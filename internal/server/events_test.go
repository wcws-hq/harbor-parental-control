package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"harbor/internal/proto"
	"harbor/internal/report"
)

type eventFeed struct {
	Events []proto.StoredEvent `json:"events"`
	Next   *int64              `json:"next"`
}

func (e *env) feed(query string) eventFeed {
	e.t.Helper()
	var f eventFeed
	e.mustCall("GET", "/api/events?"+query, nil, &f)
	return f
}

func (e *env) insertEvent(dev, id, profile, user, kind string, ts int64, data any) int64 {
	e.t.Helper()
	b, err := json.Marshal(data)
	if err != nil {
		e.t.Fatal(err)
	}
	seq, inserted, err := e.srv.store.InsertEvent(e.t.Context(), eventRow{DeviceID: dev, EventID: id, ProfileID: profile, User: user, TS: ts, Kind: kind, Data: b})
	if err != nil || !inserted {
		e.t.Fatalf("insert event %s: inserted=%v err=%v", id, inserted, err)
	}
	return seq
}

func kinds(evs []proto.StoredEvent) []string {
	out := make([]string, len(evs))
	for i, ev := range evs {
		out[i] = ev.Kind
	}
	return out
}

func TestEventsFiltersAndPagination(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")
	kid2 := e.createProfile("Sam")
	devA, _ := e.pair("PC-A")
	devB, _ := e.pair("PC-B")
	base := monday10.UnixMilli()

	for i := range 5 {
		e.insertEvent(devA, "w"+string(rune('0'+i)), kid.ID, "mia", proto.KindWeb, base+int64(i)*1000, proto.WebData{Host: "example.com", URL: "https://example.com/p" + string(rune('0'+i)), Title: "Page"})
	}
	e.insertEvent(devA, "s1", kid.ID, "mia", proto.KindSearch, base+10_000, proto.SearchData{Engine: "Google", Query: "Minecraft Seeds"})
	e.insertEvent(devA, "u1", kid.ID, "mia", proto.KindUsage, base+11_000, proto.UsageData{Seconds: 10})
	e.insertEvent(devB, "b1", kid2.ID, "sam", proto.KindBlock, base+13_000, proto.BlockData{Host: "bad.example", Reason: "category", Detail: "adult"})
	e.insertEvent(devB, "t1", "", "", proto.KindTamper, base+14_000, proto.TamperData{Detail: "proxy"})

	// Default: no usage.
	f := e.feed("limit=100")
	if len(f.Events) != 8 || slices.Contains(kinds(f.Events), proto.KindUsage) {
		t.Fatalf("default feed wrong: %v", kinds(f.Events))
	}
	if f.Next != nil {
		t.Fatalf("no further page expected: %v", *f.Next)
	}
	if f.Events[0].Kind != proto.KindTamper || !slices.IsSortedFunc(f.Events, func(a, b proto.StoredEvent) int { return int(b.Seq - a.Seq) }) {
		t.Fatalf("newest first expected: %v", kinds(f.Events))
	}
	if f.Events[0].DeviceName != "PC-B" {
		t.Fatalf("device name missing: %+v", f.Events[0])
	}

	if f := e.feed("kinds=web,search&profile=" + kid.ID); len(f.Events) != 6 {
		t.Fatalf("kinds=web,search: %v", kinds(f.Events))
	}
	if f := e.feed("kinds=usage"); len(f.Events) != 1 {
		t.Fatalf("kinds=usage: %v", kinds(f.Events))
	}

	// Profile and device filters.
	if f := e.feed("profile=" + kid2.ID); len(f.Events) != 1 || f.Events[0].Kind != proto.KindBlock {
		t.Fatalf("profile filter: %v", kinds(f.Events))
	}
	if f := e.feed("device=" + devB); len(f.Events) != 2 {
		t.Fatalf("device filter: %v", kinds(f.Events))
	}
	if f := e.feed("profile=" + kid.ID + "&device=" + devB); len(f.Events) != 0 {
		t.Fatalf("profile+device filter: %v", kinds(f.Events))
	}

	// Substring search is case insensitive over the JSON data and does not treat % as a wildcard.
	if f := e.feed("q=MINECRAFT"); len(f.Events) != 1 || f.Events[0].Kind != proto.KindSearch {
		t.Fatalf("q: %v", kinds(f.Events))
	}
	if f := e.feed("q=" + url.QueryEscape("%")); len(f.Events) != 0 {
		t.Fatalf("a percent sign must be literal, got %v", kinds(f.Events))
	}

	// Time range.
	from := base + 2000
	to := base + 4000
	if f := e.feed("kinds=web&from=" + itoa64(from) + "&to=" + itoa64(to)); len(f.Events) != 3 {
		t.Fatalf("range: %v", kinds(f.Events))
	}

	// Pagination walks every event exactly once.
	var seen []int64
	before := ""
	for range 10 {
		page := e.feed("limit=3&kinds=web,search,block,tamper" + before)
		for _, ev := range page.Events {
			seen = append(seen, ev.Seq)
		}
		if page.Next == nil {
			break
		}
		if len(page.Events) != 3 || *page.Next != page.Events[2].Seq {
			t.Fatalf("a full page must end at next: %+v next %v", kinds(page.Events), page.Next)
		}
		before = "&before=" + itoa64(*page.Next)
	}
	if len(seen) != 8 || !slices.IsSortedFunc(seen, func(a, b int64) int { return int(b - a) }) || len(slices.Compact(slices.Clone(seen))) != 8 {
		t.Fatalf("pagination visited %v", seen)
	}

	// Bad parameters.
	for _, q := range []string{"kinds=bogus", "limit=0", "limit=1000", "before=abc", "from=-1", "q=" + strings.Repeat("x", 201)} {
		if st := e.call("GET", "/api/events?"+q, nil, nil); st != http.StatusBadRequest {
			t.Errorf("%s: want 400, got %d", q, st)
		}
	}
}

func itoa64(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestRetention(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")
	dev, _ := e.pair("PC")
	var s SettingsView
	e.mustCall("GET", "/api/settings", nil, &s)
	s.Retention = Retention{EventsDays: 30}
	e.mustCall("PUT", "/api/settings", s, nil)

	day := 24 * time.Hour
	at := func(ago time.Duration) int64 { return monday10.Add(-ago).UnixMilli() }
	e.insertEvent(dev, "old-web", kid.ID, "mia", proto.KindWeb, at(40*day), proto.WebData{Host: "a.example"})
	e.insertEvent(dev, "old-tamper", "", "", proto.KindTamper, at(100*day), proto.TamperData{Detail: "x"})
	e.insertEvent(dev, "keep-web", kid.ID, "mia", proto.KindWeb, at(20*day), proto.WebData{Host: "b.example"})

	// An answered request from long ago goes with the old events.
	row := &RequestRow{ID: "r-old", ProfileID: kid.ID, DeviceID: dev, User: "mia", Kind: "site", Host: "x.example", CreatedAt: at(40 * day)}
	if _, _, _, err := e.srv.store.CreateRequest(t.Context(), row, "ask-old", at(41*day)); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.srv.store.DecideRequest(t.Context(), "r-old", "denied", "", "Alex", 0, "", at(40*day), at(41*day), nil); err != nil || !ok {
		t.Fatalf("decide old request: %v %v", ok, err)
	}

	if err := e.srv.runRetention(t.Context(), monday10); err != nil {
		t.Fatal(err)
	}
	f := e.feed("limit=100&kinds=web,tamper")
	ids := []string{}
	for _, ev := range f.Events {
		ids = append(ids, ev.Kind+":"+ev.User)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"web:mia"}) {
		t.Fatalf("after retention only the recent web event remains, got %v", ids)
	}
	var all []RequestRow
	e.mustCall("GET", "/api/requests?status=all", nil, &all)
	if len(all) != 0 {
		t.Fatalf("old answered request must be removed, have %+v", all)
	}
}

func TestRetentionDefaultsKeepRecentData(t *testing.T) {
	e := newEnv(t)
	e.setup()
	dev, _ := e.pair("PC")
	e.insertEvent(dev, "x", "", "", proto.KindTamper, monday10.Add(-89*24*time.Hour).UnixMilli(), proto.TamperData{Detail: "x"})
	e.insertEvent(dev, "y", "", "", proto.KindWeb, monday10.Add(-91*24*time.Hour).UnixMilli(), proto.WebData{Host: "y.example"})
	if err := e.srv.runRetention(t.Context(), monday10); err != nil {
		t.Fatal(err)
	}
	if f := e.feed("kinds=tamper,web"); len(f.Events) != 1 || f.Events[0].Kind != proto.KindTamper {
		t.Fatalf("90 days for events: %v", kinds(f.Events))
	}
}

func TestMaintenancePurgesExpiredThings(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")
	e.mustCall("POST", "/api/profiles/"+kid.ID+"/grants", map[string]string{"host": "a.example", "duration": "15m"}, nil)
	e.mustCall("POST", "/api/pairing", nil, nil)
	count := func(table string) int {
		var n int
		e.srv.store.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n)
		return n
	}
	if count("sessions") != 1 || count("grants") != 1 || count("pairing_codes") != 1 {
		t.Fatal("fixture wrong")
	}
	e.clock.Advance(31 * 24 * time.Hour)
	e.srv.maintain(t.Context())
	if count("sessions") != 0 || count("grants") != 0 || count("pairing_codes") != 0 {
		t.Fatalf("expired rows must be purged: sessions %d grants %d codes %d", count("sessions"), count("grants"), count("pairing_codes"))
	}
}

func TestUntilNextRetentionIsThreeAM(t *testing.T) {
	e := newEnv(t)
	if d := e.srv.untilNextRetention(monday10); d != 17*time.Hour {
		t.Fatalf("from 10:00 to 03:00 is 17h, got %v", d)
	}
	if d := e.srv.untilNextRetention(monday10.Add(-8 * time.Hour)); d != 1*time.Hour {
		t.Fatalf("from 02:00 to 03:00 is 1h, got %v", d)
	}
}

// ---------------------------------------------------------------- reports

func TestReportFromStoredEvents(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")
	other := e.createProfile("Sam")
	var p ProfileView
	e.mustCall("GET", "/api/profiles/"+kid.ID, nil, &p)
	p.AlertKeywords = []string{"vpn"}
	e.mustCall("PUT", "/api/profiles/"+kid.ID, p, nil)
	dev, _ := e.pair("MIA-PC")

	day := 24 * time.Hour
	d0 := monday10.UnixMilli()
	d1 := monday10.Add(-day).UnixMilli()
	for i := range 3 {
		e.insertEvent(dev, "w"+itoa64(int64(i)), kid.ID, "mia", proto.KindWeb, d0+int64(i), proto.WebData{Host: "example.com", URL: "https://example.com/", Title: "Example Domain", Decrypted: true})
	}
	e.insertEvent(dev, "w9", kid.ID, "mia", proto.KindWeb, d1, proto.WebData{Host: "other.org", URL: "https://other.org/", Title: "Other"})
	e.insertEvent(dev, "u1", kid.ID, "mia", proto.KindUsage, d0, proto.UsageData{Seconds: 600})
	e.insertEvent(dev, "u2", kid.ID, "mia", proto.KindUsage, d1, proto.UsageData{Seconds: 300})
	e.insertEvent(dev, "a1", kid.ID, "mia", proto.KindApp, d0, proto.AppData{App: "Minecraft", Title: "Minecraft", Seconds: 420})
	e.insertEvent(dev, "q1", kid.ID, "mia", proto.KindSearch, d0, proto.SearchData{Engine: "Google", Query: "free vpn download"})
	e.insertEvent(dev, "q2", kid.ID, "mia", proto.KindSearch, d0, proto.SearchData{Engine: "Google", Query: "minecraft seeds"})
	e.insertEvent(dev, "b1", kid.ID, "mia", proto.KindBlock, d0, proto.BlockData{Host: "bad.example", Reason: "category", Detail: "adult"})
	e.insertEvent(dev, "x1", other.ID, "sam", proto.KindUsage, d0, proto.UsageData{Seconds: 99})

	// One answered request, counted once.
	row := &RequestRow{ID: "r1", ProfileID: kid.ID, DeviceID: dev, User: "mia", Kind: "site", Host: "games.example", CreatedAt: d0}
	if _, _, _, err := e.srv.store.CreateRequest(t.Context(), row, "ask-1", d0-1); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.srv.store.DecideRequest(t.Context(), "r1", "allowed", "1h", "Alex", 0, "", d0, d0-1, new(int64(0))); err != nil || !ok {
		t.Fatalf("decide: %v %v", ok, err)
	}
	e.insertEvent(dev, "request-r1-pending", kid.ID, "mia", proto.KindRequest, d0, proto.RequestData{RequestID: "r1", Host: "games.example", Status: "pending"})
	e.insertEvent(dev, "request-r1-allowed", kid.ID, "mia", proto.KindRequest, d0+5, proto.RequestData{RequestID: "r1", Host: "games.example", Status: "allowed", Duration: "1h"})

	q := "profile=" + kid.ID + "&from=" + itoa64(monday10.Add(-6*day).UnixMilli()) + "&to=" + itoa64(d0+60_000)
	var rep report.Report
	e.mustCall("GET", "/api/report?"+q, nil, &rep)
	if len(rep.Children) != 1 || rep.Children[0].ProfileID != kid.ID || rep.Children[0].Name != "Mia" {
		t.Fatalf("one child expected: %+v", rep.Children)
	}
	c := rep.Children[0]
	if c.ActiveSec != 900 {
		t.Errorf("activeSec = %d, want 900", c.ActiveSec)
	}
	if len(c.Days) != 7 {
		t.Errorf("a 7 day range has 7 zero-filled days, got %d", len(c.Days))
	}
	if len(c.TopSites) == 0 || c.TopSites[0].Host != "example.com" || c.TopSites[0].Visits != 3 {
		t.Errorf("topSites = %+v", c.TopSites)
	}
	if len(c.TopApps) != 1 || c.TopApps[0].App != "Minecraft" || c.TopApps[0].Seconds != 420 {
		t.Errorf("topApps = %+v", c.TopApps)
	}
	flagged := map[string]bool{}
	for _, s := range c.Searches {
		flagged[s.Query] = s.Flagged
	}
	if len(c.Searches) != 2 || !flagged["free vpn download"] || flagged["minecraft seeds"] {
		t.Errorf("searches (alert keyword 'vpn' must flag) = %+v", c.Searches)
	}
	if len(c.Blocks) != 1 || c.Blocks[0].Host != "bad.example" || c.Blocks[0].Count != 1 {
		t.Errorf("blocks = %+v", c.Blocks)
	}
	if len(c.Requests) != 1 || c.Requests[0].Host != "games.example" || c.Requests[0].Status != "allowed" {
		t.Errorf("requests must appear once with the final status: %+v", c.Requests)
	}
	if len(c.Devices) != 1 || c.Devices[0] != "MIA-PC" {
		t.Errorf("devices = %v", c.Devices)
	}

	// All children when no profile is given; unknown profile is a 404.
	e.mustCall("GET", "/api/report?from="+itoa64(monday10.Add(-6*day).UnixMilli())+"&to="+itoa64(d0+60_000), nil, &rep)
	if len(rep.Children) != 2 {
		t.Fatalf("all children expected, got %d", len(rep.Children))
	}
	if st := e.call("GET", "/api/report?profile=nope", nil, nil); st != http.StatusNotFound {
		t.Fatalf("unknown profile: want 404, got %d", st)
	}
	if st := e.call("GET", "/api/report?from=100&to=50", nil, nil); st != http.StatusBadRequest {
		t.Fatalf("inverted range: want 400, got %d", st)
	}
	// Default range is the last seven days.
	e.mustCall("GET", "/api/report?profile="+kid.ID, nil, &rep)
	if rep.To != monday10.UnixMilli() || rep.From != monday10.Add(-7*day).UnixMilli() || rep.TZ != "UTC" {
		t.Fatalf("default range %d..%d tz %s", rep.From, rep.To, rep.TZ)
	}

	// HTML flavour.
	req, _ := http.NewRequest("GET", e.ts.URL+"/api/report.html?"+q, nil)
	resp, err := e.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body := new(strings.Builder)
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		body.Write(buf[:n])
		if err != nil {
			break
		}
	}
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") ||
		!strings.Contains(body.String(), "Mia") || !strings.Contains(body.String(), "example.com") {
		t.Fatalf("report.html: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "style-src 'unsafe-inline'") || strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("report.html needs its own CSP, got %q", csp)
	}
}

func TestReportSendAndWeeklySchedule(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")
	dev, _ := e.pair("PC")
	e.insertEvent(dev, "w1", kid.ID, "mia", proto.KindWeb, monday10.Add(-time.Hour).UnixMilli(), proto.WebData{Host: "example.com"})

	// Manual send goes to every parent when no recipients are configured.
	var resp struct{ Sent int }
	e.mustCall("POST", "/api/report/send", map[string]any{}, &resp)
	if resp.Sent != 1 || len(e.mail.messages()) != 1 {
		t.Fatalf("sent %d, mails %d", resp.Sent, len(e.mail.messages()))
	}
	m := e.mail.messages()[0]
	if m.To[0] != "alex@example.com" || !strings.HasPrefix(m.Subject, "Harbor report: ") || !strings.Contains(m.HTML, "Mia") || m.Text == "" {
		t.Fatalf("unexpected mail %+v", m)
	}

	// Configure recipients and enable the weekly report for Monday 10:00.
	var s SettingsView
	e.mustCall("GET", "/api/settings", nil, &s)
	s.Report = ReportSettings{Enabled: true, DayOfWeek: 1, Hour: 10, Recipients: []string{"Mom@example.com", "dad@example.com", "mom@example.com"}}
	e.mustCall("PUT", "/api/settings", s, &s)
	if len(s.Report.Recipients) != 2 || s.Report.Recipients[0] != "mom@example.com" {
		t.Fatalf("recipients must be normalized: %v", s.Report.Recipients)
	}
	e.mustCall("POST", "/api/report/send", map[string]any{}, &resp)
	if resp.Sent != 2 {
		t.Fatalf("sent %d, want 2", resp.Sent)
	}

	before := len(e.mail.messages())
	e.srv.reportTick(t.Context(), monday10.Add(-time.Hour)) // wrong hour
	e.srv.reportTick(t.Context(), monday10.Add(24*time.Hour))
	if len(e.mail.messages()) != before {
		t.Fatal("nothing may be sent outside the configured weekday and hour")
	}
	e.srv.reportTick(t.Context(), monday10)
	if got := len(e.mail.messages()) - before; got != 2 {
		t.Fatalf("weekly report must go to both recipients, sent %d", got)
	}
	last := e.mail.messages()[len(e.mail.messages())-1]
	if last.Subject != "Harbor report: Nov 3 to Nov 9" {
		t.Fatalf("the report covers the last seven days, subject %q", last.Subject)
	}
	e.srv.reportTick(t.Context(), monday10.Add(20*time.Minute))
	if got := len(e.mail.messages()) - before; got != 2 {
		t.Fatalf("a period is sent only once, sent %d", got)
	}

	// Next week it is sent again.
	e.srv.reportTick(t.Context(), monday10.Add(7*24*time.Hour))
	if got := len(e.mail.messages()) - before; got != 4 {
		t.Fatalf("next week must send again, total %d", got)
	}
}

func TestWeeklyReportRetriesAfterFailure(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.createProfile("Mia")
	var s SettingsView
	e.mustCall("GET", "/api/settings", nil, &s)
	s.Report = ReportSettings{Enabled: true, DayOfWeek: 1, Hour: 10, Recipients: []string{"mom@example.com"}}
	e.mustCall("PUT", "/api/settings", s, nil)

	e.mail.failNext(2)
	for i := range 2 {
		e.srv.reportTick(t.Context(), monday10.Add(time.Duration(i)*time.Minute))
	}
	if len(e.mail.messages()) != 0 {
		t.Fatal("sends failed, nothing may be recorded as sent")
	}
	e.srv.reportTick(t.Context(), monday10.Add(2*time.Minute))
	e.srv.reportTick(t.Context(), monday10.Add(3*time.Minute))
	if len(e.mail.messages()) != 1 {
		t.Fatalf("third attempt succeeds and then stops, got %d mails", len(e.mail.messages()))
	}

	// Manual send reports a mail failure readably.
	e.mail.failNext(1)
	if st := e.call("POST", "/api/report/send", map[string]any{}, nil); st != http.StatusBadGateway {
		t.Fatalf("mail failure: want 502, got %d", st)
	}
}
