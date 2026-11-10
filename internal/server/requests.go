package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"harbor/internal/proto"
)

const (
	requestDedupeWindow = 10 * time.Minute
	requestTTL          = 30 * time.Minute

	requestKindSite = "site"
	requestKindTime = "time"

	minAskMinutes   = 5
	maxAskMinutes   = 180
	maxGrantMinutes = 240
)

// onAsk turns a block-page "Ask permission" press into a request.
func (s *Server) onAsk(ctx context.Context, dev *Device, a proto.Ask) error {
	user := strings.ToLower(strings.TrimSpace(a.User))
	if a.ID == "" || len(a.ID) > 128 {
		return nil
	}
	kind, host, minutes := requestKindSite, "", 0
	switch a.Kind {
	case "", requestKindSite:
		h, ok := cleanHost(a.Host)
		if !ok {
			return nil
		}
		host = h
	case requestKindTime:
		if a.Minutes < minAskMinutes || a.Minutes > maxAskMinutes {
			return nil
		}
		kind, minutes = requestKindTime, a.Minutes
	default:
		return nil
	}
	accounts, err := s.store.AccountProfiles(ctx, dev.ID)
	if err != nil {
		return err
	}
	profileID := accounts[user]
	if profileID == "" {
		return nil // not a monitored child, nobody to ask on behalf of
	}
	now := s.now()
	row := &RequestRow{
		ID: newID(), ProfileID: profileID, DeviceID: dev.ID, User: user, Kind: kind, Host: host, Minutes: minutes,
		URL: truncate(a.URL, 2048), Title: truncate(a.Title, 300), Note: truncate(strings.TrimSpace(a.Note), 500),
		CreatedAt: ms(now),
	}
	if kind == requestKindTime {
		row.URL, row.Title = "", ""
	}
	req, created, updated, err := s.store.CreateRequest(ctx, row, a.ID, ms(now.Add(-requestDedupeWindow)))
	if err != nil {
		return err
	}
	if updated {
		s.sse.publish("request", req)
	}
	if !created {
		return nil
	}
	if err := s.recordRequestEvent(ctx, req); err != nil {
		return err
	}
	s.sse.publish("request", req)
	s.spawn(func() { s.notifyRequest(req) })
	return nil
}

// recordRequestEvent writes the server-made `request` activity event for the
// current state of a request.
func (s *Server) recordRequestEvent(ctx context.Context, req *RequestRow) error {
	data, err := json.Marshal(requestData(req))
	if err != nil {
		return err
	}
	now := ms(s.now())
	row := eventRow{
		DeviceID: req.DeviceID, EventID: "request-" + req.ID + "-" + req.Status, ProfileID: req.ProfileID,
		User: req.User, TS: now, Kind: proto.KindRequest, Data: data,
	}
	seq, inserted, err := s.store.InsertEvent(ctx, row)
	if err != nil || !inserted {
		return err
	}
	s.publishActivity(proto.StoredEvent{
		Seq: seq, DeviceID: row.DeviceID, DeviceName: req.DeviceName, ProfileID: row.ProfileID,
		User: row.User, TS: now, Kind: row.Kind, Data: data,
	})
	return nil
}

// requestData is the activity-event payload describing a request.
func requestData(req *RequestRow) proto.RequestData {
	return proto.RequestData{
		RequestID: req.ID, Host: req.Host, Status: req.Status, Duration: req.Duration,
		Kind: req.Kind, Minutes: req.Minutes, DecidedBy: req.DecidedBy,
	}
}

func (s *Server) handleRequests(w http.ResponseWriter, r *http.Request, _ User) error {
	status := r.URL.Query().Get("status")
	if status != "" && status != "pending" && status != "all" {
		return errf(http.StatusBadRequest, "status must be pending or all.")
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 200 {
			return errf(http.StatusBadRequest, "limit must be between 1 and 200.")
		}
		limit = n
	}
	rows, err := s.store.Requests(r.Context(), status != "all", limit)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, rows)
	return nil
}

func (s *Server) handleDecide(w http.ResponseWriter, r *http.Request, u User) error {
	id := r.PathValue("id")
	var in struct {
		Decision string `json:"decision"`
		Duration string `json:"duration"`
		Minutes  int    `json:"minutes"`
	}
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	if in.Decision != "allow" && in.Decision != "deny" {
		return errf(http.StatusBadRequest, "Decision must be allow or deny.")
	}
	row, err := s.store.Request(r.Context(), id)
	if err != nil {
		return err
	}
	var grantUntil *int64
	status := "denied"
	duration := ""
	minutes := 0
	if in.Decision == "allow" {
		status = "allowed"
		if row.Kind == requestKindTime {
			if in.Minutes < minAskMinutes || in.Minutes > maxGrantMinutes {
				return errf(http.StatusBadRequest, "The minutes must be between 5 and 240.")
			}
			minutes = in.Minutes
		} else {
			until, err := s.grantUntil(r.Context(), in.Duration)
			if err != nil {
				return err
			}
			grantUntil, duration = &until, in.Duration
		}
	}
	if row.Status != "pending" {
		return errf(http.StatusConflict, "This request was already answered.")
	}
	now := s.now()
	bonusDate := ""
	if minutes > 0 {
		loc, _, err := s.location(r.Context())
		if err != nil {
			return err
		}
		bonusDate = now.In(loc).Format("2006-01-02")
	}
	changed, err := s.store.DecideRequest(r.Context(), id, status, duration, u.Name, minutes, bonusDate, ms(now), ms(now.Add(-requestTTL)), grantUntil)
	if err != nil {
		return err
	}
	if !changed {
		s.expireRequests(r.Context())
		return errf(http.StatusConflict, "This request has expired or was already answered.")
	}
	row, err = s.store.Request(r.Context(), id)
	if err != nil {
		return err
	}

	if grantUntil != nil || minutes > 0 {
		if err := s.policyChanged(r.Context(), policyScope{Profiles: []string{row.ProfileID}}); err != nil {
			return err
		}
	}
	s.sendDecisions(r.Context(), row, grantUntil)
	if err := s.recordRequestEvent(r.Context(), row); err != nil {
		return err
	}
	s.sse.publish("request", row)
	writeJSON(w, http.StatusOK, row)
	return nil
}

// sendDecisions answers every agent ask behind a request. An agent that is
// offline learns about an allow from the grant or bonus in its next policy.
func (s *Server) sendDecisions(ctx context.Context, row *RequestRow, grantUntil *int64) {
	asks, err := s.store.RequestAsks(ctx, row.ID)
	if err != nil {
		s.log.Warn("load request asks", "request", row.ID, "err", err)
		return
	}
	d := proto.Decision{Decision: "deny", Host: row.Host, Kind: row.Kind}
	if row.Status == "allowed" {
		d.Decision = "allow"
		if row.Kind == requestKindTime {
			d.Minutes = row.Minutes
		}
	}
	if grantUntil != nil {
		d.Until = *grantUntil
	}
	for _, a := range asks {
		d.ID = a.AskID
		s.hub.send(a.DeviceID, proto.MsgDecision, d)
	}
}

// expireRequests marks stale pending requests as expired and tells the phones.
func (s *Server) expireRequests(ctx context.Context) {
	now := s.now()
	ids, err := s.store.ExpireRequests(ctx, ms(now.Add(-requestTTL)), ms(now))
	if err != nil {
		s.log.Warn("expire requests", "err", err)
		return
	}
	for _, id := range ids {
		if row, err := s.store.Request(ctx, id); err == nil {
			s.sse.publish("request", row)
		}
	}
}
