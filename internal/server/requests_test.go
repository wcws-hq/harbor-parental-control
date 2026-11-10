package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"harbor/internal/proto"
)

// askSetup creates a parent, a child with an account on a paired and connected device.
type askSetup struct {
	e     *env
	kid   *ProfileView
	devID string
	tok   string
	agent *agentWS
}

func newAskSetup(t *testing.T, mods ...func(*envOpts)) *askSetup {
	t.Helper()
	e := newEnv(t, mods...)
	e.setup()
	kid := e.createProfile("Mia")
	devID, tok := e.pair("MIA-PC")
	e.mapAccount(devID, "mia", kid.ID)
	a := e.dialAgent(tok)
	a.expect(proto.MsgWelcome, nil)
	return &askSetup{e: e, kid: kid, devID: devID, tok: tok, agent: a}
}

func (s *askSetup) ask(id, host, note string) {
	s.agent.send(proto.MsgAsk, proto.Ask{ID: id, User: "Mia", Host: host, URL: "https://" + host + "/play", Title: "Play", Note: note})
}

func (s *askSetup) pending() []*RequestRow {
	s.e.t.Helper()
	var rows []*RequestRow
	s.e.mustCall("GET", "/api/requests?status=pending", nil, &rows)
	return rows
}

func (s *askSetup) waitPending(n int) []*RequestRow {
	s.e.t.Helper()
	var rows []*RequestRow
	eventually(s.e.t, "pending requests", func() bool {
		rows = s.pending()
		return len(rows) == n
	})
	return rows
}

func TestAskAllowFlow(t *testing.T) {
	s := newAskSetup(t)
	e := s.e
	e.subscribePush("https://push.example/phone")
	sse := e.openSSE()

	s.ask("ask-1", "WWW.Minecraft.net", "pretty please")

	var req RequestRow
	if err := json.Unmarshal(sse.next(t, "request"), &req); err != nil {
		t.Fatal(err)
	}
	if req.Status != "pending" || req.Host != "www.minecraft.net" || req.ProfileID != s.kid.ID || req.ProfileName != "Mia" ||
		req.DeviceID != s.devID || req.DeviceName != "MIA-PC" || req.Note != "pretty please" || req.CreatedAt != monday10.UnixMilli() {
		t.Fatalf("unexpected request row %+v", req)
	}
	p := e.push.next(t)
	if p.payload.Kind != "request" || p.payload.ID != req.ID || p.payload.URL != "/requests/"+req.ID || p.payload.Tag == "" || p.payload.Title == "" {
		t.Fatalf("unexpected push payload %+v", p.payload)
	}
	if got := s.waitPending(1); got[0].ID != req.ID {
		t.Fatalf("pending list has %+v", got)
	}
	if ov := e.overview(); len(ov.Pending) != 1 || ov.Pending[0].ID != req.ID {
		t.Fatalf("overview pending %+v", ov.Pending)
	}

	// Validation: allow needs a valid duration.
	if st := e.call("POST", "/api/requests/"+req.ID+"/decide", map[string]string{"decision": "allow"}, nil); st != http.StatusBadRequest {
		t.Fatalf("allow without duration: want 400, got %d", st)
	}
	if st := e.call("POST", "/api/requests/"+req.ID+"/decide", map[string]string{"decision": "maybe"}, nil); st != http.StatusBadRequest {
		t.Fatalf("bad decision: want 400, got %d", st)
	}
	if st := e.call("POST", "/api/requests/nope/decide", map[string]string{"decision": "deny"}, nil); st != http.StatusNotFound {
		t.Fatalf("unknown request: want 404, got %d", st)
	}

	revBefore, _ := e.srv.store.Rev(t.Context())
	var decided RequestRow
	e.mustCall("POST", "/api/requests/"+req.ID+"/decide", map[string]string{"decision": "allow", "duration": "1h"}, &decided)
	if decided.Status != "allowed" || decided.Duration != "1h" || decided.DecidedBy != "Alex" || decided.DecidedAt != monday10.UnixMilli() {
		t.Fatalf("unexpected decided row %+v", decided)
	}
	until := monday10.Add(time.Hour).UnixMilli()

	// The agent first learns the new revision (so the grant is enforceable),
	// then gets the decision on the ask it sent.
	var notice proto.PolicyNotice
	s.agent.expect(proto.MsgPolicy, &notice)
	if notice.Rev <= revBefore {
		t.Fatalf("rev must be bumped, %d -> %d", revBefore, notice.Rev)
	}
	var dec proto.Decision
	s.agent.expect(proto.MsgDecision, &dec)
	if dec.ID != "ask-1" || dec.Decision != "allow" || dec.Host != "www.minecraft.net" || dec.Until != until {
		t.Fatalf("unexpected decision %+v", dec)
	}

	// The grant is in the compiled policy.
	pol := e.policyFor(s.tok)
	grants := pol.Profiles[s.kid.ID].Grants
	if len(grants) != 1 || grants[0].Host != "www.minecraft.net" || grants[0].Until != until {
		t.Fatalf("grant missing from policy: %+v", grants)
	}
	var prof ProfileView
	e.mustCall("GET", "/api/profiles/"+s.kid.ID, nil, &prof)
	if len(prof.Grants) != 1 {
		t.Fatalf("profile must list the grant: %+v", prof.Grants)
	}

	// The SSE stream announces the updated row, and both request events exist.
	var upd RequestRow
	for {
		if err := json.Unmarshal(sse.next(t, "request"), &upd); err != nil {
			t.Fatal(err)
		}
		if upd.Status == "allowed" {
			break
		}
	}
	var feed struct{ Events []proto.StoredEvent }
	e.mustCall("GET", "/api/events?kinds=request", nil, &feed)
	if len(feed.Events) != 2 {
		t.Fatalf("want a pending and an allowed request event, got %d", len(feed.Events))
	}
	var rd proto.RequestData
	json.Unmarshal(feed.Events[0].Data, &rd)
	if rd.RequestID != req.ID || rd.Status != "allowed" || rd.Duration != "1h" || rd.DecidedBy != "Alex" {
		t.Fatalf("unexpected request event data %+v", rd)
	}

	// A second decision is refused.
	if st := e.call("POST", "/api/requests/"+req.ID+"/decide", map[string]string{"decision": "deny"}, nil); st != http.StatusConflict {
		t.Fatalf("second decide: want 409, got %d", st)
	}
	if got := s.pending(); len(got) != 0 {
		t.Fatalf("nothing may stay pending: %+v", got)
	}
}

func TestAskDenyFlow(t *testing.T) {
	s := newAskSetup(t)
	e := s.e
	s.ask("ask-9", "games.example", "")
	req := s.waitPending(1)[0]
	revBefore, _ := e.srv.store.Rev(t.Context())

	var decided RequestRow
	e.mustCall("POST", "/api/requests/"+req.ID+"/decide", map[string]string{"decision": "deny"}, &decided)
	if decided.Status != "denied" || decided.Duration != "" {
		t.Fatalf("unexpected row %+v", decided)
	}
	var dec proto.Decision
	s.agent.expect(proto.MsgDecision, &dec)
	if dec.ID != "ask-9" || dec.Decision != "deny" || dec.Until != 0 {
		t.Fatalf("unexpected decision %+v", dec)
	}
	if pol := e.policyFor(s.tok); len(pol.Profiles[s.kid.ID].Grants) != 0 || pol.Rev != revBefore {
		t.Fatalf("a deny must not change the policy: rev %d->%d grants %+v", revBefore, pol.Rev, pol.Profiles[s.kid.ID].Grants)
	}
	var all []RequestRow
	e.mustCall("GET", "/api/requests?status=all", nil, &all)
	if len(all) != 1 || all[0].Status != "denied" {
		t.Fatalf("history: %+v", all)
	}
}

func TestAskDedupeAnswersEveryAsk(t *testing.T) {
	s := newAskSetup(t)
	e := s.e
	s.ask("a-1", "site.example", "")
	first := s.waitPending(1)[0]
	e.clock.Advance(9 * time.Minute)
	s.ask("a-2", "site.example", "second press")
	// Same child and host inside 10 minutes: still one request.
	time.Sleep(100 * time.Millisecond)
	if rows := s.pending(); len(rows) != 1 || rows[0].ID != first.ID {
		t.Fatalf("expected the same single request, got %+v", rows)
	}
	e.mustCall("POST", "/api/requests/"+first.ID+"/decide", map[string]string{"decision": "allow", "duration": "15m"}, nil)
	got := map[string]bool{}
	for range 2 {
		var d proto.Decision
		s.agent.expect(proto.MsgDecision, &d)
		got[d.ID] = true
	}
	if !got["a-1"] || !got["a-2"] {
		t.Fatalf("both asks must be answered, got %v", got)
	}

	// After the first request is decided a new ask makes a new request.
	s.ask("a-3", "site.example", "")
	if second := s.waitPending(1)[0]; second.ID == first.ID {
		t.Fatal("a decided request must not be reused")
	}
}

func TestAskOutsideDedupeWindowCreatesNewRequest(t *testing.T) {
	s := newAskSetup(t)
	s.ask("a-1", "site.example", "")
	s.waitPending(1)
	s.e.clock.Advance(11 * time.Minute)
	s.ask("a-2", "site.example", "")
	s.waitPending(2)
}

func TestAskFromUnmappedAccountIsIgnored(t *testing.T) {
	s := newAskSetup(t)
	s.agent.send(proto.MsgAsk, proto.Ask{ID: "x", User: "stranger", Host: "site.example"})
	s.agent.send(proto.MsgAsk, proto.Ask{ID: "y", User: "mia", Host: "not a host!"})
	s.agent.send(proto.MsgAsk, proto.Ask{ID: "", User: "mia", Host: "site.example"})
	time.Sleep(150 * time.Millisecond)
	if rows := s.pending(); len(rows) != 0 {
		t.Fatalf("no request expected, got %+v", rows)
	}
}

func TestGrantDurationsAndReplacement(t *testing.T) {
	s := newAskSetup(t)
	e := s.e
	decide := func(id, host, duration string) {
		s.ask(id, host, "")
		var req *RequestRow
		eventually(t, "pending ask "+id, func() bool {
			for _, r := range s.pending() {
				if r.Host == host {
					req = r
					return true
				}
			}
			return false
		})
		e.mustCall("POST", "/api/requests/"+req.ID+"/decide", map[string]string{"decision": "allow", "duration": duration}, nil)
	}
	grantsOf := func() map[string]int64 {
		out := map[string]int64{}
		for _, g := range e.policyFor(s.tok).Profiles[s.kid.ID].Grants {
			out[g.Host] = g.Until
		}
		return out
	}

	decide("1", "a.example", "15m")
	decide("2", "b.example", "today")
	decide("3", "c.example", "always")
	g := grantsOf()
	if g["a.example"] != monday10.Add(15*time.Minute).UnixMilli() {
		t.Errorf("15m grant until %d", g["a.example"])
	}
	if want := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC).UnixMilli(); g["b.example"] != want {
		t.Errorf("today grant until %d, want local midnight %d", g["b.example"], want)
	}
	if v, ok := g["c.example"]; !ok || v != 0 {
		t.Errorf("always grant must be permanent, got %v %v", v, ok)
	}

	// A second grant for the same host replaces the first one.
	decide("4", "a.example", "always")
	g = grantsOf()
	if len(g) != 3 || g["a.example"] != 0 {
		t.Fatalf("grant must be replaced, not duplicated: %+v", g)
	}

	// "today" follows the household time zone.
	var settings SettingsView
	e.mustCall("GET", "/api/settings", nil, &settings)
	settings.Timezone = "America/Toronto"
	e.mustCall("PUT", "/api/settings", settings, nil)
	decide("5", "d.example", "today")
	loc, _ := time.LoadLocation("America/Toronto")
	l := monday10.In(loc)
	if want := time.Date(l.Year(), l.Month(), l.Day()+1, 0, 0, 0, 0, loc).UnixMilli(); grantsOf()["d.example"] != want {
		t.Fatalf("today in Toronto: got %d want %d", grantsOf()["d.example"], want)
	}

	// Manual grants and revocation through the profile endpoints.
	e.mustCall("POST", "/api/profiles/"+s.kid.ID+"/grants", map[string]string{"host": "https://Manual.example/x", "duration": "1h"}, nil)
	if _, ok := grantsOf()["manual.example"]; !ok {
		t.Fatal("manual grant missing")
	}
	e.mustCall("DELETE", "/api/profiles/"+s.kid.ID+"/grants/manual.example", nil, nil)
	if _, ok := grantsOf()["manual.example"]; ok {
		t.Fatal("grant must be revoked")
	}
}

func TestExpiredGrantsAreNotInPolicy(t *testing.T) {
	s := newAskSetup(t)
	s.e.mustCall("POST", "/api/profiles/"+s.kid.ID+"/grants", map[string]string{"host": "a.example", "duration": "15m"}, nil)
	if len(s.e.policyFor(s.tok).Profiles[s.kid.ID].Grants) != 1 {
		t.Fatal("grant expected")
	}
	s.e.clock.Advance(16 * time.Minute)
	if g := s.e.policyFor(s.tok).Profiles[s.kid.ID].Grants; len(g) != 0 {
		t.Fatalf("expired grant must not be compiled: %+v", g)
	}
}

func TestRequestsExpireAfterThirtyMinutes(t *testing.T) {
	s := newAskSetup(t)
	e := s.e
	s.ask("a-1", "slow.example", "")
	req := s.waitPending(1)[0]
	sse := e.openSSE()
	e.clock.Advance(31 * time.Minute)
	e.srv.maintain(t.Context())
	var upd RequestRow
	if err := json.Unmarshal(sse.next(t, "request"), &upd); err != nil || upd.ID != req.ID || upd.Status != "expired" {
		t.Fatalf("expected an expired update, got %+v (%v)", upd, err)
	}
	if rows := s.pending(); len(rows) != 0 {
		t.Fatalf("expired request must leave the pending list: %+v", rows)
	}
	if st := e.call("POST", "/api/requests/"+req.ID+"/decide", map[string]string{"decision": "allow", "duration": "1h"}, nil); st != http.StatusConflict {
		t.Fatalf("deciding an expired request: want 409, got %d", st)
	}
}

func TestStaleRequestCannotBeDecidedBeforeSweep(t *testing.T) {
	s := newAskSetup(t)
	s.ask("a-1", "slow.example", "")
	req := s.waitPending(1)[0]
	s.e.clock.Advance(31 * time.Minute) // sweep has not run yet
	if st := s.e.call("POST", "/api/requests/"+req.ID+"/decide", map[string]string{"decision": "allow", "duration": "1h"}, nil); st != http.StatusConflict {
		t.Fatalf("want 409, got %d", st)
	}
	if g := s.e.policyFor(s.tok).Profiles[s.kid.ID].Grants; len(g) != 0 {
		t.Fatalf("no grant may be created: %+v", g)
	}
}

func TestPushGoneSubscriptionsAreDeleted(t *testing.T) {
	s := newAskSetup(t)
	e := s.e
	e.subscribePush("https://push.example/alive")
	e.subscribePush("https://push.example/dead")
	e.push.markGone("https://push.example/dead")
	s.ask("a-1", "x.example", "")
	if p := e.push.next(t); p.endpoint != "https://push.example/alive" {
		t.Fatalf("push went to %s", p.endpoint)
	}
	eventually(t, "dead subscription removed", func() bool {
		var n int
		e.srv.store.db.QueryRow(`SELECT COUNT(*) FROM push_subscriptions`).Scan(&n)
		return n == 1
	})
	var st SettingsView
	e.mustCall("GET", "/api/settings", nil, &st)
	if st.Push.Subscriptions != 1 || !st.Push.Configured {
		t.Fatalf("settings push = %+v", st.Push)
	}
}

func TestAskEmailsFirstParentOnlyWithoutSubscriptions(t *testing.T) {
	s := newAskSetup(t, func(o *envOpts) { o.mailConfigured = true })
	e := s.e
	s.ask("a-1", "mail.example", "let me in")
	eventually(t, "email", func() bool { return len(e.mail.messages()) == 1 })
	m := e.mail.messages()[0]
	if len(m.To) != 1 || m.To[0] != "alex@example.com" || m.Subject == "" || m.Text == "" {
		t.Fatalf("unexpected email %+v", m)
	}

	// With a subscription present, no email goes out.
	e.subscribePush("https://push.example/phone")
	s.ask("a-2", "other.example", "")
	e.push.next(t)
	time.Sleep(100 * time.Millisecond)
	if n := len(e.mail.messages()); n != 1 {
		t.Fatalf("no extra email expected when a phone is subscribed, have %d", n)
	}
}

func TestAskDoesNotEmailWhenMailNotConfigured(t *testing.T) {
	s := newAskSetup(t)
	s.ask("a-1", "mail.example", "")
	s.waitPending(1)
	time.Sleep(100 * time.Millisecond)
	if n := len(s.e.mail.messages()); n != 0 {
		t.Fatalf("log-only mail must not be used for requests, have %d", n)
	}
}

func (s *askSetup) askTime(id string, minutes int, note string) {
	s.agent.send(proto.MsgAsk, proto.Ask{ID: id, User: "Mia", Kind: "time", Minutes: minutes, Note: note})
}

func TestTimeAskCreatesPendingRowAndPush(t *testing.T) {
	s := newAskSetup(t)
	e := s.e
	e.subscribePush("https://push.example/phone")
	var prof ProfileView
	e.mustCall("GET", "/api/profiles/"+s.kid.ID, nil, &prof)
	prof.Schedule[1] = proto.DayRule{LimitMin: 60}
	e.mustCall("PUT", "/api/profiles/"+s.kid.ID, prof, nil)

	s.askTime("t-1", 30, "homework")
	req := s.waitPending(1)[0]
	if req.Kind != "time" || req.Minutes != 30 || req.Host != "" || req.Note != "homework" || req.Status != "pending" {
		t.Fatalf("unexpected row %+v", req)
	}
	pl := e.push.next(t).payload
	if pl.Kind != "request" || pl.Req != "time" || pl.Minutes != 30 || pl.ID != req.ID || pl.URL != "/requests/"+req.ID ||
		pl.Tag != "request-"+req.ID || pl.Title != "Mia asks for 30 more minutes" ||
		pl.Body != "homework. 60 min left today." {
		t.Fatalf("unexpected push %+v", pl)
	}
	var feed struct{ Events []proto.StoredEvent }
	e.mustCall("GET", "/api/events?kinds=request", nil, &feed)
	var rd proto.RequestData
	if len(feed.Events) != 1 || json.Unmarshal(feed.Events[0].Data, &rd) != nil || rd.Kind != "time" || rd.Minutes != 30 || rd.Host != "" {
		t.Fatalf("unexpected request events %+v", feed.Events)
	}
}

func TestTimeAskInvalidMinutesIgnored(t *testing.T) {
	s := newAskSetup(t)
	s.askTime("a", 4, "")
	s.askTime("b", 181, "")
	s.askTime("c", 0, "")
	s.agent.send(proto.MsgAsk, proto.Ask{ID: "d", User: "mia", Kind: "bogus", Host: "x.example"})
	time.Sleep(150 * time.Millisecond)
	if rows := s.pending(); len(rows) != 0 {
		t.Fatalf("no request expected, got %+v", rows)
	}
}

func TestTimeAskDedupeRaisesMinutes(t *testing.T) {
	s := newAskSetup(t)
	e := s.e
	s.askTime("t-1", 15, "")
	first := s.waitPending(1)[0]
	s.askTime("t-2", 45, "")
	eventually(t, "minutes raised", func() bool {
		rows := s.pending()
		return len(rows) == 1 && rows[0].Minutes == 45
	})
	s.askTime("t-3", 10, "")
	time.Sleep(100 * time.Millisecond)
	if rows := s.pending(); len(rows) != 1 || rows[0].ID != first.ID || rows[0].Minutes != 45 {
		t.Fatalf("a smaller ask must not lower the minutes: %+v", rows)
	}
	// A site request for the same child is a separate request.
	s.ask("a-1", "site.example", "")
	s.waitPending(2)

	e.mustCall("POST", "/api/requests/"+first.ID+"/decide", map[string]any{"decision": "allow", "minutes": 20}, nil)
	got := map[string]bool{}
	for range 3 {
		var d proto.Decision
		s.agent.expect(proto.MsgDecision, &d)
		if d.Kind != "time" || d.Minutes != 20 {
			t.Fatalf("unexpected decision %+v", d)
		}
		got[d.ID] = true
	}
	if !got["t-1"] || !got["t-2"] || !got["t-3"] {
		t.Fatalf("every ask must be answered: %v", got)
	}
}

func TestTimeDecideAllowAddsBonus(t *testing.T) {
	s := newAskSetup(t)
	e := s.e
	var prof ProfileView
	e.mustCall("GET", "/api/profiles/"+s.kid.ID, nil, &prof)
	prof.Schedule[1] = proto.DayRule{LimitMin: 60}
	e.mustCall("PUT", "/api/profiles/"+s.kid.ID, prof, nil)
	e.mustCall("POST", "/api/profiles/"+s.kid.ID+"/bonus", map[string]int{"minutes": 10}, nil)
	s.agent.expect(proto.MsgPolicy, nil)
	s.agent.expect(proto.MsgPolicy, nil)

	s.askTime("t-1", 30, "")
	req := s.waitPending(1)[0]

	for _, minutes := range []int{0, 4, 241} {
		if st := e.call("POST", "/api/requests/"+req.ID+"/decide", map[string]any{"decision": "allow", "minutes": minutes}, nil); st != http.StatusBadRequest {
			t.Fatalf("minutes %d: want 400, got %d", minutes, st)
		}
	}
	revBefore, _ := e.srv.store.Rev(t.Context())
	var decided RequestRow
	e.mustCall("POST", "/api/requests/"+req.ID+"/decide", map[string]any{"decision": "allow", "minutes": 45}, &decided)
	if decided.Status != "allowed" || decided.Kind != "time" || decided.Minutes != 45 || decided.Duration != "" || decided.DecidedBy != "Alex" {
		t.Fatalf("unexpected row %+v", decided)
	}
	var notice proto.PolicyNotice
	s.agent.expect(proto.MsgPolicy, &notice)
	if notice.Rev <= revBefore {
		t.Fatalf("rev must be bumped, %d -> %d", revBefore, notice.Rev)
	}
	var dec proto.Decision
	s.agent.expect(proto.MsgDecision, &dec)
	if dec.ID != "t-1" || dec.Decision != "allow" || dec.Kind != "time" || dec.Minutes != 45 || dec.Until != 0 || dec.Host != "" {
		t.Fatalf("unexpected decision %+v", dec)
	}
	pp := e.policyFor(s.tok).Profiles[s.kid.ID]
	if pp.BonusDate != "2026-11-09" || pp.BonusMinutes != 55 || len(pp.Grants) != 0 {
		t.Fatalf("bonus must be added to today's: %+v", pp)
	}
	var feed struct{ Events []proto.StoredEvent }
	e.mustCall("GET", "/api/events?kinds=request", nil, &feed)
	var rd proto.RequestData
	if len(feed.Events) != 2 || json.Unmarshal(feed.Events[0].Data, &rd) != nil || rd.Status != "allowed" || rd.Minutes != 45 || rd.Kind != "time" {
		t.Fatalf("unexpected request events %+v", feed.Events)
	}
}

func TestTimeDecideDeny(t *testing.T) {
	s := newAskSetup(t)
	e := s.e
	s.askTime("t-1", 30, "")
	req := s.waitPending(1)[0]
	revBefore, _ := e.srv.store.Rev(t.Context())
	var decided RequestRow
	e.mustCall("POST", "/api/requests/"+req.ID+"/decide", map[string]string{"decision": "deny"}, &decided)
	if decided.Status != "denied" || decided.Kind != "time" {
		t.Fatalf("unexpected row %+v", decided)
	}
	var dec proto.Decision
	s.agent.expect(proto.MsgDecision, &dec)
	if dec.ID != "t-1" || dec.Decision != "deny" || dec.Kind != "time" || dec.Minutes != 0 {
		t.Fatalf("unexpected decision %+v", dec)
	}
	pol := e.policyFor(s.tok)
	if pol.Rev != revBefore || pol.Profiles[s.kid.ID].BonusMinutes != 0 {
		t.Fatalf("a deny must not change the policy: %+v", pol.Profiles[s.kid.ID])
	}
}

func TestTimeAskEmailsWithoutSubscription(t *testing.T) {
	s := newAskSetup(t, func(o *envOpts) { o.mailConfigured = true })
	s.askTime("t-1", 60, "please")
	eventually(t, "email", func() bool { return len(s.e.mail.messages()) == 1 })
	m := s.e.mail.messages()[0]
	if m.Subject != "Mia asks for 60 more minutes" || len(m.To) != 1 || m.To[0] != "alex@example.com" {
		t.Fatalf("unexpected email %+v", m)
	}
}

func TestLimitNoticeOncePerProfileReasonAndDay(t *testing.T) {
	s := newAskSetup(t)
	e := s.e
	e.subscribePush("https://push.example/phone")
	n := 0
	lock := func(why string) {
		n++
		s.agent.send(proto.MsgEvents, proto.EventsBatch{Seq: int64(n), Events: []proto.Event{
			evt(fmt.Sprintf("s%d", n), proto.KindSession, "mia", monday10.UnixMilli(), proto.SessionData{State: "forced-lock", Why: why}),
		}})
		s.agent.expect(proto.MsgAck, nil)
	}

	lock("limit")
	p := e.push.next(t).payload
	if p.Kind != "limit" || p.Title != "Mia reached the daily limit" || p.URL != "/" {
		t.Fatalf("unexpected push %+v", p)
	}
	lock("limit")
	e.push.none(t)
	lock("schedule")
	if p := e.push.next(t).payload; p.Title != "Mia reached the schedule end" {
		t.Fatalf("unexpected push %+v", p)
	}
	lock("parent")
	e.push.none(t)

	e.clock.Advance(24 * time.Hour)
	lock("limit")
	e.push.next(t)
}
