package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------- helpers

type reply struct {
	status  int
	header  http.Header
	cookies []*http.Cookie
	body    []byte
	took    time.Duration
}

func (r reply) errText() string {
	var v struct{ Error string }
	_ = json.Unmarshal(r.body, &v)
	return v.Error
}

// send performs a JSON request as client c and keeps the headers and timing.
func (e *env) send(c *http.Client, method, path string, body any, hdr map[string]string) reply {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.ts.URL+path, rd)
	if err != nil {
		e.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	start := time.Now()
	resp, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return reply{status: resp.StatusCode, header: resp.Header, cookies: resp.Cookies(), body: raw, took: time.Since(start)}
}

// fromIP makes the server see the request as coming from ip.
func fromIP(ip string) map[string]string { return map[string]string{"X-Forwarded-For": ip} }

// ipEnv is an environment that trusts X-Forwarded-For, so one test can play
// many addresses.
func ipEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.srv.cfg.TrustProxy = true
	return e
}

func (e *env) identify(email string, ip string) reply {
	e.t.Helper()
	return e.send(e.newClient(), "POST", "/api/login/identify", map[string]string{"email": email}, fromIP(ip))
}

func (e *env) loginAttempt(c *http.Client, email, password, ip string) reply {
	e.t.Helper()
	return e.send(c, "POST", "/api/login", map[string]string{"email": email, "password": password}, fromIP(ip))
}

func (e *env) sessionCookieOf(c *http.Client) string {
	for _, ck := range c.Jar.Cookies(mustURL(e.ts.URL)) {
		if ck.Name == sessionCookie {
			return ck.Value
		}
	}
	return ""
}

func (e *env) sessionCount() int {
	var n int
	if err := e.srv.store.db.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func mean(ds []time.Duration) time.Duration {
	var sum time.Duration
	for _, d := range ds {
		sum += d
	}
	return sum / time.Duration(len(ds))
}

func absDur(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

// signInFixture has four parents: alex (password only, signed in on e.http),
// bob (passkey and password), carol (passkey only) and the unknown ghost.
type signInFixture struct {
	bob, carol       *http.Client
	bobKey, carolKey *softAuthenticator
}

func (e *env) signInFixture(origin string) signInFixture {
	e.t.Helper()
	e.setup()
	var f signInFixture
	f.bob = e.addParent("Bob", "bob@example.com")
	f.bobKey = newSoftAuthenticator(e.t, origin)
	if st, _ := e.registerPasskey(f.bob, f.bobKey, "Phone"); st != http.StatusOK {
		e.t.Fatalf("bob passkey: %d", st)
	}
	f.carol = e.addParent("Carol", "carol@example.com")
	f.carolKey = newSoftAuthenticator(e.t, origin)
	if st, _ := e.registerPasskey(f.carol, f.carolKey, "Laptop"); st != http.StatusOK {
		e.t.Fatalf("carol passkey: %d", st)
	}
	if st := e.callWith(f.carol, "PUT", "/api/account/password-login", map[string]any{"enabled": false}, nil, nil); st != http.StatusOK {
		e.t.Fatalf("carol password off: %d", st)
	}
	return f
}

// ---------------------------------------------------------------- identify

func TestIdentifyAnswersWithoutRevealingAccounts(t *testing.T) {
	e, origin := passkeyEnv(t)
	e.srv.cfg.TrustProxy = true
	e.signInFixture(origin)

	want := map[string]string{
		"alex@example.com":  `{"methods":["password"]}`,
		"ghost@example.com": `{"methods":["password"]}`,
		"bob@example.com":   `{"methods":["passkey","password"]}`,
		"carol@example.com": `{"methods":["passkey"]}`,
	}
	for email, body := range want {
		r := e.identify(email, "11.0.0.1")
		if r.status != http.StatusOK || strings.TrimSpace(string(r.body)) != body {
			t.Errorf("identify %s: %d %s, want %s", email, r.status, r.body, body)
		}
	}
	// The email is normalised like everywhere else.
	if r := e.identify("  BOB@example.com ", "11.0.0.2"); !strings.Contains(string(r.body), `"passkey"`) {
		t.Errorf("identify must normalise the email: %s", r.body)
	}
	if r := e.identify("not an email", "11.0.0.3"); r.status != http.StatusBadRequest {
		t.Errorf("malformed email: want 400, got %d", r.status)
	}

	// An unknown email and a known one without a passkey are the same on the
	// wire, byte for byte, headers included.
	known, unknown := e.identify("alex@example.com", "11.0.1.1"), e.identify("ghost@example.com", "11.0.1.2")
	if !bytes.Equal(known.body, unknown.body) || known.status != unknown.status ||
		known.header.Get("Content-Type") != unknown.header.Get("Content-Type") || len(known.cookies)+len(unknown.cookies) != 0 {
		t.Errorf("identify differs: %q %v vs %q %v", known.body, known.header, unknown.body, unknown.header)
	}
}

func TestIdentifyTakesTheSameTime(t *testing.T) {
	e := ipEnv(t)
	e.setup()
	var known, unknown []time.Duration
	for i := range 12 {
		known = append(known, e.identify("alex@example.com", fmt.Sprintf("11.1.0.%d", i)).took)
		unknown = append(unknown, e.identify("ghost@example.com", fmt.Sprintf("11.2.0.%d", i)).took)
	}
	for _, d := range append(slices.Clone(known), unknown...) {
		if d < signInFloor-5*time.Millisecond {
			t.Fatalf("an answer came back in %v, under the %v floor", d, signInFloor)
		}
	}
	if diff := absDur(mean(known) - mean(unknown)); diff > 20*time.Millisecond {
		t.Errorf("mean identify time differs by %v (known %v, unknown %v)", diff, mean(known), mean(unknown))
	}
}

func TestIdentifyIsRateLimitedAlike(t *testing.T) {
	e := ipEnv(t)
	e.setup()
	e.srv.signInFloor = 0

	// Per email: 30 answers in five minutes, from any address, for any email.
	for _, email := range []string{"alex@example.com", "ghost@example.com"} {
		var last reply
		for i := range 31 {
			last = e.identify(email, fmt.Sprintf("11.3.%d.%d", len(email), i))
			if i < 30 && last.status != http.StatusOK {
				t.Fatalf("%s: request %d refused with %d", email, i+1, last.status)
			}
		}
		if last.status != http.StatusTooManyRequests || last.header.Get("Retry-After") == "" {
			t.Fatalf("%s: want 429 with Retry-After, got %d", email, last.status)
		}
		if msg := last.errText(); msg != "Too many failed attempts. Try again in 5 minutes." {
			t.Errorf("%s: refusal = %q", email, msg)
		}
	}

	// Per address: 20 a minute whatever the emails are, known or not.
	ok, refused := 0, 0
	for i := range 25 {
		email := fmt.Sprintf("person%d@example.com", i)
		if i%2 == 0 {
			email = fmt.Sprintf("alex+%d@example.com", i) // none of these exist
		}
		switch r := e.identify(email, "11.9.9.9"); r.status {
		case http.StatusOK:
			ok++
		case http.StatusTooManyRequests:
			refused++
		default:
			t.Fatalf("status %d", r.status)
		}
	}
	if ok != 20 || refused != 5 {
		t.Errorf("per address: %d answered, %d refused, want 20 and 5", ok, refused)
	}
	// The limit lifts.
	e.clock.Advance(6 * time.Minute)
	if r := e.identify("alex@example.com", "11.9.9.9"); r.status != http.StatusOK {
		t.Errorf("after the lock: %d", r.status)
	}
}

// ---------------------------------------------------------------- backoff

func newTestGuard(t *testing.T) (*loginGuard, *Store) {
	t.Helper()
	st, err := openStore(t.Context(), filepath.Join(t.TempDir(), "harbor.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	g, err := newLoginGuard(t.Context(), st, slog.New(slog.NewTextHandler(io.Discard, nil)), monday10)
	if err != nil {
		t.Fatal(err)
	}
	return g, st
}

func TestBackoffSchedule(t *testing.T) {
	g, _ := newTestGuard(t)
	ctx := t.Context()
	now := monday10
	// Five failures, then 1, 2, 5 and 15 minutes, then an hour from there on.
	want := []time.Duration{0, 0, 0, 0, time.Minute, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, time.Hour, time.Hour}
	for i, w := range want {
		if wait := g.wait("1.2.3.4", "a@example.com", now); wait != 0 {
			t.Fatalf("failure %d: locked for %v before the attempt", i+1, wait)
		}
		g.failed(ctx, "1.2.3.4", "a@example.com", now, true)
		if got := g.wait("1.2.3.4", "a@example.com", now); got != w {
			t.Fatalf("after failure %d: locked for %v, want %v", i+1, got, w)
		}
		now = now.Add(w)
	}
	// Another address and another email are not held by that pair.
	if wait := g.wait("5.6.7.8", "a@example.com", now); wait != 0 {
		t.Errorf("another address: locked for %v", wait)
	}
	if wait := g.wait("1.2.3.4", "b@example.com", now); wait != 0 {
		t.Errorf("another email: locked for %v", wait)
	}
	// A success forgets the pair.
	g.succeeded(ctx, "1.2.3.4", "a@example.com", now)
	g.failed(ctx, "1.2.3.4", "a@example.com", now, true)
	if wait := g.wait("1.2.3.4", "a@example.com", now); wait != 0 {
		t.Errorf("after a success: locked for %v", wait)
	}
}

func TestBackoffEmailCeilingAndAddressLimit(t *testing.T) {
	g, _ := newTestGuard(t)
	ctx := t.Context()
	// Guesses for one email from many addresses: nothing until 25, then at
	// most 15 minutes however long it goes on.
	for i := range 24 {
		g.failed(ctx, fmt.Sprintf("9.9.9.%d", i), "a@example.com", monday10, true)
	}
	if wait := g.wait("8.8.8.8", "a@example.com", monday10); wait != 0 {
		t.Fatalf("24 failures: locked for %v", wait)
	}
	for i := 24; i < 200; i++ {
		g.failed(ctx, fmt.Sprintf("9.9.9.%d", i), "a@example.com", monday10, true)
	}
	if wait := g.wait("8.8.8.8", "a@example.com", monday10); wait != 15*time.Minute {
		t.Fatalf("the email ceiling must be 15 minutes, got %v", wait)
	}
	if wait := g.wait("8.8.8.8", "a@example.com", monday10.Add(16*time.Minute)); wait != 0 {
		t.Errorf("the email lock must end: %v", wait)
	}
	// One address trying many emails is stopped after 30 failures.
	for i := range 29 {
		g.failed(ctx, "7.7.7.7", fmt.Sprintf("u%d@example.com", i), monday10, false)
	}
	if wait := g.wait("7.7.7.7", "fresh@example.com", monday10); wait != 0 {
		t.Fatalf("29 failures: locked for %v", wait)
	}
	g.failed(ctx, "7.7.7.7", "last@example.com", monday10, false)
	if wait := g.wait("7.7.7.7", "fresh@example.com", monday10); wait != time.Minute {
		t.Errorf("30 failures from one address: locked for %v, want 1m", wait)
	}
}

func TestBackoffForgetsAfterADay(t *testing.T) {
	g, _ := newTestGuard(t)
	ctx := t.Context()
	for range 4 {
		g.failed(ctx, "1.1.1.1", "a@example.com", monday10, true)
	}
	later := monday10.Add(25 * time.Hour)
	for range 4 {
		g.failed(ctx, "1.1.1.1", "a@example.com", later, true)
	}
	if wait := g.wait("1.1.1.1", "a@example.com", later); wait != 0 {
		t.Errorf("failures a day apart must not add up: locked for %v", wait)
	}
}

func TestBackoffSurvivesARestartOfTheStore(t *testing.T) {
	g, st := newTestGuard(t)
	ctx := t.Context()
	for range 6 {
		g.failed(ctx, "1.2.3.4", "a@example.com", monday10, true)
	}
	want := g.wait("1.2.3.4", "a@example.com", monday10)
	if want != 2*time.Minute {
		t.Fatalf("setup: locked for %v", want)
	}

	// A new guard over the same store is what a restart produces.
	again, err := newLoginGuard(ctx, st, slog.New(slog.NewTextHandler(io.Discard, nil)), monday10)
	if err != nil {
		t.Fatal(err)
	}
	if got := again.wait("1.2.3.4", "a@example.com", monday10); got != want {
		t.Fatalf("after a restart: locked for %v, want %v", got, want)
	}
	// The count carries on where it stopped: the next failure is the 7th.
	again.failed(ctx, "1.2.3.4", "a@example.com", monday10.Add(want), true)
	if got := again.wait("1.2.3.4", "a@example.com", monday10.Add(want)); got != 5*time.Minute {
		t.Errorf("seventh failure after a restart: locked for %v, want 5m", got)
	}
	// What a success forgot stays forgotten.
	again.succeeded(ctx, "1.2.3.4", "a@example.com", monday10)
	third, err := newLoginGuard(ctx, st, slog.New(slog.NewTextHandler(io.Discard, nil)), monday10)
	if err != nil {
		t.Fatal(err)
	}
	if got := third.wait("1.2.3.4", "a@example.com", monday10); got != 0 {
		t.Errorf("after a success and a restart: locked for %v", got)
	}
	// Quiet counters are dropped from the database by the sweep.
	third.failed(ctx, "2.2.2.2", "b@example.com", monday10, true)
	third.sweep(ctx, monday10.Add(25*time.Hour))
	rows, err := st.LoadBackoff(ctx, 0)
	if err != nil || len(rows) != 0 {
		t.Errorf("rows left after the sweep: %v %v", rows, err)
	}
}

func TestLoginBackoffSurvivesAServerRestart(t *testing.T) {
	e := newEnv(t)
	e.setup()
	for i := range 5 {
		if st := e.passwordLogin(e.newClient(), "alex@example.com", "wrong password!"); st != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d", i+1, st)
		}
	}
	if st := e.passwordLogin(e.newClient(), "alex@example.com", testPassword); st != http.StatusTooManyRequests {
		t.Fatalf("locked: %d", st)
	}

	// A second server on the same database stands in for the restarted one.
	srv2, err := New(context.Background(), e.srv.cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{
		Mail: e.mail, Pusher: e.push, Now: e.clock.Now, Web: e.srv.web,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts2 := httptest.NewServer(srv2.Handler())
	t.Cleanup(func() { ts2.Close(); srv2.Close() })
	body, _ := json.Marshal(map[string]string{"email": "alex@example.com", "password": testPassword})
	resp, err := http.Post(ts2.URL+"/api/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("after a restart the lock must hold: %d", resp.StatusCode)
	}
	e.clock.Advance(2 * time.Minute)
	resp, err = http.Post(ts2.URL+"/api/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("after the lock: %d", resp.StatusCode)
	}
}

func TestLoginThrottleDoesNotRevealAccounts(t *testing.T) {
	e := ipEnv(t)
	e.setup()
	e.mustCall("POST", "/api/logout", nil, nil)

	type run struct {
		statuses []int
		locked   reply
		goodPw   reply
	}
	attempt := func(email string) run {
		var r run
		for range 7 {
			rep := e.loginAttempt(e.newClient(), email, "wrong password!", "20.0.0.1")
			r.statuses = append(r.statuses, rep.status)
			r.locked = rep
		}
		r.goodPw = e.loginAttempt(e.newClient(), email, testPassword, "20.0.0.1")
		return r
	}
	known, unknown := attempt("alex@example.com"), attempt("ghost@example.com")
	if fmt.Sprint(known.statuses) != fmt.Sprint(unknown.statuses) || fmt.Sprint(known.statuses) != "[401 401 401 401 401 429 429]" {
		t.Fatalf("statuses: known %v, unknown %v", known.statuses, unknown.statuses)
	}
	if known.locked.errText() != unknown.locked.errText() || known.locked.header.Get("Retry-After") != unknown.locked.header.Get("Retry-After") {
		t.Errorf("refusals differ: %q/%q vs %q/%q", known.locked.errText(), known.locked.header.Get("Retry-After"),
			unknown.locked.errText(), unknown.locked.header.Get("Retry-After"))
	}
	// Even the right password is refused while locked, with the same answer.
	if known.goodPw.status != http.StatusTooManyRequests || known.goodPw.errText() != unknown.goodPw.errText() {
		t.Errorf("right password while locked: %d %q vs %d %q", known.goodPw.status, known.goodPw.errText(), unknown.goodPw.status, unknown.goodPw.errText())
	}
	// An attacker at one address does not lock the parent out elsewhere.
	if r := e.loginAttempt(e.newClient(), "alex@example.com", testPassword, "20.0.0.2"); r.status != http.StatusOK {
		t.Errorf("the parent from another address: %d", r.status)
	}
}

func TestEmailWideLockIsShortAndPasskeyIsUnaffected(t *testing.T) {
	e, origin := passkeyEnv(t)
	e.srv.cfg.TrustProxy = true
	f := e.signInFixture(origin)

	// 25 wrong guesses from 25 addresses lock the email for a minute.
	for i := range 25 {
		if r := e.loginAttempt(e.newClient(), "bob@example.com", "wrong password!", fmt.Sprintf("30.0.0.%d", i)); r.status != http.StatusUnauthorized {
			t.Fatalf("guess %d: %d", i+1, r.status)
		}
	}
	good := e.loginAttempt(e.newClient(), "bob@example.com", testPassword, "30.1.0.1")
	if good.status != http.StatusTooManyRequests {
		t.Fatalf("email lock: want 429, got %d", good.status)
	}
	// Bob can still sign in with his passkey, which also clears the lock.
	c := e.newClient()
	var begin ceremonyReply[requestOptions]
	e.callWith(c, "POST", "/api/login/passkey/begin", map[string]string{"email": "bob@example.com"}, &begin, nil)
	if st := e.callWith(c, "POST", "/api/login/passkey/finish",
		map[string]any{"ceremony": begin.Ceremony, "credential": f.bobKey.get(begin.Options)}, nil, nil); st != http.StatusOK {
		t.Fatalf("passkey sign-in during the lock: %d", st)
	}
	if r := e.loginAttempt(e.newClient(), "bob@example.com", testPassword, "30.1.0.2"); r.status != http.StatusOK {
		t.Errorf("password after the passkey sign-in: %d", r.status)
	}
}

func TestRepeatedFailuresNotifyOncePerHour(t *testing.T) {
	e := ipEnv(t)
	e.setup()
	e.subscribePush("https://push.example/phone")
	fail := func(email string, n int, ipBase string) {
		for i := range n {
			e.loginAttempt(e.newClient(), email, "wrong password!", fmt.Sprintf("%s.%d", ipBase, i))
		}
	}

	// Strangers' emails are nobody's business.
	fail("ghost@example.com", 8, "40.0.0")
	e.push.none(t)

	fail("alex@example.com", 4, "41.0.0")
	e.push.none(t)
	fail("alex@example.com", 1, "41.0.1")
	m := e.push.next(t)
	if m.payload.Title != "Repeated failed sign-ins for alex@example.com" || m.payload.Kind != "security" {
		t.Fatalf("notification = %+v", m.payload)
	}
	// Five more inside the hour do not notify again.
	fail("alex@example.com", 5, "41.0.2")
	e.push.none(t)
	e.clock.Advance(61 * time.Minute)
	fail("alex@example.com", 1, "41.0.3")
	e.push.next(t)

	var rows []AuditRow
	e.mustCall("GET", "/api/audit?limit=200", nil, &rows)
	alerts := 0
	for _, r := range rows {
		if r.Kind == "login_alert" {
			alerts++
			if r.Detail != "alex@example.com" {
				t.Errorf("alert detail %q", r.Detail)
			}
		}
	}
	if alerts != 2 {
		t.Errorf("%d alert rows, want 2", alerts)
	}
}

// ---------------------------------------------------------------- sessions

func TestLoginRotatesTheSession(t *testing.T) {
	e := newEnv(t)
	e.setup()
	first := e.sessionCookieOf(e.http)
	if len(first) != 43 {
		t.Fatalf("session token %q must be 256 bits of base64url", first)
	}
	// Signing in again on the same browser replaces the session.
	e.mustCall("POST", "/api/login", map[string]string{"email": "alex@example.com", "password": testPassword}, nil)
	second := e.sessionCookieOf(e.http)
	if second == first || len(second) != 43 {
		t.Fatalf("token was not rotated: %q -> %q", first, second)
	}
	if n := e.sessionCount(); n != 1 {
		t.Fatalf("%d sessions after rotating, want 1", n)
	}
	other := e.newClient()
	other.Jar.SetCookies(mustURL(e.ts.URL), []*http.Cookie{{Name: sessionCookie, Value: first, Path: "/"}})
	if st := e.callWith(other, "GET", "/api/profiles", nil, nil, nil); st != http.StatusUnauthorized {
		t.Errorf("the old token must be dead: %d", st)
	}
	if st := e.call("GET", "/api/profiles", nil, nil); st != http.StatusOK {
		t.Errorf("the new token: %d", st)
	}
}

func TestSessionIdleAndAbsoluteLifetime(t *testing.T) {
	e := newEnv(t)
	e.setup()
	day := 24 * time.Hour

	// Used at least every ten days the session stays, until 30 days from the start.
	for _, d := range []time.Duration{10, 20, 29} {
		e.clock.Set(monday10.Add(d * day))
		r := e.send(e.http, "GET", "/api/profiles", nil, nil)
		if r.status != http.StatusOK {
			t.Fatalf("day %d: %d", d, r.status)
		}
		for _, ck := range r.cookies {
			if ck.Name == sessionCookie {
				remaining := monday10.Add(30 * day).Sub(e.clock.Now())
				if time.Duration(ck.MaxAge)*time.Second > remaining {
					t.Errorf("day %d: cookie lives %ds, session has only %v left", d, ck.MaxAge, remaining)
				}
			}
		}
	}
	e.clock.Set(monday10.Add(30*day + time.Hour))
	if st := e.call("GET", "/api/profiles", nil, nil); st != http.StatusUnauthorized {
		t.Fatalf("30 days after the start the session must end even though it is in use: %d", st)
	}

	// Unused for 14 days it ends well before that.
	e.clock.Set(monday10.Add(40 * day))
	e.mustCall("POST", "/api/login", map[string]string{"email": "alex@example.com", "password": testPassword}, nil)
	e.clock.Advance(13 * day)
	if st := e.call("GET", "/api/profiles", nil, nil); st != http.StatusOK {
		t.Fatalf("13 idle days: %d", st)
	}
	e.clock.Advance(15 * day)
	if st := e.call("GET", "/api/profiles", nil, nil); st != http.StatusUnauthorized {
		t.Fatalf("15 idle days: want 401, got %d", st)
	}
}

const safariPhone = "Mozilla/5.0 (iPhone; CPU iPhone OS 17_4 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.4 Mobile/15E148 Safari/604.1"

func (e *env) sessions(c *http.Client) []SessionView {
	e.t.Helper()
	var out []SessionView
	if st := e.callWith(c, "GET", "/api/sessions", nil, &out, nil); st != http.StatusOK {
		e.t.Fatalf("sessions: %d", st)
	}
	return out
}

func TestSessionListRevokeAndSignOutEverywhere(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.clock.Advance(time.Hour)
	phone := e.newClient()
	if st := e.callWith(phone, "POST", "/api/login", map[string]string{"email": "alex@example.com", "password": testPassword}, nil,
		map[string]string{"User-Agent": safariPhone}); st != http.StatusOK {
		t.Fatalf("phone sign-in: %d", st)
	}
	e.clock.Advance(time.Hour)

	rows := e.sessions(e.http)
	if len(rows) != 2 {
		t.Fatalf("sessions = %+v", rows)
	}
	// The list call itself counts as use, so this device comes first.
	if !rows[0].Current || rows[0].LastUsedAt != ms(monday10.Add(2*time.Hour)) || rows[0].Device != "Unknown device" {
		t.Errorf("this device row = %+v", rows[0])
	}
	if rows[1].Device != "Safari on iPhone" || rows[1].Current || rows[1].IP != "127.0.0.1" || rows[1].CreatedAt != ms(monday10.Add(time.Hour)) {
		t.Errorf("phone row = %+v", rows[1])
	}
	phoneRow := rows[1]
	raw, _ := json.Marshal(rows)
	if strings.Contains(string(raw), hashToken(e.sessionCookieOf(e.http))) || strings.Contains(string(raw), e.sessionCookieOf(e.http)) {
		t.Error("the list must not expose the token or its hash")
	}

	// A parent cannot touch another parent's session.
	bob := e.addParent("Bob", "bob@example.com")
	bobRow := e.sessions(bob)[0]
	if st := e.call("DELETE", "/api/sessions/"+bobRow.ID, nil, nil); st != http.StatusNotFound {
		t.Errorf("revoking another parent's session: want 404, got %d", st)
	}
	if st := e.callWith(bob, "GET", "/api/profiles", nil, nil, nil); st != http.StatusOK {
		t.Errorf("bob's session must survive: %d", st)
	}
	if st := e.call("DELETE", "/api/sessions/nope", nil, nil); st != http.StatusNotFound {
		t.Errorf("unknown id: want 404, got %d", st)
	}

	// Revoke the phone.
	if st := e.call("DELETE", "/api/sessions/"+phoneRow.ID, nil, nil); st != http.StatusOK {
		t.Fatalf("revoke: %d", st)
	}
	if st := e.callWith(phone, "GET", "/api/profiles", nil, nil, nil); st != http.StatusUnauthorized {
		t.Errorf("revoked session: want 401, got %d", st)
	}
	if n := len(e.sessions(e.http)); n != 1 {
		t.Errorf("%d sessions after revoking, want 1", n)
	}

	// Sign out everywhere ends this one too and clears the cookie.
	phone = e.newClient()
	e.passwordLogin(phone, "alex@example.com", testPassword)
	r := e.send(e.http, "POST", "/api/sessions/sign-out-everywhere", nil, nil)
	if r.status != http.StatusOK {
		t.Fatalf("sign out everywhere: %d", r.status)
	}
	cleared := false
	for _, ck := range r.cookies {
		cleared = cleared || (ck.Name == sessionCookie && ck.MaxAge < 0)
	}
	if !cleared {
		t.Error("the cookie must be cleared")
	}
	for name, c := range map[string]*http.Client{"this browser": e.http, "phone": phone} {
		if st := e.callWith(c, "GET", "/api/profiles", nil, nil, nil); st != http.StatusUnauthorized {
			t.Errorf("%s after signing out everywhere: %d", name, st)
		}
	}
	if st := e.callWith(bob, "GET", "/api/profiles", nil, nil, nil); st != http.StatusOK {
		t.Errorf("bob must stay signed in: %d", st)
	}

	// Revoking the current session signs this browser out.
	e.mustCall("POST", "/api/login", map[string]string{"email": "alex@example.com", "password": testPassword}, nil)
	cur := e.sessions(e.http)[0]
	r = e.send(e.http, "DELETE", "/api/sessions/"+cur.ID, nil, nil)
	if r.status != http.StatusOK || e.callWith(e.http, "GET", "/api/profiles", nil, nil, nil) != http.StatusUnauthorized {
		t.Errorf("revoking the current session: %d", r.status)
	}

	var audit []AuditRow
	e.mustCall("POST", "/api/login", map[string]string{"email": "alex@example.com", "password": testPassword}, nil)
	e.mustCall("GET", "/api/audit?limit=200", nil, &audit)
	var kinds []string
	for _, a := range audit {
		kinds = append(kinds, a.Kind+":"+a.Detail)
	}
	for _, want := range []string{"session_revoked:Safari on iPhone", "signed_out_everywhere:"} {
		if !slices.Contains(kinds, want) {
			t.Errorf("audit lacks %q: %v", want, kinds)
		}
	}
}

func TestSessionsNeedASession(t *testing.T) {
	e := newEnv(t)
	for _, c := range [][2]string{{"GET", "/api/sessions"}, {"DELETE", "/api/sessions/x"}, {"POST", "/api/sessions/sign-out-everywhere"}} {
		if st := e.call(c[0], c[1], nil, nil); st != http.StatusUnauthorized {
			t.Errorf("%s %s: want 401, got %d", c[0], c[1], st)
		}
	}
}

func TestPasswordChangeEndsEverySessionAndRotates(t *testing.T) {
	e := newEnv(t)
	e.setup()
	second := newClientFor(e)
	e.passwordLogin(second, "alex@example.com", testPassword)
	before := e.sessionCookieOf(e.http)
	e.mustCall("POST", "/api/password", map[string]string{"current": testPassword, "next": "another long secret"}, nil)
	if after := e.sessionCookieOf(e.http); after == "" || after == before {
		t.Errorf("this browser must get a new token: %q -> %q", before, after)
	}
	if st := e.callWith(second, "GET", "/api/profiles", nil, nil, nil); st != http.StatusUnauthorized {
		t.Errorf("other session: %d", st)
	}
	if st := e.call("GET", "/api/profiles", nil, nil); st != http.StatusOK {
		t.Errorf("this session: %d", st)
	}
	if n := e.sessionCount(); n != 1 {
		t.Errorf("%d sessions, want 1", n)
	}
}

func TestTurningPasswordOnEndsOtherSessions(t *testing.T) {
	e, origin := passkeyEnv(t)
	e.setup()
	a := newSoftAuthenticator(t, origin)
	e.registerPasskey(e.http, a, "Phone")
	e.mustCall("PUT", "/api/account/password-login", map[string]any{"enabled": false}, nil)
	second := e.newClient()
	if st := e.passkeyLogin(second, a); st != http.StatusOK {
		t.Fatalf("second session: %d", st)
	}
	before := e.sessionCookieOf(e.http)
	e.mustCall("PUT", "/api/account/password-login", map[string]any{"enabled": true, "password": "a brand new secret"}, nil)
	if e.sessionCookieOf(e.http) == before {
		t.Error("this browser must get a new token")
	}
	if st := e.callWith(second, "GET", "/api/profiles", nil, nil, nil); st != http.StatusUnauthorized {
		t.Errorf("other session: %d", st)
	}
	if st := e.call("GET", "/api/profiles", nil, nil); st != http.StatusOK {
		t.Errorf("this session: %d", st)
	}
}

func TestDeviceLabel(t *testing.T) {
	for ua, want := range map[string]string{
		safariPhone: "Safari on iPhone",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0 Safari/537.36":           "Chrome on Windows",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0 Safari/537.36 Edg/124.0": "Edge on Windows",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7; rv:125.0) Gecko/20100101 Firefox/125.0":                                "Firefox on Mac",
		"Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0 Mobile Safari/537.36":     "Chrome on Android",
		"curl/8.4.0": "Unknown device",
		"":           "Unknown device",
	} {
		if got := deviceLabel(ua); got != want {
			t.Errorf("deviceLabel(%q) = %q, want %q", ua, got, want)
		}
	}
}

// ---------------------------------------------------------------- audit

func TestCleanLogText(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{
		{"plain", 10, "plain"},
		{"a\x00b\nc\rd\te", 50, "a b c d e"},
		{"  spaced    out  ", 50, "spaced out"},
		{"bad\xffbytes", 50, "badbytes"},
		{"rtl\u202eoverride", 50, "rtl override"},
		{"héllo wörld", 6, "héllo"},
		{strings.Repeat("x", 500), 200, strings.Repeat("x", 200)},
	} {
		if got := cleanLogText(c.in, c.n); got != c.want {
			t.Errorf("cleanLogText(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}

func TestSignInEventsAreAudited(t *testing.T) {
	e := ipEnv(t)
	e.setup()
	ua := "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 Safari/605.1.15 " + strings.Repeat("padding ", 60)
	hdr := func(ip string) map[string]string { return map[string]string{"X-Forwarded-For": ip, "User-Agent": ua} }
	send := func(email, password, ip string) {
		e.send(e.newClient(), "POST", "/api/login", map[string]string{"email": email, "password": password}, hdr(ip))
	}
	send("alex@example.com", "wrong password!", "50.0.0.1")
	send("ghost@example.com", "wrong password!", "50.0.0.2")
	send("alex@example.com", testPassword, "50.0.0.3")

	var rows []AuditRow
	e.mustCall("GET", "/api/audit", nil, &rows)
	if len(rows) < 3 {
		t.Fatalf("audit rows: %+v", rows)
	}
	type want struct{ actor, kind, detail, ip string }
	for i, w := range []want{
		{"Alex", "login", "password", "50.0.0.3"},
		{"ghost@example.com", "login_failed", "password", "50.0.0.2"},
		{"alex@example.com", "login_failed", "password", "50.0.0.1"},
	} {
		r := rows[i]
		if r.Actor != w.actor || r.Kind != w.kind || r.Detail != w.detail || r.IP != w.ip {
			t.Errorf("row %d = %+v, want %+v", i, r, w)
		}
		if len(r.UA) == 0 || len(r.UA) > 200 || !strings.HasPrefix(r.UA, "Mozilla/5.0 (Macintosh") {
			t.Errorf("row %d user agent %q must be kept and cut to 200", i, r.UA)
		}
	}
	// What a stranger typed as the email is stored cleaned and bounded.
	long := strings.Repeat("a", 60) + "@" + strings.Repeat("b", 60) + ".example"
	send(long, "wrong password!", "50.0.0.4")
	e.mustCall("GET", "/api/audit?limit=1", nil, &rows)
	if len(rows[0].Actor) > 120 {
		t.Errorf("actor of %d bytes", len(rows[0].Actor))
	}
}

// ---------------------------------------------------------------- email-scoped passkey sign-in

type allowDescriptor struct {
	Type       string   `json:"type"`
	ID         string   `json:"id"`
	Transports []string `json:"transports"`
}

type scopedBegin struct {
	status   int
	ceremony string
	opts     requestOptions
	allow    []allowDescriptor
	keys     []string // top level keys of publicKey
	took     time.Duration
}

func (e *env) beginFor(c *http.Client, email, ip string) scopedBegin {
	e.t.Helper()
	r := e.send(c, "POST", "/api/login/passkey/begin", map[string]string{"email": email}, fromIP(ip))
	out := scopedBegin{status: r.status, took: r.took}
	if r.status != http.StatusOK {
		return out
	}
	var reply struct {
		Ceremony string `json:"ceremony"`
		Options  struct {
			PublicKey map[string]json.RawMessage `json:"publicKey"`
		} `json:"options"`
	}
	if err := json.Unmarshal(r.body, &reply); err != nil {
		e.t.Fatal(err)
	}
	out.ceremony = reply.Ceremony
	for k := range reply.Options.PublicKey {
		out.keys = append(out.keys, k)
	}
	slices.Sort(out.keys)
	if raw, ok := reply.Options.PublicKey["allowCredentials"]; ok {
		if err := json.Unmarshal(raw, &out.allow); err != nil {
			e.t.Fatal(err)
		}
	}
	var opts ceremonyReply[requestOptions]
	if err := json.Unmarshal(r.body, &opts); err != nil {
		e.t.Fatal(err)
	}
	out.opts = opts.Options
	return out
}

func TestEmailScopedPasskeyLogin(t *testing.T) {
	e, origin := passkeyEnv(t)
	e.srv.cfg.TrustProxy = true
	f := e.signInFixture(origin)
	e.srv.signInFloor = 0

	b := e.beginFor(e.newClient(), "BOB@example.com", "60.0.0.1")
	if b.status != http.StatusOK || len(b.allow) != 1 || b.allow[0].ID != b64(f.bobKey.credID) || b.allow[0].Type != "public-key" {
		t.Fatalf("bob's options: %+v", b)
	}
	if b.opts.PublicKey.UserVerification != "required" {
		t.Errorf("user verification: %q", b.opts.PublicKey.UserVerification)
	}
	c := e.newClient()
	if st := e.callWith(c, "POST", "/api/login/passkey/finish",
		map[string]any{"ceremony": b.ceremony, "credential": f.bobKey.get(b.opts)}, nil, nil); st != http.StatusOK {
		t.Fatalf("bob signs in: %d", st)
	}
	if u, _, _ := e.sessionOf(c); u == nil || u.Email != "bob@example.com" {
		t.Fatalf("session user %v", u)
	}

	// A ceremony started for bob does not accept carol's passkey.
	b = e.beginFor(e.newClient(), "bob@example.com", "60.0.0.2")
	if st := e.callWith(e.newClient(), "POST", "/api/login/passkey/finish",
		map[string]any{"ceremony": b.ceremony, "credential": f.carolKey.get(b.opts)}, nil, nil); st != http.StatusUnauthorized {
		t.Errorf("carol's passkey in bob's ceremony: want 401, got %d", st)
	}
	// The discoverable flow still works without an email, and a malformed one is refused.
	if st := e.passkeyLogin(e.newClient(), f.carolKey); st != http.StatusOK {
		t.Errorf("discoverable sign-in: %d", st)
	}
	if b := e.beginFor(e.newClient(), "nope", "60.0.0.3"); b.status != http.StatusBadRequest {
		t.Errorf("malformed email: %d", b.status)
	}
}

func TestPasskeyDecoyLooksReal(t *testing.T) {
	e, origin := passkeyEnv(t)
	e.srv.cfg.TrustProxy = true
	f := e.signInFixture(origin)

	real := e.beginFor(e.newClient(), "bob@example.com", "61.0.0.1")
	ghost := e.beginFor(e.newClient(), "ghost@example.com", "61.0.0.2")
	noKey := e.beginFor(e.newClient(), "alex@example.com", "61.0.0.3")
	again := e.beginFor(e.newClient(), "ghost@example.com", "61.0.0.4")

	for name, b := range map[string]scopedBegin{"ghost": ghost, "alex": noKey} {
		if b.status != http.StatusOK || len(b.allow) != 1 || b.allow[0].Type != "public-key" || len(unb64(t, b.allow[0].ID)) != 32 {
			t.Fatalf("%s decoy: %+v", name, b)
		}
		if fmt.Sprint(b.keys) != fmt.Sprint(real.keys) {
			t.Errorf("%s options have keys %v, a real one %v", name, b.keys, real.keys)
		}
		if b.opts.PublicKey.RPID != real.opts.PublicKey.RPID || b.opts.PublicKey.UserVerification != real.opts.PublicKey.UserVerification ||
			len(b.opts.PublicKey.Challenge) != len(real.opts.PublicKey.Challenge) || len(b.ceremony) != len(real.ceremony) {
			t.Errorf("%s options differ in shape: %+v vs %+v", name, b.opts, real.opts)
		}
		if fmt.Sprint(b.allow[0].Transports) != fmt.Sprint(real.allow[0].Transports) && len(b.allow[0].Transports) == 0 {
			t.Errorf("%s decoy has no transports", name)
		}
	}
	if ghost.allow[0].ID != again.allow[0].ID || ghost.allow[0].ID == noKey.allow[0].ID || ghost.allow[0].ID == real.allow[0].ID {
		t.Error("a decoy must be stable per email and differ between emails")
	}

	// Nothing signs in through a decoy, and the attempt is audited.
	for _, b := range []scopedBegin{ghost, noKey} {
		c := e.newClient()
		if st := e.callWith(c, "POST", "/api/login/passkey/finish",
			map[string]any{"ceremony": b.ceremony, "credential": f.bobKey.get(b.opts)}, nil, nil); st != http.StatusUnauthorized {
			t.Errorf("decoy finish: want 401, got %d", st)
		}
	}
	var rows []AuditRow
	e.mustCall("GET", "/api/audit?limit=5", nil, &rows)
	failed := 0
	for _, r := range rows {
		if r.Kind == "login_failed" && r.Detail == "passkey" && (r.Actor == "ghost@example.com" || r.Actor == "alex@example.com") {
			failed++
		}
	}
	if failed != 2 {
		t.Errorf("%d failed passkey rows, want 2: %+v", failed, rows)
	}
}

func TestPasskeyDecoyTakesTheSameTime(t *testing.T) {
	e, origin := passkeyEnv(t)
	e.srv.cfg.TrustProxy = true
	e.signInFixture(origin)
	var real, ghost []time.Duration
	for i := range 12 {
		real = append(real, e.beginFor(e.newClient(), "bob@example.com", fmt.Sprintf("62.0.0.%d", i)).took)
		ghost = append(ghost, e.beginFor(e.newClient(), "ghost@example.com", fmt.Sprintf("62.1.0.%d", i)).took)
	}
	if diff := absDur(mean(real) - mean(ghost)); diff > 20*time.Millisecond {
		t.Errorf("mean begin time differs by %v (real %v, decoy %v)", diff, mean(real), mean(ghost))
	}
}

func TestEmailScopedBeginIsRateLimitedAlike(t *testing.T) {
	e, origin := passkeyEnv(t)
	e.srv.cfg.TrustProxy = true
	e.signInFixture(origin)
	e.srv.signInFloor = 0
	for _, email := range []string{"bob@example.com", "ghost@example.com"} {
		var last scopedBegin
		for i := range 31 {
			last = e.beginFor(e.newClient(), email, fmt.Sprintf("63.%d.0.%d", len(email), i))
			if i < 30 && last.status != http.StatusOK {
				t.Fatalf("%s: begin %d refused with %d", email, i+1, last.status)
			}
		}
		if last.status != http.StatusTooManyRequests {
			t.Errorf("%s: want 429 on the 31st, got %d", email, last.status)
		}
	}
}
