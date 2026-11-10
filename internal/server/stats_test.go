package server

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"harbor/internal/proto"
)

func (e *env) stats(query string) statsResponse {
	e.t.Helper()
	var s statsResponse
	e.mustCall("GET", "/api/stats"+query, nil, &s)
	return s
}

func (e *env) setTimezone(tz string) {
	e.t.Helper()
	var s SettingsView
	e.mustCall("GET", "/api/settings", nil, &s)
	s.Timezone = tz
	e.mustCall("PUT", "/api/settings", s, nil)
}

func usageOf(d dayUsage, id string) int {
	for _, p := range d.Profiles {
		if p.ProfileID == id {
			return p.ActiveSec
		}
	}
	return -1
}

func TestStatsRequiresSignIn(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.mustCall("GET", "/api/stats", nil, nil)
	e.mustCall("POST", "/api/logout", nil, nil)
	if st := e.call("GET", "/api/stats", nil, nil); st != http.StatusUnauthorized {
		t.Fatalf("stats without a session: %d", st)
	}
}

func TestStatsValidation(t *testing.T) {
	e := newEnv(t)
	e.setup()
	for _, q := range []string{"?days=0", "?days=32", "?days=x"} {
		if st := e.call("GET", "/api/stats"+q, nil, nil); st != http.StatusBadRequest {
			t.Errorf("%s: want 400, got %d", q, st)
		}
	}
	if st := e.call("GET", "/api/stats?profile=nope", nil, nil); st != http.StatusNotFound {
		t.Errorf("unknown profile: want 404, got %d", st)
	}
	s := e.stats("")
	if len(s.Days) != 7 || len(s.PerMinute) != 60 || s.TZ != "UTC" || s.Generated != monday10.UnixMilli() {
		t.Fatalf("empty household: days=%d minutes=%d tz=%q generated=%d", len(s.Days), len(s.PerMinute), s.TZ, s.Generated)
	}
	if s.Today.TopSites == nil || s.Today.TopApps == nil || s.Days[0].Profiles == nil {
		t.Fatal("lists must be empty arrays, not null")
	}
}

func TestStatsDayBoundariesInSettingsTimezone(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.setTimezone("America/New_York") // UTC-5 on 9 Nov 2026; monday10 is 05:00 local
	mia := e.createProfile("Mia")
	sam := e.createProfile("Sam")
	dev, _ := e.pair("PC")

	midnight := time.Date(2026, 11, 9, 5, 0, 0, 0, time.UTC).UnixMilli() // 00:00 local Monday
	usage := func(id, who string, ts int64, sec int) {
		e.insertEvent(dev, id, who, "u", proto.KindUsage, ts, proto.UsageData{Seconds: sec})
	}
	usage("a", mia.ID, midnight-1, 30)                                                                  // 23:59:59.999 Sunday
	usage("b", mia.ID, midnight, 60)                                                                    // 00:00 Monday
	usage("c", mia.ID, midnight+3600_000, 40)                                                           // Monday
	usage("d", sam.ID, midnight-86400_000, 25)                                                          // 00:00 Sunday
	usage("e", mia.ID, midnight-7*86400_000-1, 999)                                                     // before the 7 day window
	e.insertEvent(dev, "x", "", "guest", proto.KindUsage, midnight+1000, proto.UsageData{Seconds: 500}) // unmonitored

	s := e.stats("")
	if s.TZ != "America/New_York" {
		t.Fatalf("tz %q", s.TZ)
	}
	if got := s.Days[0].Date + ".." + s.Days[6].Date; got != "2026-11-03..2026-11-09" {
		t.Fatalf("days %s", got)
	}
	today, sunday := s.Days[6], s.Days[5]
	if usageOf(today, mia.ID) != 100 || usageOf(today, sam.ID) != 0 {
		t.Errorf("today: %+v", today)
	}
	if usageOf(sunday, mia.ID) != 30 || usageOf(sunday, sam.ID) != 25 {
		t.Errorf("sunday: %+v", sunday)
	}
	for i, d := range s.Days[:5] {
		if usageOf(d, mia.ID) != 0 || usageOf(d, sam.ID) != 0 {
			t.Errorf("day %d should be empty: %+v", i, d)
		}
	}
	if len(today.Profiles) != 2 || today.Profiles[0].ProfileID != mia.ID {
		t.Errorf("every child appears on every day, in profile order: %+v", today.Profiles)
	}

	one := e.stats("?profile=" + sam.ID + "&days=2")
	if len(one.Days) != 2 || len(one.Days[1].Profiles) != 1 || usageOf(one.Days[0], sam.ID) != 25 {
		t.Fatalf("single child, two days: %+v", one.Days)
	}
}

func TestStatsDayBoundariesAcrossDaylightSaving(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.setTimezone("America/New_York")
	mia := e.createProfile("Mia")
	dev, _ := e.pair("PC")
	// 1 Nov 2026 is 25 hours long in New York (clocks go back at 02:00).
	e.clock.Set(time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC))
	start := func(day int) int64 { return time.Date(2026, 11, day, 0, 0, 0, 0, time.FixedZone("", 0)).UnixMilli() }
	nov1 := start(1) + 4*3600_000 // 00:00 EDT (UTC-4)
	nov2 := start(2) + 5*3600_000 // 00:00 EST (UTC-5)
	e.insertEvent(dev, "a", mia.ID, "u", proto.KindUsage, nov2-1, proto.UsageData{Seconds: 10})
	e.insertEvent(dev, "b", mia.ID, "u", proto.KindUsage, nov2, proto.UsageData{Seconds: 20})
	e.insertEvent(dev, "c", mia.ID, "u", proto.KindUsage, nov1, proto.UsageData{Seconds: 5})
	s := e.stats("?days=3")
	if s.Days[0].Date != "2026-10-31" || usageOf(s.Days[0], mia.ID) != 0 {
		t.Fatalf("oct 31: %+v", s.Days[0])
	}
	if usageOf(s.Days[1], mia.ID) != 15 || usageOf(s.Days[2], mia.ID) != 20 {
		t.Fatalf("nov 1 and 2: %+v %+v", s.Days[1], s.Days[2])
	}
}

func TestStatsPerMinuteBuckets(t *testing.T) {
	e := newEnv(t)
	e.setup()
	mia := e.createProfile("Mia")
	sam := e.createProfile("Sam")
	dev, _ := e.pair("PC")
	now := monday10.UnixMilli() // 10:00:00.000, the first millisecond of the current minute
	add := func(id, who, kind string, ts int64) {
		e.insertEvent(dev, id, who, "u", kind, ts, map[string]any{"host": "a.test", "seconds": 5})
	}
	add("w1", mia.ID, proto.KindWeb, now)
	add("w2", mia.ID, proto.KindWeb, now-1)            // 09:59:59.999, previous minute
	add("w3", sam.ID, proto.KindSearch, now-59*60_000) // first bucket (09:01)
	add("w4", mia.ID, proto.KindBlock, now-59*60_000+59_999)
	add("old", mia.ID, proto.KindWeb, now-60*60_000) // 09:00, out of the window
	add("fut", mia.ID, proto.KindWeb, now+60_000)    // next minute, out of the window
	add("use", mia.ID, proto.KindUsage, now)         // usage ticks are not activity
	add("anon", "", proto.KindWeb, now)              // unmonitored account
	e.clock.Set(monday10.Add(30 * time.Second))

	s := e.stats("")
	if len(s.PerMinute) != 60 {
		t.Fatalf("want 60 points, got %d", len(s.PerMinute))
	}
	if s.PerMinute[0].T != now-59*60_000 || s.PerMinute[59].T != now {
		t.Fatalf("window %d..%d", s.PerMinute[0].T, s.PerMinute[59].T)
	}
	counts := make([]int, 60)
	for i, p := range s.PerMinute {
		counts[i] = p.Count
		if i > 0 && p.T-s.PerMinute[i-1].T != 60_000 {
			t.Fatalf("buckets are not consecutive minutes at %d", i)
		}
	}
	want := make([]int, 60)
	want[0], want[58], want[59] = 2, 1, 1
	if !slices.Equal(counts, want) {
		t.Fatalf("counts %v, want %v", counts, want)
	}

	one := e.stats("?profile=" + mia.ID)
	if one.PerMinute[0].Count != 1 || one.PerMinute[58].Count != 1 || one.PerMinute[59].Count != 1 {
		t.Fatalf("one child: %v", one.PerMinute)
	}
	if sam := e.stats("?profile=" + sam.ID); sam.PerMinute[0].Count != 1 || sam.PerMinute[59].Count != 0 {
		t.Fatalf("other child: %v", sam.PerMinute)
	}
}

func TestStatsTodayAggregation(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.setTimezone("America/New_York")
	mia := e.createProfile("Mia")
	sam := e.createProfile("Sam")
	dev, _ := e.pair("PC")
	// 14:30 UTC is 09:30 local; the local day started at 05:00 UTC.
	now := time.Date(2026, 11, 9, 14, 30, 0, 0, time.UTC)
	e.clock.Set(now)
	todayStart := time.Date(2026, 11, 9, 5, 0, 0, 0, time.UTC).UnixMilli()
	yStart := todayStart - 86400_000
	hour := int64(3600_000)

	n := 0
	ev := func(who, kind string, ts int64, data any) {
		n++
		e.insertEvent(dev, "e"+itoa64(int64(n)), who, "u", kind, ts, data)
	}
	web := func(who, host string, ts int64) {
		ev(who, proto.KindWeb, ts, proto.WebData{Host: host, URL: "https://" + host + "/"})
	}

	// Sites: YouTube.com 3 visits (different case), wikipedia 2, blocked-only host 1 web hit + 1 block, port stripped.
	web(mia.ID, "YouTube.com", todayStart+hour)
	web(mia.ID, "youtube.com", todayStart+2*hour)
	web(sam.ID, "youtube.com:443", todayStart+3*hour)
	web(mia.ID, "wikipedia.org", todayStart+hour)
	web(sam.ID, "wikipedia.org", todayStart+hour)
	web(mia.ID, "bad.example", todayStart+hour)
	ev(mia.ID, proto.KindBlock, todayStart+hour, proto.BlockData{Host: "bad.example", Reason: "category"})
	web(mia.ID, "yesterday.example", yStart+hour) // not today
	web("", "guest.example", todayStart+hour)     // unmonitored

	// Apps.
	ev(mia.ID, proto.KindApp, todayStart+hour, proto.AppData{App: "Minecraft", Seconds: 600})
	ev(sam.ID, proto.KindApp, todayStart+hour, proto.AppData{App: "minecraft", Seconds: 300})
	ev(mia.ID, proto.KindApp, todayStart+hour, proto.AppData{App: "Chrome", Seconds: 120})
	ev(mia.ID, proto.KindApp, yStart+hour, proto.AppData{App: "Chrome", Seconds: 9999})

	// Counters today.
	ev(mia.ID, proto.KindSearch, todayStart+hour, proto.SearchData{Query: "cats"})
	ev(sam.ID, proto.KindSearch, todayStart+hour, proto.SearchData{Query: "dogs"})
	ev(sam.ID, proto.KindSearch, todayStart+hour, proto.SearchData{Query: "frogs"})
	ev(mia.ID, proto.KindAlert, todayStart+hour, proto.AlertData{Reason: "keyword", Term: "x", Source: "search", Detail: "x"})
	ev(mia.ID, proto.KindTamper, todayStart+hour, proto.TamperData{Detail: "proxy"})
	ev(mia.ID, proto.KindUsage, todayStart+hour, proto.UsageData{Seconds: 10})
	// Yesterday: counted up to the same time of day (09:30 local), not the whole day.
	ev(mia.ID, proto.KindSearch, yStart+hour, proto.SearchData{Query: "old"})
	ev(mia.ID, proto.KindBlock, yStart+9*hour, proto.BlockData{Host: "a.example", Reason: "category"})  // 09:00 local, counted
	ev(mia.ID, proto.KindBlock, yStart+10*hour, proto.BlockData{Host: "a.example", Reason: "category"}) // 10:00 local, after "now"
	ev(sam.ID, proto.KindAlert, yStart+hour, proto.AlertData{Reason: "keyword", Term: "x"})
	// Events from the day before yesterday are not compared.
	ev(mia.ID, proto.KindSearch, yStart-hour, proto.SearchData{Query: "older"})

	// Requests, from the requests table.
	mk := func(id, who string, created int64) {
		_, _, _, err := e.srv.store.CreateRequest(t.Context(), &RequestRow{ID: id, ProfileID: who, DeviceID: dev, Kind: "site", Host: id + ".test", CreatedAt: created}, id, 0)
		if err != nil {
			t.Fatal(err)
		}
	}
	mk("r1", mia.ID, todayStart+hour)
	mk("r2", sam.ID, todayStart+2*hour)
	mk("r3", mia.ID, yStart+hour)
	mk("r4", mia.ID, yStart+10*hour)

	s := e.stats("")
	wantSites := []topSite{{"youtube.com", 3}, {"wikipedia.org", 2}}
	if !slices.Equal(s.Today.TopSites, wantSites) {
		t.Errorf("top sites %+v, want %+v", s.Today.TopSites, wantSites)
	}
	wantApps := []topApp{{"Minecraft", 900}, {"Chrome", 120}}
	if len(s.Today.TopApps) != 2 || s.Today.TopApps[0].Seconds != 900 || s.Today.TopApps[1] != wantApps[1] ||
		!strings.EqualFold(s.Today.TopApps[0].App, "minecraft") {
		t.Errorf("top apps %+v, want %+v", s.Today.TopApps, wantApps)
	}
	if got, want := s.Today.dayCounters, (dayCounters{Blocks: 1, Searches: 3, Alerts: 1, Requests: 2}); got != want {
		t.Errorf("today %+v, want %+v", got, want)
	}
	if got, want := s.Yesterday, (dayCounters{Blocks: 1, Searches: 1, Alerts: 1, Requests: 1}); got != want {
		t.Errorf("yesterday %+v, want %+v", got, want)
	}

	one := e.stats("?profile=" + sam.ID)
	if got, want := one.Today.dayCounters, (dayCounters{Searches: 2, Requests: 1}); got != want {
		t.Errorf("sam today %+v, want %+v", got, want)
	}
	if len(one.Today.TopSites) != 2 || one.Today.TopApps[0].Seconds != 300 {
		t.Errorf("sam lists %+v %+v", one.Today.TopSites, one.Today.TopApps)
	}
}

func TestStatsTopListsAreLimited(t *testing.T) {
	e := newEnv(t)
	e.setup()
	mia := e.createProfile("Mia")
	dev, _ := e.pair("PC")
	ts := monday10.UnixMilli() - 3600_000
	for i := range 8 {
		host := string(rune('a'+i)) + ".test"
		for j := range i + 1 {
			e.insertEvent(dev, host+itoa64(int64(j)), mia.ID, "u", proto.KindWeb, ts, proto.WebData{Host: host})
		}
		e.insertEvent(dev, "app"+host, mia.ID, "u", proto.KindApp, ts, proto.AppData{App: host, Seconds: 10 * (i + 1)})
	}
	s := e.stats("")
	if len(s.Today.TopSites) != 5 || s.Today.TopSites[0].Host != "h.test" || s.Today.TopSites[0].Visits != 8 || s.Today.TopSites[4].Host != "d.test" {
		t.Errorf("sites %+v", s.Today.TopSites)
	}
	if len(s.Today.TopApps) != 5 || s.Today.TopApps[0].App != "h.test" || s.Today.TopApps[0].Seconds != 80 {
		t.Errorf("apps %+v", s.Today.TopApps)
	}
}
