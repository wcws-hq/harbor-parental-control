package server

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
)

const (
	argonTime    = 2
	argonMemory  = 64 * 1024 // KiB
	argonThreads = 2
	argonKeyLen  = 32
	argonSaltLen = 16

	sessionCookie     = "harbor_session"        // the name before the __Host- prefix; still read for one release
	hostSessionCookie = "__Host-harbor_session" // the name used over https
	// reauthWindow is how long a sign-in or a step-up counts as fresh for
	// operations that create persistence or take over an account.
	reauthWindow    = 10 * time.Minute
	sessionAbsolute = 30 * 24 * time.Hour // longest a session lives, however busy
	sessionIdle     = 14 * 24 * time.Hour // longest a session lives without being used
	sessionSlide    = time.Hour           // how stale last_seen may get before it is refreshed
	minPasswordLen  = 10
	maxPasswordLen  = 256
)

func hashPassword(pw string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(pw), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

// verifyPassword compares pw to an encoded argon2id hash in constant time.
func verifyPassword(pw, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false
	}
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
		return false
	}
	if m == 0 || m > 1<<20 || t == 0 || t > 16 || p == 0 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) == 0 {
		return false
	}
	got := argon2.IDKey([]byte(pw), salt, t, m, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// ---------------------------------------------------------------- throttle

// throttle blocks a key for lock after max failures inside window.
type throttle struct {
	max    int
	window time.Duration
	lock   time.Duration

	mu sync.Mutex
	m  map[string]*attempt
}

type attempt struct {
	fails int
	first time.Time
	until time.Time
}

const throttleCap = 10000

func newThrottle(max int, window, lock time.Duration) *throttle {
	return &throttle{max: max, window: window, lock: lock, m: map[string]*attempt{}}
}

// blocked reports whether key is locked and for how long.
func (t *throttle) blocked(key string, now time.Time) (time.Duration, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	a := t.m[key]
	if a == nil || !now.Before(a.until) {
		return 0, false
	}
	return a.until.Sub(now), true
}

// fail records one failure and locks the key when the budget is spent.
func (t *throttle) fail(key string, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	a := t.m[key]
	if a == nil {
		if len(t.m) >= throttleCap {
			t.sweepLocked(now)
			for k := range t.m {
				if len(t.m) < throttleCap {
					break
				}
				delete(t.m, k)
			}
		}
		a = &attempt{first: now}
		t.m[key] = a
	}
	if now.Sub(a.first) > t.window && !now.Before(a.until) {
		a.fails, a.first = 0, now
	}
	a.fails++
	if a.fails >= t.max {
		a.until = now.Add(t.lock)
		a.fails = 0
		a.first = now
	}
}

func (t *throttle) reset(key string) {
	t.mu.Lock()
	delete(t.m, key)
	t.mu.Unlock()
}

func (t *throttle) sweep(now time.Time) {
	t.mu.Lock()
	t.sweepLocked(now)
	t.mu.Unlock()
}

func (t *throttle) sweepLocked(now time.Time) {
	for k, a := range t.m {
		if !now.Before(a.until) && now.Sub(a.first) > t.window {
			delete(t.m, k)
		}
	}
}

// ---------------------------------------------------------------- request helpers

// clientAddr is the caller's address as text. It is the visitor's address
// only behind a trusted proxy (HARBOR_TRUST_PROXY): then the address comes
// from the header named by HARBOR_CLIENT_IP_HEADER when it holds an IP, else
// from the rightmost X-Forwarded-For entry that is not a private or loopback
// address (those are the proxies in front of this server). Whatever is not
// valid or not trusted falls back to the connection's own address. Without
// proxy trust no header is read, so a client cannot choose its own address.
func (s *Server) clientAddr(r *http.Request) string {
	if s.cfg.TrustProxy {
		if h := s.cfg.ClientIPHeader; h != "" {
			if a, ok := parseClientAddr(r.Header.Get(h)); ok {
				return a.String()
			}
		}
		if a, ok := forwardedClient(r.Header.Values("X-Forwarded-For")); ok {
			return a.String()
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// clientIP is the key under which a caller is throttled: its address, with an
// IPv6 address reduced to its /64 so that one network cannot dodge a limit by
// rotating through the addresses it was given.
func (s *Server) clientIP(r *http.Request) string {
	text := s.clientAddr(r)
	a, err := netip.ParseAddr(text)
	if err != nil {
		return text
	}
	if a = a.Unmap(); a.Is6() {
		return netip.PrefixFrom(a, 64).Masked().Addr().String()
	}
	return a.String()
}

// parseClientAddr reads an IP address from a header value.
func parseClientAddr(v string) (netip.Addr, bool) {
	a, err := netip.ParseAddr(strings.TrimSpace(v))
	if err != nil || a.Zone() != "" {
		return netip.Addr{}, false
	}
	return a.Unmap(), true
}

// forwardedClient walks X-Forwarded-For from the right, where the nearest
// proxy appended the address it saw, and returns the first entry that is not
// private or loopback. An entry that is not an IP ends the walk: nothing to its
// left can be trusted.
func forwardedClient(values []string) (netip.Addr, bool) {
	parts := strings.Split(strings.Join(values, ","), ",")
	for i := len(parts) - 1; i >= 0; i-- {
		a, ok := parseClientAddr(parts[i])
		if !ok {
			return netip.Addr{}, false
		}
		if !blockedAddr(a) {
			return a, true
		}
	}
	return netip.Addr{}, false
}

func (s *Server) isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if s.cfg.TrustProxy && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return true
	}
	return strings.HasPrefix(s.cfg.PublicURL, "https://")
}

// originOK implements the CSRF defence for state-changing API calls: the
// Origin header, when present, must name this server.
func (s *Server) originOK(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return r.Header.Get("Sec-Fetch-Site") != "cross-site"
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	if s.cfg.TrustProxy {
		if fh := r.Header.Get("X-Forwarded-Host"); fh != "" && strings.EqualFold(u.Host, strings.TrimSpace(strings.Split(fh, ",")[0])) {
			return true
		}
	}
	if s.cfg.PublicURL != "" {
		if pu, err := url.Parse(s.cfg.PublicURL); err == nil && strings.EqualFold(u.Host, pu.Host) {
			return true
		}
	}
	return false
}

// sessionExpiry is when a session ends unless it is used again: sessionIdle
// after its last use, but never later than sessionAbsolute after it began.
func sessionExpiry(created, lastSeen time.Time) time.Time {
	idle, abs := lastSeen.Add(sessionIdle), created.Add(sessionAbsolute)
	if abs.Before(idle) {
		return abs
	}
	return idle
}

// sessionCookieName is the cookie that carries the session over this
// connection. Over https it has the __Host- prefix: browsers then accept it
// only when it is Secure, has Path=/ and no Domain, so a sibling subdomain can
// neither set nor overwrite it.
func (s *Server) sessionCookieName(r *http.Request) string {
	if s.isHTTPS(r) {
		return hostSessionCookie
	}
	return sessionCookie
}

// sessionToken is the session secret r presents. Over https a cookie under the
// old, unprefixed name is still accepted for one release so that sessions
// survive the upgrade; legacy says that is where it came from.
func (s *Server) sessionToken(r *http.Request) (token string, legacy bool) {
	name := s.sessionCookieName(r)
	if c, err := r.Cookie(name); err == nil && c.Value != "" {
		return c.Value, false
	}
	if name != sessionCookie {
		if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
			return c.Value, true
		}
	}
	return "", false
}

// sessionHash is the stored hash of the session r presents, "" without one.
func (s *Server) sessionHash(r *http.Request) string {
	if token, _ := s.sessionToken(r); token != "" {
		return hashToken(token)
	}
	return ""
}

// dropLegacyCookie ends the unprefixed cookie of the previous release, if the
// browser still sends one.
func (s *Server) dropLegacyCookie(w http.ResponseWriter, r *http.Request) {
	if s.sessionCookieName(r) == sessionCookie {
		return
	}
	if _, err := r.Cookie(sessionCookie); err != nil {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.sessionCookieName(r),
		Value:    token,
		Path:     "/",
		MaxAge:   max(1, int(expires.Sub(s.now())/time.Second)),
		HttpOnly: true,
		Secure:   s.isHTTPS(r),
		SameSite: http.SameSiteStrictMode,
	})
	s.dropLegacyCookie(w, r)
}

func (s *Server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.sessionCookieName(r),
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.isHTTPS(r),
		SameSite: http.SameSiteStrictMode,
	})
	s.dropLegacyCookie(w, r)
}

// clientTag is the address and user agent of a request as kept in sessions and
// the audit log: control characters removed, length bounded.
func (s *Server) clientTag(r *http.Request) (ip, ua string) {
	return cleanLogText(s.clientAddr(r), 45), cleanLogText(r.UserAgent(), 200)
}

// startSession signs u in with a brand new session and token. A session the
// request already presented is ended, so a cookie never outlives a sign-in.
func (s *Server) startSession(w http.ResponseWriter, r *http.Request, u User) error {
	for _, name := range []string{s.sessionCookieName(r), sessionCookie} {
		if c, err := r.Cookie(name); err == nil && c.Value != "" {
			if err := s.store.DeleteSession(r.Context(), hashToken(c.Value)); err != nil {
				return err
			}
		}
	}
	token := newToken()
	now := s.now()
	expires := sessionExpiry(now, now)
	ip, ua := s.clientTag(r)
	if err := s.store.CreateSession(r.Context(), NewSession{
		TokenHash: hashToken(token), ID: newID(), UserID: u.ID, UA: ua, IP: ip, Now: ms(now), Expires: ms(expires),
	}); err != nil {
		return err
	}
	s.setSessionCookie(w, r, token, expires)
	return nil
}

// sessionUser resolves the cookie to a user, sliding the expiry when due.
// It returns the stored token hash so callers can keep or end that session.
// A session that arrived under the old cookie name is moved to the new one.
func (s *Server) sessionUser(w http.ResponseWriter, r *http.Request) (User, string, error) {
	token, legacy := s.sessionToken(r)
	if token == "" {
		return User{}, "", ErrNotFound
	}
	hash := hashToken(token)
	now := s.now()
	u, created, lastSeen, err := s.store.SessionUser(r.Context(), hash, ms(now))
	if err != nil {
		return User{}, "", err
	}
	if legacy || now.Sub(time.UnixMilli(lastSeen)) > sessionSlide {
		expires := sessionExpiry(time.UnixMilli(created), now)
		if err := s.store.SlideSession(r.Context(), hash, ms(now), ms(expires)); err == nil {
			s.setSessionCookie(w, r, token, expires)
		}
	}
	return u, hash, nil
}
