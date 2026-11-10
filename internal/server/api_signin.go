package server

import (
	"context"
	"net/http"
	"strings"
	"time"

	"harbor/internal/push"
)

// signInFloor is the default least time the email step of sign-in takes,
// however little work it did, so the response time does not tell whether an
// email belongs to a parent.
const signInFloor = 50 * time.Millisecond

// padTo waits until at least floor has passed since start.
func (s *Server) padTo(ctx context.Context, start time.Time, floor time.Duration) {
	if d := floor - time.Since(start); d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-t.C:
		case <-ctx.Done():
		}
	}
}

// handleIdentify tells the sign-in screen which methods to offer for an email.
// An email that is unknown and one that has no passkey both answer
// ["password"]; only an account with a passkey answers differently. The
// answer, its shape and its timing never depend on whether the account exists
// otherwise, and the step is rate limited per address and per email.
func (s *Server) handleIdentify(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Email string `json:"email"`
	}
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	email, err := normalizeEmail(in.Email)
	if err != nil {
		return err
	}
	ip := s.clientIP(r)
	if err := s.throttled(w, s.identifyIPThrottle, ip); err != nil {
		return err
	}
	if err := s.throttled(w, s.identifyEmailThrottle, email); err != nil {
		return err
	}
	now := s.now()
	s.identifyIPThrottle.fail(ip, now)
	s.identifyEmailThrottle.fail(email, now)
	start := time.Now()
	state, err := s.store.SignInMethods(r.Context(), email)
	if err != nil {
		return err
	}
	methods := []string{"password"}
	if state.Passkeys > 0 {
		methods = []string{"passkey"}
		if state.PasswordLogin {
			methods = append(methods, "password")
		}
	}
	s.padTo(r.Context(), start, s.signInFloor)
	writeJSON(w, http.StatusOK, map[string]any{"methods": methods})
	return nil
}

// alertRepeatedFailures tells the parents that sign-ins keep failing for an
// existing account. The guard calls it at most once per hour per account. The
// audit row is written first so it is there when the push arrives.
func (s *Server) alertRepeatedFailures(email string) {
	s.spawn(func() {
		ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
		defer cancel()
		s.record(ctx, NewAudit{ActorName: "Harbor", Kind: "login_alert", Detail: email}, nil)
		s.pushToAll(ctx, push.Payload{
			Kind:  "security",
			Title: "Repeated failed sign-ins for " + email,
			Body:  "If this was not you, open More, then Security, and sign out everywhere.",
			URL:   "/more/security",
			Tag:   "signin-" + backoffKey("alert", email),
		})
	})
}

// ---------------------------------------------------------------- sessions

// SessionView is the REST shape of a sign-in session.
type SessionView struct {
	ID         string `json:"id"`
	Device     string `json:"device"`
	IP         string `json:"ip"`
	CreatedAt  int64  `json:"createdAt"`
	LastUsedAt int64  `json:"lastUsedAt"`
	Current    bool   `json:"current"`
}

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request, u User) error {
	rows, err := s.store.Sessions(r.Context(), u.ID, s.sessionHash(r), ms(s.now()))
	if err != nil {
		return err
	}
	out := make([]SessionView, len(rows))
	for i, row := range rows {
		out[i] = SessionView{ID: row.ID, Device: deviceLabel(row.UA), IP: row.IP, CreatedAt: row.CreatedAt, LastUsedAt: row.LastSeen, Current: row.Current}
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) handleRevokeSession(w http.ResponseWriter, r *http.Request, u User) error {
	hash, ua, err := s.store.RevokeSession(r.Context(), u.ID, r.PathValue("id"))
	if err != nil {
		return err
	}
	if hash == s.sessionHash(r) {
		s.clearSessionCookie(w, r)
	}
	s.audit(r, u, "session_revoked", deviceLabel(ua))
	writeOK(w)
	return nil
}

// handleSignOutEverywhere ends every session of the parent, this one included.
func (s *Server) handleSignOutEverywhere(w http.ResponseWriter, r *http.Request, u User) error {
	if err := s.store.DeleteSessions(r.Context(), u.ID); err != nil {
		return err
	}
	s.clearSessionCookie(w, r)
	s.audit(r, u, "signed_out_everywhere", "")
	writeOK(w)
	return nil
}

// deviceLabel names the browser and system in a user agent, like "Safari on
// iPhone". It is a label for a person to recognise, not a fingerprint.
func deviceLabel(ua string) string {
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(ua, s) {
				return true
			}
		}
		return false
	}
	var browser string
	switch {
	case has("Edg/", "EdgA/", "EdgiOS/"):
		browser = "Edge"
	case has("OPR/", "Opera"):
		browser = "Opera"
	case has("Firefox/", "FxiOS/"):
		browser = "Firefox"
	case has("Chrome/", "CriOS/"):
		browser = "Chrome"
	case has("Safari/"):
		browser = "Safari"
	}
	var system string
	switch {
	case has("iPhone"):
		system = "iPhone"
	case has("iPad"):
		system = "iPad"
	case has("Android"):
		system = "Android"
	case has("Windows"):
		system = "Windows"
	case has("Macintosh", "Mac OS X"):
		system = "Mac"
	case has("CrOS"):
		system = "Chromebook"
	case has("Linux", "X11"):
		system = "Linux"
	}
	switch {
	case browser != "" && system != "":
		return browser + " on " + system
	case browser != "":
		return browser
	case system != "":
		return system
	}
	return "Unknown device"
}
