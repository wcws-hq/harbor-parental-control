package server

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"

	"harbor/internal/proto"
	"harbor/internal/push"
)

// ---------------------------------------------------------------- client address

func addrRequest(remote string, hdr map[string][]string) *http.Request {
	r, _ := http.NewRequest("GET", "/", nil)
	r.RemoteAddr = remote
	for k, vs := range hdr {
		for _, v := range vs {
			r.Header.Add(k, v)
		}
	}
	return r
}

func TestClientAddress(t *testing.T) {
	cf := Config{TrustProxy: true, ClientIPHeader: "CF-Connecting-IP"}
	tests := []struct {
		name   string
		cfg    Config
		remote string
		hdr    map[string][]string
		want   string
	}{
		{"no proxy trust ignores X-Forwarded-For", Config{}, "198.51.100.7:1", map[string][]string{"X-Forwarded-For": {"203.0.113.9"}}, "198.51.100.7"},
		{"no proxy trust ignores the client IP header", Config{ClientIPHeader: "CF-Connecting-IP"}, "198.51.100.7:1", map[string][]string{"Cf-Connecting-Ip": {"203.0.113.9"}}, "198.51.100.7"},
		{"trusted header wins", cf, "172.18.0.2:1", map[string][]string{"Cf-Connecting-Ip": {"203.0.113.9"}, "X-Forwarded-For": {"192.0.2.1, 198.51.100.7"}}, "203.0.113.9"},
		{"trusted header with an IPv6 address", cf, "172.18.0.2:1", map[string][]string{"Cf-Connecting-Ip": {" 2001:db8::1 "}}, "2001:db8::1"},
		{"a header that is not an IP falls back to X-Forwarded-For", cf, "172.18.0.2:1", map[string][]string{"Cf-Connecting-Ip": {"not-an-ip"}, "X-Forwarded-For": {"198.51.100.7"}}, "198.51.100.7"},
		{"a header with a zone falls back", cf, "172.18.0.2:1", map[string][]string{"Cf-Connecting-Ip": {"fe80::1%eth0"}}, "172.18.0.2"},
		{"no header falls back to the connection", cf, "172.18.0.2:1", nil, "172.18.0.2"},
		{"rightmost X-Forwarded-For entry", Config{TrustProxy: true}, "172.18.0.2:1", map[string][]string{"X-Forwarded-For": {"1.1.1.1, 203.0.113.9"}}, "203.0.113.9"},
		{"private proxies on the right are skipped", Config{TrustProxy: true}, "172.18.0.2:1", map[string][]string{"X-Forwarded-For": {"1.1.1.1, 203.0.113.9, 10.0.0.5, 172.18.0.3, 127.0.0.1, fd00::1"}}, "203.0.113.9"},
		{"entries the client added on the left are never reached", Config{TrustProxy: true}, "172.18.0.2:1", map[string][]string{"X-Forwarded-For": {"6.6.6.6", "203.0.113.9"}}, "203.0.113.9"},
		{"only private entries falls back to the connection", Config{TrustProxy: true}, "172.18.0.2:1", map[string][]string{"X-Forwarded-For": {"10.0.0.5, 192.168.1.1"}}, "172.18.0.2"},
		{"garbage on the right ends the walk", Config{TrustProxy: true}, "172.18.0.2:1", map[string][]string{"X-Forwarded-For": {"203.0.113.9, garbage"}}, "172.18.0.2"},
		{"an IPv4 mapped IPv6 address is the IPv4 address", Config{TrustProxy: true}, "172.18.0.2:1", map[string][]string{"X-Forwarded-For": {"::ffff:203.0.113.9"}}, "203.0.113.9"},
		{"a connection without a port", Config{}, "198.51.100.7", nil, "198.51.100.7"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{cfg: tc.cfg}
			if got := s.clientAddr(addrRequest(tc.remote, tc.hdr)); got != tc.want {
				t.Fatalf("clientAddr = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestClientKeyUsesTheIPv6Slash64(t *testing.T) {
	s := &Server{cfg: Config{TrustProxy: true}}
	key := func(ip string) string {
		return s.clientIP(addrRequest("172.18.0.2:1", map[string][]string{"X-Forwarded-For": {ip}}))
	}
	a, b := key("2001:db8:1:2:aaaa:bbbb:cccc:dddd"), key("2001:db8:1:2:1111:2222:3333:4444")
	if a != b || a != "2001:db8:1:2::" {
		t.Fatalf("one /64 must be one key: %q %q", a, b)
	}
	if other := key("2001:db8:1:3::1"); other == a {
		t.Fatalf("a different /64 must be a different key: %q", other)
	}
	if v4 := key("203.0.113.9"); v4 != "203.0.113.9" {
		t.Fatalf("IPv4 key = %q", v4)
	}
	if got := s.clientAddr(addrRequest("172.18.0.2:1", map[string][]string{"X-Forwarded-For": {"2001:db8:1:2:aaaa:bbbb:cccc:dddd"}})); got != "2001:db8:1:2:aaaa:bbbb:cccc:dddd" {
		t.Fatalf("the audit address stays exact: %q", got)
	}
}

// Without proxy trust a client cannot pick its own address: rotating
// X-Forwarded-For and CF-Connecting-IP values still hits one lock.
func TestSpoofedHeadersDoNotEvadeThrottlesWithoutProxyTrust(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.srv.cfg.ClientIPHeader = "CF-Connecting-IP"
	var last reply
	for i := range 6 {
		last = e.send(e.newClient(), "POST", "/api/login", map[string]string{"email": "alex@example.com", "password": "wrong password!"},
			map[string]string{"X-Forwarded-For": fmt.Sprintf("203.0.113.%d", i+1), "CF-Connecting-IP": fmt.Sprintf("198.51.100.%d", i+1)})
		if i < 5 && last.status != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d", i+1, last.status)
		}
	}
	if last.status != http.StatusTooManyRequests {
		t.Fatalf("a spoofed address must not reset the lock, got %d", last.status)
	}
}

// Behind a proxy that names the visitor in a header, the lock follows the visitor.
func TestClientIPHeaderSeparatesVisitors(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.srv.cfg.TrustProxy = true
	e.srv.cfg.ClientIPHeader = "CF-Connecting-IP"
	login := func(ip, password string) reply {
		return e.send(e.newClient(), "POST", "/api/login", map[string]string{"email": "alex@example.com", "password": password},
			map[string]string{"CF-Connecting-IP": ip, "X-Forwarded-For": "198.51.100.1"})
	}
	for range 5 {
		login("203.0.113.1", "wrong password!")
	}
	if r := login("203.0.113.1", testPassword); r.status != http.StatusTooManyRequests {
		t.Fatalf("the attacker's address is locked: %d", r.status)
	}
	if r := login("203.0.113.2", testPassword); r.status != http.StatusOK {
		t.Fatalf("another visitor behind the same edge must not be locked: %d", r.status)
	}
}

func TestConfigFromEnvHardeningSettings(t *testing.T) {
	get := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	c, err := ConfigFromEnv(get(map[string]string{
		"HARBOR_TRUST_PROXY": "true", "HARBOR_CLIENT_IP_HEADER": " cf-connecting-ip ",
		"HARBOR_PUSH_HOSTS": "Push.Example.org, , other.example", "HARBOR_SETUP_TOKEN": " tok ",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.ClientIPHeader != "Cf-Connecting-Ip" || c.SetupToken != "tok" || strings.Join(c.PushHosts, ",") != "push.example.org,other.example" {
		t.Fatalf("config = %+v", c)
	}
	for k, v := range map[string]string{"HARBOR_CLIENT_IP_HEADER": "bad header", "HARBOR_PUSH_HOSTS": "10.0.0.1"} {
		if _, err := ConfigFromEnv(get(map[string]string{k: v})); err == nil {
			t.Errorf("%s=%q must be refused", k, v)
		}
	}
	if c, _ := ConfigFromEnv(get(nil)); c.ClientIPHeader != "" || len(c.PushHosts) != 0 || c.SetupToken != "" {
		t.Fatalf("defaults must be empty: %+v", c)
	}
}

// ---------------------------------------------------------------- sign-in pools and audit

func TestAttemptPoolsAreIndependent(t *testing.T) {
	g := &loginGuard{}
	now := monday10
	// Two addresses that land in different pools.
	first := "203.0.113.1"
	var second string
	for i := 2; ; i++ {
		second = fmt.Sprintf("203.0.113.%d", i)
		if poolOf(g, second) != poolOf(g, first) {
			break
		}
	}
	for i := range loginBucketMax {
		if !g.reserve(first, now) {
			t.Fatalf("attempt %d refused inside the budget", i+1)
		}
	}
	if g.reserve(first, now) {
		t.Fatal("a spent pool must refuse")
	}
	if !g.reserve(second, now) {
		t.Fatal("one noisy address must not spend another pool")
	}
	if !g.reserve(first, now.Add(time.Minute)) {
		t.Fatal("the pool refills with the next minute")
	}
}

func poolOf(g *loginGuard, ip string) *attemptPool {
	for i := range g.pools {
		before := g.pools[i].count
		g.reserve(ip, monday10.Add(-24*time.Hour))
		if g.pools[i].count != before+1 {
			continue
		}
		g.pools[i].count = before
		g.pools[i].window = 0
		return &g.pools[i]
	}
	return nil
}

// A locked attempt costs no hashing, so it must not use the pool, and a noisy
// address must not stop anyone else from signing in.
func TestOnlyHashedAttemptsAreCountedAndNoisyAddressesLockThemselves(t *testing.T) {
	e := ipEnv(t)
	e.setup()
	noisy := "11.0.0.1"
	var statuses []int
	for i := range 32 {
		statuses = append(statuses, e.loginAttempt(e.newClient(), fmt.Sprintf("ghost%d@example.com", i), "wrong password!", noisy).status)
	}
	hashed := 0
	for i, st := range statuses {
		switch st {
		case http.StatusUnauthorized:
			hashed++
		case http.StatusTooManyRequests:
			if i < 30 {
				t.Fatalf("attempt %d locked before the address budget of 30", i+1)
			}
		default:
			t.Fatalf("attempt %d: %d", i+1, st)
		}
	}
	if hashed != 30 {
		t.Fatalf("%d attempts hashed, want 30 (then the address lock)", hashed)
	}
	used := 0
	for i := range e.srv.guard.pools {
		used += e.srv.guard.pools[i].count
	}
	if used != 30 {
		t.Fatalf("pools counted %d attempts, want only the 30 that reached the hash", used)
	}
	if r := e.loginAttempt(e.newClient(), "alex@example.com", testPassword, "11.0.0.2"); r.status != http.StatusOK {
		t.Fatalf("an unrelated address must still sign in: %d", r.status)
	}
}

func auditRows(e *env) []AuditRow {
	e.t.Helper()
	var rows []AuditRow
	e.mustCall("GET", "/api/audit?limit=200", nil, &rows)
	return rows
}

func TestUnknownEmailFailuresAreFoldedPerAddress(t *testing.T) {
	e := ipEnv(t)
	e.setup()
	for i := range 6 {
		e.loginAttempt(e.newClient(), fmt.Sprintf("ghost%d@example.com", i), "wrong password!", "11.0.0.1")
	}
	// Another address in the same IPv6 /64 and a different one.
	e.loginAttempt(e.newClient(), "ghost@example.com", "wrong password!", "2001:db8:1:2::1")
	e.loginAttempt(e.newClient(), "ghost@example.com", "wrong password!", "2001:db8:1:2:ffff::2")
	e.loginAttempt(e.newClient(), "ghost@example.com", "wrong password!", "11.0.0.9")

	byIP := map[string]AuditRow{}
	var rows int
	for _, r := range auditRows(e) {
		if r.Kind == "login_failed" {
			rows++
			byIP[r.IP] = r
		}
	}
	if rows != 3 {
		t.Fatalf("%d failure rows, want one per address: %+v", rows, byIP)
	}
	if r := byIP["11.0.0.1"]; r.Attempts != 6 || r.Actor != "ghost0@example.com" || r.Detail != "password" {
		t.Errorf("11.0.0.1 row = %+v", r)
	}
	if r := byIP["2001:db8:1:2::"]; r.Attempts != 2 {
		t.Errorf("one /64 must fold into one row: %+v", r)
	}
	if r := byIP["11.0.0.9"]; r.Attempts != 1 {
		t.Errorf("11.0.0.9 row = %+v", r)
	}

	// After ten minutes the same address starts a new row.
	e.clock.Advance(auditFoldWindow + time.Second)
	e.loginAttempt(e.newClient(), "ghost@example.com", "wrong password!", "11.0.0.1")
	n := 0
	for _, r := range auditRows(e) {
		if r.Kind == "login_failed" && r.IP == "11.0.0.1" {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d rows for 11.0.0.1 after the window, want 2", n)
	}

	// A wrong password for a real parent still gets a row of its own each time.
	before := len(auditRows(e))
	e.loginAttempt(e.newClient(), "alex@example.com", "wrong password!", "11.0.0.20")
	e.loginAttempt(e.newClient(), "alex@example.com", "wrong password!", "11.0.0.20")
	if got := len(auditRows(e)) - before; got != 2 {
		t.Errorf("failures for a real account wrote %d rows, want 2", got)
	}
}

func TestAuditRowsAreCappedByTheNightlyJob(t *testing.T) {
	e := newEnv(t)
	e.setup()
	extra := 25
	if _, err := e.srv.store.db.Exec(
		`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		 INSERT INTO audit(ts, actor_id, actor_name, kind, detail) SELECT ?, '', 'x', 'flood', i FROM n`,
		auditKeepRows+extra, ms(e.clock.Now())); err != nil {
		t.Fatal(err)
	}
	var newest int64
	e.srv.store.db.QueryRow(`SELECT MAX(id) FROM audit`).Scan(&newest)
	if err := e.srv.runRetention(t.Context(), e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	var n int
	var oldest int64
	e.srv.store.db.QueryRow(`SELECT COUNT(*), MIN(id) FROM audit`).Scan(&n, &oldest)
	if n != auditKeepRows {
		t.Fatalf("%d audit rows after retention, want %d", n, auditKeepRows)
	}
	if oldest != newest-int64(auditKeepRows)+1 {
		t.Fatalf("the oldest rows must go: oldest id %d, newest %d", oldest, newest)
	}
	if left, err := e.srv.store.CapAudit(t.Context(), auditKeepRows); err != nil || left != 0 {
		t.Fatalf("a second pass deletes nothing: %d %v", left, err)
	}
}

// ---------------------------------------------------------------- push

func TestPushEndpointAllowList(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.srv.cfg.PushHosts = nil
	sub := func(endpoint string) int {
		return e.call("POST", "/api/push/subscribe", map[string]any{
			"subscription": map[string]any{"endpoint": endpoint, "keys": map[string]string{"p256dh": "key", "auth": "auth"}},
		}, nil)
	}
	for _, ok := range []string{
		"https://fcm.googleapis.com/fcm/send/abc",
		"https://updates.push.services.mozilla.com/wpush/v2/abc",
		"https://web.push.apple.com/abc",
		"https://api.push.apple.com/3/device/abc",
		"https://wns2-par02p.notify.windows.com/w/?token=abc",
		"https://db5p.notify.windows.com/abc",
		"https://fcm.googleapis.com:443/fcm/send/abc",
	} {
		if st := sub(ok); st != http.StatusOK {
			t.Errorf("%s: want 200, got %d", ok, st)
		}
	}
	for _, bad := range []string{
		"https://127.0.0.1/x", "https://[::1]/x", "https://localhost/x", "https://169.254.169.254/latest/meta-data",
		"https://10.0.0.5/x", "https://evil.example/x", "https://fcm.googleapis.com.evil.example/x",
		"https://notfcm.googleapis.com/x", "https://evilnotify.windows.com/x", "https://user:pw@fcm.googleapis.com/x",
		"https://fcm.googleapis.com:8443/x", "http://fcm.googleapis.com/x", "https://fcm.googleapis.com./x", "ftp://fcm.googleapis.com/x",
	} {
		if st := sub(bad); st != http.StatusBadRequest {
			t.Errorf("%s: want 400, got %d", bad, st)
		}
	}
	if st := sub("https://push.example/x"); st != http.StatusBadRequest {
		t.Errorf("a host outside the list: want 400, got %d", st)
	}
	e.srv.cfg.PushHosts = []string{"push.example"}
	if st := sub("https://push.example/x"); st != http.StatusOK {
		t.Errorf("HARBOR_PUSH_HOSTS entry: want 200, got %d", st)
	}
	if st := sub("https://eu.push.example/x"); st != http.StatusOK {
		t.Errorf("subdomain of a HARBOR_PUSH_HOSTS entry: want 200, got %d", st)
	}
}

func TestPushSubscriptionsAreCappedPerParent(t *testing.T) {
	e := newEnv(t)
	e.setup()
	sub := func(c *http.Client, n int) int {
		return e.callWith(c, "POST", "/api/push/subscribe", map[string]any{
			"subscription": map[string]any{"endpoint": fmt.Sprintf("https://push.example/%d", n), "keys": map[string]string{"p256dh": "key", "auth": "auth"}},
		}, nil, nil)
	}
	for i := range maxPushSubs {
		if st := sub(e.http, i); st != http.StatusOK {
			t.Fatalf("subscription %d: %d", i, st)
		}
	}
	if st := sub(e.http, maxPushSubs); st != http.StatusConflict {
		t.Fatalf("past the cap: want 409, got %d", st)
	}
	if st := sub(e.http, 3); st != http.StatusOK {
		t.Fatalf("renewing a held endpoint is not a new subscription: %d", st)
	}
	bob := e.addParent("Bob", "bob@example.com")
	if st := sub(bob, 100); st != http.StatusOK {
		t.Fatalf("the cap is per parent: %d", st)
	}
	e.mustCall("DELETE", "/api/push/subscribe", map[string]string{"endpoint": "https://push.example/0"}, nil)
	if st := sub(e.http, maxPushSubs); st != http.StatusOK {
		t.Fatalf("after removing one: %d", st)
	}
}

// concurrencyPusher records how many Send calls run at once.
type concurrencyPusher struct {
	running, peak atomic.Int64
	release       chan struct{}
}

func (p *concurrencyPusher) Send(ctx context.Context, _ push.Subscription, _ push.Payload) error {
	n := p.running.Add(1)
	for {
		peak := p.peak.Load()
		if n <= peak || p.peak.CompareAndSwap(peak, n) {
			break
		}
	}
	select {
	case <-p.release:
	case <-ctx.Done():
	}
	p.running.Add(-1)
	return nil
}

func TestPushBroadcastIsBounded(t *testing.T) {
	e := newEnv(t)
	e.setup()
	bob := e.addParent("Bob", "bob@example.com")
	for i := range 2 * maxPushSubs {
		c := e.http
		if i%2 == 1 {
			c = bob
		}
		if st := e.callWith(c, "POST", "/api/push/subscribe", map[string]any{
			"subscription": map[string]any{"endpoint": fmt.Sprintf("https://push.example/%d", i), "keys": map[string]string{"p256dh": "key", "auth": "auth"}},
		}, nil, nil); st != http.StatusOK {
			t.Fatalf("subscribe %d: %d", i, st)
		}
	}
	p := &concurrencyPusher{release: make(chan struct{})}
	e.srv.pusher = p
	done := make(chan int)
	go func() {
		sent, _ := e.srv.pushToAll(t.Context(), push.Payload{Kind: "test", Title: "t"})
		done <- sent
	}()
	eventually(t, "the workers to fill up", func() bool { return p.running.Load() == pushWorkers })
	time.Sleep(50 * time.Millisecond)
	if n := p.running.Load(); n != pushWorkers {
		t.Fatalf("%d sends in flight, want the bound of %d", n, pushWorkers)
	}
	close(p.release)
	if sent := <-done; sent != 2*maxPushSubs {
		t.Fatalf("sent %d, want %d", sent, 2*maxPushSubs)
	}
	if peak := p.peak.Load(); peak > pushWorkers {
		t.Fatalf("peak concurrency %d exceeds %d", peak, pushWorkers)
	}
}

func testSubscriptionKeys(t *testing.T) push.Subscription {
	t.Helper()
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	rand.Read(auth)
	return push.Subscription{
		P256dh: base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes()),
		Auth:   base64.RawURLEncoding.EncodeToString(auth),
	}
}

// A host on the allow-list that resolves to a private address is refused when
// the connection is made, so DNS cannot point a push endpoint inside the network.
func TestWebPusherRefusesPrivateTargets(t *testing.T) {
	keys, err := push.GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	w := &webPusher{keys: keys, subject: func(context.Context) string { return "mailto:a@example.com" }, hosts: []string{"localhost"}}
	sub := testSubscriptionKeys(t)

	sub.Endpoint = "https://localhost/send/abc"
	if err := w.Send(t.Context(), sub, push.Payload{Kind: "test", Title: "t"}); !errors.Is(err, errBlockedAddress) {
		t.Fatalf("a loopback target must be refused at dial time, got %v", err)
	}
	sub.Endpoint = "https://127.0.0.1/send/abc"
	if err := w.Send(t.Context(), sub, push.Payload{Kind: "test", Title: "t"}); !errors.Is(err, errPushHost) {
		t.Fatalf("an address that is not an allowed host must be refused, got %v", err)
	}
	sub.Endpoint = "https://evil.example/send/abc"
	if err := w.Send(t.Context(), sub, push.Payload{Kind: "test", Title: "t"}); !errors.Is(err, errPushHost) {
		t.Fatalf("a host outside the list must be refused, got %v", err)
	}
}

// ---------------------------------------------------------------- setup token

func openServer(t *testing.T, cfg Config, logOut io.Writer) *Server {
	t.Helper()
	cfg.TZ = "UTC"
	if cfg.DBPath == "" {
		cfg.DBPath = filepath.Join(t.TempDir(), "harbor.db")
	}
	srv, err := New(t.Context(), cfg, slog.New(slog.NewTextHandler(logOut, nil)), Options{
		Mail: &fakeMail{}, Pusher: newFakePusher(), Now: (&fakeClock{t: monday10}).Now,
		Web: fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	return srv
}

func TestSetupTokenIsRequiredWhenConfigured(t *testing.T) {
	e := newEnv(t)
	e.srv.cfg.SetupToken = "open-sesame-123"
	var sess map[string]any
	e.mustCall("GET", "/api/session", nil, &sess)
	if sess["needsSetup"] != true || sess["setupTokenRequired"] != true {
		t.Fatalf("session before setup = %v", sess)
	}
	body := func(token string) map[string]string {
		m := map[string]string{"name": "Alex", "email": "alex@example.com", "password": testPassword}
		if token != "" {
			m["setupToken"] = token
		}
		return m
	}
	if st := e.call("POST", "/api/setup", body(""), nil); st != http.StatusForbidden {
		t.Fatalf("without the token: want 403, got %d", st)
	}
	if st := e.call("POST", "/api/setup", body("wrong"), nil); st != http.StatusForbidden {
		t.Fatalf("wrong token: want 403, got %d", st)
	}
	if n, _ := e.srv.store.UserCount(t.Context()); n != 0 {
		t.Fatal("no parent may exist after refused attempts")
	}
	if st := e.call("POST", "/api/setup", body("open-sesame-123"), nil); st != http.StatusOK {
		t.Fatalf("right token: want 200, got %d", st)
	}
	sess = nil
	e.mustCall("GET", "/api/session", nil, &sess)
	if _, ok := sess["setupTokenRequired"]; ok || sess["needsSetup"] != false {
		t.Fatalf("session after setup = %v", sess)
	}
}

func TestSetupTokenGuessesAreThrottled(t *testing.T) {
	e := newEnv(t)
	e.srv.cfg.SetupToken = "open-sesame-123"
	body := map[string]string{"name": "Alex", "email": "alex@example.com", "password": testPassword, "setupToken": "guess"}
	for i := range 5 {
		if st := e.call("POST", "/api/setup", body, nil); st != http.StatusForbidden {
			t.Fatalf("guess %d: %d", i+1, st)
		}
	}
	body["setupToken"] = "open-sesame-123"
	if st := e.call("POST", "/api/setup", body, nil); st != http.StatusTooManyRequests {
		t.Fatalf("after five wrong tokens even the right one waits: %d", st)
	}
}

func TestSetupWithoutTokenBehavesAsBefore(t *testing.T) {
	e := newEnv(t)
	var sess map[string]any
	e.mustCall("GET", "/api/session", nil, &sess)
	if _, ok := sess["setupTokenRequired"]; ok {
		t.Fatalf("no token configured, yet session says %v", sess)
	}
	e.setup()
}

func TestStartupWarnsAboutOpenSetup(t *testing.T) {
	const warning = "HARBOR_SETUP_TOKEN"
	var open bytes.Buffer
	openServer(t, Config{}, &open)
	if !strings.Contains(open.String(), warning) || !strings.Contains(open.String(), "level=WARN") {
		t.Fatalf("an empty server without a token must warn: %q", open.String())
	}
	var guarded bytes.Buffer
	openServer(t, Config{SetupToken: "x"}, &guarded)
	if strings.Contains(guarded.String(), warning) {
		t.Fatalf("a token is set, no warning expected: %q", guarded.String())
	}
	var ignored bytes.Buffer
	openServer(t, Config{SetupToken: "x", ClientIPHeader: "Cf-Connecting-Ip"}, &ignored)
	if !strings.Contains(ignored.String(), "HARBOR_CLIENT_IP_HEADER is ignored") {
		t.Fatalf("a client IP header without proxy trust must warn: %q", ignored.String())
	}
	var trusted bytes.Buffer
	openServer(t, Config{SetupToken: "x", ClientIPHeader: "Cf-Connecting-Ip", TrustProxy: true}, &trusted)
	if strings.Contains(trusted.String(), "HARBOR_CLIENT_IP_HEADER") {
		t.Fatalf("no warning expected when the proxy is trusted: %q", trusted.String())
	}
	// Once a parent exists the warning is moot.
	e := newEnv(t)
	e.setup()
	var after bytes.Buffer
	openServer(t, Config{DBPath: e.srv.cfg.DBPath}, &after)
	if strings.Contains(after.String(), warning) {
		t.Fatalf("a parent exists, no warning expected: %q", after.String())
	}
}

// ---------------------------------------------------------------- cookies

func TestSessionCookieHasTheHostPrefixOverHTTPS(t *testing.T) {
	e := newEnv(t)
	e.srv.cfg.PublicURL = "https://harbor.example"
	e.srv.cfg.TrustProxy = false
	e.setup() // creates the account (over "https" as far as the server is concerned)
	plain := &http.Client{Timeout: 10 * time.Second}

	r := e.send(plain, "POST", "/api/login", map[string]string{"email": "alex@example.com", "password": testPassword}, nil)
	if r.status != http.StatusOK {
		t.Fatalf("login: %d", r.status)
	}
	var token string
	for _, c := range r.cookies {
		if c.Name == sessionCookie {
			t.Fatal("the unprefixed name must not be used over https")
		}
		if c.Name == hostSessionCookie {
			token = c.Value
			if !c.Secure || !c.HttpOnly || c.Path != "/" || c.Domain != "" || c.SameSite != http.SameSiteStrictMode {
				t.Errorf("cookie attributes: %+v", c)
			}
		}
	}
	if token == "" {
		t.Fatal("no __Host- cookie")
	}
	has := func(c string) reply {
		return e.send(plain, "GET", "/api/session", nil, map[string]string{"Cookie": c})
	}
	if r := has(hostSessionCookie + "=" + token); !strings.Contains(string(r.body), `"alex@example.com"`) {
		t.Fatalf("__Host- cookie does not sign in: %s", r.body)
	}

	// A session from before the prefix is accepted once and moved.
	old := has(sessionCookie + "=" + token)
	if !strings.Contains(string(old.body), `"alex@example.com"`) {
		t.Fatalf("the old cookie name must still work for one release: %s", old.body)
	}
	var moved, dropped bool
	for _, c := range old.cookies {
		moved = moved || (c.Name == hostSessionCookie && c.Value == token && c.Secure)
		dropped = dropped || (c.Name == sessionCookie && c.MaxAge < 0)
	}
	if !moved || !dropped {
		t.Fatalf("the old cookie must be re-issued under the new name and removed: %+v", old.cookies)
	}

	// The prefixed cookie wins over a planted unprefixed one.
	mixed := has(hostSessionCookie + "=nope; " + sessionCookie + "=" + token)
	if strings.Contains(string(mixed.body), `"alex@example.com"`) {
		t.Fatal("a present __Host- cookie must not fall back to the old name")
	}

	// Signing out clears both names.
	out := e.send(plain, "POST", "/api/logout", nil, map[string]string{"Cookie": hostSessionCookie + "=" + token + "; " + sessionCookie + "=" + token})
	cleared := map[string]bool{}
	for _, c := range out.cookies {
		if c.MaxAge < 0 {
			cleared[c.Name] = true
		}
	}
	if !cleared[hostSessionCookie] || !cleared[sessionCookie] {
		t.Fatalf("logout must clear both cookie names: %+v", out.cookies)
	}
	if r := has(hostSessionCookie + "=" + token); strings.Contains(string(r.body), `"alex@example.com"`) {
		t.Fatal("the session must be gone after logout")
	}
}

// ---------------------------------------------------------------- step-up

type stepUpOp struct {
	name   string
	method string
	path   string
	body   any
}

var stepUpOps = []stepUpOp{
	{"enable password sign-in", "PUT", "/api/account/password-login", map[string]any{"enabled": true, "password": testPassword}},
	{"create invite", "POST", "/api/invites", map[string]string{"name": "Sam"}},
	{"reset login", "POST", "/api/users/someone/reset-login", nil},
	{"create parent", "POST", "/api/users", map[string]string{"name": "Sam", "email": "sam@example.com", "password": testPassword}},
	{"delete parent", "DELETE", "/api/users/someone", nil},
	{"delete passkey", "DELETE", "/api/passkeys/something", nil},
	{"sign out everywhere", "POST", "/api/sessions/sign-out-everywhere", nil},
}

// needsStepUp reports whether the operation answers 403 reauth_required.
func (e *env) needsStepUp(c *http.Client, op stepUpOp) bool {
	e.t.Helper()
	var out struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	st := e.callWith(c, op.method, op.path, op.body, &out, nil)
	return st == http.StatusForbidden && out.Code == codeReauth && out.Error != ""
}

func TestSensitiveActionsNeedARecentAuthentication(t *testing.T) {
	e := newEnv(t)
	e.setup()

	// A fresh sign-in counts: nothing asks again straight away.
	for _, op := range stepUpOps[:6] {
		if e.needsStepUp(e.http, op) {
			t.Errorf("%s asked to confirm right after signing in", op.name)
		}
	}
	e.clock.Advance(reauthWindow - time.Second)
	if e.needsStepUp(e.http, stepUpOps[1]) {
		t.Error("still inside the window")
	}
	e.clock.Advance(2 * time.Second)
	for _, op := range stepUpOps {
		if !e.needsStepUp(e.http, op) {
			t.Errorf("%s must ask to confirm once the sign-in is older than %v", op.name, reauthWindow)
		}
	}
	// Reading and everyday actions never ask.
	for _, p := range []string{"/api/users", "/api/sessions", "/api/audit", "/api/passkeys"} {
		if st := e.call("GET", p, nil, nil); st != http.StatusOK {
			t.Errorf("GET %s: %d", p, st)
		}
	}
	e.createProfile("Mia")

	// A wrong password does not confirm.
	var bad struct{ Error, Code string }
	if st := e.call("POST", "/api/reauth", map[string]string{"password": "not the password"}, &bad); st != http.StatusForbidden || bad.Code != "" || bad.Error == "" {
		t.Fatalf("wrong password: %d %+v", st, bad)
	}
	if !e.needsStepUp(e.http, stepUpOps[1]) {
		t.Fatal("a wrong password must not refresh the session")
	}
	if st := e.confirm(e.http); st != http.StatusOK {
		t.Fatalf("confirm with the password: %d", st)
	}
	for _, op := range stepUpOps[:6] {
		if e.needsStepUp(e.http, op) {
			t.Errorf("%s still asks after confirming", op.name)
		}
	}
	rows := auditRows(e)
	foundReauth := false
	for _, r := range rows {
		foundReauth = foundReauth || (r.Kind == "reauth" && r.Detail == "password")
	}
	if !foundReauth {
		t.Errorf("the confirmation must be audited: %+v", rows)
	}

	// The freshness is per session and runs out again.
	e.clock.Advance(reauthWindow + time.Second)
	if !e.needsStepUp(e.http, stepUpOps[1]) {
		t.Error("confirmation must expire after the window")
	}
	// A session that existed before step-up (reauth_at 0) asks too.
	e.confirm(e.http)
	if _, err := e.srv.store.db.Exec(`UPDATE sessions SET reauth_at = 0`); err != nil {
		t.Fatal(err)
	}
	if !e.needsStepUp(e.http, stepUpOps[1]) {
		t.Error("a session from before the upgrade must confirm on its first sensitive action")
	}
	// Signing out everywhere works after confirming, and ends this session too.
	e.confirm(e.http)
	e.mustCall("POST", "/api/sessions/sign-out-everywhere", nil, nil)
	if st := e.call("GET", "/api/users", nil, nil); st != http.StatusUnauthorized {
		t.Errorf("after signing out everywhere: %d", st)
	}
}

func TestSessionOfAnotherParentIsNotConfirmed(t *testing.T) {
	e := newEnv(t)
	e.setup()
	bob := e.addParent("Bob", "bob@example.com")
	e.clock.Advance(reauthWindow + time.Minute)
	if st := e.confirm(e.http); st != http.StatusOK {
		t.Fatal(st)
	}
	if !e.needsStepUp(bob, stepUpOps[1]) {
		t.Fatal("confirming one parent must not confirm another")
	}
}

func TestReauthNeedsASessionAndIsRateLimited(t *testing.T) {
	e := ipEnv(t)
	e.setup()
	if st := e.callWith(e.newClient(), "POST", "/api/reauth", map[string]string{"password": testPassword}, nil, nil); st != http.StatusUnauthorized {
		t.Fatalf("no session: want 401, got %d", st)
	}
	var last int
	for i := range 6 {
		last = e.callWith(e.http, "POST", "/api/reauth", map[string]string{"password": "wrong password!"}, nil, fromIP("11.1.1.1"))
		if i < 5 && last != http.StatusForbidden {
			t.Fatalf("attempt %d: %d", i+1, last)
		}
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("guessing the password through reauth must hit the sign-in lock, got %d", last)
	}
	// The same lock covers sign-in for that email from that address.
	if r := e.loginAttempt(e.newClient(), "alex@example.com", testPassword, "11.1.1.1"); r.status != http.StatusTooManyRequests {
		t.Fatalf("sign-in from the locked address: %d", r.status)
	}
	if r := e.send(e.http, "POST", "/api/reauth", map[string]string{"password": strings.Repeat("x", maxPasswordLen+1)}, fromIP("11.1.1.9")); r.status != http.StatusBadRequest {
		t.Fatalf("overlong password: %d", r.status)
	}
}

func TestStepUpWithAPasskey(t *testing.T) {
	e, origin := passkeyEnv(t)
	e.setup()
	bob := e.addParent("Bob", "bob@example.com")
	carol := e.addParent("Carol", "carol@example.com")
	a := newSoftAuthenticator(t, origin)
	if st, _ := e.registerPasskey(e.http, a, "Phone"); st != http.StatusOK {
		t.Fatalf("register: %d", st)
	}
	e.mustCall("PUT", "/api/account/password-login", map[string]any{"enabled": false}, nil)

	reauthBegin := func(c *http.Client) (ceremonyReply[requestOptions], int) {
		var begin ceremonyReply[requestOptions]
		st := e.callWith(c, "POST", "/api/reauth/passkey/begin", nil, &begin, nil)
		return begin, st
	}
	finish := func(c *http.Client, ceremony string, auth *softAuthenticator, opts requestOptions) int {
		return e.callWith(c, "POST", "/api/reauth/passkey/finish", map[string]any{"ceremony": ceremony, "credential": auth.get(opts)}, nil, nil)
	}

	e.clock.Advance(reauthWindow + time.Minute)
	if !e.needsStepUp(e.http, stepUpOps[1]) {
		t.Fatal("must ask after the window")
	}
	if st := e.confirm(e.http); st != http.StatusConflict {
		t.Fatalf("password confirmation with password sign-in off: want 409, got %d", st)
	}

	// Someone else's ceremony and an unrelated key do not confirm.
	bobKey := newSoftAuthenticator(t, origin)
	if st, _ := e.registerPasskey(bob, bobKey, "Bob's phone"); st != http.StatusOK {
		t.Fatalf("bob register: %d", st)
	}
	e.clock.Advance(reauthWindow + time.Minute)
	bobBegin, _ := reauthBegin(bob)
	if st := finish(e.http, bobBegin.Ceremony, a, bobBegin.Options); st != http.StatusBadRequest {
		t.Errorf("another parent's ceremony: want 400, got %d", st)
	}
	begin, st := reauthBegin(e.http)
	if st != http.StatusOK {
		t.Fatalf("begin: %d", st)
	}
	if st := finish(e.http, begin.Ceremony, bobKey, begin.Options); st != http.StatusForbidden {
		t.Errorf("a passkey of another parent: want 403, got %d", st)
	}
	if !e.needsStepUp(e.http, stepUpOps[1]) {
		t.Fatal("failed assertions must not confirm")
	}

	begin, _ = reauthBegin(e.http)
	if st := finish(e.http, begin.Ceremony, a, begin.Options); st != http.StatusOK {
		t.Fatalf("real assertion: %d", st)
	}
	if st := finish(e.http, begin.Ceremony, a, begin.Options); st != http.StatusBadRequest {
		t.Errorf("a ceremony is single use: want 400, got %d", st)
	}
	for _, op := range []stepUpOp{stepUpOps[1], stepUpOps[2], stepUpOps[4], stepUpOps[5]} {
		if e.needsStepUp(e.http, op) {
			t.Errorf("%s still asks after the passkey confirmation", op.name)
		}
	}
	var found bool
	for _, r := range auditRows(e) {
		found = found || (r.Kind == "reauth" && r.Detail == "passkey")
	}
	if !found {
		t.Error("the passkey confirmation must be audited")
	}

	// A parent without a passkey cannot start one.
	if _, st := reauthBegin(carol); st != http.StatusConflict {
		t.Errorf("begin without a passkey: want 409, got %d", st)
	}
	if st := e.callWith(e.newClient(), "POST", "/api/reauth/passkey/begin", nil, nil, nil); st != http.StatusUnauthorized {
		t.Errorf("begin without a session: want 401, got %d", st)
	}
}

// A parent who has neither a password nor a passkey has nothing to confirm with.
func TestStepUpIsSkippedWithoutAnyWayToConfirm(t *testing.T) {
	e, _ := passkeyEnv(t)
	e.setup()
	_, token := e.invite("Sam", "")
	sam := e.newClient()
	if st := e.callWith(sam, "POST", "/api/invites/"+token+"/accept", map[string]string{"name": "Sam", "email": "sam@example.com"}, nil, nil); st != http.StatusOK {
		t.Fatalf("accept: %d", st)
	}
	e.clock.Advance(reauthWindow + time.Hour)
	if e.needsStepUp(sam, stepUpOps[1]) {
		t.Fatal("a parent with no password and no passkey must not be stuck behind a confirmation that cannot happen")
	}
}

// ---------------------------------------------------------------- event batches

func TestAgentBatchesAreCappedAndStoredTogether(t *testing.T) {
	e := newEnv(t)
	e.setup()
	_, token := e.pair("PC")
	a := e.dialAgent(token)
	ts := monday10.UnixMilli()
	batch := func(n int, prefix string) proto.EventsBatch {
		b := proto.EventsBatch{Seq: int64(n)}
		for i := range n {
			b.Events = append(b.Events, evt(fmt.Sprintf("%s%d", prefix, i), proto.KindWeb, "mia", ts+int64(i), proto.WebData{Host: "example.com"}))
		}
		return b
	}
	count := func() int {
		var n int
		e.srv.store.db.QueryRow(`SELECT COUNT(*) FROM events`).Scan(&n)
		return n
	}

	a.send(proto.MsgEvents, batch(maxBatchEvents, "ok"))
	var ack proto.Ack
	a.expect(proto.MsgAck, &ack)
	if ack.Seq != maxBatchEvents || count() != maxBatchEvents {
		t.Fatalf("a full batch: ack %d, %d stored", ack.Seq, count())
	}

	a.send(proto.MsgEvents, batch(maxBatchEvents+1, "big"))
	ce := a.readClosed()
	if ce.Code != websocket.StatusMessageTooBig {
		t.Fatalf("oversized batch: close code %d (%s), want %d", ce.Code, ce.Reason, websocket.StatusMessageTooBig)
	}
	if count() != maxBatchEvents {
		t.Fatalf("nothing of an oversized batch may be stored, %d rows", count())
	}
}

func TestInsertEventsIsAllOrNothing(t *testing.T) {
	e := newEnv(t)
	e.setup()
	dev, _ := e.pair("PC")
	if _, err := e.srv.store.db.Exec(
		`CREATE TRIGGER refuse_boom BEFORE INSERT ON events WHEN NEW.event_id = 'boom' BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
		t.Fatal(err)
	}
	rows := []eventRow{
		{DeviceID: dev, EventID: "a", TS: 1, Kind: proto.KindWeb, Data: []byte(`{}`)},
		{DeviceID: dev, EventID: "boom", TS: 2, Kind: proto.KindWeb, Data: []byte(`{}`)},
	}
	if _, err := e.srv.store.InsertEvents(t.Context(), rows); err == nil {
		t.Fatal("the failing row must fail the batch")
	}
	var n int
	e.srv.store.db.QueryRow(`SELECT COUNT(*) FROM events`).Scan(&n)
	if n != 0 {
		t.Fatalf("a failed batch left %d rows behind", n)
	}
	seqs, err := e.srv.store.InsertEvents(t.Context(), rows[:1])
	if err != nil || len(seqs) != 1 || seqs[0] == 0 {
		t.Fatalf("insert: %v %v", seqs, err)
	}
	if seqs, _ := e.srv.store.InsertEvents(t.Context(), rows[:1]); seqs[0] != 0 {
		t.Fatalf("a duplicate must report seq 0, got %v", seqs)
	}
}
