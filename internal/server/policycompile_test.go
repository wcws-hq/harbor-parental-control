package server

import (
	"compress/gzip"
	"context"
	"io"
	"maps"
	"net/http"
	"slices"
	"testing"
	"time"

	"harbor/internal/lists"
	"harbor/internal/policy"
	"harbor/internal/proto"
)

func fetchFixed(domains ...string) func(context.Context, string) ([]string, error) {
	return func(context.Context, string) ([]string, error) { return domains, nil }
}

func TestPolicyIncludesOnlyNeededListsAndAccounts(t *testing.T) {
	e := newEnv(t)
	e.setup()
	one := e.createProfile("One")
	two := e.createProfile("Two")

	var p1 ProfileView
	e.mustCall("GET", "/api/profiles/"+one.ID, nil, &p1)
	p1.Categories = []string{"adult"}
	p1.AskCategories = []string{"social"}
	e.mustCall("PUT", "/api/profiles/"+one.ID, p1, nil)
	var p2 ProfileView
	e.mustCall("GET", "/api/profiles/"+two.ID, nil, &p2)
	p2.Categories = []string{"games"}
	p2.AskCategories = []string{}
	e.mustCall("PUT", "/api/profiles/"+two.ID, p2, nil)

	devA, tokA := e.pair("PC-A")
	devB, tokB := e.pair("PC-B")
	devC, tokC := e.pair("PC-C")
	e.mapAccount(devA, "one", one.ID)
	e.mapAccount(devB, "two", two.ID)
	// A parent account and an unmapped account never produce profiles or lists.
	e.mustCall("PUT", "/api/devices/"+devC+"/accounts/dad", map[string]any{"profileId": nil, "parent": true}, nil)

	a := e.policyFor(tokA)
	if got := slices.Sorted(maps.Keys(a.Lists)); !slices.Equal(got, []string{"adult", "social"}) {
		t.Fatalf("device A lists = %v, want adult and social only", got)
	}
	if len(a.Profiles) != 1 || a.Profiles[one.ID] == nil || a.Accounts["one"] != one.ID || len(a.Accounts) != 1 {
		t.Fatalf("device A must only see the first child: %+v", a)
	}
	b := e.policyFor(tokB)
	if got := slices.Sorted(maps.Keys(b.Lists)); !slices.Equal(got, []string{"games"}) {
		t.Fatalf("device B lists = %v, want games only", got)
	}
	if b.Profiles[one.ID] != nil {
		t.Fatal("device B must not see the first child's profile")
	}
	c := e.policyFor(tokC)
	if len(c.Lists) != 0 || len(c.Profiles) != 0 || len(c.Accounts) != 0 {
		t.Fatalf("device C has no monitored accounts: %+v", c)
	}

	// Hash and count equal what lists.Compile produces for the built-in domains.
	domains := slices.Clone(lists.Builtin()["adult"])
	slices.Sort(domains)
	_, hash, count := lists.Compile(slices.Compact(domains))
	if a.Lists["adult"].Hash != hash || a.Lists["adult"].Count != count || count == 0 {
		t.Fatalf("adult list info %+v, want hash %s count %d", a.Lists["adult"], hash, count)
	}
	if !a.Settings.InspectAllHTTPS {
		t.Fatal("inspectAllHttps defaults to true so full URLs are visible and SNI fronting is closed")
	}
}

func TestListDownload(t *testing.T) {
	e := newEnv(t)
	e.setup()
	_, tok := e.pair("PC")

	req, _ := http.NewRequest("GET", e.ts.URL+"/api/agent/lists/adult", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := (&http.Client{Transport: &http.Transport{DisableCompression: true}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Encoding") != "gzip" || resp.Header.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("status %d headers %v", resp.StatusCode, resp.Header)
	}
	zr, err := gzip.NewReader(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(zr)
	set := policy.HashSetFromBytes(raw)
	builtin := lists.Builtin()["adult"]
	if set.Len() == 0 || !set.Match(builtin[0]) || !set.Match("sub."+builtin[0]) || set.Match("example.org") {
		t.Fatalf("list contents wrong (len %d)", set.Len())
	}
	etag := resp.Header.Get("ETag")
	if etag == "" || etag[0] != '"' {
		t.Fatalf("missing ETag %q", etag)
	}
	if st, _ := e.agentGet("/api/agent/lists/adult", tok, nil, map[string]string{"If-None-Match": etag}); st != http.StatusNotModified {
		t.Fatalf("matching ETag: want 304, got %d", st)
	}
	if st, _ := e.agentGet("/api/agent/lists/nonsense", tok, nil, nil); st != http.StatusNotFound {
		t.Fatalf("unknown category: want 404, got %d", st)
	}
}

func TestCategoryImportAndResetChangePolicy(t *testing.T) {
	e := newEnv(t, func(o *envOpts) { o.fetch = fetchFixed("evil-one.example", "evil-two.example", "Evil-One.example") })
	e.setup()
	kid := e.createProfile("Mia") // default categories include adult
	devID, tok := e.pair("PC")
	e.mapAccount(devID, "mia", kid.ID)
	a := e.dialAgent(tok)
	a.expect(proto.MsgWelcome, nil)

	before := e.policyFor(tok)
	var cats []categoryRow
	e.mustCall("GET", "/api/categories", nil, &cats)
	if len(cats) != len(lists.Categories) {
		t.Fatalf("want %d categories, got %d", len(lists.Categories), len(cats))
	}
	var adult categoryRow
	for _, c := range cats {
		if c.Name == "adult" {
			adult = c
		}
	}
	if adult.Source != "builtin" || adult.Count != before.Lists["adult"].Count || adult.Label == "" {
		t.Fatalf("adult row %+v vs policy %+v", adult, before.Lists["adult"])
	}

	var imported categoryRow
	e.mustCall("POST", "/api/categories/adult/import", map[string]string{"url": "https://lists.example/adult.txt"}, &imported)
	if imported.Source != "imported" || imported.UpdatedAt != monday10.UnixMilli() || imported.Count != adult.Count+2 {
		t.Fatalf("import row %+v (builtin had %d)", imported, adult.Count)
	}
	var notice proto.PolicyNotice
	a.expect(proto.MsgPolicy, &notice)
	after := e.policyFor(tok)
	if after.Rev != notice.Rev || after.Rev <= before.Rev {
		t.Fatalf("rev must move with the import: %d -> %d (notice %d)", before.Rev, after.Rev, notice.Rev)
	}
	if after.Lists["adult"].Hash == before.Lists["adult"].Hash || after.Lists["adult"].Count != adult.Count+2 {
		t.Fatalf("list info must change: %+v -> %+v", before.Lists["adult"], after.Lists["adult"])
	}
	// The served list contains the imported domains.
	req, _ := http.NewRequest("GET", e.ts.URL+"/api/agent/lists/adult", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !policy.HashSetFromBytes(raw).Match("evil-one.example") {
		t.Fatal("imported domain missing from the served list")
	}

	e.mustCall("POST", "/api/categories/adult/reset", nil, &imported)
	if imported.Source != "builtin" || imported.Count != adult.Count {
		t.Fatalf("reset row %+v", imported)
	}
	a.expect(proto.MsgPolicy, &notice)
	if reset := e.policyFor(tok); reset.Lists["adult"].Hash != before.Lists["adult"].Hash {
		t.Fatal("reset must restore the original list hash")
	}
	if st := e.call("POST", "/api/categories/nope/reset", nil, nil); st != http.StatusNotFound {
		t.Fatalf("unknown category: want 404, got %d", st)
	}
}

func TestPresetsListed(t *testing.T) {
	e := newEnv(t)
	e.setup()
	var presets []struct{ Category, Label, Description, URL string }
	e.mustCall("GET", "/api/categories/presets", nil, &presets)
	if len(presets) != len(lists.Presets) || len(presets) == 0 || presets[0].URL == "" || presets[0].Category == "" {
		t.Fatalf("presets %+v", presets)
	}
}

func TestInspectAllHTTPSAndTimezoneBumpPolicy(t *testing.T) {
	e := newEnv(t)
	e.setup()
	devID, tok := e.pair("PC")
	_ = devID
	a := e.dialAgent(tok)
	a.expect(proto.MsgWelcome, nil)
	var s SettingsView
	e.mustCall("GET", "/api/settings", nil, &s)
	if s.Timezone != "UTC" || s.Retention.EventsDays != 90 || s.Report.DayOfWeek != 0 || s.Report.Hour != 18 || s.Email.Configured {
		t.Fatalf("unexpected defaults %+v", s)
	}
	s.InspectAllHTTPS = false
	s.Retention = Retention{EventsDays: 30}
	e.mustCall("PUT", "/api/settings", s, nil)
	var n proto.PolicyNotice
	a.expect(proto.MsgPolicy, &n)
	if pol := e.policyFor(tok); pol.Settings.InspectAllHTTPS || pol.Rev != n.Rev {
		t.Fatalf("policy must reflect the setting: %+v", pol)
	}
	// Retention is not part of the policy: no bump.
	rev, _ := e.srv.store.Rev(t.Context())
	s.Retention.EventsDays = 31
	e.mustCall("PUT", "/api/settings", s, nil)
	if now, _ := e.srv.store.Rev(t.Context()); now != rev {
		t.Fatal("changing retention must not bump the policy revision")
	}
	s.Timezone = "Not/AZone"
	if st := e.call("PUT", "/api/settings", s, nil); st != http.StatusBadRequest {
		t.Fatalf("bad timezone: want 400, got %d", st)
	}
	s.Timezone = "Europe/Paris"
	e.mustCall("PUT", "/api/settings", s, nil)
	a.expect(proto.MsgPolicy, &n)
	if pol := e.policyFor(tok); pol.TZ != "Europe/Paris" {
		t.Fatalf("tz %q", pol.TZ)
	}
}

func TestProfileEditPushesPolicyOnlyToMappedDevices(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")
	other := e.createProfile("Other")
	devA, tokA := e.pair("A")
	_, tokB := e.pair("B")
	e.mapAccount(devA, "mia", kid.ID)
	a := e.dialAgent(tokA)
	a.expect(proto.MsgWelcome, nil)
	b := e.dialAgent(tokB)
	b.expect(proto.MsgWelcome, nil)

	e.mustCall("POST", "/api/profiles/"+kid.ID+"/lock", map[string]bool{"locked": true}, nil)
	var n proto.PolicyNotice
	a.expect(proto.MsgPolicy, &n)
	if !e.policyFor(tokA).Profiles[kid.ID].Locked {
		t.Fatal("lock must be in the policy")
	}
	e.mustCall("POST", "/api/profiles/"+other.ID+"/lock", map[string]bool{"locked": true}, nil)
	e.mustCall("POST", "/api/profiles/"+kid.ID+"/bonus", map[string]int{"minutes": 20}, nil)
	a.expect(proto.MsgPolicy, &n)
	pol := e.policyFor(tokA).Profiles[kid.ID]
	if pol.BonusMinutes != 20 || pol.BonusDate != "2026-11-09" {
		t.Fatalf("bonus %d on %q", pol.BonusMinutes, pol.BonusDate)
	}
	// Floor at zero, and a bonus from an earlier day is discarded.
	e.mustCall("POST", "/api/profiles/"+kid.ID+"/bonus", map[string]int{"minutes": -50}, nil)
	if got := e.policyFor(tokA).Profiles[kid.ID].BonusMinutes; got != 0 {
		t.Fatalf("bonus must floor at 0, got %d", got)
	}
	e.mustCall("POST", "/api/profiles/"+kid.ID+"/bonus", map[string]int{"minutes": 10}, nil)
	e.clock.Advance(24 * time.Hour)
	e.mustCall("POST", "/api/profiles/"+kid.ID+"/bonus", map[string]int{"minutes": 5}, nil)
	if got := e.policyFor(tokA).Profiles[kid.ID].BonusMinutes; got != 5 {
		t.Fatalf("yesterday's bonus must not carry over, got %d", got)
	}

	// Device B has no account for either child: it never got a notice.
	short, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, data, err := b.conn.Read(short); err == nil {
		t.Fatalf("device B must not receive policy notices, got %s", data)
	}
}

func TestProfileRevisionIsMonotonic(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")
	var last int64
	for i := range 3 {
		e.mustCall("POST", "/api/profiles/"+kid.ID+"/lock", map[string]bool{"locked": i%2 == 0}, nil)
		rev, _ := e.srv.store.Rev(t.Context())
		if rev <= last {
			t.Fatalf("rev %d after %d", rev, last)
		}
		last = rev
	}
}
