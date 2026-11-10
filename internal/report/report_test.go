package report

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"harbor/internal/proto"
)

var est = time.FixedZone("EST", -5*3600)

var seq int64

// at builds a time in the test zone.
func at(day, hour, min int) time.Time {
	return time.Date(2026, time.November, day, hour, min, 0, 0, est)
}

func ev(profile, device, kind string, ts time.Time, data any) proto.StoredEvent {
	raw, err := json.Marshal(data)
	if err != nil {
		panic(err)
	}
	seq++
	return proto.StoredEvent{Seq: seq, DeviceID: "d-" + device, DeviceName: device, ProfileID: profile, User: strings.ToLower(profile), TS: ts.UnixMilli(), Kind: kind, Data: raw}
}

func child(t *testing.T, r Report, id string) ChildReport {
	t.Helper()
	for _, c := range r.Children {
		if c.ProfileID == id {
			return c
		}
	}
	t.Fatalf("no child %q in report", id)
	return ChildReport{}
}

func sampleInput() Input {
	flagged := func(id string) []string {
		if id == "anna" {
			return []string{"weapons", "vape"}
		}
		return nil
	}
	var evs []proto.StoredEvent
	add := func(e proto.StoredEvent) { evs = append(evs, e) }

	// Screen time, including a day boundary in the test zone: 23:30 EST on the
	// 3rd is 04:30 UTC on the 4th, and 00:30 EST on the 4th is 05:30 UTC.
	add(ev("anna", "Study PC", proto.KindUsage, at(3, 23, 30), proto.UsageData{Seconds: 600}))
	add(ev("anna", "Study PC", proto.KindUsage, at(4, 0, 30), proto.UsageData{Seconds: 300}))
	add(ev("anna", "Study PC", proto.KindUsage, at(9, 23, 59), proto.UsageData{Seconds: 60}))
	add(ev("anna", "Study PC", proto.KindUsage, at(2, 23, 59), proto.UsageData{Seconds: 9999})) // before the range
	add(ev("anna", "Study PC", proto.KindUsage, at(10, 0, 0), proto.UsageData{Seconds: 9999}))  // after the range
	add(ev("anna", "Study PC", proto.KindUsage, at(5, 10, 0), proto.UsageData{Seconds: -50}))   // nonsense
	add(ev("ben", "Den PC", proto.KindUsage, at(5, 10, 0), proto.UsageData{Seconds: 3700}))
	add(ev("stranger", "Den PC", proto.KindUsage, at(5, 10, 0), proto.UsageData{Seconds: 5000})) // not reported
	add(ev("", "Den PC", proto.KindUsage, at(5, 10, 0), proto.UsageData{Seconds: 5000}))         // unmonitored user

	// Sites. blocked.example was only ever a blocked attempt, mixed.example
	// was visited twice and blocked once.
	for i, title := range []string{"First", "", "Last Title"} {
		add(ev("anna", "Study PC", proto.KindWeb, at(5, 9, i), proto.WebData{Host: "Example.com.", Title: title}))
	}
	add(ev("anna", "Study PC", proto.KindWeb, at(5, 9, 30), proto.WebData{Host: "blocked.example", Title: "Blocked"}))
	add(ev("anna", "Study PC", proto.KindBlock, at(5, 9, 30).Add(2*time.Second), proto.BlockData{Host: "blocked.example", Reason: "category", Detail: "adult"}))
	add(ev("anna", "Study PC", proto.KindBlock, at(6, 9, 30), proto.BlockData{Host: "only-blocked.example", Reason: "blacklist"}))
	add(ev("anna", "Study PC", proto.KindWeb, at(5, 11, 0), proto.WebData{Host: "mixed.example", Title: "Mixed one"}))
	add(ev("anna", "Study PC", proto.KindWeb, at(5, 12, 0), proto.WebData{Host: "mixed.example", Title: "Mixed two"}))
	add(ev("anna", "Study PC", proto.KindWeb, at(5, 12, 0).Add(time.Second), proto.WebData{Host: "mixed.example", Title: "Block page"}))
	add(ev("anna", "Study PC", proto.KindBlock, at(5, 12, 0).Add(2*time.Second), proto.BlockData{Host: "mixed.example", Reason: "category", Detail: "games"}))
	add(ev("anna", "Study PC", proto.KindBlock, at(7, 12, 1), proto.BlockData{Host: "blocked.example", Reason: "category", Detail: "adult"}))

	// Apps.
	add(ev("anna", "Study PC", proto.KindApp, at(5, 9, 0), proto.AppData{App: "Chrome", Seconds: 100}))
	add(ev("anna", "Study PC", proto.KindApp, at(5, 9, 5), proto.AppData{App: "chrome", Seconds: 50}))
	add(ev("anna", "Study PC", proto.KindApp, at(5, 9, 6), proto.AppData{App: "Notepad", Seconds: 30}))
	add(ev("anna", "Study PC", proto.KindApp, at(5, 9, 7), proto.AppData{App: "", Seconds: 30}))

	// Searches.
	add(ev("anna", "Study PC", proto.KindSearch, at(4, 8, 0), proto.SearchData{Engine: "Google", Query: "where to buy WEAPONS online"}))
	add(ev("anna", "Study PC", proto.KindSearch, at(5, 8, 0), proto.SearchData{Engine: "Bing", Query: "weaponsmith history"})) // word boundary: not flagged
	add(ev("anna", "Study PC", proto.KindSearch, at(6, 8, 0), proto.SearchData{Engine: "Google", Query: "pasta recipe"}))
	add(ev("ben", "Den PC", proto.KindSearch, at(6, 8, 0), proto.SearchData{Engine: "Google", Query: "weapons"})) // ben has no keywords

	// Permission requests: the latest status per request id wins.
	add(ev("anna", "Study PC", proto.KindRequest, at(5, 15, 0), proto.RequestData{RequestID: "r1", Host: "roblox.com", Status: "pending"}))
	add(ev("anna", "Study PC", proto.KindRequest, at(5, 15, 5), proto.RequestData{RequestID: "r1", Host: "roblox.com", Status: "allowed", Duration: "1h", DecidedBy: "parent"}))
	add(ev("anna", "Study PC", proto.KindRequest, at(6, 15, 0), proto.RequestData{RequestID: "r2", Host: "pending.example", Status: "pending"}))
	add(ev("anna", "Study PC", proto.KindRequest, at(7, 15, 0), proto.RequestData{RequestID: "r3", Host: "tiktok.com", Status: "pending"}))
	add(ev("anna", "Study PC", proto.KindRequest, at(7, 15, 9), proto.RequestData{RequestID: "r3", Host: "tiktok.com", Status: "denied"}))
	add(ev("anna", "Study PC", proto.KindRequest, at(7, 16, 0), proto.RequestData{RequestID: "r4", Kind: "time", Minutes: 60, Status: "pending"}))
	add(ev("anna", "Study PC", proto.KindRequest, at(7, 16, 2), proto.RequestData{RequestID: "r4", Kind: "time", Minutes: 30, Status: "allowed", DecidedBy: "parent"}))

	// Alerts, sessions.
	add(ev("anna", "Study PC", proto.KindAlert, at(4, 8, 0), proto.AlertData{Reason: "keyword", Term: "weapons", Source: "search", Detail: "where to buy weapons online", Pack: "Weapons"}))
	add(ev("anna", "Study PC", proto.KindAlert, at(8, 8, 0), proto.AlertData{Reason: "keyword", Term: "vape", Source: "search", Detail: "a vape shop"}))
	add(ev("anna", "Study PC", proto.KindSession, at(3, 8, 0), proto.SessionData{State: "login"}))
	add(ev("anna", "Study PC", proto.KindSession, at(3, 8, 5), proto.SessionData{State: "lock"}))
	add(ev("anna", "Study PC", proto.KindSession, at(3, 9, 0), proto.SessionData{State: "forced-lock", Why: "schedule"}))
	add(ev("anna", "Den PC", proto.KindSession, at(3, 10, 0), proto.SessionData{State: "logout"}))
	add(ev("anna", "Study PC", proto.KindTamper, at(3, 10, 0), proto.TamperData{Detail: "ignored kind"}))

	return Input{
		From:     at(3, 0, 0),
		To:       at(9, 23, 59),
		TZ:       est,
		Profiles: []ProfileInfo{{ID: "anna", Name: "Anna"}, {ID: "ben", Name: "Ben"}},
		Events:   evs,
		BaseURL:  "https://harbor.example.org",
		Flagged:  flagged,
	}
}

func TestBuildAggregation(t *testing.T) {
	in := sampleInput()
	// Events may arrive in any order.
	slices.Reverse(in.Events)
	r := Build(in)

	if r.TZ != "EST" || r.From != in.From.UnixMilli() || r.To != in.To.UnixMilli() || r.Generated == 0 {
		t.Fatalf("header: %+v", r)
	}
	if len(r.Children) != 2 || r.Children[0].ProfileID != "anna" || r.Children[1].ProfileID != "ben" {
		t.Fatalf("children are not in profile order: %+v", r.Children)
	}

	a := child(t, r, "anna")
	if a.Name != "Anna" {
		t.Errorf("name %q", a.Name)
	}

	// Screen time and the timezone day boundary.
	if a.ActiveSec != 600+300+60 {
		t.Errorf("active %d", a.ActiveSec)
	}
	if len(a.Days) != 7 || a.Days[0].Date != "2026-11-03" || a.Days[6].Date != "2026-11-09" {
		t.Fatalf("days: %+v", a.Days)
	}
	wantDays := map[string]int{"2026-11-03": 600, "2026-11-04": 300, "2026-11-09": 60}
	for _, d := range a.Days {
		if d.ActiveSec != wantDays[d.Date] {
			t.Errorf("day %s: %d, want %d", d.Date, d.ActiveSec, wantDays[d.Date])
		}
	}

	// Sites: blocked-only hosts are not listed, paired block attempts are not visits.
	wantSites := []SiteStat{
		{Host: "example.com", Visits: 3, LastTitle: "Last Title"},
		{Host: "mixed.example", Visits: 2, LastTitle: "Mixed two"},
	}
	if !slices.Equal(a.TopSites, wantSites) {
		t.Errorf("sites: %+v", a.TopSites)
	}

	// Apps are grouped without regard to case.
	wantApps := []AppStat{{App: "chrome", Seconds: 150}, {App: "Notepad", Seconds: 30}}
	if !slices.Equal(a.TopApps, wantApps) {
		t.Errorf("apps: %+v", a.TopApps)
	}

	// Searches: newest first, only whole-word keyword matches are flagged.
	wantSearches := []SearchItem{
		{TS: at(6, 8, 0).UnixMilli(), Engine: "Google", Query: "pasta recipe"},
		{TS: at(5, 8, 0).UnixMilli(), Engine: "Bing", Query: "weaponsmith history"},
		{TS: at(4, 8, 0).UnixMilli(), Engine: "Google", Query: "where to buy WEAPONS online", Flagged: true},
	}
	if !slices.Equal(a.Searches, wantSearches) {
		t.Errorf("searches: %+v", a.Searches)
	}
	if ben := child(t, r, "ben"); len(ben.Searches) != 1 || ben.Searches[0].Flagged {
		t.Errorf("ben searches: %+v", ben.Searches)
	}

	// Blocks grouped by host and reason, most frequent first.
	wantBlocks := []BlockStat{
		{Host: "blocked.example", Reason: "category", Detail: "adult", Count: 2, LastTS: at(7, 12, 1).UnixMilli()},
		{Host: "only-blocked.example", Reason: "blacklist", Count: 1, LastTS: at(6, 9, 30).UnixMilli()},
		{Host: "mixed.example", Reason: "category", Detail: "games", Count: 1, LastTS: at(5, 12, 0).Add(2 * time.Second).UnixMilli()},
	}
	if !slices.EqualFunc(a.Blocks, wantBlocks, func(x, y BlockStat) bool { return x == y }) {
		t.Errorf("blocks: %+v", a.Blocks)
	}

	// Requests: answered only, latest status, newest first.
	wantRequests := []RequestItem{
		{TS: at(7, 16, 2).UnixMilli(), Host: "More time", Status: "allowed", Minutes: 30},
		{TS: at(7, 15, 9).UnixMilli(), Host: "tiktok.com", Status: "denied"},
		{TS: at(5, 15, 5).UnixMilli(), Host: "roblox.com", Status: "allowed", Duration: "1h"},
	}
	if !slices.Equal(a.Requests, wantRequests) {
		t.Errorf("requests: %+v", a.Requests)
	}

	// Alerts newest first.
	if len(a.Alerts) != 2 || a.Alerts[0].Term != "vape" || a.Alerts[1].Term != "weapons" || a.Alerts[1].Source != "search" || a.Alerts[1].Pack != "Weapons" || a.Alerts[0].Pack != "" {
		t.Errorf("alerts: %+v", a.Alerts)
	}

	// Sign-ins: lock is not listed, newest first, with the device name.
	wantLogins := []LoginItem{
		{TS: at(3, 10, 0).UnixMilli(), User: "anna", Device: "Den PC", State: "logout"},
		{TS: at(3, 9, 0).UnixMilli(), User: "anna", Device: "Study PC", State: "forced-lock"},
		{TS: at(3, 8, 0).UnixMilli(), User: "anna", Device: "Study PC", State: "login"},
	}
	if !slices.Equal(a.Logins, wantLogins) {
		t.Errorf("logins: %+v", a.Logins)
	}

	if !slices.Equal(a.Devices, []string{"Den PC", "Study PC"}) {
		t.Errorf("devices: %v", a.Devices)
	}

	ben := child(t, r, "ben")
	if ben.ActiveSec != 3700 {
		t.Errorf("ben active %d", ben.ActiveSec)
	}
	if ben.Days[2].Date != "2026-11-05" || ben.Days[2].ActiveSec != 3700 {
		t.Errorf("ben days: %+v", ben.Days)
	}
}

func TestBuildDayBoundaryUsesZone(t *testing.T) {
	// 2026-11-04 04:30 UTC is still the 3rd in New York time zone but already
	// the 4th in UTC.
	e := ev("anna", "PC", proto.KindUsage, time.Date(2026, 11, 4, 4, 30, 0, 0, time.UTC), proto.UsageData{Seconds: 100})
	base := Input{
		From:     time.Date(2026, 11, 3, 0, 0, 0, 0, est),
		To:       time.Date(2026, 11, 5, 0, 0, 0, 0, est),
		Profiles: []ProfileInfo{{ID: "anna", Name: "Anna"}},
		Events:   []proto.StoredEvent{e},
	}
	base.TZ = est
	got := child(t, Build(base), "anna")
	if got.Days[0].Date != "2026-11-03" || got.Days[0].ActiveSec != 100 {
		t.Errorf("EST days: %+v", got.Days)
	}

	base.TZ = time.UTC
	base.From, base.To = base.From.UTC(), base.To.UTC()
	got = child(t, Build(base), "anna")
	if got.Days[0].ActiveSec != 0 || got.Days[1].Date != "2026-11-04" || got.Days[1].ActiveSec != 100 {
		t.Errorf("UTC days: %+v", got.Days)
	}
}

func TestBuildEmptyAndNilZone(t *testing.T) {
	r := Build(Input{
		From:     time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC),
		To:       time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC),
		Profiles: []ProfileInfo{{ID: "anna", Name: "Anna"}},
	})
	if r.TZ != "UTC" {
		t.Errorf("tz %q", r.TZ)
	}
	c := child(t, r, "anna")
	if len(c.Days) != 3 {
		t.Errorf("days %+v", c.Days)
	}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "null") {
		t.Errorf("empty lists must be [] in JSON: %s", raw)
	}
}

func TestBuildLimits(t *testing.T) {
	in := Input{
		From:     at(3, 0, 0),
		To:       at(9, 23, 59),
		TZ:       est,
		Profiles: []ProfileInfo{{ID: "anna", Name: "Anna"}},
		Flagged:  func(string) []string { return []string{"secret"} },
	}
	for i := range 40 {
		host := fmt.Sprintf("site%02d.example", i)
		for range i + 1 {
			in.Events = append(in.Events, ev("anna", "PC", proto.KindWeb, at(4, 10, i), proto.WebData{Host: host}))
		}
		in.Events = append(in.Events,
			ev("anna", "PC", proto.KindApp, at(4, 10, i), proto.AppData{App: fmt.Sprintf("app%02d", i), Seconds: i + 1}),
			ev("anna", "PC", proto.KindBlock, at(4, 11, i), proto.BlockData{Host: host, Reason: "blacklist"}),
			ev("anna", "PC", proto.KindRequest, at(4, 12, i), proto.RequestData{RequestID: host, Host: host, Status: "denied"}),
			ev("anna", "PC", proto.KindAlert, at(4, 13, i), proto.AlertData{Term: "t", Source: "search"}),
			ev("anna", "PC", proto.KindSession, at(4, 14, i), proto.SessionData{State: "login"}),
		)
	}
	// The one flagged search is the oldest of 150 searches and must survive the cut.
	in.Events = append(in.Events, ev("anna", "PC", proto.KindSearch, at(3, 1, 0), proto.SearchData{Engine: "Google", Query: "my secret"}))
	for i := range 150 {
		in.Events = append(in.Events, ev("anna", "PC", proto.KindSearch, at(5, 1, 0).Add(time.Duration(i)*time.Second), proto.SearchData{Engine: "Google", Query: fmt.Sprintf("query %d", i)}))
	}

	c := child(t, Build(in), "anna")
	if len(c.TopSites) != 15 || c.TopSites[0].Host != "site39.example" || c.TopSites[0].Visits != 40 {
		t.Errorf("sites: %d, first %+v", len(c.TopSites), c.TopSites[0])
	}
	if len(c.TopApps) != 10 || c.TopApps[0].App != "app39" {
		t.Errorf("apps: %+v", c.TopApps)
	}
	if len(c.Blocks) != 20 || len(c.Requests) != 40 || len(c.Alerts) != 40 || len(c.Logins) != 40 {
		t.Errorf("sizes: blocks %d requests %d alerts %d logins %d", len(c.Blocks), len(c.Requests), len(c.Alerts), len(c.Logins))
	}
	if len(c.Searches) != 100 {
		t.Fatalf("searches: %d", len(c.Searches))
	}
	last := c.Searches[len(c.Searches)-1]
	if !last.Flagged || last.Query != "my secret" {
		t.Errorf("flagged search was dropped, last is %+v", last)
	}
	if !slices.IsSortedFunc(c.Searches, func(x, y SearchItem) int { return int(y.TS - x.TS) }) {
		t.Error("searches are not newest first")
	}
}

func TestJSONShape(t *testing.T) {
	r := Build(sampleInput())
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"from", "to", "tz", "generated", "children"} {
		if _, ok := top[k]; !ok {
			t.Errorf("missing report key %q", k)
		}
	}
	var children []map[string]json.RawMessage
	if err := json.Unmarshal(top["children"], &children); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"profileId", "name", "activeSec", "days", "topSites", "topApps", "searches", "blocks", "requests", "alerts", "logins", "devices"} {
		if _, ok := children[0][k]; !ok {
			t.Errorf("missing child key %q", k)
		}
	}
	checks := map[string][]string{
		"searches": {"ts", "engine", "query", "flagged"},
		"blocks":   {"host", "reason", "detail", "count", "lastTs"},
		"requests": {"ts", "host", "status", "duration", "minutes"},
		"alerts":   {"ts", "term", "source", "detail", "pack"},
		"logins":   {"ts", "user", "device", "state"},
		"topSites": {"host", "visits", "lastTitle"},
		"topApps":  {"app", "seconds"},
		"days":     {"date", "activeSec"},
	}
	for field, keys := range checks {
		var items []map[string]json.RawMessage
		if err := json.Unmarshal(children[0][field], &items); err != nil {
			var one map[string]json.RawMessage
			if err := json.Unmarshal(children[0][field], &one); err != nil {
				t.Fatalf("%s: %v", field, err)
			}
			items = []map[string]json.RawMessage{one}
		}
		for _, k := range keys {
			if _, ok := items[0][k]; !ok {
				t.Errorf("%s: missing key %q", field, k)
			}
		}
	}
}

func TestFormatDuration(t *testing.T) {
	tests := map[int]string{
		-5: "0m", 0: "0m", 1: "under 1m", 29: "under 1m", 30: "1m", 59: "1m", 60: "1m", 89: "1m", 90: "2m",
		1500: "25m", 3600: "1h", 3629: "1h", 3630: "1h 1m", 5100: "1h 25m", 3599: "1h", 86400: "24h", 45240: "12h 34m",
	}
	for sec, want := range tests {
		if got := formatDuration(sec); got != want {
			t.Errorf("formatDuration(%d) = %q, want %q", sec, got, want)
		}
	}
}

func TestSubject(t *testing.T) {
	week := Report{TZ: "UTC"}
	week.From = time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC).UnixMilli()
	week.To = time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC).UnixMilli()
	if got, want := Subject(week), "Harbor weekly report, Nov 3 to Nov 9"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	week.To = week.From
	if got, want := Subject(week), "Harbor weekly report, Nov 3"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	cross := Report{
		From: time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC).UnixMilli(),
		To:   time.Date(2027, 1, 4, 12, 0, 0, 0, time.UTC).UnixMilli(),
		TZ:   "UTC",
	}
	if got, want := Subject(cross), "Harbor weekly report, Dec 29, 2026 to Jan 4, 2027"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	// A real zone is honoured: 02:00 UTC on the 4th is still the 3rd in New York.
	ny := Report{
		From: time.Date(2026, 11, 4, 2, 0, 0, 0, time.UTC).UnixMilli(),
		To:   time.Date(2026, 11, 10, 2, 0, 0, 0, time.UTC).UnixMilli(),
		TZ:   "America/New_York",
	}
	if got, want := Subject(ny), "Harbor weekly report, Nov 3 to Nov 9"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

var hostile = `<script>alert("x")</script>`

func hostileReport() Report {
	in := sampleInput()
	in.Profiles[0].Name = hostile
	for i := range in.Events {
		e := &in.Events[i]
		e.DeviceName = `<b onmouseover="x">` + e.DeviceName + `</b>`
		switch e.Kind {
		case proto.KindWeb:
			e.Data = mustJSON(proto.WebData{Host: `"><img src=x onerror=alert(1)>`, Title: hostile})
		case proto.KindSearch:
			e.Data = mustJSON(proto.SearchData{Engine: `<i>`, Query: hostile + " weapons"})
		case proto.KindApp:
			e.Data = mustJSON(proto.AppData{App: `<svg onload=alert(1)>`, Seconds: 10})
		case proto.KindBlock:
			e.Data = mustJSON(proto.BlockData{Host: `evil"><a href="javascript:alert(1)">`, Reason: "keyword", Detail: hostile})
		case proto.KindAlert:
			e.Data = mustJSON(proto.AlertData{Term: hostile, Source: "<x>", Detail: "line one\nline two " + hostile})
		case proto.KindRequest:
			e.Data = mustJSON(proto.RequestData{RequestID: e.DeviceName + fmt.Sprint(e.Seq), Host: hostile, Status: "allowed", Duration: "<1h>"})
		}
	}
	in.TZ = est
	return Build(in)
}

func mustJSON(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return raw
}

func TestRenderHTMLEscapesUserData(t *testing.T) {
	out := RenderHTML(hostileReport(), "https://harbor.example.org/app?x=1&y=\"2\"")

	for _, bad := range []string{"<script", "<img src=x", "<svg", "<b onmouseover", "<a href=\"javascript", "<i>", "<x>", "<1h>"} {
		if strings.Contains(out, bad) {
			t.Errorf("unescaped %q in output", bad)
		}
	}
	if !strings.Contains(out, "&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt;") {
		t.Error("expected the escaped script text in the output")
	}
	if !strings.Contains(out, `href="https://harbor.example.org/app?x=1&amp;y=&#34;2&#34;"`) {
		t.Errorf("base URL attribute is not escaped: %s", regexp.MustCompile(`href="[^"]*"`).FindString(out))
	}
	// Only the Harbor link and the stylesheet's own markup may be present.
	if got := regexp.MustCompile(`<a [^>]*>`).FindAllString(out, -1); len(got) != 1 {
		t.Errorf("expected one link, got %v", got)
	}
}

func TestRenderHTMLBaseURL(t *testing.T) {
	r := Build(sampleInput())
	for _, bad := range []string{"", "javascript:alert(1)", "data:text/html,x", "//harbor.example.org", "harbor.example.org", "https://"} {
		if out := RenderHTML(r, bad); strings.Contains(out, "<a ") || strings.Contains(out, "Open in Harbor") {
			t.Errorf("base URL %q must not produce a button", bad)
		}
		if out := RenderText(r, bad); strings.Contains(out, "Open in Harbor") {
			t.Errorf("base URL %q must not produce a text link", bad)
		}
	}
	if out := RenderHTML(r, "http://192.168.1.5:8080"); !strings.Contains(out, `href="http://192.168.1.5:8080"`) || !strings.Contains(out, "Open in Harbor") {
		t.Error("http base URL should produce a button")
	}
}

func TestRenderHTMLContent(t *testing.T) {
	r := Build(sampleInput())
	out := RenderHTML(r, "https://harbor.example.org")

	for _, want := range []string{
		"<!doctype html>", `name="color-scheme"`, "prefers-color-scheme:dark", "#0f766e", "max-width:640px",
		"Open in Harbor", ">Anna<", ">Ben<", "16m", "1h 2m",
		"Screen time per day", "Top sites", "Top apps", "Blocked attempts", "Permission requests", "Searches", "Alerts", "Sign-ins",
		"example.com", "Last Title", "Category: Adult content", "Allowed for 1 hour", "Denied", "Flagged", "Locked by Harbor", "Signed in", "Search, Weapons",
		"Tue 3", "Mon 9",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output is missing %q", want)
		}
	}
	// Flagged searches come first.
	if strings.Index(out, "where to buy WEAPONS online") > strings.Index(out, "pasta recipe") {
		t.Error("flagged search should be listed before the others")
	}
	// Nothing is loaded from outside and no emoji or dash punctuation is used.
	for _, bad := range []string{"<img", "<link", "@import", "url(", "src=", "\u2014", "\u2013"} {
		if strings.Contains(out, bad) {
			t.Errorf("output must not contain %q", bad)
		}
	}
	for _, c := range out {
		if c >= 0x1F000 || (c >= 0x2600 && c <= 0x27BF) {
			t.Fatalf("emoji %q in output", c)
		}
	}
	// Typed text never reaches the email.
	if strings.Contains(out, "hello") {
		t.Error("typed text leaked into the email")
	}
}

func TestRenderHTMLQuietSections(t *testing.T) {
	r := Build(Input{
		From:     at(3, 0, 0),
		To:       at(9, 23, 59),
		TZ:       est,
		Profiles: []ProfileInfo{{ID: "anna", Name: "Anna"}},
	})
	out := RenderHTML(r, "")
	for _, want := range []string{
		"No sites recorded.", "No app time recorded.", "Nothing was blocked.", "No permission requests.",
		"No searches recorded.", "No alerts.", "No sign-ins recorded.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing quiet line %q", want)
		}
	}
	if n := strings.Count(out, "0m"); n < 7 {
		t.Errorf("expected zero-filled day rows, found %d zero values", n)
	}
	if empty := RenderHTML(Build(Input{From: at(3, 0, 0), To: at(9, 0, 0), TZ: est}), ""); !strings.Contains(empty, "No children to report on.") {
		t.Error("report without children needs a quiet line")
	}
}

func TestRenderHTMLBarWidths(t *testing.T) {
	c := ChildReport{Name: "A", Days: []DayUsage{
		{Date: "2026-11-03", ActiveSec: 7200},
		{Date: "2026-11-04", ActiveSec: 3600},
		{Date: "2026-11-05", ActiveSec: 1},
		{Date: "2026-11-06"},
	}}
	out := RenderHTML(Report{TZ: "UTC", Children: []ChildReport{c}}, "")
	for _, want := range []string{`width="100%" style="width:100%;`, `width="50%" style="width:50%;`, `width="2%" style="width:2%;`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing bar %q", want)
		}
	}
}

func TestRenderText(t *testing.T) {
	r := Build(sampleInput())
	out := RenderText(r, "https://harbor.example.org")
	for _, want := range []string{
		"Harbor weekly report", "Anna: 16m, about 2m a day", "Ben: 1h 2m",
		"Open in Harbor: https://harbor.example.org",
		"  Tue 3  10m", "  example.com, 3 visits (Last Title)",
		"  blocked.example, Category: Adult content, 2 times",
		"  roblox.com, Allowed for 1 hour,", "  tiktok.com, Denied,",
		"  [flagged] where to buy WEAPONS online, Google,",
		"  weapons, Search, Weapons, ",
		"  Locked by Harbor, anna on Study PC,",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("text is missing %q\n%s", want, out)
		}
	}
	if strings.Contains(out, "<") {
		t.Error("text output must be plain")
	}

	h := RenderText(hostileReport(), "")
	if strings.Contains(h, "line one\nline two") {
		t.Error("user data must be flattened to one line")
	}
	if !strings.Contains(h, "line one line two") {
		t.Error("expected flattened detail")
	}
}

func TestThousands(t *testing.T) {
	tests := map[int]string{0: "0", 12: "12", 999: "999", 1000: "1,000", 18420: "18,420", 1234567: "1,234,567"}
	for n, want := range tests {
		if got := thousands(n); got != want {
			t.Errorf("thousands(%d) = %q, want %q", n, got, want)
		}
	}
}
