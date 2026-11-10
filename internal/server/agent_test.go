package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"harbor/internal/proto"
)

// agentGet performs an authenticated agent REST call and returns the status and headers.
func (e *env) agentGet(path, token string, out any, hdr map[string]string) (int, http.Header) {
	e.t.Helper()
	req, _ := http.NewRequest("GET", e.ts.URL+path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if out != nil && resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(raw, out); err != nil {
			e.t.Fatalf("decode %q: %v", raw, err)
		}
	}
	return resp.StatusCode, resp.Header
}

func (e *env) policyFor(token string) proto.Policy {
	e.t.Helper()
	var pol proto.Policy
	if st, _ := e.agentGet("/api/agent/policy", token, &pol, nil); st != http.StatusOK {
		e.t.Fatalf("policy: status %d", st)
	}
	return pol
}

func (e *env) subscribePush(endpoint string) {
	e.t.Helper()
	e.mustCall("POST", "/api/push/subscribe", map[string]any{
		"subscription": map[string]any{"endpoint": endpoint, "keys": map[string]string{"p256dh": "key", "auth": "auth"}},
		"label":        "test phone",
	}, nil)
}

func evt(id, kind, user string, ts int64, data any) proto.Event {
	b, _ := json.Marshal(data)
	return proto.Event{ID: id, TS: ts, Kind: kind, User: user, Data: b}
}

// ---------------------------------------------------------------- pairing

func TestPairing(t *testing.T) {
	dl := t.TempDir()
	if err := os.WriteFile(filepath.Join(dl, "harbor-windows-amd64.zip"), []byte("zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dl, "harbor-darwin-arm64.tar.gz"), []byte("tgz"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(o *envOpts) { o.downloads = dl })
	e.setup()

	var pc struct {
		Code      string            `json:"code"`
		ExpiresAt int64             `json:"expiresAt"`
		ServerURL string            `json:"serverUrl"`
		Downloads map[string]string `json:"downloads"`
	}
	e.mustCall("POST", "/api/pairing", nil, &pc)
	if !regexp.MustCompile(`^[A-HJ-KM-NP-Z2-9]{4}-[A-HJ-KM-NP-Z2-9]{4}$`).MatchString(pc.Code) {
		t.Fatalf("code %q has the wrong format", pc.Code)
	}
	if want := monday10.Add(15 * time.Minute).UnixMilli(); pc.ExpiresAt != want {
		t.Fatalf("expiresAt = %d, want %d", pc.ExpiresAt, want)
	}
	if pc.ServerURL != e.ts.URL {
		t.Fatalf("serverUrl = %q, want %q", pc.ServerURL, e.ts.URL)
	}
	if len(pc.Downloads) != 2 || !strings.HasPrefix(pc.Downloads["windows"], "/downloads/harbor-windows-amd64.zip?v=") || pc.Downloads["darwinArm64"] == "" {
		t.Fatalf("downloads must list only files that exist: %v", pc.Downloads)
	}
	if st := e.call("GET", pc.Downloads["windows"], nil, nil); st != http.StatusOK {
		t.Fatalf("download not served: %d", st)
	}
	if st := e.call("GET", "/downloads/", nil, nil); st != http.StatusNotFound {
		t.Fatalf("downloads must not be listable: %d", st)
	}

	pair := func(code string) (int, proto.PairResponse) {
		var resp proto.PairResponse
		st := e.callWith(&http.Client{}, "POST", "/api/agent/pair",
			proto.PairRequest{Code: code, Hostname: "MIA-PC", OS: "windows", Arch: "amd64", Version: "1.0.0"}, &resp, nil)
		return st, resp
	}

	// Lower case and no dash are accepted.
	st, resp := pair("  " + toLowerNoDash(pc.Code))
	if st != http.StatusOK || resp.DeviceID == "" || len(resp.Token) < 43 {
		t.Fatalf("pair: status %d resp %+v", st, resp)
	}
	var tokenHash string
	if err := e.srv.store.db.QueryRow(`SELECT token_hash FROM devices WHERE id = ?`, resp.DeviceID).Scan(&tokenHash); err != nil {
		t.Fatal(err)
	}
	if tokenHash != hashToken(resp.Token) {
		t.Fatal("the device token must be stored as its sha256")
	}
	var devs []DeviceLive
	e.mustCall("GET", "/api/devices", nil, &devs)
	if len(devs) != 1 || devs[0].Name != "MIA-PC" || devs[0].OS != "windows" || devs[0].Online || devs[0].State != nil {
		t.Fatalf("unexpected devices %+v", devs)
	}

	// Single use.
	if st, _ := pair(pc.Code); st != http.StatusBadRequest {
		t.Fatalf("reused code: want 400, got %d", st)
	}
	// Malformed.
	if st, _ := pair("12"); st != http.StatusBadRequest {
		t.Fatalf("short code: want 400, got %d", st)
	}
	// Expired.
	e.mustCall("POST", "/api/pairing", nil, &pc)
	e.clock.Advance(16 * time.Minute)
	if st, _ := pair(pc.Code); st != http.StatusBadRequest {
		t.Fatalf("expired code: want 400, got %d", st)
	}
	e.mustCall("GET", "/api/devices", nil, &devs)
	if len(devs) != 1 {
		t.Fatalf("an expired code must not create a device, have %d", len(devs))
	}
}

func toLowerNoDash(s string) string {
	out := make([]byte, 0, len(s))
	for i := range len(s) {
		c := s[i]
		if c == '-' {
			continue
		}
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out = append(out, c)
	}
	return string(out)
}

func TestPairAttemptsAreRateLimited(t *testing.T) {
	e := newEnv(t)
	codes := 0
	for i := range 12 {
		st := e.callWith(&http.Client{}, "POST", "/api/agent/pair",
			proto.PairRequest{Code: "ABCD-2345", Hostname: "x", OS: "windows"}, nil, nil)
		if st == http.StatusTooManyRequests {
			codes = i
			break
		}
		if st != http.StatusBadRequest {
			t.Fatalf("attempt %d: want 400, got %d", i+1, st)
		}
	}
	if codes != 10 {
		t.Fatalf("the 11th attempt must be refused with 429, got it at index %d", codes)
	}
}

func TestAgentEndpointsNeedToken(t *testing.T) {
	e := newEnv(t)
	e.setup()
	_, tok := e.pair("PC")
	for _, p := range []string{"/api/agent/policy", "/api/agent/lists/adult", "/api/agent/ws"} {
		if st, _ := e.agentGet(p, "", nil, nil); st != http.StatusUnauthorized {
			t.Errorf("%s without token: want 401, got %d", p, st)
		}
		if st, _ := e.agentGet(p, tok+"x", nil, nil); st != http.StatusUnauthorized {
			t.Errorf("%s with wrong token: want 401, got %d", p, st)
		}
	}
}

// ---------------------------------------------------------------- websocket session

func TestAgentWebSocketSession(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")
	e.createProfile("Sam") // two children: no automatic default, so the new account waits for a choice
	devID, tok := e.pair("MIA-PC")
	sse := e.openSSE()

	a := e.dialAgent(tok)
	var welcome proto.Welcome
	a.expect(proto.MsgWelcome, &welcome)
	if welcome.ServerTime != monday10.UnixMilli() || welcome.PolicyRev < 1 {
		t.Fatalf("unexpected welcome %+v", welcome)
	}
	var dev DeviceLive
	if err := json.Unmarshal(sse.next(t, "device"), &dev); err != nil || dev.ID != devID || !dev.Online {
		t.Fatalf("expected an online device event, got %+v (%v)", dev, err)
	}

	// A stale policy revision is answered with a policy notice.
	a.send(proto.MsgHello, proto.Hello{Version: "1.2.3", OS: "windows", Arch: "amd64", Hostname: "MIA-PC", PolicyRev: 0})
	var notice proto.PolicyNotice
	a.expect(proto.MsgPolicy, &notice)
	if notice.Rev != welcome.PolicyRev {
		t.Fatalf("policy notice rev %d, want %d", notice.Rev, welcome.PolicyRev)
	}

	// State: a new OS user shows up as unassigned.
	a.send(proto.MsgState, proto.DeviceState{
		Sessions: []proto.Session{{User: "Mia", State: "active"}}, ActiveUser: "Mia",
		UsedTodaySec: map[string]int{"mia": 600},
	})
	eventually(t, "unassigned account", func() bool {
		ov := e.overview()
		return len(ov.Unassigned) == 1 && ov.Unassigned[0].User == "mia" && ov.Unassigned[0].DeviceID == devID
	})
	var persisted string
	e.srv.store.db.QueryRow(`SELECT last_state FROM devices WHERE id = ?`, devID).Scan(&persisted)
	if persisted == "" {
		t.Fatal("last_state must be persisted")
	}

	// Mapping the account bumps the revision and pushes policy to the device.
	e.mapAccount(devID, "mia", kid.ID)
	a.expect(proto.MsgPolicy, &notice)
	if notice.Rev <= welcome.PolicyRev {
		t.Fatalf("rev must increase, got %d after %d", notice.Rev, welcome.PolicyRev)
	}
	if ov := e.overview(); len(ov.Unassigned) != 0 {
		t.Fatalf("mapped account must leave the unassigned list: %+v", ov.Unassigned)
	}

	// Events are stored once, resolved to the profile, and acknowledged.
	ts := monday10.UnixMilli()
	batch := proto.EventsBatch{Seq: 7, Events: []proto.Event{
		evt("e1", proto.KindWeb, "Mia", ts, proto.WebData{Host: "example.com", URL: "https://example.com/", Title: "Example"}),
		evt("e2", proto.KindSearch, "mia", ts+1, proto.SearchData{Engine: "Google", Query: "cats"}),
		evt("e1", proto.KindWeb, "mia", ts, proto.WebData{Host: "example.com"}), // duplicate id
		evt("", proto.KindWeb, "mia", ts, proto.WebData{}),                      // invalid, dropped
		evt("e3", "bogus", "mia", ts, nil),                                      // unknown kind, dropped
		evt("e4", proto.KindUsage, "mia", ts+2, proto.UsageData{Seconds: 10}),
	}}
	a.send(proto.MsgEvents, batch)
	var ack proto.Ack
	a.expect(proto.MsgAck, &ack)
	if ack.Seq != 7 {
		t.Fatalf("ack seq %d, want 7", ack.Seq)
	}
	a.send(proto.MsgEvents, batch) // retry after a lost ack
	a.expect(proto.MsgAck, &ack)
	if ack.Seq != 7 {
		t.Fatalf("retry ack seq %d, want 7", ack.Seq)
	}
	var feed struct {
		Events []proto.StoredEvent `json:"events"`
		Next   *int64              `json:"next"`
	}
	e.mustCall("GET", "/api/events?kinds=web,search,usage", nil, &feed)
	if len(feed.Events) != 3 {
		t.Fatalf("want 3 stored events after a retried batch, got %d: %+v", len(feed.Events), feed.Events)
	}
	for _, ev := range feed.Events {
		if ev.ProfileID != kid.ID || ev.User != "mia" || ev.DeviceID != devID || ev.DeviceName != "MIA-PC" {
			t.Fatalf("event not resolved to the child: %+v", ev)
		}
	}
	var activity proto.StoredEvent
	if err := json.Unmarshal(sse.next(t, "activity"), &activity); err != nil || activity.Kind != proto.KindWeb {
		t.Fatalf("expected the web event on the stream, got %+v (%v)", activity, err)
	}

	// Policy for the device carries the account and profile.
	pol := e.policyFor(tok)
	if pol.Accounts["mia"] != kid.ID || pol.Profiles[kid.ID] == nil || pol.TZ != "UTC" {
		t.Fatalf("unexpected policy %+v", pol)
	}
	st, hdr := e.agentGet("/api/agent/policy", tok, nil, map[string]string{"If-None-Match": fmt.Sprintf("%q", fmt.Sprint(pol.Rev))})
	if st != http.StatusNotModified || hdr.Get("ETag") != fmt.Sprintf(`"%d"`, pol.Rev) {
		t.Fatalf("matching ETag: want 304 with ETag, got %d %q", st, hdr.Get("ETag"))
	}

	// Dropping the socket marks the device offline and keeps the state.
	a.conn.Close(websocket.StatusNormalClosure, "bye")
	eventually(t, "offline", func() bool {
		var devs []DeviceLive
		e.mustCall("GET", "/api/devices", nil, &devs)
		return len(devs) == 1 && !devs[0].Online && devs[0].State != nil && devs[0].LastSeen > 0
	})
}

func TestNewSocketReplacesOld(t *testing.T) {
	e := newEnv(t)
	e.setup()
	devID, tok := e.pair("PC")
	first := e.dialAgent(tok)
	first.expect(proto.MsgWelcome, nil)
	second := e.dialAgent(tok)
	second.expect(proto.MsgWelcome, nil)
	if ce := first.readClosed(); ce.Code != websocket.StatusPolicyViolation {
		t.Fatalf("old socket closed with %v, want policy violation", ce.Code)
	}
	// The replaced socket must not flip the device to offline.
	time.Sleep(100 * time.Millisecond)
	if !e.srv.hub.online(devID) {
		t.Fatal("device must stay online on the new socket")
	}
}

func TestDeleteDeviceRevokesAccess(t *testing.T) {
	e := newEnv(t)
	e.setup()
	devID, tok := e.pair("PC")
	a := e.dialAgent(tok)
	a.expect(proto.MsgWelcome, nil)
	e.mustCall("DELETE", "/api/devices/"+devID, nil, nil)
	if ce := a.readClosed(); ce.Code != websocket.StatusPolicyViolation || ce.Reason != "revoked" {
		t.Fatalf("socket closed with %+v, want revoked", ce)
	}
	if st, _ := e.agentGet("/api/agent/policy", tok, nil, nil); st != http.StatusUnauthorized {
		t.Fatalf("revoked token: want 401, got %d", st)
	}
	var devs []DeviceLive
	e.mustCall("GET", "/api/devices", nil, &devs)
	if len(devs) != 0 {
		t.Fatalf("device must be gone, got %d", len(devs))
	}
}

func TestTamperAndAlertNotifications(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")
	devID, tok := e.pair("MIA-PC")
	e.mapAccount(devID, "mia", kid.ID)
	e.subscribePush("https://push.example/phone")
	a := e.dialAgent(tok)
	a.expect(proto.MsgWelcome, nil)

	ts := monday10.UnixMilli()
	sendBatch := func(seq int64, evs ...proto.Event) {
		a.send(proto.MsgEvents, proto.EventsBatch{Seq: seq, Events: evs})
		a.expect(proto.MsgAck, nil)
	}
	sendBatch(1, evt("t1", proto.KindTamper, "", ts, proto.TamperData{Detail: "System proxy was changed and restored"}))
	p := e.push.next(t)
	if p.payload.Kind != "tamper" || p.payload.Tag != "tamper-"+devID || p.endpoint != "https://push.example/phone" {
		t.Fatalf("unexpected tamper push %+v", p)
	}
	// Second tamper inside 30 minutes is rate limited.
	sendBatch(2, evt("t2", proto.KindTamper, "", ts+1, proto.TamperData{Detail: "again"}))
	e.push.none(t)
	// After 30 minutes the next one goes out.
	e.clock.Advance(31 * time.Minute)
	sendBatch(3, evt("t3", proto.KindTamper, "", ts+2, proto.TamperData{Detail: "later"}))
	e.push.next(t)

	sendBatch(4, evt("a1", proto.KindAlert, "mia", ts, proto.AlertData{Reason: "keyword", Term: "vpn", Source: "search", Detail: "free vpn"}))
	p = e.push.next(t)
	if p.payload.Kind != "alert" || p.payload.Title != "Mia: flagged word" {
		t.Fatalf("unexpected alert push %+v", p.payload)
	}
}

func TestStateSanitized(t *testing.T) {
	e := newEnv(t)
	e.setup()
	devID, tok := e.pair("PC")
	a := e.dialAgent(tok)
	a.expect(proto.MsgWelcome, nil)
	a.send(proto.MsgState, proto.DeviceState{
		TS: 5, ActiveUser: "  KID ", Sessions: []proto.Session{{User: "KID", State: "active", ProfileID: "forged"}},
		UsedTodaySec: map[string]int{"KID": 5, "": 3, "neg": -1},
	})
	eventually(t, "state saved", func() bool {
		d, err := e.srv.store.Device(t.Context(), devID)
		return err == nil && d.State != nil
	})
	d, _ := e.srv.store.Device(t.Context(), devID)
	st := d.State
	if st.TS != monday10.UnixMilli() || st.ActiveUser != "kid" || st.Sessions[0].User != "kid" || st.Sessions[0].ProfileID != "" {
		t.Fatalf("state not sanitized: %+v", st)
	}
	if len(st.UsedTodaySec) != 1 || st.UsedTodaySec["kid"] != 5 {
		t.Fatalf("usedTodaySec not sanitized: %+v", st.UsedTodaySec)
	}
}
