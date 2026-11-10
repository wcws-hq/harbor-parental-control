package server

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestPasswordHashRoundTrip(t *testing.T) {
	h, err := hashPassword("a long enough secret")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=65536,t=2,p=2$") {
		t.Fatalf("unexpected hash format %q", h)
	}
	if !verifyPassword("a long enough secret", h) {
		t.Error("correct password rejected")
	}
	if verifyPassword("a long enough secreT", h) {
		t.Error("wrong password accepted")
	}
	if verifyPassword("x", "not a hash") {
		t.Error("garbage hash accepted")
	}
}

func TestThrottle(t *testing.T) {
	th := newThrottle(3, time.Minute, 15*time.Minute)
	now := monday10
	for i := range 2 {
		th.fail("k", now)
		if _, blocked := th.blocked("k", now); blocked {
			t.Fatalf("blocked after %d failures", i+1)
		}
	}
	th.fail("k", now)
	wait, blocked := th.blocked("k", now)
	if !blocked || wait != 15*time.Minute {
		t.Fatalf("expected a 15 minute lock, got %v %v", wait, blocked)
	}
	if _, blocked := th.blocked("other", now); blocked {
		t.Error("a different key must not be blocked")
	}
	if _, blocked := th.blocked("k", now.Add(15*time.Minute)); blocked {
		t.Error("lock must end after 15 minutes")
	}
	th.reset("k")
	th.fail("k", now)
	if _, blocked := th.blocked("k", now); blocked {
		t.Error("reset must clear the failure count")
	}
}

func TestSetupLoginLogout(t *testing.T) {
	e := newEnv(t)

	var sess struct {
		User       *User `json:"user"`
		NeedsSetup bool  `json:"needsSetup"`
	}
	e.mustCall("GET", "/api/session", nil, &sess)
	if sess.User != nil || !sess.NeedsSetup {
		t.Fatalf("fresh server must ask for setup, got %+v", sess)
	}
	if st := e.call("GET", "/api/profiles", nil, nil); st != http.StatusUnauthorized {
		t.Fatalf("anonymous profiles call: want 401, got %d", st)
	}
	if st := e.call("POST", "/api/setup", map[string]string{"name": "Alex", "email": "alex@example.com", "password": "short"}, nil); st != http.StatusBadRequest {
		t.Fatalf("short password: want 400, got %d", st)
	}
	if st := e.call("POST", "/api/setup", map[string]string{"name": "Alex", "email": "not-an-email", "password": testPassword}, nil); st != http.StatusBadRequest {
		t.Fatalf("bad email: want 400, got %d", st)
	}

	u := e.setup()
	if u.Email != "alex@example.com" || u.ID == "" {
		t.Fatalf("unexpected user %+v", u)
	}
	if st := e.call("POST", "/api/setup", map[string]string{"name": "Eve", "email": "eve@example.com", "password": testPassword}, nil); st != http.StatusConflict {
		t.Fatalf("second setup: want 409, got %d", st)
	}
	e.mustCall("GET", "/api/session", nil, &sess)
	if sess.User == nil || sess.User.ID != u.ID || sess.NeedsSetup {
		t.Fatalf("after setup the session must be signed in, got %+v", sess)
	}

	e.mustCall("POST", "/api/logout", nil, nil)
	if st := e.call("GET", "/api/profiles", nil, nil); st != http.StatusUnauthorized {
		t.Fatalf("after logout: want 401, got %d", st)
	}
	e.mustCall("POST", "/api/login", map[string]string{"email": "ALEX@example.com", "password": testPassword}, nil)
	if st := e.call("GET", "/api/profiles", nil, nil); st != http.StatusOK {
		t.Fatalf("after login: want 200, got %d", st)
	}
}

func TestSessionCookieFlagsAndSliding(t *testing.T) {
	e := newEnv(t)
	req, _ := http.NewRequest("POST", e.ts.URL+"/api/setup", strings.NewReader(`{"name":"Alex","email":"alex@example.com","password":"`+testPassword+`"}`))
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	var c *http.Cookie
	for _, ck := range resp.Cookies() {
		if ck.Name == sessionCookie {
			c = ck
		}
	}
	if c == nil || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.MaxAge != 14*24*3600 {
		t.Fatalf("session cookie flags wrong: %+v", c)
	}
	if c.Value == "" || strings.Contains(c.Value, "alex") {
		t.Fatal("cookie value must be an opaque token")
	}
	var stored string
	if err := e.srv.store.db.QueryRow(`SELECT token_hash FROM sessions`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == c.Value || stored != hashToken(c.Value) {
		t.Fatal("the session token must be stored hashed")
	}

	// The expiry slides forward once the session has been idle for a while.
	e.http.Jar.SetCookies(mustURL(e.ts.URL), []*http.Cookie{c})
	var before int64
	e.srv.store.db.QueryRow(`SELECT expires_at FROM sessions`).Scan(&before)
	e.clock.Advance(2 * time.Hour)
	if st := e.call("GET", "/api/profiles", nil, nil); st != http.StatusOK {
		t.Fatalf("status %d", st)
	}
	var after int64
	e.srv.store.db.QueryRow(`SELECT expires_at FROM sessions`).Scan(&after)
	if after-before != int64(2*time.Hour/time.Millisecond) {
		t.Fatalf("expiry moved by %d ms, want 2h", after-before)
	}

	// Left alone for longer than the idle limit the session is dead.
	e.clock.Advance(15 * 24 * time.Hour)
	if st := e.call("GET", "/api/profiles", nil, nil); st != http.StatusUnauthorized {
		t.Fatalf("expired session: want 401, got %d", st)
	}
}

func TestLoginThrottle(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.mustCall("POST", "/api/logout", nil, nil)

	bad := map[string]string{"email": "alex@example.com", "password": "wrong password!"}
	for i := range 5 {
		if st := e.call("POST", "/api/login", bad, nil); st != http.StatusUnauthorized {
			t.Fatalf("attempt %d: want 401, got %d", i+1, st)
		}
	}
	// Locked now, even with the right password.
	good := map[string]string{"email": "alex@example.com", "password": testPassword}
	if st := e.call("POST", "/api/login", good, nil); st != http.StatusTooManyRequests {
		t.Fatalf("locked login: want 429, got %d", st)
	}
	// A different email from the same address is tracked separately.
	if st := e.call("POST", "/api/login", map[string]string{"email": "other@example.com", "password": "wrong password!"}, nil); st != http.StatusUnauthorized {
		t.Fatalf("other email: want 401, got %d", st)
	}
	// After the lock period the right password works again.
	e.clock.Advance(16 * time.Minute)
	if st := e.call("POST", "/api/login", good, nil); st != http.StatusOK {
		t.Fatalf("after lock: want 200, got %d", st)
	}
}

func TestOriginCheck(t *testing.T) {
	e := newEnv(t)
	e.setup()
	body := map[string]string{"name": "Sam"}
	if st := e.callWith(e.http, "POST", "/api/profiles", body, nil, map[string]string{"Origin": "https://evil.example"}); st != http.StatusForbidden {
		t.Fatalf("cross-origin POST: want 403, got %d", st)
	}
	if st := e.callWith(e.http, "POST", "/api/profiles", body, nil, map[string]string{"Origin": e.ts.URL}); st != http.StatusOK {
		t.Fatalf("same-origin POST: want 200, got %d", st)
	}
	if st := e.callWith(e.http, "POST", "/api/profiles", body, nil, map[string]string{"Sec-Fetch-Site": "cross-site"}); st != http.StatusForbidden {
		t.Fatalf("cross-site fetch metadata: want 403, got %d", st)
	}
	// GET is never blocked by the origin check.
	if st := e.callWith(e.http, "GET", "/api/profiles", nil, nil, map[string]string{"Origin": "https://evil.example"}); st != http.StatusOK {
		t.Fatalf("GET: want 200, got %d", st)
	}
}

func TestUsersAndPassword(t *testing.T) {
	e := newEnv(t)
	me := e.setup()

	var other User
	e.mustCall("POST", "/api/users", map[string]string{"name": "Jo", "email": "jo@example.com", "password": testPassword}, &other)
	if st := e.call("POST", "/api/users", map[string]string{"name": "Jo", "email": "JO@example.com", "password": testPassword}, nil); st != http.StatusConflict {
		t.Fatalf("duplicate email: want 409, got %d", st)
	}
	var users []User
	e.mustCall("GET", "/api/users", nil, &users)
	if len(users) != 2 {
		t.Fatalf("want 2 users, got %d", len(users))
	}
	if st := e.call("DELETE", "/api/users/"+me.ID, nil, nil); st != http.StatusBadRequest {
		t.Fatalf("deleting yourself: want 400, got %d", st)
	}
	e.mustCall("DELETE", "/api/users/"+other.ID, nil, nil)

	// Change password; another session of the same user is signed out.
	second := newClientFor(e)
	e.callWith(second, "POST", "/api/login", map[string]string{"email": "alex@example.com", "password": testPassword}, nil, nil)
	if st := e.callWith(second, "GET", "/api/profiles", nil, nil, nil); st != http.StatusOK {
		t.Fatalf("second session: %d", st)
	}
	if st := e.call("POST", "/api/password", map[string]string{"current": "wrong password!", "next": "another long secret"}, nil); st != http.StatusForbidden {
		t.Fatalf("wrong current password: want 403, got %d", st)
	}
	if st := e.call("POST", "/api/password", map[string]string{"current": testPassword, "next": "short"}, nil); st != http.StatusBadRequest {
		t.Fatalf("short new password: want 400, got %d", st)
	}
	e.mustCall("POST", "/api/password", map[string]string{"current": testPassword, "next": "another long secret"}, nil)
	if st := e.callWith(second, "GET", "/api/profiles", nil, nil, nil); st != http.StatusUnauthorized {
		t.Fatalf("other session after password change: want 401, got %d", st)
	}
	if st := e.call("GET", "/api/profiles", nil, nil); st != http.StatusOK {
		t.Fatalf("current session must survive: %d", st)
	}
	// The last remaining parent cannot be removed by anyone.
	if err := e.srv.store.DeleteUser(t.Context(), me.ID); err == nil {
		t.Fatal("deleting the last user must fail")
	}
}
