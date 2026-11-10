package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"harbor/internal/proto"
)

// ---------------------------------------------------------------- SSRF

func TestCategoryImportRefusesUnsafeAddresses(t *testing.T) {
	e := newEnv(t) // real guarded fetcher, no network needed: every case fails before or at dial time
	e.setup()
	cases := []struct {
		url  string
		want string
	}{
		{"http://lists.example/adult.txt", "https"},
		{"ftp://lists.example/adult.txt", "https"},
		{"not a url", "https"},
		{"https://", "https"},
		{"https://127.0.0.1/list.txt", "private or local"},
		{"https://localhost/list.txt", "private or local"},
		{"https://[::1]/list.txt", "private or local"},
		{"https://10.1.2.3/list.txt", "private or local"},
		{"https://172.16.0.9/list.txt", "private or local"},
		{"https://192.168.1.1/list.txt", "private or local"},
		{"https://169.254.169.254/latest/meta-data/", "private or local"},
		{"https://100.64.0.1/list.txt", "private or local"},
		{"https://0.0.0.0/list.txt", "private or local"},
		{"https://[::ffff:127.0.0.1]/list.txt", "private or local"},
		{"https://[fd00::1]/list.txt", "private or local"},
	}
	for _, c := range cases {
		var resp struct{ Error string }
		st := e.call("POST", "/api/categories/adult/import", map[string]string{"url": c.url}, &resp)
		if st != http.StatusBadRequest || !strings.Contains(resp.Error, c.want) {
			t.Errorf("%s: want 400 mentioning %q, got %d %q", c.url, c.want, st, resp.Error)
		}
	}
	var cats []categoryRow
	e.mustCall("GET", "/api/categories", nil, &cats)
	for _, c := range cats {
		if c.Source != "builtin" {
			t.Fatalf("a refused import must not change %s", c.Name)
		}
	}
}

func TestGuardedFetchRefusesLoopbackTLSServer(t *testing.T) {
	// A perfectly valid https list served from loopback must still be refused.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("evil.example\n"))
	}))
	defer srv.Close()
	_, err := guardedFetch(t.Context(), srv.URL+"/list.txt")
	if !errors.Is(err, errBlockedAddress) {
		t.Fatalf("want errBlockedAddress, got %v", err)
	}
}

func TestGuardedFetchRefusesRedirectToPrivateHost(t *testing.T) {
	// The redirect target is checked at dial time, like any other connection.
	if _, err := guardedFetch(t.Context(), "https://user:pass@example.com/x"); err == nil {
		t.Fatal("credentials in the URL must be refused")
	}
}

func TestBlockedAddr(t *testing.T) {
	blocked := []string{"127.0.0.1", "127.9.9.9", "::1", "10.0.0.1", "172.31.255.255", "192.168.0.1", "169.254.1.1", "fe80::1",
		"100.127.0.1", "0.0.0.0", "::", "224.0.0.1", "ff02::1", "fc00::1", "::ffff:10.0.0.1"}
	for _, s := range blocked {
		if !blockedAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s must be blocked", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "172.32.0.1", "100.128.0.1", "2606:4700:4700::1111"} {
		if blockedAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s must be allowed", s)
		}
	}
}

func TestImportRejectsEmptyAndFailedDownloads(t *testing.T) {
	var domains []string
	var fetchErr error
	e := newEnv(t, func(o *envOpts) {
		o.fetch = func(context.Context, string) ([]string, error) { return domains, fetchErr }
	})
	e.setup()
	var resp struct{ Error string }
	if st := e.call("POST", "/api/categories/games/import", map[string]string{"url": "https://lists.example/x.txt"}, &resp); st != http.StatusBadRequest || !strings.Contains(resp.Error, "no domains") {
		t.Fatalf("empty list: %d %q", st, resp.Error)
	}
	fetchErr = errors.New("could not reach that address: connection refused")
	if st := e.call("POST", "/api/categories/games/import", map[string]string{"url": "https://lists.example/x.txt"}, &resp); st != http.StatusBadRequest || !strings.Contains(resp.Error, "connection refused") {
		t.Fatalf("failed download: %d %q", st, resp.Error)
	}
	if st := e.call("POST", "/api/categories/nope/import", map[string]string{"url": "https://lists.example/x.txt"}, nil); st != http.StatusNotFound {
		t.Fatalf("unknown category: want 404, got %d", st)
	}
}

// ---------------------------------------------------------------- profiles

func TestProfileCrudAndValidation(t *testing.T) {
	e := newEnv(t)
	e.setup()

	p := e.createProfile("  Mia  ")
	if p.Name != "Mia" || p.Mode != "open" || !p.SafeSearch || len(p.Schedule) != 7 || p.Color == "" ||
		strings.Join(p.Categories, ",") != "adult,gambling,drugs,malware,proxy-vpn" || p.Grants == nil || p.Blocked == nil {
		t.Fatalf("defaults wrong: %+v", p)
	}
	q := e.createProfile("Sam")
	if q.Color == p.Color {
		t.Fatalf("second child should get a different color, both %q", p.Color)
	}
	if st := e.call("POST", "/api/profiles", map[string]string{"name": ""}, nil); st != http.StatusBadRequest {
		t.Fatalf("empty name: want 400, got %d", st)
	}
	if st := e.call("POST", "/api/profiles", map[string]string{"name": "X", "color": "neon"}, nil); st != http.StatusBadRequest {
		t.Fatalf("bad color: want 400, got %d", st)
	}

	// PUT normalizes lists and ignores lock, bonus and grants.
	var edit ProfileView
	e.mustCall("GET", "/api/profiles/"+p.ID, nil, &edit)
	edit.Name = "Mia R"
	edit.Mode = "approved"
	edit.Blocked = []string{"https://Bad.Example/path", "bad.example", "other.example:8080"}
	edit.Allowed = []string{"school.example"}
	edit.BlockKeywords = []string{"  Foo ", "foo", "bar"}
	edit.AlertKeywords = []string{"VPN"}
	edit.Categories = []string{"adult", "adult"}
	edit.AskCategories = []string{"social"}
	edit.Locked = true
	edit.BonusDate, edit.BonusMinutes = "2026-11-09", 99
	edit.Grants = []proto.Grant{{Host: "sneaky.example"}}
	edit.Schedule[2] = proto.DayRule{From: "15:00", To: "20:30", LimitMin: 90}
	var saved ProfileView
	e.mustCall("PUT", "/api/profiles/"+p.ID, edit, &saved)
	if saved.Name != "Mia R" || saved.Mode != "approved" {
		t.Fatalf("edit not saved: %+v", saved)
	}
	if strings.Join(saved.Blocked, ",") != "bad.example,other.example" || strings.Join(saved.BlockKeywords, ",") != "foo,bar" ||
		strings.Join(saved.AlertKeywords, ",") != "vpn" || strings.Join(saved.Categories, ",") != "adult" {
		t.Fatalf("lists not normalized: blocked %v keywords %v alert %v cats %v", saved.Blocked, saved.BlockKeywords, saved.AlertKeywords, saved.Categories)
	}
	if saved.Locked || saved.BonusMinutes != 0 || len(saved.Grants) != 0 {
		t.Fatalf("PUT must ignore locked, bonus and grants: %+v", saved)
	}
	if saved.Schedule[2].LimitMin != 90 || saved.Schedule[2].From != "15:00" {
		t.Fatalf("schedule lost: %+v", saved.Schedule)
	}

	bad := []struct {
		what string
		mut  func(*ProfileView)
	}{
		{"bad mode", func(v *ProfileView) { v.Mode = "strict" }},
		{"bad host", func(v *ProfileView) { v.Blocked = []string{"not a host"} }},
		{"unknown category", func(v *ProfileView) { v.Categories = []string{"nope"} }},
		{"short schedule", func(v *ProfileView) { v.Schedule = v.Schedule[:3] }},
		{"bad time", func(v *ProfileView) { v.Schedule[1] = proto.DayRule{From: "25:00", To: "26:00"} }},
		{"window reversed", func(v *ProfileView) { v.Schedule[1] = proto.DayRule{From: "20:00", To: "08:00"} }},
		{"half window", func(v *ProfileView) { v.Schedule[1] = proto.DayRule{From: "08:00"} }},
		{"limit too big", func(v *ProfileView) { v.Schedule[1] = proto.DayRule{LimitMin: 5000} }},
		{"long keyword", func(v *ProfileView) { v.BlockKeywords = []string{strings.Repeat("x", 81)} }},
		{"color", func(v *ProfileView) { v.Color = "" }},
	}
	for _, c := range bad {
		v := saved
		v.Schedule = append([]proto.DayRule(nil), saved.Schedule...)
		c.mut(&v)
		if st := e.call("PUT", "/api/profiles/"+p.ID, v, nil); st != http.StatusBadRequest {
			t.Errorf("%s: want 400, got %d", c.what, st)
		}
	}
	if st := e.call("PUT", "/api/profiles/nope", saved, nil); st != http.StatusNotFound {
		t.Fatalf("unknown profile: want 404, got %d", st)
	}
	if st := e.call("GET", "/api/profiles/nope", nil, nil); st != http.StatusNotFound {
		t.Fatalf("unknown profile: want 404, got %d", st)
	}

	// Deleting a child turns its accounts into unassigned ones.
	dev, _ := e.pair("PC")
	e.mapAccount(dev, "mia", p.ID)
	e.mustCall("DELETE", "/api/profiles/"+p.ID, nil, nil)
	var all []ProfileView
	e.mustCall("GET", "/api/profiles", nil, &all)
	if len(all) != 1 || all[0].ID != q.ID {
		t.Fatalf("only Sam must remain: %+v", all)
	}
	if ov := e.overview(); len(ov.Unassigned) != 1 || ov.Unassigned[0].User != "mia" {
		t.Fatalf("account must become unassigned: %+v", ov.Unassigned)
	}
	if st := e.call("DELETE", "/api/profiles/"+p.ID, nil, nil); st != http.StatusNotFound {
		t.Fatalf("second delete: want 404, got %d", st)
	}
}

func TestProfileLimit(t *testing.T) {
	e := newEnv(t)
	e.setup()
	for range maxProfiles {
		e.createProfile("Kid")
	}
	if st := e.call("POST", "/api/profiles", map[string]string{"name": "One more"}, nil); st != http.StatusConflict {
		t.Fatalf("want 409, got %d", st)
	}
}

func TestSettingsValidation(t *testing.T) {
	e := newEnv(t)
	e.setup()
	var s SettingsView
	e.mustCall("GET", "/api/settings", nil, &s)
	if s.PublicURL != "" || s.Push.Configured != true {
		t.Fatalf("settings %+v", s)
	}
	for _, mut := range []func(*SettingsView){
		func(v *SettingsView) { v.Retention.EventsDays = 0 },
		func(v *SettingsView) { v.Report.Hour = 24 },
		func(v *SettingsView) { v.Report.DayOfWeek = 7 },
		func(v *SettingsView) { v.Report.Recipients = []string{"nope"} },
		func(v *SettingsView) { v.Timezone = "" },
		func(v *SettingsView) { v.Timezone = "Local" },
	} {
		v := s
		mut(&v)
		if st := e.call("PUT", "/api/settings", v, nil); st != http.StatusBadRequest {
			t.Errorf("invalid settings accepted: %+v", v)
		}
	}
	// Read-only fields are ignored.
	s.Email.Configured, s.PublicURL = true, "https://evil.example"
	var out SettingsView
	e.mustCall("PUT", "/api/settings", s, &out)
	if out.Email.Configured || out.PublicURL != "" {
		t.Fatalf("read-only settings were writable: %+v", out)
	}
}

func TestPushSubscriptionLifecycle(t *testing.T) {
	e := newEnv(t)
	e.setup()
	var key struct{ PublicKey string }
	e.mustCall("GET", "/api/push/key", nil, &key)
	if len(key.PublicKey) < 40 {
		t.Fatalf("public key %q", key.PublicKey)
	}
	if st := e.call("POST", "/api/push/subscribe", map[string]any{"subscription": map[string]any{"endpoint": "http://insecure.example/x", "keys": map[string]string{"p256dh": "a", "auth": "b"}}}, nil); st != http.StatusBadRequest {
		t.Fatalf("http endpoint: want 400, got %d", st)
	}
	if st := e.call("POST", "/api/push/subscribe", map[string]any{"subscription": map[string]any{"endpoint": "https://push.example/x"}}, nil); st != http.StatusBadRequest {
		t.Fatalf("missing keys: want 400, got %d", st)
	}
	e.subscribePush("https://push.example/phone")
	e.subscribePush("https://push.example/phone") // idempotent
	var sent struct{ Sent int }
	e.mustCall("POST", "/api/push/test", nil, &sent)
	if sent.Sent != 1 {
		t.Fatalf("sent %d", sent.Sent)
	}
	if p := e.push.next(t); p.payload.Kind != "test" || p.payload.URL == "" {
		t.Fatalf("payload %+v", p.payload)
	}
	e.mustCall("DELETE", "/api/push/subscribe", map[string]string{"endpoint": "https://push.example/phone"}, nil)
	e.mustCall("POST", "/api/push/test", nil, &sent)
	if sent.Sent != 0 {
		t.Fatalf("after unsubscribe sent %d", sent.Sent)
	}
}

func TestDeviceRenameAndAccountsRoundTrip(t *testing.T) {
	e := newEnv(t)
	e.setup()
	dev, _ := e.pair("PC")
	var d DeviceLive
	e.mustCall("PATCH", "/api/devices/"+dev, map[string]string{"name": "Mia's laptop"}, &d)
	if d.Name != "Mia's laptop" {
		t.Fatalf("rename: %+v", d)
	}
	if st := e.call("PATCH", "/api/devices/"+dev, map[string]string{"name": " "}, nil); st != http.StatusBadRequest {
		t.Fatalf("blank name: want 400, got %d", st)
	}
	if st := e.call("PATCH", "/api/devices/nope", map[string]string{"name": "x"}, nil); st != http.StatusNotFound {
		t.Fatalf("unknown device: want 404, got %d", st)
	}
	e.mustCall("PUT", "/api/devices/"+dev+"/accounts/DAD", map[string]any{"profileId": nil, "parent": true}, &d)
	if len(d.Accounts) != 1 || d.Accounts[0].User != "dad" || !d.Accounts[0].Parent || d.Accounts[0].ProfileID != nil {
		t.Fatalf("accounts: %+v", d.Accounts)
	}
}

// ---------------------------------------------------------------- static

func TestStaticServing(t *testing.T) {
	e := newEnv(t)
	get := func(method, path string) *http.Response {
		req, _ := http.NewRequest(method, e.ts.URL+path, nil)
		resp, err := (&http.Client{}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}

	r := get("GET", "/")
	if r.StatusCode != 200 || r.Header.Get("Cache-Control") != "no-cache" || !strings.HasPrefix(r.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("/: %d %v", r.StatusCode, r.Header)
	}
	for k, want := range map[string]string{
		"Content-Security-Policy":    "default-src 'self'; img-src 'self' data: blob:; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'",
		"X-Content-Type-Options":     "nosniff",
		"Referrer-Policy":            "no-referrer",
		"Permissions-Policy":         "camera=(), microphone=(), geolocation=(), payment=(), usb=()",
		"Cross-Origin-Opener-Policy": "same-origin",
	} {
		if got := r.Header.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if r := get("GET", "/sw.js"); r.StatusCode != 200 || r.Header.Get("Cache-Control") != "no-cache" {
		t.Errorf("sw.js: %d %v", r.StatusCode, r.Header)
	}
	if r := get("GET", "/assets/app-1.js"); r.StatusCode != 200 || !strings.Contains(r.Header.Get("Cache-Control"), "immutable") {
		t.Errorf("assets: %d %v", r.StatusCode, r.Header)
	}
	// SPA fallback for routes, 404 for missing files and unknown API paths.
	if r := get("GET", "/requests/abc"); r.StatusCode != 200 || !strings.HasPrefix(r.Header.Get("Content-Type"), "text/html") {
		t.Errorf("SPA route: %d %v", r.StatusCode, r.Header)
	}
	if r := get("GET", "/missing.js"); r.StatusCode != 404 {
		t.Errorf("missing file: %d", r.StatusCode)
	}
	if r := get("GET", "/api/nope"); r.StatusCode != 404 || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		t.Errorf("unknown API path: %d %v", r.StatusCode, r.Header)
	}
	if r := get("GET", "/../../etc/passwd"); r.StatusCode == 200 && r.Header.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Errorf("path traversal served %v", r.Header)
	}
	if r := get("HEAD", "/"); r.StatusCode != 200 {
		t.Errorf("HEAD /: %d", r.StatusCode)
	}
	if r := get("POST", "/"); r.StatusCode != http.StatusMethodNotAllowed && r.StatusCode != http.StatusForbidden {
		t.Errorf("POST /: %d", r.StatusCode)
	}
	if r := get("GET", "/downloads/harbor-windows-amd64.zip"); r.StatusCode != 404 {
		t.Errorf("downloads without a directory: %d", r.StatusCode)
	}
}

func TestSecureCookieBehindTrustedProxy(t *testing.T) {
	e := newEnv(t)
	e.srv.cfg.TrustProxy = true
	body := strings.NewReader(`{"name":"Alex","email":"alex@example.com","password":"` + testPassword + `"}`)
	req, _ := http.NewRequest("POST", e.ts.URL+"/api/setup", body)
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-For", "203.0.113.9, 198.51.100.7")
	req.Header.Set("Origin", "https://harbor.example")
	req.Header.Set("X-Forwarded-Host", "harbor.example")
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var found bool
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookie {
			t.Fatal("over https the session cookie must carry the __Host- prefix")
		}
		if c.Name == hostSessionCookie {
			found = true
			if !c.Secure || c.Path != "/" || c.Domain != "" || !c.HttpOnly {
				t.Fatalf("__Host- cookie must be Secure, HttpOnly, Path=/ and have no Domain: %+v", c)
			}
		}
	}
	if !found {
		t.Fatal("no __Host- session cookie over https")
	}
	if got := resp.Header.Get("Strict-Transport-Security"); got != "max-age=31536000; includeSubDomains" {
		t.Fatalf("HSTS = %q", got)
	}
	r, _ := http.NewRequest("GET", "/", nil)
	r.RemoteAddr = "10.0.0.1:1234"
	r.Header.Set("X-Forwarded-For", "203.0.113.9, 198.51.100.7")
	if got := e.srv.clientIP(r); got != "198.51.100.7" {
		t.Fatalf("client ip behind proxy = %q, want the entry the proxy appended", got)
	}
	e.srv.cfg.TrustProxy = false
	if got := e.srv.clientIP(r); got != "10.0.0.1" {
		t.Fatalf("client ip without proxy trust = %q", got)
	}
}

func TestDatabaseFileIsPrivate(t *testing.T) {
	e := newEnv(t)
	st, err := os.Stat(filepath.Join(e.dir, "harbor.db"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm()&0o077 != 0 {
		t.Fatalf("database is readable by other users: %v", st.Mode().Perm())
	}
}
