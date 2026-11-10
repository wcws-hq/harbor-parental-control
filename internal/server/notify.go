package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"harbor/internal/mail"
	"harbor/internal/proto"
	"harbor/internal/push"
)

const tamperNoticeEvery = 30 * time.Minute

// pushWorkers bounds how many pushes one broadcast sends at the same time.
const pushWorkers = 8

// maxPushSubs is how many notification devices one parent can register.
const maxPushSubs = 10

var errPushHost = errors.New("the push endpoint is not on an allowed push service host (see HARBOR_PUSH_HOSTS)")

// webPusher sends Web Push messages signed with the stored VAPID keys. It only
// talks to the push services in the allow-list and never to a private address.
type webPusher struct {
	keys    push.Keys
	subject func(ctx context.Context) string
	hosts   []string // HARBOR_PUSH_HOSTS
}

func (w *webPusher) Send(ctx context.Context, sub push.Subscription, p push.Payload) error {
	if !push.EndpointAllowed(sub.Endpoint, w.hosts) {
		return errPushHost
	}
	return push.NewSender(w.keys, w.subject(ctx), push.WithDialControl(refuseBlocked)).Send(ctx, sub, p)
}

// vapidSubject is the contact URI push services may use to reach the operator.
func (s *Server) vapidSubject(ctx context.Context) string {
	if s.cfg.VAPIDSubject != "" {
		return s.cfg.VAPIDSubject
	}
	if u, err := s.store.FirstUser(ctx); err == nil {
		return "mailto:" + u.Email
	}
	return "mailto:harbor@localhost"
}

// pushToAll sends p to every subscription of the household and drops the ones
// the push service reports as gone. It returns how many were delivered. At most
// pushWorkers requests run at the same time.
func (s *Server) pushToAll(ctx context.Context, p push.Payload) (sent, total int) {
	subs, err := s.store.PushSubs(ctx)
	if err != nil {
		s.log.Warn("load push subscriptions", "err", err)
		return 0, 0
	}
	var ok atomic.Int64
	var wg sync.WaitGroup
	slots := make(chan struct{}, pushWorkers)
	for _, sub := range subs {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			err := s.pusher.Send(ctx, push.Subscription{Endpoint: sub.Endpoint, P256dh: sub.P256dh, Auth: sub.Auth}, p)
			switch {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, push.ErrGone):
				if derr := s.store.DeletePushSub(ctx, sub.Endpoint); derr != nil {
					s.log.Warn("delete gone push subscription", "err", derr)
				}
			default:
				s.log.Warn("push failed", "kind", p.Kind, "err", err)
			}
		})
	}
	wg.Wait()
	return int(ok.Load()), len(subs)
}

// notifyRequest tells the parents about a new request: Web Push first, and an
// email to the first parent when no phone is subscribed.
func (s *Server) notifyRequest(req *RequestRow) {
	ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
	defer cancel()
	isTime := req.Kind == requestKindTime
	p := push.Payload{
		Kind: "request",
		ID:   req.ID,
		Req:  req.Kind,
		URL:  "/requests/" + req.ID,
		Tag:  "request-" + req.ID,
	}
	var subject, text, htmlBody string
	if isTime {
		left := s.timeLeftToday(ctx, req.ProfileID)
		p.Minutes = req.Minutes
		p.Title = fmt.Sprintf("%s asks for %d more minutes", req.ProfileName, req.Minutes)
		p.Body = joinNonEmpty(" ", noteSentence(req.Note), left)
		subject = p.Title
		text = p.Title + ".\n"
		htmlBody = "<p>" + html.EscapeString(p.Title) + ".</p>"
		if left != "" {
			text += left + "\n"
			htmlBody += "<p>" + html.EscapeString(left) + "</p>"
		}
	} else {
		p.Title = req.ProfileName + " is asking for access"
		p.Body = req.Host
		if req.Note != "" {
			p.Body += ": " + truncate(req.Note, 120)
		}
		subject = req.ProfileName + " is asking to visit " + req.Host
		text = fmt.Sprintf("%s is asking to visit %s.\n", req.ProfileName, req.Host)
		htmlBody = fmt.Sprintf("<p>%s is asking to visit <strong>%s</strong>.</p>", html.EscapeString(req.ProfileName), html.EscapeString(req.Host))
	}
	if _, total := s.pushToAll(ctx, p); total > 0 || !s.mailConfigured {
		return
	}
	parent, err := s.store.FirstUser(ctx)
	if err != nil {
		return
	}
	if req.Note != "" {
		text += "They wrote: " + req.Note + "\n"
		htmlBody += "<p>They wrote: " + html.EscapeString(req.Note) + "</p>"
	}
	if s.cfg.PublicURL != "" {
		link := s.cfg.PublicURL + "/requests/" + req.ID
		text += "Open Harbor to answer: " + link + "\n"
		htmlBody += fmt.Sprintf(`<p><a href="%s">Open Harbor to answer</a></p>`, html.EscapeString(link))
	}
	err = s.mail.Send(ctx, mail.Message{To: []string{parent.Email}, Subject: subject, HTML: htmlBody, Text: text})
	if err != nil {
		s.log.Warn("send request email", "err", err)
	}
}

func noteSentence(note string) string {
	if note == "" {
		return ""
	}
	return truncate(note, 120) + "."
}

func joinNonEmpty(sep string, parts ...string) string {
	var out []string
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, sep)
}

// timeLeftToday describes how much computer time a child has left today, or ""
// when that is unbounded or unknown.
func (s *Server) timeLeftToday(ctx context.Context, profileID string) string {
	now := s.now()
	loc, _, err := s.location(ctx)
	if err != nil {
		return ""
	}
	prof, err := s.store.Profile(ctx, profileID, now)
	if err != nil {
		return ""
	}
	devices, err := s.store.Devices(ctx)
	if err != nil {
		return ""
	}
	op, err := s.profileOverview(ctx, prof, devices, now.In(loc))
	if err != nil || op.SecondsLeft == nil {
		return ""
	}
	if *op.SecondsLeft <= 0 {
		return "No time left today."
	}
	return fmt.Sprintf("%d min left today.", (*op.SecondsLeft+59)/60)
}

// triggerEventNotice sends a push for events that need a parent's attention.
func (s *Server) triggerEventNotice(ev proto.StoredEvent) {
	switch ev.Kind {
	case proto.KindAlert, proto.KindTamper:
	case proto.KindSession:
		s.triggerLimitNotice(ev)
		return
	default:
		return
	}
	s.spawn(func() {
		ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
		defer cancel()
		var p push.Payload
		switch ev.Kind {
		case proto.KindAlert:
			var d proto.AlertData
			if json.Unmarshal(ev.Data, &d) != nil {
				return
			}
			who := "Your child"
			if prof, err := s.store.Profile(ctx, ev.ProfileID, s.now()); err == nil {
				who = prof.Name
			}
			body := fmt.Sprintf("%q in %s. %s", d.Term, d.Source, truncate(d.Detail, 120))
			if d.Pack != "" {
				body = fmt.Sprintf("%s: %q in %s. %s", d.Pack, d.Term, d.Source, truncate(d.Detail, 120))
			}
			p = push.Payload{
				Kind:  "alert",
				Title: who + ": flagged word",
				Body:  body,
				URL:   "/activity",
				Tag:   "alert-" + ev.ProfileID,
			}
		case proto.KindTamper:
			if !s.tamper.allow(ev.DeviceID, s.now()) {
				return
			}
			var d proto.TamperData
			if json.Unmarshal(ev.Data, &d) != nil {
				return
			}
			p = push.Payload{
				Kind:  "tamper",
				Title: ev.DeviceName + ": tampering detected",
				Body:  truncate(d.Detail, 160),
				URL:   "/more/computers",
				Tag:   "tamper-" + ev.DeviceID,
			}
		}
		s.pushToAll(ctx, p)
	})
}

// triggerLimitNotice tells the parents when a child's session was locked by the
// schedule or the daily limit, once per child, reason and day.
func (s *Server) triggerLimitNotice(ev proto.StoredEvent) {
	var d proto.SessionData
	if ev.ProfileID == "" || json.Unmarshal(ev.Data, &d) != nil || d.State != "forced-lock" {
		return
	}
	what := ""
	switch d.Why {
	case "limit":
		what = "daily limit"
	case "schedule":
		what = "schedule end"
	default:
		return
	}
	s.spawn(func() {
		ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
		defer cancel()
		loc, _, err := s.location(ctx)
		if err != nil {
			s.log.Warn("limit notice timezone", "err", err)
			return
		}
		if !s.limits.first(ev.ProfileID, d.Why, s.now().In(loc).Format("2006-01-02")) {
			return
		}
		prof, err := s.store.Profile(ctx, ev.ProfileID, s.now())
		if err != nil {
			return
		}
		s.pushToAll(ctx, push.Payload{
			Kind:  "limit",
			Title: prof.Name + " reached the " + what,
			Body:  "Computer locked on " + ev.DeviceName + ".",
			URL:   "/",
			Tag:   "limit-" + ev.ProfileID + "-" + d.Why,
		})
	})
}

// dailyNotices remembers which notices were already sent today.
type dailyNotices struct {
	mu   sync.Mutex
	last map[string]string // profile + reason -> day
}

func newDailyNotices() *dailyNotices { return &dailyNotices{last: map[string]string{}} }

// first reports whether this is the first call for the profile and reason on day.
func (d *dailyNotices) first(profileID, reason, day string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	key := profileID + "/" + reason
	if d.last[key] == day {
		return false
	}
	d.last[key] = day
	return true
}

// tamperLimiter allows one tamper notification per device per 30 minutes.
type tamperLimiter struct {
	mu   sync.Mutex
	last map[string]time.Time
}

func newTamperLimiter() *tamperLimiter { return &tamperLimiter{last: map[string]time.Time{}} }

func (t *tamperLimiter) allow(deviceID string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if last, ok := t.last[deviceID]; ok && now.Sub(last) < tamperNoticeEvery {
		return false
	}
	t.last[deviceID] = now
	return true
}

// ---------------------------------------------------------------- push endpoints

func (s *Server) handlePushKey(w http.ResponseWriter, r *http.Request, _ User) error {
	writeJSON(w, http.StatusOK, map[string]string{"publicKey": s.vapidPublic})
	return nil
}

func (s *Server) handlePushSubscribe(w http.ResponseWriter, r *http.Request, u User) error {
	var in struct {
		Subscription struct {
			Endpoint string `json:"endpoint"`
			Keys     struct {
				P256dh string `json:"p256dh"`
				Auth   string `json:"auth"`
			} `json:"keys"`
		} `json:"subscription"`
		Label string `json:"label"`
	}
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	sub := in.Subscription
	if len(sub.Endpoint) == 0 || len(sub.Endpoint) > 2048 || !push.EndpointAllowed(sub.Endpoint, s.cfg.PushHosts) ||
		sub.Keys.P256dh == "" || sub.Keys.Auth == "" || len(sub.Keys.P256dh) > 256 || len(sub.Keys.Auth) > 256 {
		return errf(http.StatusBadRequest, "That push subscription is not valid.")
	}
	label, _ := cleanText(truncate(in.Label, 80), 80)
	err := s.store.UpsertPushSub(r.Context(), u.ID, PushSub{Endpoint: sub.Endpoint, P256dh: sub.Keys.P256dh, Auth: sub.Keys.Auth, Label: label}, ms(s.now()), maxPushSubs)
	if errors.Is(err, errLimit) {
		return errf(http.StatusConflict, "You can turn notifications on for at most %d devices. Remove one first.", maxPushSubs)
	}
	if err != nil {
		return err
	}
	writeOK(w)
	return nil
}

func (s *Server) handlePushUnsubscribe(w http.ResponseWriter, r *http.Request, _ User) error {
	var in struct {
		Endpoint string `json:"endpoint"`
	}
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	if in.Endpoint == "" {
		return errf(http.StatusBadRequest, "An endpoint is required.")
	}
	if err := s.store.DeletePushSub(r.Context(), in.Endpoint); err != nil {
		return err
	}
	writeOK(w)
	return nil
}

func (s *Server) handlePushTest(w http.ResponseWriter, r *http.Request, _ User) error {
	sent, _ := s.pushToAll(r.Context(), push.Payload{
		Kind:  "test",
		Title: "Harbor",
		Body:  "Notifications are working.",
		URL:   "/",
		Tag:   "test",
	})
	writeJSON(w, http.StatusOK, map[string]int{"sent": sent})
	return nil
}
