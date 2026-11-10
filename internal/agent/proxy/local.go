package proxy

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"harbor/internal/agent/blockpage"
	"harbor/internal/policy"
	"harbor/internal/proto"
)

const (
	askBodyMax = 4 << 10
	askNoteMax = 140
	askURLMax  = 2048
	asksPerMin = 6
	// askRequestsPerMin bounds all requests to the ask endpoint, answered from
	// the local state or not.
	askRequestsPerMin = 30
	askUnreached      = "Your parent cannot be reached right now. Please try again in a little while."

	// helpHost is the pseudo-host of the computer time page. The proxy answers
	// it itself for monitored users and never resolves or contacts it.
	helpHost = "harbor.help"

	kindSite = "site"
	kindTime = "time"
	// askMinutesMin and askMinutesMax bound the minutes a child can ask for.
	askMinutesMin = 5
	askMinutesMax = 180
)

// askLimiter lets a user through max times per minute. It stops a child from
// flooding the parent with requests, or the agent with work.
type askLimiter struct {
	max   int
	mu    sync.Mutex
	times map[string][]time.Time
}

func newAskLimiter(max int) *askLimiter {
	return &askLimiter{max: max, times: map[string][]time.Time{}}
}

func (l *askLimiter) allow(user string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	kept := l.times[user][:0]
	for _, t := range l.times[user] {
		if now.Sub(t) < time.Minute {
			kept = append(kept, t)
		}
	}
	if len(kept) >= l.max {
		l.times[user] = kept
		return false
	}
	l.times[user] = append(kept, now)
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// local answers requests under proto.BlockPathPrefix. They are never
// forwarded to the real site.
func (s *Server) local(w http.ResponseWriter, r *http.Request, a actor, host string) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == proto.BlockPathPrefix+"ask":
		s.handleAsk(w, r, a, host)
	case r.Method == http.MethodGet && r.URL.Path == proto.BlockPathPrefix+"status":
		s.handleStatus(w, r, a, host)
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	}
}

type askBody struct {
	Note    string `json:"note"`
	URL     string `json:"url"`
	Kind    string `json:"kind"`
	Minutes int    `json:"minutes"`
}

func (s *Server) handleAsk(w http.ResponseWriter, r *http.Request, a actor, host string) {
	// Before anything is decoded or decided: a flood of requests must cost the
	// agent next to nothing, whichever branch they would have taken.
	if !s.askGate.allow(a.user, s.now()) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Too many requests. Please wait a minute and try again."})
		return
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "Something went wrong. Please reload the page."})
		return
	}
	var body askBody
	r.Body = http.MaxBytesReader(w, r.Body, askBodyMax)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && err != io.EOF {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Something went wrong. Please reload the page."})
		return
	}

	// time requests come from the time page only, and the time page asks for nothing else
	switch body.Kind {
	case kindTime:
		if host != helpHost {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Something went wrong. Please reload the page."})
			return
		}
		if body.Minutes < askMinutesMin || body.Minutes > askMinutesMax {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("Please ask for between %d and %d minutes.", askMinutesMin, askMinutesMax)})
			return
		}
		s.submit(w, a, timeKey(a.user), proto.Ask{Kind: kindTime, Minutes: body.Minutes, Note: cleanNote(body.Note)})
		return
	case "", kindSite:
		if host == helpHost {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Something went wrong. Please reload the page."})
			return
		}
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Something went wrong. Please reload the page."})
		return
	}

	d := s.decide(a, host, policy.Navigation)
	switch d.Action {
	case policy.Block:
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "This site cannot be requested."})
		return
	case policy.Allow:
		// already approved, for example a moment ago; the page will reload into it
		id := uuid.NewString()
		s.decisions.AddAnswered(id, host, StatusAllow)
		writeJSON(w, http.StatusOK, map[string]string{"id": id})
		return
	}
	s.submit(w, a, host, proto.Ask{Host: host, URL: askURL(body.URL, host), Note: cleanNote(body.Note)})
}

// timeKey is the key an open time request is remembered under. It cannot
// collide with a host name.
func timeKey(user string) string { return "time|" + user }

// submit sends ask to the parent unless one is already open under key, and
// answers the page with the id to poll.
func (s *Server) submit(w http.ResponseWriter, a actor, key string, ask proto.Ask) {
	if id, ok := s.decisions.Pending(key); ok {
		writeJSON(w, http.StatusOK, map[string]string{"id": id})
		return
	}
	if !s.asks.allow(a.user, s.now()) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "You have asked a lot just now. Please wait a minute and try again."})
		return
	}
	ask.ID = uuid.NewString()
	ask.User = a.user
	if s.cfg.Asker == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": askUnreached})
		return
	}
	if err := s.cfg.Asker.SendAsk(ask); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": askUnreached})
		return
	}
	s.decisions.AddPending(ask.ID, key)
	writeJSON(w, http.StatusOK, map[string]string{"id": ask.ID})
}

// askURL accepts the page's own URL only when it belongs to the host being
// asked about, otherwise it falls back to the site root.
func askURL(raw, host string) string {
	fallback := "https://" + host + "/"
	if raw == "" || len(raw) > askURLMax {
		return fallback
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || policy.Normalize(u.Hostname()) != host {
		return fallback
	}
	u.User = nil
	u.Fragment = ""
	u.RawFragment = ""
	return u.String()
}

func cleanNote(s string) string {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	if utf8.RuneCountInString(s) > askNoteMax {
		s = string([]rune(s)[:askNoteMax])
	}
	return s
}

type statusBody struct {
	Status  string `json:"status"`
	Minutes int    `json:"minutes,omitempty"` // time requests: minutes granted
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request, a actor, host string) {
	id := r.URL.Query().Get("id")
	if !validID(id) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
		return
	}
	out := statusBody{Status: s.decisions.Status(id), Minutes: s.decisions.Minutes(id)}
	// A newer grant beats an older answer, and a grant that arrived through the
	// policy (not through this ask) must also release the page. The time page
	// has no site to release.
	if host != helpHost && s.decide(a, host, policy.Navigation).Action == policy.Allow {
		out.Status = StatusAllow
	}
	writeJSON(w, http.StatusOK, out)
}

// help answers every request to helpHost: the computer time page and the
// reserved paths it talks to. Nothing is forwarded.
func (s *Server) help(w http.ResponseWriter, r *http.Request, a actor) {
	if strings.HasPrefix(r.URL.Path, proto.BlockPathPrefix) {
		s.local(w, r, a, helpHost)
		return
	}
	setPageHeaders(w)
	if r.URL.Path != "/" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		if r.Method != http.MethodHead {
			w.Write([]byte("Not found.\n"))
		}
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	used := 0
	if s.cfg.Usage != nil {
		used = s.cfg.Usage(a.user)
	}
	left := 0
	if st := policy.EvaluateSchedule(a.prof, a.snap.In(s.now()), used); st.Allowed {
		left = st.SecondsLeft
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		w.Write(blockpage.RenderTime(blockpage.TimeData{Name: a.prof.Name, UsedSec: used, LeftSec: left}))
	}
}
