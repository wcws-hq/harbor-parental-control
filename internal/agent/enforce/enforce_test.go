package enforce

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"harbor/internal/agent/ipc"
	"harbor/internal/agent/platform"
	"harbor/internal/agent/state"
	"harbor/internal/policy"
	"harbor/internal/proto"
)

// ------------------------------------------------------------------ fakes

type ev struct {
	Kind string
	User string
	Data json.RawMessage
}

type fakeEvents struct {
	mu  sync.Mutex
	evs []ev
}

func (f *fakeEvents) Emit(kind, user string, data any) {
	raw, _ := json.Marshal(data)
	f.mu.Lock()
	f.evs = append(f.evs, ev{kind, user, raw})
	f.mu.Unlock()
}

func (f *fakeEvents) of(kind string) []ev {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []ev
	for _, e := range f.evs {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func data[T any](t *testing.T, e ev) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(e.Data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

type fakeHelper struct {
	mu      sync.Mutex
	sys     *fakeSystem
	status  map[string]ipc.Status
	locks   []string
	notes   []string
	lockErr error
	noteErr error
	shots   int
	// autoLock makes Lock lock the user's session, like a real helper.
	autoLock bool
}

func newFakeHelper(sys *fakeSystem) *fakeHelper {
	return &fakeHelper{sys: sys, status: map[string]ipc.Status{}}
}

func (h *fakeHelper) Status(user string) (ipc.Status, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.status[user]
	return s, ok
}
func (h *fakeHelper) set(user string, mutate func(*ipc.Report)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.status[user]
	s.User = user
	mutate(&s.Report)
	h.status[user] = s
}
func (h *fakeHelper) Lock(ctx context.Context, user string) error {
	h.mu.Lock()
	h.locks = append(h.locks, user)
	lock := h.autoLock && h.lockErr == nil
	err := h.lockErr
	h.mu.Unlock()
	if lock {
		h.sys.setLocked(user, true)
	}
	return err
}
func (h *fakeHelper) Notify(ctx context.Context, user, title, text string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.noteErr != nil {
		return h.noteErr
	}
	h.notes = append(h.notes, user+"|"+text)
	return nil
}
func (h *fakeHelper) Screenshot(ctx context.Context, user string, w, q int) (ipc.Shot, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.shots++
	return ipc.Shot{JPEG: []byte{1, 2, 3}, W: w, H: 540}, nil
}
func (h *fakeHelper) lockCount() int { h.mu.Lock(); defer h.mu.Unlock(); return len(h.locks) }
func (h *fakeHelper) noteList() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.notes...)
}

// fakeSystem is the operating system as the service asks it: the lock and
// idle state of each user's session, and the service's own means to lock it.
type fakeSystem struct {
	mu            sync.Mutex
	state         map[string]platform.SessionState
	stateErr      error
	forced        []platform.ForceLevel
	forceErr      error
	noLockOnForce bool // ForceLock succeeds but leaves the session as it was
	restarts      int
	restartErr    error
}

func newFakeSystem() *fakeSystem {
	return &fakeSystem{state: map[string]platform.SessionState{}}
}

func (s *fakeSystem) SessionState(user string) (platform.SessionState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stateErr != nil {
		return platform.SessionState{}, s.stateErr
	}
	return s.state[user], nil
}

func (s *fakeSystem) ForceLock(user string, level platform.ForceLevel) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forced = append(s.forced, level)
	if s.forceErr != nil {
		return s.forceErr
	}
	if !s.noLockOnForce {
		st := s.state[user]
		st.Locked = true
		s.state[user] = st
	}
	return nil
}

func (s *fakeSystem) RestartHelper(user string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.restarts++
	return s.restartErr
}

func (s *fakeSystem) setLocked(user string, v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state[user]
	st.Locked = v
	s.state[user] = st
}

func (s *fakeSystem) setIdle(user string, sec int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state[user]
	st.IdleSec = sec
	s.state[user] = st
}

func (s *fakeSystem) forces() []platform.ForceLevel {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]platform.ForceLevel(nil), s.forced...)
}

type fakeIdentity struct {
	mu       sync.Mutex
	active   string
	sessions []proto.Session
}

func (i *fakeIdentity) Active() string { i.mu.Lock(); defer i.mu.Unlock(); return i.active }
func (i *fakeIdentity) Sessions() []proto.Session {
	i.mu.Lock()
	defer i.mu.Unlock()
	return append([]proto.Session(nil), i.sessions...)
}
func (i *fakeIdentity) set(active string, ss ...proto.Session) {
	i.mu.Lock()
	i.active, i.sessions = active, ss
	i.mu.Unlock()
}

type fakeScreens struct {
	mu     sync.Mutex
	frames []proto.Screen
}

func (s *fakeScreens) SendScreen(f proto.Screen) error {
	s.mu.Lock()
	s.frames = append(s.frames, f)
	s.mu.Unlock()
	return nil
}
func (s *fakeScreens) n() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.frames) }

type rig struct {
	t       *testing.T
	e       *Enforcer
	store   *state.Store
	helper  *fakeHelper
	sys     *fakeSystem
	id      *fakeIdentity
	events  *fakeEvents
	screens *fakeScreens
	dir     string
	now     time.Time
	rev     int64
}

// monday 2026-11-09 12:00 UTC
var start = time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)

func newRig(t *testing.T) *rig {
	t.Helper()
	sys := newFakeSystem()
	r := &rig{t: t, sys: sys, helper: newFakeHelper(sys), id: &fakeIdentity{}, events: &fakeEvents{}, screens: &fakeScreens{}, dir: t.TempDir(), now: start}
	r.store = state.NewStore(t.TempDir())
	r.build()
	r.id.set("kid", proto.Session{User: "kid", State: "active"})
	r.helper.set("kid", func(rep *ipc.Report) {})
	return r
}

func (r *rig) build() {
	e, err := New(Options{
		Store: r.store, Identity: r.id, Helper: r.helper, Sys: r.sys, Events: r.events, Screens: r.screens,
		Dir: r.dir, Now: func() time.Time { return r.now },
	})
	if err != nil {
		r.t.Fatal(err)
	}
	r.e = e
}

func week(rule proto.DayRule) []proto.DayRule {
	out := make([]proto.DayRule, 7)
	for i := range out {
		out[i] = rule
	}
	return out
}

func (r *rig) setProfile(p proto.Profile) {
	r.t.Helper()
	r.rev++
	p.ID, p.Name = "p1", "Ayaan"
	err := r.store.Set(&proto.Policy{
		Rev: r.rev, TZ: "UTC",
		Accounts: map[string]string{"kid": "p1"},
		Profiles: map[string]*proto.Profile{"p1": &p},
	}, nil)
	if err != nil {
		r.t.Fatal(err)
	}
}

// tick advances the clock by d and runs one pass.
func (r *rig) tick(d time.Duration) {
	r.now = r.now.Add(d)
	r.e.Tick(r.now)
}

// run ticks every 3 seconds for total time.
func (r *rig) run(total time.Duration) {
	for el := time.Duration(0); el < total; el += TickEvery {
		r.tick(TickEvery)
	}
}

// ------------------------------------------------------------------ tests

func TestUsageCountsOnlyActivePresence(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{})
	r.tick(0)
	r.run(30 * time.Second)
	if got := r.e.View().UsedTodaySec["kid"]; got < 29 || got > 30 {
		t.Fatalf("used = %d after 30s of presence", got)
	}

	// idle for two minutes: not counted
	r.sys.setIdle("kid", 130)
	before := r.e.View().UsedTodaySec["kid"]
	r.run(30 * time.Second)
	if got := r.e.View().UsedTodaySec["kid"]; got != before {
		t.Fatalf("idle time was counted: %d -> %d", before, got)
	}

	// locked: not counted
	r.sys.setIdle("kid", 0)
	r.sys.setLocked("kid", true)
	r.run(30 * time.Second)
	if got := r.e.View().UsedTodaySec["kid"]; got != before {
		t.Fatalf("locked time was counted: %d -> %d", before, got)
	}

	// back: counted again
	r.sys.setLocked("kid", false)
	r.run(30 * time.Second)
	if got := r.e.View().UsedTodaySec["kid"]; got < before+28 {
		t.Fatalf("counting did not resume: %d", got)
	}
}

func TestUnmonitoredUserIsIgnored(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{Locked: true})
	r.id.set("parent", proto.Session{User: "parent", State: "active"})
	r.helper.set("parent", func(rep *ipc.Report) {})
	r.run(30 * time.Second)
	if r.helper.lockCount() != 0 {
		t.Fatal("an unmonitored user was locked")
	}
	if len(r.e.View().UsedTodaySec) != 0 {
		t.Fatalf("usage recorded for unmonitored user: %v", r.e.View().UsedTodaySec)
	}
	if n := len(r.events.of(proto.KindSession)) + len(r.events.of(proto.KindApp)) + len(r.events.of(proto.KindUsage)); n != 0 {
		t.Fatalf("events recorded for unmonitored user: %d", n)
	}
}

func TestParentLockAndRelock(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{Locked: true})
	r.tick(0)
	if r.helper.lockCount() != 1 {
		t.Fatalf("locks = %d, want 1 on first pass", r.helper.lockCount())
	}
	v := r.e.View()
	if v.LockReason != "parent" {
		t.Fatalf("reason = %q", v.LockReason)
	}
	forced := r.events.of(proto.KindSession)
	if len(forced) != 1 {
		t.Fatalf("session events = %d", len(forced))
	}
	if d := data[proto.SessionData](t, forced[0]); d.State != "forced-lock" || d.Why != "parent" {
		t.Fatalf("event = %+v", d)
	}

	// the session may still look unlocked for a moment; do not hammer
	r.tick(3 * time.Second)
	if r.helper.lockCount() != 1 {
		t.Fatalf("locked again after only 3s: %d", r.helper.lockCount())
	}
	// now it is locked
	r.sys.setLocked("kid", true)
	r.run(30 * time.Second)
	if r.helper.lockCount() != 1 {
		t.Fatalf("locked a locked screen: %d", r.helper.lockCount())
	}
	if !r.e.View().Locked {
		t.Fatal("view must show the screen as locked")
	}
	// the child unlocks: locked again within a pass or two
	r.sys.setLocked("kid", false)
	r.tick(3 * time.Second)
	if r.helper.lockCount() != 2 {
		t.Fatalf("not re-locked after unlock: %d", r.helper.lockCount())
	}
	// the parent unlocks the profile: no more locking
	r.setProfile(proto.Profile{})
	r.sys.setLocked("kid", false)
	r.run(20 * time.Second)
	if r.helper.lockCount() != 2 {
		t.Fatalf("locked after the parent removed the lock: %d", r.helper.lockCount())
	}
}

func TestLockFailureIsRetried(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{Locked: true})
	r.helper.lockErr = errors.New("no helper")
	r.sys.forceErr = errors.New("no session to lock") // the fallback fails too
	r.tick(0)
	r.run(12 * time.Second)
	if r.helper.lockCount() < 2 {
		t.Fatalf("failed lock not retried: %d", r.helper.lockCount())
	}
	if n := len(r.events.of(proto.KindSession)); n != 0 {
		t.Fatalf("forced-lock reported although the lock failed: %d", n)
	}
}

func TestScheduleWindowLocks(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{Schedule: week(proto.DayRule{From: "15:00", To: "20:00"})})
	r.tick(0) // 12:00, outside the window
	if r.helper.lockCount() != 1 || r.e.View().LockReason != "schedule" {
		t.Fatalf("locks=%d reason=%q", r.helper.lockCount(), r.e.View().LockReason)
	}
	d := data[proto.SessionData](t, r.events.of(proto.KindSession)[0])
	if d.Why != "schedule" {
		t.Fatalf("why = %q", d.Why)
	}

	// inside the window: free
	r.now = time.Date(2026, 11, 9, 16, 0, 0, 0, time.UTC)
	r.sys.setLocked("kid", false)
	r.e.Tick(r.now)
	n := r.helper.lockCount()
	r.run(30 * time.Second)
	if r.helper.lockCount() != n || r.e.View().LockReason != "" {
		t.Fatal("locked inside the allowed window")
	}
	// window closes
	r.now = time.Date(2026, 11, 9, 20, 0, 5, 0, time.UTC)
	r.e.Tick(r.now)
	if r.helper.lockCount() != n+1 {
		t.Fatalf("not locked at the end of the window: %d", r.helper.lockCount())
	}
}

func TestDailyLimitLocksAndBonusUnlocks(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{Schedule: week(proto.DayRule{LimitMin: 1})})
	r.helper.autoLock = true
	r.tick(0)
	r.run(57 * time.Second)
	if r.helper.lockCount() != 0 {
		t.Fatalf("locked before the limit: used %d", r.e.View().UsedTodaySec["kid"])
	}
	r.run(9 * time.Second)
	if r.helper.lockCount() != 1 || r.e.View().LockReason != "limit" {
		t.Fatalf("locks=%d reason=%q used=%d", r.helper.lockCount(), r.e.View().LockReason, r.e.View().UsedTodaySec["kid"])
	}
	if d := data[proto.SessionData](t, r.events.of(proto.KindSession)[0]); d.Why != "limit" {
		t.Fatalf("why = %q", d.Why)
	}

	// the parent adds time
	r.setProfile(proto.Profile{Schedule: week(proto.DayRule{LimitMin: 1}), BonusDate: "2026-11-09", BonusMinutes: 10})
	r.sys.setLocked("kid", false)
	n := r.helper.lockCount()
	r.run(15 * time.Second)
	if r.helper.lockCount() != n || r.e.View().LockReason != "" {
		t.Fatal("still locked after the parent added time")
	}
}

func TestWarningsOnceEach(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{Schedule: week(proto.DayRule{From: "08:00", To: "20:00"})})
	at := func(h, m, s int) {
		r.now = time.Date(2026, 11, 9, h, m, s, 0, time.UTC)
		r.e.Tick(r.now)
	}
	at(19, 40, 0) // 20 min left
	at(19, 40, 3)
	if len(r.helper.noteList()) != 0 {
		t.Fatalf("warned too early: %v", r.helper.noteList())
	}
	at(19, 45, 0) // exactly 15
	at(19, 45, 3)
	at(19, 50, 0)
	if got := r.helper.noteList(); len(got) != 1 || !strings.Contains(got[0], "15 minutes") || !strings.HasPrefix(got[0], "kid|") {
		t.Fatalf("notes = %v", got)
	}
	at(19, 55, 0) // 5
	at(19, 55, 6)
	at(19, 58, 0)
	if got := r.helper.noteList(); len(got) != 2 || !strings.Contains(got[1], "5 minutes") {
		t.Fatalf("notes = %v", got)
	}
	at(19, 59, 0) // 1
	at(19, 59, 3)
	at(19, 59, 30)
	got := r.helper.noteList()
	if len(got) != 3 || !strings.Contains(got[2], "1 minute") {
		t.Fatalf("notes = %v", got)
	}
	for _, n := range got {
		if !strings.HasSuffix(n, "To ask for more time, open harbor.help in your browser.") {
			t.Errorf("warning does not say how to ask for more time: %q", n)
		}
	}
}

func TestUsedToday(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{})
	r.tick(0)
	r.run(30 * time.Second)
	if got := r.e.UsedToday("kid"); got < 29 || got > 30 || got != r.e.View().UsedTodaySec["kid"] {
		t.Fatalf("UsedToday = %d", got)
	}
	if got := r.e.UsedToday("nobody"); got != 0 {
		t.Fatalf("UsedToday(nobody) = %d", got)
	}
}

func TestWarningStartingLateSaysOnlyTheLatestLevel(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{Schedule: week(proto.DayRule{From: "08:00", To: "20:00"})})
	r.now = time.Date(2026, 11, 9, 19, 56, 0, 0, time.UTC)
	r.e.Tick(r.now)
	if got := r.helper.noteList(); len(got) != 1 || !strings.Contains(got[0], "5 minutes") {
		t.Fatalf("notes = %v", got)
	}
}

func TestFailedWarningIsRetried(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{Schedule: week(proto.DayRule{From: "08:00", To: "20:00"})})
	r.helper.noteErr = errors.New("busy")
	r.now = time.Date(2026, 11, 9, 19, 50, 0, 0, time.UTC)
	r.e.Tick(r.now)
	r.helper.noteErr = nil
	r.now = r.now.Add(3 * time.Second)
	r.e.Tick(r.now)
	if got := r.helper.noteList(); len(got) != 1 {
		t.Fatalf("notes = %v", got)
	}
}

func TestTimeAddedMessageAndWarningsRearm(t *testing.T) {
	r := newRig(t)
	rule := proto.DayRule{LimitMin: 20}
	r.setProfile(proto.Profile{Schedule: week(rule), BonusDate: "2026-11-09", BonusMinutes: 0})
	// preload 6 minutes used so 14 minutes remain
	r.tick(0)
	r.e.mu.Lock()
	r.e.usage.Seconds["kid"] = 6 * 60
	r.e.mu.Unlock()
	r.tick(3 * time.Second)
	if got := r.helper.noteList(); len(got) != 1 || !strings.Contains(got[0], "15 minutes") {
		t.Fatalf("notes = %v", got)
	}

	r.setProfile(proto.Profile{Schedule: week(rule), BonusDate: "2026-11-09", BonusMinutes: 20})
	r.tick(3 * time.Second)
	got := r.helper.noteList()
	if len(got) != 2 || !strings.Contains(got[1], "added 20 more minutes") {
		t.Fatalf("notes = %v", got)
	}
	// 34 minutes left: no warning; running down again warns again
	r.tick(3 * time.Second)
	if len(r.helper.noteList()) != 2 {
		t.Fatalf("notes = %v", r.helper.noteList())
	}
	r.e.mu.Lock()
	r.e.usage.Seconds["kid"] = 28 * 60
	r.e.mu.Unlock()
	r.tick(3 * time.Second)
	got = r.helper.noteList()
	if len(got) != 3 || !strings.Contains(got[2], "15 minutes") {
		t.Fatalf("warnings did not re-arm: %v", got)
	}
}

func TestUsageRolloverAtLocalMidnight(t *testing.T) {
	r := newRig(t)
	// Toronto is UTC-5 in November: local midnight is 05:00 UTC
	r.rev++
	prof := proto.Profile{ID: "p1", Name: "Ayaan", Schedule: week(proto.DayRule{LimitMin: 1})}
	if err := r.store.Set(&proto.Policy{Rev: r.rev, TZ: "America/Toronto", Accounts: map[string]string{"kid": "p1"}, Profiles: map[string]*proto.Profile{"p1": &prof}}, nil); err != nil {
		t.Fatal(err)
	}
	r.helper.autoLock = true
	r.now = time.Date(2026, 11, 10, 4, 58, 0, 0, time.UTC) // 23:58 on the 9th, Toronto
	r.e.Tick(r.now)
	r.run(110 * time.Second)
	if r.helper.lockCount() == 0 {
		t.Fatalf("limit not reached before midnight, used %d", r.e.View().UsedTodaySec["kid"])
	}
	// it is now past 00:00 on the 10th: a fresh day
	r.sys.setLocked("kid", false)
	r.now = time.Date(2026, 11, 10, 4, 59, 58, 0, time.UTC)
	r.e.Tick(r.now)
	r.sys.setLocked("kid", false)
	n := r.helper.lockCount()
	r.now = time.Date(2026, 11, 10, 5, 0, 1, 0, time.UTC)
	r.e.Tick(r.now)
	if used := r.e.View().UsedTodaySec["kid"]; used > 3 {
		t.Fatalf("counter not reset at local midnight: %d", used)
	}
	if r.helper.lockCount() != n {
		t.Fatal("still locked in the new day")
	}
	// the old day's seconds were reported, and the file holds the new day
	var total int
	for _, e := range r.events.of(proto.KindUsage) {
		total += data[proto.UsageData](t, e).Seconds
	}
	if total < 60 {
		t.Fatalf("usage events sum to %d, want at least the 60s limit", total)
	}
	b, err := os.ReadFile(filepath.Join(r.dir, "usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	var u usageFile
	json.Unmarshal(b, &u)
	if u.Day != "2026-11-10" {
		t.Fatalf("usage file day = %q", u.Day)
	}
}

func TestUsageSurvivesRestartSameDayOnly(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{})
	r.tick(0)
	r.run(60 * time.Second)
	r.e.Close()
	r.build()
	r.tick(0)
	if got := r.e.View().UsedTodaySec["kid"]; got < 55 {
		t.Fatalf("usage lost across restart: %d", got)
	}
	r.e.Close()
	r.build()
	r.now = r.now.Add(24 * time.Hour)
	r.tick(0)
	if got := r.e.View().UsedTodaySec["kid"]; got != 0 {
		t.Fatalf("yesterday's usage carried over: %d", got)
	}
}

func TestUsageEventEveryMinute(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{})
	r.tick(0)
	r.run(57 * time.Second)
	if n := len(r.events.of(proto.KindUsage)); n != 0 {
		t.Fatalf("usage event before a minute: %d", n)
	}
	r.run(6 * time.Second)
	us := r.events.of(proto.KindUsage)
	if len(us) != 1 {
		t.Fatalf("usage events = %d", len(us))
	}
	if d := data[proto.UsageData](t, us[0]); d.Seconds < 58 || d.Seconds > 63 || us[0].User != "kid" {
		t.Fatalf("usage = %+v", d)
	}
}

func TestSessionEvents(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{})
	r.tick(0) // seeds
	if n := len(r.events.of(proto.KindSession)); n != 0 {
		t.Fatalf("seed produced %d events", n)
	}
	steps := []struct {
		active string
		ss     []proto.Session
		locked bool
		want   string
	}{
		{"kid", []proto.Session{{User: "kid", State: "active"}}, true, "lock"},
		{"kid", []proto.Session{{User: "kid", State: "active"}}, false, "unlock"},
		{"", []proto.Session{{User: "kid", State: "disconnected"}}, false, "logout"},
		{"kid", []proto.Session{{User: "kid", State: "active"}}, false, "login"},
	}
	for i, s := range steps {
		r.id.set(s.active, s.ss...)
		r.sys.setLocked("kid", s.locked)
		r.tick(3 * time.Second)
		evs := r.events.of(proto.KindSession)
		if len(evs) != i+1 {
			t.Fatalf("step %d: %d session events", i, len(evs))
		}
		if d := data[proto.SessionData](t, evs[i]); d.State != s.want {
			t.Fatalf("step %d: %q, want %q", i, d.State, s.want)
		}
	}
	// other accounts on the machine do not produce events
	r.id.set("kid", proto.Session{User: "kid", State: "active"}, proto.Session{User: "parent", State: "active"})
	r.tick(3 * time.Second)
	if n := len(r.events.of(proto.KindSession)); n != 4 {
		t.Fatalf("unmonitored login produced an event: %d", n)
	}
}

func TestAccountsThatNeverSignedInAreListedWithoutEvents(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{})
	r.id.set("", proto.Session{User: "kid", State: "disconnected"}, proto.Session{User: "dad", State: "disconnected", Admin: true})
	r.tick(0)
	r.tick(3 * time.Second)
	if n := len(r.events.of(proto.KindSession)); n != 0 {
		t.Fatalf("accounts that are not signed in produced %d session events", n)
	}
	want := []proto.Session{{User: "kid", State: "disconnected"}, {User: "dad", State: "disconnected", Admin: true}}
	if got := r.e.View().Sessions; !reflect.DeepEqual(got, want) {
		t.Fatalf("sessions in the view = %+v", got)
	}
}

func TestAppEventsCoalesce(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{})
	set := func(app, title string) {
		r.helper.set("kid", func(rep *ipc.Report) { rep.Foreground = proto.Foreground{App: app, Title: title} })
	}
	set("chrome", "Docs")
	r.tick(0)
	r.run(9 * time.Second)
	set("chrome", "Mail - inbox")
	r.run(3 * time.Second)
	set("chrome", "Docs")
	r.run(6 * time.Second)
	if n := len(r.events.of(proto.KindApp)); n != 0 {
		t.Fatalf("flushed too early: %d", n)
	}
	set("Minecraft", "Minecraft 1.21")
	r.tick(3 * time.Second)
	apps := r.events.of(proto.KindApp)
	if len(apps) != 1 {
		t.Fatalf("app events = %d", len(apps))
	}
	d := data[proto.AppData](t, apps[0])
	if d.App != "chrome" || d.Title != "Docs" || d.Seconds < 15 || d.Seconds > 21 {
		t.Fatalf("app = %+v", d)
	}
	// a minute in one app is flushed without a change
	r.run(61 * time.Second)
	if n := len(r.events.of(proto.KindApp)); n != 2 {
		t.Fatalf("app events after a minute = %d", n)
	}
	if fg := r.e.View().Foreground; fg == nil || fg.App != "Minecraft" {
		t.Fatalf("view foreground = %+v", fg)
	}
}

func TestHealthShowsScreenPermissionProblem(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{})
	r.helper.set("kid", func(rep *ipc.Report) {
		rep.ScreenIssue = "Screen Recording permission missing"
	})
	r.tick(0)
	v := r.e.View()
	if v.ScreenOK || !v.HelperOK {
		t.Fatalf("health = %+v", v)
	}
	if len(v.Issues) != 1 || v.Issues[0] != "Screen Recording permission missing" {
		t.Fatalf("issues = %v", v.Issues)
	}
	// no helper at all
	delete(r.helper.status, "kid")
	r.tick(3 * time.Second)
	if v := r.e.View(); v.HelperOK {
		t.Fatal("helper reported OK although none is running")
	}
}

func TestForcedLockIsReportedAfterAFailedFirstAttempt(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{Locked: true})
	r.helper.lockErr = errors.New("helper not up yet")
	r.tick(0)
	r.helper.lockErr = nil
	r.helper.autoLock = true
	r.tick(6 * time.Second)
	evs := r.events.of(proto.KindSession)
	if len(evs) != 1 || data[proto.SessionData](t, evs[0]).State != "forced-lock" {
		t.Fatalf("session events = %d", len(evs))
	}
}

func TestScreenStreamingHonoursTTL(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{})
	ctx := context.Background()
	r.e.ScreenTick(ctx, r.now)
	if r.screens.n() != 0 {
		t.Fatal("streaming without being asked")
	}
	r.e.HandleCmd(proto.Cmd{Cmd: proto.CmdScreenOn, TTLSec: 10})
	if !r.e.View().ScreenOn {
		t.Fatal("ScreenOn not set")
	}
	for i := 0; i < 4; i++ {
		r.now = r.now.Add(2 * time.Second)
		r.e.ScreenTick(ctx, r.now)
	}
	if r.screens.n() != 4 {
		t.Fatalf("frames = %d", r.screens.n())
	}
	f := r.screens.frames[0]
	if f.W != 960 || len(f.JPEG) != 3 || f.TS == 0 {
		t.Fatalf("frame = %+v", f)
	}
	// renewed by repeating
	r.e.HandleCmd(proto.Cmd{Cmd: proto.CmdScreenOn, TTLSec: 10})
	r.now = r.now.Add(9 * time.Second)
	r.e.ScreenTick(ctx, r.now)
	if r.screens.n() != 5 {
		t.Fatalf("frames after renew = %d", r.screens.n())
	}
	// expires
	r.now = r.now.Add(3 * time.Second)
	r.e.ScreenTick(ctx, r.now)
	if r.screens.n() != 5 || r.e.View().ScreenOn {
		t.Fatalf("frame after expiry: %d", r.screens.n())
	}
	// off stops at once
	r.e.HandleCmd(proto.Cmd{Cmd: proto.CmdScreenOn, TTLSec: 100})
	r.e.HandleCmd(proto.Cmd{Cmd: proto.CmdScreenOff})
	r.e.ScreenTick(ctx, r.now)
	if r.screens.n() != 5 || r.e.View().ScreenOn {
		t.Fatal("screen_off ignored")
	}
}

func TestMessageCommandNotifiesActiveUser(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{})
	r.e.HandleCmd(proto.Cmd{Cmd: proto.CmdMessage, Text: "Dinner in five"})
	r.e.g.Wait()
	if got := r.helper.noteList(); len(got) != 1 || got[0] != "kid|Dinner in five" {
		t.Fatalf("notes = %v", got)
	}
	r.e.HandleCmd(proto.Cmd{Cmd: proto.CmdMessage, Text: ""})
	r.e.g.Wait()
	if len(r.helper.noteList()) != 1 {
		t.Fatal("empty message shown")
	}
	r.id.set("")
	r.e.HandleCmd(proto.Cmd{Cmd: proto.CmdMessage, Text: "anyone?"})
	r.e.g.Wait()
	if len(r.helper.noteList()) != 1 {
		t.Fatal("message with nobody signed in")
	}
}

func TestPolicyTypesStayInSync(t *testing.T) {
	// the enforcer relies on policy.EvaluateSchedule semantics for windows; guard the contract it assumes
	p := &proto.Profile{Schedule: week(proto.DayRule{From: "15:00", To: "20:00"})}
	if st := policy.EvaluateSchedule(p, time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC), 0); st.Allowed || st.Reason != "schedule" {
		t.Fatalf("schedule contract changed: %+v", st)
	}
}

func TestRunLoopTicksAndStops(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{Locked: true})
	r.build()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.e.Run(ctx); close(done) }()
	deadline := time.Now().Add(3 * time.Second)
	for r.helper.lockCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if r.helper.lockCount() == 0 {
		t.Fatal("Run did not enforce")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop")
	}
}
