package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/coder/websocket"

	"harbor/internal/proto"
)

func (e *env) profileOverview(id string) overviewProfile {
	e.t.Helper()
	for _, p := range e.overview().Profiles {
		if p.Profile.ID == id {
			return p
		}
	}
	e.t.Fatalf("profile %s missing from overview", id)
	return overviewProfile{}
}

func (e *env) waitProfile(id, what string, cond func(overviewProfile) bool) overviewProfile {
	e.t.Helper()
	var op overviewProfile
	eventually(e.t, what, func() bool {
		op = e.profileOverview(id)
		return cond(op)
	})
	return op
}

func intPtr(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestOverviewStatusAndLimitMath(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")

	// Monday: window 08:00-20:00, one hour limit.
	var p ProfileView
	e.mustCall("GET", "/api/profiles/"+kid.ID, nil, &p)
	if len(p.Schedule) != 7 {
		t.Fatalf("schedule must always have 7 entries, got %d", len(p.Schedule))
	}
	p.Schedule[1] = proto.DayRule{From: "08:00", To: "20:00", LimitMin: 60}
	e.mustCall("PUT", "/api/profiles/"+kid.ID, p, nil)

	devID, tok := e.pair("MIA-PC")
	e.mapAccount(devID, "mia", kid.ID)
	laptopID, laptopTok := e.pair("MIA-LAPTOP")
	e.mapAccount(laptopID, "mia-l", kid.ID)

	a := e.dialAgent(tok)
	a.expect(proto.MsgWelcome, nil)
	laptop := e.dialAgent(laptopTok)
	laptop.expect(proto.MsgWelcome, nil)

	// Online device without any state yet: not signed in, but the limits are known.
	op := e.profileOverview(kid.ID)
	if op.Status != "offline" || op.DeviceID != nil || intPtr(op.LimitSec) != 3600 || intPtr(op.SecondsLeft) != 3600 || op.UsedTodaySec != 0 {
		t.Fatalf("before any state: %+v", op)
	}

	active := proto.DeviceState{
		ActiveUser: "mia", Sessions: []proto.Session{{User: "mia", State: "active"}},
		UsedTodaySec: map[string]int{"mia": 1800},
		Foreground:   &proto.Foreground{App: "chrome.exe", Title: "Minecraft Wiki"},
		Site:         &proto.SiteInfo{Host: "minecraft.wiki", URL: "https://minecraft.wiki/", Title: "Wiki", TS: monday10.UnixMilli()},
	}
	a.send(proto.MsgState, active)
	// The second computer reports another account of the same child, not in use.
	laptop.send(proto.MsgState, proto.DeviceState{
		ActiveUser: "dad", Sessions: []proto.Session{{User: "mia-l", State: "disconnected"}},
		UsedTodaySec: map[string]int{"mia-l": 600},
	})
	op = e.waitProfile(kid.ID, "active", func(o overviewProfile) bool { return o.Status == "active" && o.UsedTodaySec == 2400 })
	if intPtr(op.LimitSec) != 3600 || intPtr(op.SecondsLeft) != 1200 {
		t.Fatalf("limit math: limit %v left %v (used 2400 of 3600)", intPtr(op.LimitSec), intPtr(op.SecondsLeft))
	}
	if op.DeviceID == nil || *op.DeviceID != devID || *op.DeviceName != "MIA-PC" {
		t.Fatalf("the child is on MIA-PC, got %v %v", op.DeviceID, op.DeviceName)
	}
	if op.Foreground == nil || op.Foreground.App != "chrome.exe" || op.Site == nil || op.Site.Host != "minecraft.wiki" {
		t.Fatalf("foreground/site not passed through: %+v %+v", op.Foreground, op.Site)
	}
	if op.LastActiveTS != monday10.UnixMilli() || op.LockReason != "" {
		t.Fatalf("lastActiveTs %d lockReason %q", op.LastActiveTS, op.LockReason)
	}

	// Bonus minutes extend the limit.
	e.mustCall("POST", "/api/profiles/"+kid.ID+"/bonus", map[string]int{"minutes": 15}, nil)
	op = e.profileOverview(kid.ID)
	if intPtr(op.LimitSec) != 4500 || intPtr(op.SecondsLeft) != 2100 {
		t.Fatalf("with bonus: limit %v left %v", intPtr(op.LimitSec), intPtr(op.SecondsLeft))
	}

	// Idle after 120 seconds without input.
	active.IdleSec = 119
	a.send(proto.MsgState, active)
	e.waitProfile(kid.ID, "still active at 119s", func(o overviewProfile) bool { return o.Status == "active" })
	active.IdleSec = 120
	a.send(proto.MsgState, active)
	op = e.waitProfile(kid.ID, "idle", func(o overviewProfile) bool { return o.Status == "idle" })
	if op.LastActiveTS != monday10.UnixMilli() && op.LastActiveTS != 0 {
		// Idle children fall back to the newest usage event (none stored yet).
		t.Fatalf("lastActiveTs while idle = %d", op.LastActiveTS)
	}

	// Locked screen reports its reason.
	active.IdleSec = 0
	active.Locked, active.LockReason = true, "limit"
	a.send(proto.MsgState, active)
	op = e.waitProfile(kid.ID, "locked", func(o overviewProfile) bool { return o.Status == "locked" })
	if op.LockReason != "limit" {
		t.Fatalf("lockReason %q", op.LockReason)
	}

	// Limit reached: no time left. Window end: the window is the tighter bound.
	active.Locked, active.LockReason = false, ""
	active.UsedTodaySec = map[string]int{"mia": 4500}
	a.send(proto.MsgState, active)
	op = e.waitProfile(kid.ID, "limit used up", func(o overviewProfile) bool { return o.UsedTodaySec == 5100 })
	if intPtr(op.SecondsLeft) != 0 {
		t.Fatalf("secondsLeft with the limit used up = %v", intPtr(op.SecondsLeft))
	}
	active.UsedTodaySec = map[string]int{"mia": 60}
	e.clock.Set(time.Date(2026, 11, 9, 19, 50, 0, 0, time.UTC))
	a.send(proto.MsgState, active)
	op = e.waitProfile(kid.ID, "window end bound", func(o overviewProfile) bool { return o.UsedTodaySec == 660 })
	if intPtr(op.SecondsLeft) != 600 {
		t.Fatalf("10 minutes of window left, got %v", intPtr(op.SecondsLeft))
	}
	e.clock.Set(time.Date(2026, 11, 9, 21, 0, 0, 0, time.UTC))
	if op := e.profileOverview(kid.ID); intPtr(op.SecondsLeft) != 0 {
		t.Fatalf("outside the window secondsLeft must be 0, got %v", intPtr(op.SecondsLeft))
	}

	// A day without a rule has no limit and nothing left to count down.
	e.clock.Set(time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)) // Sunday
	if op := e.profileOverview(kid.ID); op.LimitSec != nil || op.SecondsLeft != nil {
		t.Fatalf("Sunday has no rule: limit %v left %v", intPtr(op.LimitSec), intPtr(op.SecondsLeft))
	}

	// Offline: no online device, last usage from the stored events, usage of a
	// previous day does not count.
	e.clock.Set(monday10)
	usageTS := monday10.Add(-3 * time.Minute).UnixMilli()
	if _, _, err := e.srv.store.InsertEvent(t.Context(), eventRow{DeviceID: devID, EventID: "u1", ProfileID: kid.ID, User: "mia", TS: usageTS, Kind: proto.KindUsage, Data: json.RawMessage(`{"seconds":10}`)}); err != nil {
		t.Fatal(err)
	}
	a.conn.Close(websocket.StatusNormalClosure, "bye")
	op = e.waitProfile(kid.ID, "offline", func(o overviewProfile) bool { return o.Status == "offline" })
	if op.DeviceID != nil || op.LastActiveTS != usageTS {
		t.Fatalf("offline: device %v lastActiveTs %d want %d", op.DeviceID, op.LastActiveTS, usageTS)
	}
	e.clock.Advance(26 * time.Hour)
	if op := e.profileOverview(kid.ID); op.UsedTodaySec != 0 {
		t.Fatalf("yesterday's usage must not count today, got %d", op.UsedTodaySec)
	}
}

func TestOverviewLockedScreenWithoutConsoleUser(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")
	devID, tok := e.pair("PC")
	e.mapAccount(devID, "mia", kid.ID)
	a := e.dialAgent(tok)
	a.expect(proto.MsgWelcome, nil)
	a.send(proto.MsgState, proto.DeviceState{ActiveUser: "", Sessions: []proto.Session{{User: "mia", State: "locked"}}})
	e.waitProfile(kid.ID, "locked session", func(o overviewProfile) bool { return o.Status == "locked" })
}

func TestOverviewUnassignedAndParentAccounts(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")
	e.createProfile("Sam") // two children: no automatic default, so accounts wait for a choice
	devID, tok := e.pair("PC")
	a := e.dialAgent(tok)
	a.expect(proto.MsgWelcome, nil)
	a.send(proto.MsgState, proto.DeviceState{
		ActiveUser: "mia",
		Sessions:   []proto.Session{{User: "mia", State: "active"}, {User: "dad", State: "disconnected"}, {User: "guest", State: "disconnected"}},
	})
	eventually(t, "three unassigned", func() bool { return len(e.overview().Unassigned) == 3 })

	e.mustCall("PUT", "/api/devices/"+devID+"/accounts/dad", map[string]any{"profileId": nil, "parent": true}, nil)
	e.mapAccount(devID, "mia", kid.ID)
	ov := e.overview()
	if len(ov.Unassigned) != 1 || ov.Unassigned[0].User != "guest" {
		t.Fatalf("only guest remains unassigned: %+v", ov.Unassigned)
	}
	if st := e.call("PUT", "/api/devices/"+devID+"/accounts/dad", map[string]any{"profileId": kid.ID, "parent": true}, nil); st != http.StatusBadRequest {
		t.Fatalf("an account cannot be child and parent: want 400, got %d", st)
	}
	if st := e.call("PUT", "/api/devices/"+devID+"/accounts/dad", map[string]any{"profileId": "nope"}, nil); st != http.StatusBadRequest {
		t.Fatalf("unknown child: want 400, got %d", st)
	}
}

func TestMessageDelivery(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")
	devA, tokA := e.pair("A")
	devB, tokB := e.pair("B")
	e.mapAccount(devA, "mia", kid.ID)
	e.mapAccount(devB, "mia", kid.ID)
	a := e.dialAgent(tokA)
	a.expect(proto.MsgWelcome, nil)
	b := e.dialAgent(tokB)
	b.expect(proto.MsgWelcome, nil)

	say := func(text string) (int, int) {
		var resp struct{ Delivered int }
		st := e.call("POST", "/api/profiles/"+kid.ID+"/message", map[string]string{"text": text}, &resp)
		return st, resp.Delivered
	}
	// Nobody is signed in: falls back to every device mapped to the child.
	if st, n := say("dinner time"); st != 200 || n != 2 {
		t.Fatalf("fallback delivery: status %d delivered %d, want 2", st, n)
	}
	var cmd proto.Cmd
	a.expect(proto.MsgCmd, &cmd)
	if cmd.Cmd != proto.CmdMessage || cmd.Text != "dinner time" {
		t.Fatalf("unexpected command %+v", cmd)
	}
	b.expect(proto.MsgCmd, &cmd)

	// When the child is at one computer, only that one is told.
	a.send(proto.MsgState, proto.DeviceState{ActiveUser: "mia", Sessions: []proto.Session{{User: "mia", State: "active"}}})
	e.waitProfile(kid.ID, "active", func(o overviewProfile) bool { return o.Status == "active" })
	if _, n := say("homework?"); n != 1 {
		t.Fatalf("delivered %d, want 1", n)
	}
	a.expect(proto.MsgCmd, &cmd)

	if st, _ := say("  "); st != 400 {
		t.Fatalf("empty text: want 400, got %d", st)
	}
	long := make([]rune, 281)
	for i := range long {
		long[i] = 'x'
	}
	if st, _ := say(string(long)); st != 400 {
		t.Fatalf("281 characters: want 400, got %d", st)
	}
	b.conn.Close(websocket.StatusNormalClosure, "")
	a.conn.Close(websocket.StatusNormalClosure, "")
	eventually(t, "both offline", func() bool { return !e.srv.hub.online(devA) && !e.srv.hub.online(devB) })
	if st, n := say("anyone?"); st != 200 || n != 0 {
		t.Fatalf("offline: status %d delivered %d", st, n)
	}
}

func TestScreenCommands(t *testing.T) {
	e := newEnv(t)
	e.setup()
	devID, tok := e.pair("PC")
	var resp struct {
		OK     bool `json:"ok"`
		Online bool `json:"online"`
	}
	e.mustCall("POST", "/api/devices/"+devID+"/screen", map[string]bool{"on": true}, &resp)
	if !resp.OK || resp.Online {
		t.Fatalf("offline device: %+v", resp)
	}
	if st := e.call("POST", "/api/devices/nope/screen", map[string]bool{"on": true}, nil); st != 404 {
		t.Fatalf("unknown device: want 404, got %d", st)
	}
	if st := e.call("GET", "/api/devices/"+devID+"/screen.jpg", nil, nil); st != 404 {
		t.Fatalf("no frame yet: want 404, got %d", st)
	}

	a := e.dialAgent(tok)
	a.expect(proto.MsgWelcome, nil)
	e.mustCall("POST", "/api/devices/"+devID+"/screen", map[string]bool{"on": true}, &resp)
	if !resp.Online {
		t.Fatal("device is online")
	}
	var cmd proto.Cmd
	a.expect(proto.MsgCmd, &cmd)
	if cmd.Cmd != proto.CmdScreenOn || cmd.TTLSec != 30 {
		t.Fatalf("unexpected command %+v", cmd)
	}

	jpeg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 1, 2, 3}
	a.send(proto.MsgScreen, proto.Screen{W: 10, H: 5, JPEG: []byte("not a jpeg")}) // rejected
	a.send(proto.MsgScreen, proto.Screen{W: 10, H: 5, JPEG: jpeg})
	eventually(t, "frame stored", func() bool { _, ok := e.srv.screens.get(devID); return ok })
	req, _ := http.NewRequest("GET", e.ts.URL+"/api/devices/"+devID+"/screen.jpg", nil)
	resp2, err := e.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != 200 || resp2.Header.Get("Content-Type") != "image/jpeg" || resp2.Header.Get("Cache-Control") != "no-store" ||
		resp2.Header.Get("X-Frame-Ts") != strconv.FormatInt(monday10.UnixMilli(), 10) {
		t.Fatalf("screen.jpg: %d %v", resp2.StatusCode, resp2.Header)
	}

	e.mustCall("POST", "/api/devices/"+devID+"/screen", map[string]bool{"on": false}, &resp)
	a.expect(proto.MsgCmd, &cmd)
	if cmd.Cmd != proto.CmdScreenOff {
		t.Fatalf("unexpected command %+v", cmd)
	}
	if st := e.call("GET", "/api/devices/"+devID+"/screen.jpg", nil, nil); st != 404 {
		t.Fatalf("frame must be dropped when the view stops: %d", st)
	}
}
