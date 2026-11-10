package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"harbor/internal/mail"
	"harbor/internal/proto"
	"harbor/internal/report"
)

const maxReportRange = 366 * 24 * time.Hour

// resolveRange fills in defaults (the last seven days) and validates a range given in unix ms.
func (s *Server) resolveRange(from, to int64) (int64, int64, error) {
	if to == 0 {
		to = ms(s.now())
	}
	if from == 0 {
		from = to - 7*24*60*60*1000
	}
	if from < 0 || to <= from {
		return 0, 0, errf(http.StatusBadRequest, "The end of the range must be after its start.")
	}
	if time.Duration(to-from)*time.Millisecond > maxReportRange {
		return 0, 0, errf(http.StatusBadRequest, "A report can cover at most one year.")
	}
	return from, to, nil
}

// buildReport collects the stored events and requests of one child (all
// children when profileID is empty) and builds the report. Requests come from
// the requests table with their final status, so each one is counted once.
func (s *Server) buildReport(ctx context.Context, profileID string, from, to int64, baseURL string) (report.Report, error) {
	loc, _, err := s.location(ctx)
	if err != nil {
		return report.Report{}, err
	}
	all, err := s.store.Profiles(ctx, s.now())
	if err != nil {
		return report.Report{}, err
	}
	ps, err := s.packs.get(ctx)
	if err != nil {
		return report.Report{}, err
	}
	var infos []report.ProfileInfo
	ids := []string{}
	keywords := map[string][]string{}
	for _, p := range all {
		if profileID != "" && p.ID != profileID {
			continue
		}
		infos = append(infos, report.ProfileInfo{ID: p.ID, Name: p.Name})
		ids = append(ids, p.ID)
		_, keywords[p.ID] = ps.merged(p)
	}
	if profileID != "" && len(infos) == 0 {
		return report.Report{}, ErrNotFound
	}
	events, err := s.store.ReportEvents(ctx, ids, from, to)
	if err != nil {
		return report.Report{}, err
	}
	reqs, err := s.store.RequestsInRange(ctx, ids, from, to)
	if err != nil {
		return report.Report{}, err
	}
	for _, rq := range reqs {
		data, err := json.Marshal(requestData(rq))
		if err != nil {
			return report.Report{}, err
		}
		events = append(events, proto.StoredEvent{
			DeviceID: rq.DeviceID, DeviceName: rq.DeviceName, ProfileID: rq.ProfileID, User: rq.User,
			TS: rq.CreatedAt, Kind: proto.KindRequest, Data: data,
		})
	}
	return report.Build(report.Input{
		From:     time.UnixMilli(from).In(loc),
		To:       time.UnixMilli(to).In(loc),
		TZ:       loc,
		Profiles: infos,
		Events:   events,
		BaseURL:  baseURL,
		Flagged:  func(id string) []string { return keywords[id] },
	}), nil
}

func (s *Server) reportFromQuery(r *http.Request) (report.Report, error) {
	from, err := queryInt(r, "from", 0, 0, 1<<62)
	if err != nil {
		return report.Report{}, err
	}
	to, err := queryInt(r, "to", 0, 0, 1<<62)
	if err != nil {
		return report.Report{}, err
	}
	if from, to, err = s.resolveRange(from, to); err != nil {
		return report.Report{}, err
	}
	return s.buildReport(r.Context(), r.URL.Query().Get("profile"), from, to, s.baseURL(r))
}

func (s *Server) handleReport(w http.ResponseWriter, r *http.Request, _ User) error {
	rep, err := s.reportFromQuery(r)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, rep)
	return nil
}

func (s *Server) handleReportHTML(w http.ResponseWriter, r *http.Request, _ User) error {
	rep, err := s.reportFromQuery(r)
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	// The email markup is styled inline and may be shown in a frame of the app.
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'self'")
	_, _ = w.Write([]byte(report.RenderHTML(rep, s.baseURL(r))))
	return nil
}

func (s *Server) handleReportSend(w http.ResponseWriter, r *http.Request, _ User) error {
	var in struct {
		From    int64  `json:"from"`
		To      int64  `json:"to"`
		Profile string `json:"profile"`
	}
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	from, to, err := s.resolveRange(in.From, in.To)
	if err != nil {
		return err
	}
	sent, err := s.sendReport(r.Context(), in.Profile, from, to, s.baseURL(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]int{"sent": sent})
	return nil
}

// reportRecipients is the configured list, or every parent when none is set.
func (s *Server) reportRecipients(ctx context.Context, g General) ([]string, error) {
	if len(g.Report.Recipients) > 0 {
		return g.Report.Recipients, nil
	}
	users, err := s.store.Users(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(users))
	for _, u := range users {
		out = append(out, u.Email)
	}
	return out, nil
}

// sendReport emails the report to each recipient and returns how many were sent.
func (s *Server) sendReport(ctx context.Context, profileID string, from, to int64, baseURL string) (int, error) {
	loc, g, err := s.location(ctx)
	if err != nil {
		return 0, err
	}
	recipients, err := s.reportRecipients(ctx, g)
	if err != nil {
		return 0, err
	}
	if len(recipients) == 0 {
		return 0, errf(http.StatusBadRequest, "There is nobody to send the report to.")
	}
	rep, err := s.buildReport(ctx, profileID, from, to, baseURL)
	if err != nil {
		return 0, err
	}
	const day = "Jan 2"
	subject := fmt.Sprintf("Harbor report: %s to %s", time.UnixMilli(from).In(loc).Format(day), time.UnixMilli(to).In(loc).Format(day))
	msg := mail.Message{Subject: subject, HTML: report.RenderHTML(rep, baseURL), Text: report.RenderText(rep, baseURL)}
	sent := 0
	var lastErr error
	for _, addr := range recipients {
		m := msg
		m.To = []string{addr}
		if err := s.mail.Send(ctx, m); err != nil {
			s.log.Warn("send report", "err", err)
			lastErr = err
			continue
		}
		sent++
	}
	if sent == 0 && lastErr != nil {
		return 0, errf(http.StatusBadGateway, "The email could not be sent. Check the email settings.")
	}
	return sent, nil
}
