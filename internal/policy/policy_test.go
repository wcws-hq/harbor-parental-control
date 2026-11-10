package policy

import (
	"net/url"
	"testing"
	"time"

	"harbor/internal/proto"
)

func engine() *Engine {
	return &Engine{Lists: map[string]*HashSet{
		"adult":  NewHashSet([]string{"badsite.com", "x.example.org"}),
		"social": NewHashSet([]string{"chirp.com"}),
	}}
}

func TestDecideOrder(t *testing.T) {
	now := time.Date(2026, 11, 9, 16, 0, 0, 0, time.UTC)
	p := &proto.Profile{
		Mode:          "open",
		Categories:    []string{"adult"},
		AskCategories: []string{"social"},
		Blocked:       []string{"tracker.net"},
		Allowed:       []string{"school.edu", "badsite.com"},
		Ask:           []string{"games.io"},
		Grants: []proto.Grant{
			{Host: "chirp.com", Until: now.Add(time.Hour).UnixMilli()},
			{Host: "old.com", Until: now.Add(-time.Hour).UnixMilli()},
			{Host: "forever.com", Until: 0},
		},
	}
	e := engine()
	cases := []struct {
		host string
		kind Kind
		want Action
		why  string
	}{
		{"www.chirp.com", Navigation, Allow, "granted"},      // grant beats ask-category
		{"badsite.com", Navigation, Allow, "allowed"},        // allowed beats category
		{"cdn.tracker.net", Resource, Block, "blacklist"},    // subdomain of blacklist
		{"a.b.x.example.org", Navigation, Block, "category"}, // deep subdomain of category
		{"example.org", Navigation, Allow, "default"},        // parent of listed subdomain is not listed
		{"games.io", Navigation, Ask, "ask-list"},
		{"old.com", Navigation, Allow, "default"}, // expired grant ignored in open mode
		{"forever.com", Navigation, Allow, "granted"},
		{"localhost:3000", Navigation, Allow, "default"},
		{"com", Navigation, Allow, "default"},
	}
	for _, c := range cases {
		d := e.Decide(p, c.host, c.kind, now)
		if d.Action != c.want || d.Reason != c.why {
			t.Errorf("%s: got %+v want %s/%s", c.host, d, c.want, c.why)
		}
	}
}

func TestApprovedModeGatesNavigationsAndFrames(t *testing.T) {
	now := time.Now()
	p := &proto.Profile{Mode: "approved", Allowed: []string{"khanacademy.org"}}
	e := engine()
	if d := e.Decide(p, "wikipedia.org", Navigation, now); d.Action != Ask || d.Reason != "not-approved" {
		t.Fatalf("navigation: %+v", d)
	}
	if d := e.Decide(p, "wikipedia.org", Frame, now); d.Action != Ask || d.Reason != "not-approved" {
		t.Fatalf("an embedded document is a way to reach the site and must be gated: %+v", d)
	}
	if d := e.Decide(p, "cdn.wikipedia.org", Resource, now); d.Action != Allow {
		t.Fatalf("resource must pass in approved mode: %+v", d)
	}
	for _, kind := range []Kind{Navigation, Frame} {
		if d := e.Decide(p, "khanacademy.org", kind, now); d.Action != Allow {
			t.Fatalf("allowed (kind %d): %+v", kind, d)
		}
	}
	open := &proto.Profile{Mode: "open"}
	if d := e.Decide(open, "wikipedia.org", Frame, now); d.Action != Allow {
		t.Fatalf("open mode frame: %+v", d)
	}
}

func TestHashSetRoundTrip(t *testing.T) {
	s := NewHashSet([]string{"B.com", "a.com", "a.com", ""})
	if s.Len() != 2 {
		t.Fatalf("len %d", s.Len())
	}
	r := HashSetFromBytes(s.Bytes())
	if !r.Match("www.a.com") || !r.Match("b.com") || r.Match("c.com") {
		t.Fatal("match after round trip")
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"WWW.Example.com:443": "www.example.com",
		"example.com.":        "example.com",
		"[::1]:8080":          "::1",
		"::1":                 "::1",
	} {
		if got := Normalize(in); got != want {
			t.Errorf("%q -> %q want %q", in, got, want)
		}
	}
}

func TestSchedule(t *testing.T) {
	week := make([]proto.DayRule, 7)
	for i := range week {
		week[i] = proto.DayRule{From: "15:00", To: "20:00", LimitMin: 120}
	}
	week[0] = proto.DayRule{Off: true}
	p := &proto.Profile{Schedule: week}
	mon := func(h, m int) time.Time { return time.Date(2026, 11, 9, h, m, 0, 0, time.UTC) } // Monday
	sun := time.Date(2026, 11, 8, 16, 0, 0, 0, time.UTC)

	if s := EvaluateSchedule(p, mon(14, 59), 0); s.Allowed || s.Reason != "schedule" {
		t.Fatalf("before window: %+v", s)
	}
	if s := EvaluateSchedule(p, mon(20, 0), 0); s.Allowed {
		t.Fatalf("window end is exclusive: %+v", s)
	}
	if s := EvaluateSchedule(p, sun, 0); s.Allowed || s.Reason != "schedule" {
		t.Fatalf("day off: %+v", s)
	}
	s := EvaluateSchedule(p, mon(19, 30), 100*60)
	if !s.Allowed || s.SecondsLeft != 20*60 { // limit left 20m, window left 30m
		t.Fatalf("soonest bound: %+v", s)
	}
	if s := EvaluateSchedule(p, mon(16, 0), 120*60); s.Allowed || s.Reason != "limit" {
		t.Fatalf("limit reached: %+v", s)
	}
	p.BonusDate, p.BonusMinutes = "2026-11-09", 30
	if s := EvaluateSchedule(p, mon(16, 0), 120*60); !s.Allowed || s.SecondsLeft != 30*60 {
		t.Fatalf("bonus: %+v", s)
	}
	p.BonusDate = "2026-11-08" // yesterday's bonus does not carry over
	if s := EvaluateSchedule(p, mon(16, 0), 120*60); s.Allowed {
		t.Fatalf("stale bonus: %+v", s)
	}
	if s := EvaluateSchedule(&proto.Profile{}, mon(3, 0), 99999); !s.Allowed || s.SecondsLeft != -1 {
		t.Fatalf("no schedule: %+v", s)
	}
}

func TestExtractSearch(t *testing.T) {
	cases := []struct{ in, engine, q string }{
		{"https://www.google.com/search?q=minecraft+skins&hl=en", "Google", "minecraft skins"},
		{"https://www.google.co.uk/search?q=hello", "Google", "hello"},
		{"https://www.bing.com/search?q=cats", "Bing", "cats"},
		{"https://duckduckgo.com/?q=how+to+draw", "DuckDuckGo", "how to draw"},
		{"https://www.youtube.com/results?search_query=lego", "YouTube", "lego"},
		{"https://search.yahoo.com/search?p=dogs", "Yahoo", "dogs"},
	}
	for _, c := range cases {
		u, _ := url.Parse(c.in)
		e, q, ok := ExtractSearch(u)
		if !ok || e != c.engine || q != c.q {
			t.Errorf("%s: %q %q %v", c.in, e, q, ok)
		}
	}
	for _, in := range []string{"https://www.google.com/maps?q=x", "https://example.com/search?q=x", "https://www.google.com/search"} {
		u, _ := url.Parse(in)
		if _, _, ok := ExtractSearch(u); ok {
			t.Errorf("%s should not be a search", in)
		}
	}
}

func TestSafeSearch(t *testing.T) {
	u, _ := url.Parse("https://www.google.com/search?q=cats")
	n, changed := ApplySafeSearch(u)
	if !changed || n.Query().Get("safe") != "active" || n.Query().Get("q") != "cats" {
		t.Fatalf("%v %v", n, changed)
	}
	if _, changed := ApplySafeSearch(n); changed {
		t.Fatal("idempotent")
	}
}

func TestKeywordsWordBoundary(t *testing.T) {
	got := MatchKeywords("What is the class about? gun safety", []string{"ass", "gun", "Gun Safety", ""})
	if len(got) != 2 || got[0] != "gun" || got[1] != "gun safety" {
		t.Fatalf("%v", got)
	}
}
