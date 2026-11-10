// Package enforce is the part of the agent that watches the person at the
// computer: it counts usage, applies schedules, daily limits and parent locks,
// warns before time runs out, records sessions and foreground apps,
// and streams the screen when the phone asks for it.
//
// Everything runs from Tick(now), which the service calls every few seconds.
// All time comes from the argument, so tests drive it with a fake clock.
package enforce

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"harbor/internal/agent/ipc"
	"harbor/internal/agent/platform"
	"harbor/internal/agent/safego"
	"harbor/internal/agent/state"
	"harbor/internal/policy"
	"harbor/internal/proto"
)

const (
	// TickEvery is how often the service calls Tick.
	TickEvery = 3 * time.Second

	idleLimit      = 120 // seconds without input before the child counts as away
	relockGap      = 4 * time.Second
	forcedLockGap  = 30 * time.Second
	usageFlush     = time.Minute
	usagePersist   = 15 * time.Second
	maxDT          = 10 * time.Second
	screenEvery    = 2 * time.Second
	screenWidth    = 960
	screenQuality  = 55
	screenDefTTL   = 30
	screenMinTTL   = 5
	screenMaxTTL   = 120
	messageMax     = 280
	messageTitle   = "Message from your parent"
	noticeTitle    = "Harbor"
	usageFileName  = "usage.json"
	warnNoneYet    = 16 // minutes; larger than every threshold
	notifyDeadline = 10 * time.Second

	// helperMissingLimit is how long the helper may be silent before the
	// service enforces by itself and tells the parent.
	helperMissingLimit = 20 * time.Second
	// lockMissLimit is how many lock requests may leave the session unlocked
	// before the service stops relying on the helper.
	lockMissLimit = 2
	// forceGap spaces the service's own lock attempts, so a disconnect has time
	// to take effect.
	forceGap = 10 * time.Second
	// endWindow is how long after the service locked a session it ends the
	// session instead, should the person unlock it again.
	endWindow = 10 * time.Minute
	// restartGap spaces attempts to replace a missing helper.
	restartGap = time.Minute
	// tamperGap spaces repeated tamper events of one kind.
	tamperGap = 10 * time.Minute

	helperMissingIssue = "The Harbor helper is not running in the signed-in session"
	sessionStateIssue  = "Cannot read the lock state of the session from the operating system"
)

var warnLevels = []int{15, 5, 1}

// Helper is what the enforcer needs from the per-user helper channel. The IPC
// server implements it.
type Helper interface {
	Status(user string) (ipc.Status, bool)
	Lock(ctx context.Context, user string) error
	Notify(ctx context.Context, user, title, text string) error
	Screenshot(ctx context.Context, user string, maxWidth, quality int) (ipc.Shot, error)
}

// System is what the enforcer needs from the operating system. It is the
// service's own view: nothing a helper reports counts as lock or idle state.
type System interface {
	SessionState(user string) (platform.SessionState, error)
	ForceLock(user string, level platform.ForceLevel) error
	RestartHelper(user string) error
}

// Identity is the cached console user and session list.
type Identity interface {
	Active() string
	Sessions() []proto.Session
}

// ScreenSink receives screenshot frames for the phone.
type ScreenSink interface {
	SendScreen(proto.Screen) error
}

// Options wires an Enforcer.
type Options struct {
	Store    *state.Store
	Identity Identity
	Helper   Helper
	// Sys is the operating system as the service sees it: the lock and idle
	// state of the console session, and the means to lock it without a helper.
	Sys     System
	Events  state.Emitter
	Screens ScreenSink
	// Dir is where usage.json lives.
	Dir string
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

type usageFile struct {
	Day     string         `json:"day"`
	Seconds map[string]int `json:"seconds"`
}

type userState struct {
	frac       float64 // seconds not yet added to the whole-second counter
	unreported int     // seconds not yet sent in a usage event

	lastLock   time.Time
	lastForced map[string]time.Time

	warnLevel int // smallest threshold already announced, in minutes
	bonusDay  string
	bonusMin  int

	// The helper is missing, and the service locks the session itself, when
	// the helper has not reported since helperGone (zero while it reports).
	helperGone    time.Time
	helperAlertAt time.Time // last tamper event about the missing helper
	lastRestart   time.Time
	// lockPending is set when a lock was requested and the session had not
	// been seen locked since; lockMisses counts requests that left it unlocked.
	lockPending bool
	lockMisses  int
	lastForce   time.Time
	softAt      time.Time // the service last locked the session at this time
}

// View is the enforcer's contribution to the device state.
type View struct {
	Sessions     []proto.Session
	ActiveUser   string
	Locked       bool
	LockReason   string
	IdleSec      int
	Foreground   *proto.Foreground
	UsedTodaySec map[string]int
	ScreenOn     bool
	HelperOK     bool
	ScreenOK     bool
	Issues       []string
}

// Enforcer applies the policy to the active user.
type Enforcer struct {
	o  Options
	g  safego.Group
	gt *gates

	mu             sync.Mutex
	usage          usageFile
	usageDirty     bool
	lastPersist    time.Time
	lastUsageFlush time.Time
	last           time.Time // time of the previous Tick
	users          map[string]*userState
	prevSess       map[string]string // user -> state at the previous tick, nil before the first
	app            *appAccum
	screenTill     time.Time
	view           View
}

// New loads the usage counters and returns an Enforcer.
func New(o Options) (*Enforcer, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	e := &Enforcer{o: o, users: map[string]*userState{}, gt: newGates()}
	e.lastUsageFlush = o.Now()
	if err := e.loadUsage(); err != nil {
		slog.Warn("usage counters unreadable, starting from zero", "err", err)
	}
	return e, nil
}

func (e *Enforcer) usagePath() string { return filepath.Join(e.o.Dir, usageFileName) }

func (e *Enforcer) loadUsage() error {
	e.usage = usageFile{Seconds: map[string]int{}}
	b, err := os.ReadFile(e.usagePath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var u usageFile
	if err := json.Unmarshal(b, &u); err != nil {
		return err
	}
	if u.Seconds == nil {
		u.Seconds = map[string]int{}
	}
	e.usage = u
	return nil
}

func (e *Enforcer) persistLocked(now time.Time) {
	b, _ := json.Marshal(e.usage)
	tmp := e.usagePath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		slog.Warn("cannot save usage counters", "err", err)
		return
	}
	if err := os.Rename(tmp, e.usagePath()); err != nil {
		slog.Warn("cannot save usage counters", "err", err)
		return
	}
	e.usageDirty = false
	e.lastPersist = now
}

// Run drives the enforcer until ctx ends, then flushes what is buffered.
func (e *Enforcer) Run(ctx context.Context) {
	var g safego.Group
	g.Loop(ctx, "enforce-screen", func(ctx context.Context) {
		t := time.NewTicker(screenEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				e.ScreenTick(ctx, e.o.Now())
			}
		}
	})
	g.Loop(ctx, "enforce-tick", func(ctx context.Context) {
		t := time.NewTicker(TickEvery)
		defer t.Stop()
		sub := e.o.Store.Subscribe()
		e.Tick(e.o.Now())
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				e.Tick(e.o.Now())
			case <-sub:
				e.Tick(e.o.Now())
			}
		}
	})
	g.Wait()
	e.g.Wait()
	e.Close()
}

// Close flushes buffered events and saves the counters.
func (e *Enforcer) Close() {
	now := e.o.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.flushApp()
	e.flushUsageLocked(now)
	e.persistLocked(now)
}

// View returns the latest picture for the device state.
func (e *Enforcer) View() View {
	now := e.o.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	v := e.view
	v.ScreenOn = now.Before(e.screenTill)
	v.Sessions = append([]proto.Session(nil), v.Sessions...)
	used := make(map[string]int, len(e.usage.Seconds))
	for u, s := range e.usage.Seconds {
		used[u] = s
	}
	v.UsedTodaySec = used
	return v
}

// UsedToday returns the active seconds user has used today.
func (e *Enforcer) UsedToday(user string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.usage.Seconds[user]
}

// action is work done after the lock is released, because helper calls can
// take seconds.
type action func()

// osView is the operating system's own account of the console session.
type osView struct {
	known bool // false when the operating system could not be asked
	platform.SessionState
}

// Tick runs one enforcement pass.
func (e *Enforcer) Tick(now time.Time) {
	snap := e.o.Store.Snapshot()
	active := e.o.Identity.Active()
	sessions := e.o.Identity.Sessions()
	var st ipc.Status
	haveStatus := false
	var osv osView
	if active != "" {
		st, haveStatus = e.o.Helper.Status(active)
		if ss, err := e.o.Sys.SessionState(active); err == nil {
			osv = osView{known: true, SessionState: ss}
		} else if e.gt.allow("sessionstate|"+active, time.Minute, now) {
			slog.Warn("cannot read the session state from the operating system", "user", active, "err", err)
		}
	}

	e.mu.Lock()
	acts := e.tickLocked(now, snap, active, sessions, st, haveStatus, osv)
	e.mu.Unlock()
	for _, a := range acts {
		a()
	}
}

func (e *Enforcer) userLocked(u string) *userState {
	us := e.users[u]
	if us == nil {
		us = &userState{warnLevel: warnNoneYet, lastForced: map[string]time.Time{}}
		e.users[u] = us
	}
	return us
}

// resetEnforcement forgets what was tracked about a missing helper and failed
// locks, for a user who is no longer the monitored person at the console.
func (us *userState) resetEnforcement() {
	us.helperGone, us.helperAlertAt = time.Time{}, time.Time{}
	us.lockPending, us.lockMisses = false, 0
	us.softAt = time.Time{}
}

func (e *Enforcer) tickLocked(now time.Time, snap *state.Snapshot, active string, sessions []proto.Session, st ipc.Status, haveStatus bool, osv osView) []action {
	var acts []action
	local := snap.In(now)
	day := local.Format("2006-01-02")

	var dt time.Duration
	if !e.last.IsZero() {
		dt = min(max(now.Sub(e.last), 0), maxDT)
	}
	e.last = now

	if e.usage.Day != day {
		e.flushUsageLocked(now)
		e.flushApp()
		e.usage = usageFile{Day: day, Seconds: map[string]int{}}
		for _, us := range e.users {
			us.frac, us.warnLevel = 0, warnNoneYet
		}
		e.persistLocked(now)
	}

	// Effective state of every session. The console user's lock state is the
	// operating system's; what the helper reports about locking is not used.
	eff := make(map[string]string, len(sessions))
	for i := range sessions {
		s := &sessions[i]
		if s.User == active && osv.known && s.State != "disconnected" && osv.Locked {
			s.State = "locked"
		}
		eff[s.User] = s.State
	}
	e.sessionEvents(snap, eff, sessions)

	prof := snap.ProfileFor(active)
	unlocked := active != "" && eff[active] == "active"
	view := View{
		Sessions: sessions, ActiveUser: active, Locked: active != "" && eff[active] == "locked",
		IdleSec: osv.IdleSec, HelperOK: active == "" || haveStatus, ScreenOK: true,
	}
	if active != "" && !osv.known {
		view.Issues = append(view.Issues, sessionStateIssue)
	}
	if haveStatus {
		if !osv.Locked && (st.Foreground.App != "" || st.Foreground.Title != "") {
			fg := st.Foreground
			view.Foreground = &fg
		}
		view.ScreenOK = st.ScreenIssue == ""
		view.Issues = append(view.Issues, st.Issues...)
		if st.ScreenIssue != "" {
			view.Issues = append(view.Issues, st.ScreenIssue)
		}
	}

	// Whatever was tracked for people who are not at the console, or not
	// monitored, no longer applies.
	for u, us := range e.users {
		if u != active || prof == nil {
			us.resetEnforcement()
		}
	}
	if prof == nil {
		// nobody monitored at the console: nothing to enforce or record
		e.flushApp()
		e.maybeFlushUsage(now)
		e.maybePersist(now)
		e.view = view
		return acts
	}

	us := e.userLocked(active)
	away := osv.known && osv.IdleSec >= idleLimit
	if unlocked && !away {
		us.frac += dt.Seconds()
		if whole := int(us.frac); whole > 0 {
			us.frac -= float64(whole)
			e.usage.Seconds[active] += whole
			us.unreported += whole
			e.usageDirty = true
		}
	}
	used := e.usage.Seconds[active]

	sched := policy.EvaluateSchedule(prof, local, used)
	reason := ""
	switch {
	case prof.Locked:
		reason = "parent"
	case !sched.Allowed:
		reason = sched.Reason
	}
	view.LockReason = reason

	helperMissing := false
	if haveStatus {
		us.helperGone, us.helperAlertAt = time.Time{}, time.Time{}
	} else {
		if us.helperGone.IsZero() {
			us.helperGone = now
		}
		helperMissing = now.Sub(us.helperGone) > helperMissingLimit
	}
	if helperMissing {
		view.Issues = append(view.Issues, helperMissingIssue)
		acts = append(acts, e.helperMissingLocked(us, active, now)...)
	}

	if reason == "" {
		us.softAt = time.Time{}
	}
	needLock := reason != "" && unlocked
	if !needLock {
		us.lockPending, us.lockMisses = false, 0
	} else {
		if us.lockPending && now.Sub(us.lastLock) >= relockGap {
			// the last attempt, answered or not, left the session unlocked
			us.lockMisses++
			us.lockPending = false
		}
		// Only an operating system that says "unlocked" can show the helper's
		// locking does not work; when it cannot say, the helper keeps trying.
		fallback := osv.known && (helperMissing || us.lockMisses >= lockMissLimit)
		switch {
		case fallback:
			if !helperMissing && e.gt.allow("fallback|"+active, tamperGap, now) {
				e.o.Events.Emit(proto.KindTamper, active, proto.TamperData{Detail: "The Harbor helper did not lock the screen when asked, so Harbor locked it itself"})
			}
			if now.Sub(us.lastForce) >= forceGap {
				acts = append(acts, e.forceAction(us, active, reason, now))
			}
		case haveStatus && now.Sub(us.lastLock) >= relockGap:
			us.lastLock = now
			us.lockPending = true
			acts = append(acts, e.helperLockAction(us, active, reason, now))
		}
	}

	if reason == "" && unlocked {
		acts = append(acts, e.warnings(us, prof, active, local, sched, now)...)
	}

	e.trackApp(now, dt, active, unlocked && !away, st, haveStatus)

	e.maybeFlushUsage(now)
	e.maybePersist(now)
	e.view = view
	return acts
}

// helperLockAction asks the helper to lock the screen. Only a lock that
// happened counts towards the report throttle.
func (e *Enforcer) helperLockAction(us *userState, active, reason string, now time.Time) action {
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), notifyDeadline)
		defer cancel()
		if err := e.o.Helper.Lock(ctx, active); err != nil {
			if e.gt.allow("lockfail|"+active, time.Minute, now) {
				slog.Warn("cannot lock the screen", "user", active, "err", err)
			}
			return
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		e.reportForcedLocked(us, active, reason, now)
	}
}

// forceAction locks the session from the service, without the helper. The
// first time in a violation it locks; when the person comes back within
// endWindow it ends the session.
func (e *Enforcer) forceAction(us *userState, active, reason string, now time.Time) action {
	level := platform.ForceLock
	if !us.softAt.IsZero() && now.Sub(us.softAt) < endWindow {
		level = platform.ForceEnd
	} else {
		us.softAt = now
	}
	us.lastForce = now
	return func() {
		if err := e.o.Sys.ForceLock(active, level); err != nil {
			if e.gt.allow("forcefail|"+active, time.Minute, now) {
				slog.Warn("cannot lock the session from the service", "user", active, "err", err)
			}
			return
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		if level == platform.ForceEnd {
			e.o.Events.Emit(proto.KindTamper, active, proto.TamperData{Detail: "Harbor signed " + active + " out because the screen was unlocked again after Harbor had locked it"})
			return
		}
		e.reportForcedLocked(us, active, reason, now)
	}
}

// reportForcedLocked emits the forced-lock event at most once per forcedLockGap
// per reason. Caller holds e.mu.
func (e *Enforcer) reportForcedLocked(us *userState, active, reason string, now time.Time) {
	if now.Sub(us.lastForced[reason]) < forcedLockGap {
		return
	}
	us.lastForced[reason] = now
	e.o.Events.Emit(proto.KindSession, active, proto.SessionData{State: "forced-lock", Why: reason})
}

// helperMissingLocked reports a helper that has been gone for too long and
// tries to replace it. Caller holds e.mu.
func (e *Enforcer) helperMissingLocked(us *userState, active string, now time.Time) []action {
	if us.helperAlertAt.IsZero() || now.Sub(us.helperAlertAt) >= tamperGap {
		us.helperAlertAt = now
		e.o.Events.Emit(proto.KindTamper, active, proto.TamperData{Detail: "The Harbor helper is not running for " + active + ". Harbor enforces time limits itself, but cannot show messages or the screen until it is back"})
	}
	if now.Sub(us.lastRestart) < restartGap {
		return nil
	}
	us.lastRestart = now
	return []action{func() {
		if err := e.o.Sys.RestartHelper(active); err != nil && e.gt.allow("restart|"+active, time.Minute, now) {
			slog.Warn("cannot restart the helper", "user", active, "err", err)
		}
	}}
}

// sessionEvents records login, logout, lock and unlock for monitored users by
// comparing against the previous tick. The first tick only seeds the state.
func (e *Enforcer) sessionEvents(snap *state.Snapshot, eff map[string]string, sessions []proto.Session) {
	prev := e.prevSess
	e.prevSess = eff
	if prev == nil {
		return
	}
	users := map[string]bool{}
	for u := range prev {
		users[u] = true
	}
	for u := range eff {
		users[u] = true
	}
	for u := range users {
		if snap.ProfileFor(u) == nil {
			continue
		}
		was, now := prev[u], eff[u]
		if was == "disconnected" {
			was = ""
		}
		if now == "disconnected" {
			now = ""
		}
		var ev string
		switch {
		case was == now:
			continue
		case was == "" && now != "":
			ev = "login"
		case was != "" && now == "":
			ev = "logout"
		case now == "locked":
			ev = "lock"
		case now == "active":
			ev = "unlock"
		}
		if ev != "" {
			e.o.Events.Emit(proto.KindSession, u, proto.SessionData{State: ev})
		}
	}
}

// warnings announces remaining time at 15, 5 and 1 minutes (once each) and
// tells the child when the parent added time.
func (e *Enforcer) warnings(us *userState, prof *proto.Profile, user string, local time.Time, sched policy.ScheduleStatus, now time.Time) []action {
	var acts []action

	today := local.Format("2006-01-02")
	bonus := 0
	if prof.BonusDate == today {
		bonus = prof.BonusMinutes
	}
	if us.bonusDay != today {
		us.bonusDay, us.bonusMin = today, bonus
	} else if bonus > us.bonusMin {
		added := bonus - us.bonusMin
		acts = append(acts, e.notify(user, noticeTitle, timeAddedText(added), func(ok bool) {
			if ok {
				us.bonusMin = bonus
			}
		}))
	} else {
		us.bonusMin = bonus
	}

	if sched.SecondsLeft < 0 {
		us.warnLevel = warnNoneYet
		return acts
	}
	left := sched.SecondsLeft
	if left > warnLevels[0]*60 {
		us.warnLevel = warnNoneYet
		return acts
	}
	level := 0
	for _, l := range warnLevels {
		if left <= l*60 {
			level = l
		}
	}
	if level != 0 && level < us.warnLevel {
		acts = append(acts, e.notify(user, noticeTitle, warnText(level), func(ok bool) {
			if ok && level < us.warnLevel {
				us.warnLevel = level
			}
		}))
	}
	return acts
}

// askMoreText tells the child how to ask for more time.
const askMoreText = " To ask for more time, open harbor.help in your browser."

func warnText(minutes int) string {
	if minutes == 1 {
		return "Less than 1 minute of computer time left. Please save your work." + askMoreText
	}
	return fmt.Sprintf("Less than %d minutes of computer time left.", minutes) + askMoreText
}

func timeAddedText(min int) string {
	if min == 1 {
		return "Your parent added 1 more minute for today."
	}
	return fmt.Sprintf("Your parent added %d more minutes for today.", min)
}

// notify returns an action that shows a message and then reports success under
// the lock.
func (e *Enforcer) notify(user, title, text string, done func(ok bool)) action {
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), notifyDeadline)
		defer cancel()
		err := e.o.Helper.Notify(ctx, user, title, text)
		if err != nil {
			slog.Debug("cannot show message", "user", user, "err", err)
		}
		if done != nil {
			e.mu.Lock()
			done(err == nil)
			e.mu.Unlock()
		}
	}
}

// HandleCmd runs a command from the parent's phone.
func (e *Enforcer) HandleCmd(c proto.Cmd) {
	switch c.Cmd {
	case proto.CmdMessage:
		text := truncate(c.Text, messageMax)
		if text == "" {
			return
		}
		user := e.o.Identity.Active()
		if user == "" {
			return
		}
		e.g.Go("enforce-message", e.notify(user, messageTitle, text, nil))
	case proto.CmdScreenOn:
		ttl := c.TTLSec
		if ttl == 0 {
			ttl = screenDefTTL
		}
		ttl = min(max(ttl, screenMinTTL), screenMaxTTL)
		e.mu.Lock()
		e.screenTill = e.o.Now().Add(time.Duration(ttl) * time.Second)
		e.mu.Unlock()
	case proto.CmdScreenOff:
		e.mu.Lock()
		e.screenTill = time.Time{}
		e.mu.Unlock()
	}
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// ScreenTick sends one screenshot frame when live view is on.
func (e *Enforcer) ScreenTick(ctx context.Context, now time.Time) {
	e.mu.Lock()
	on := now.Before(e.screenTill)
	e.mu.Unlock()
	user := e.o.Identity.Active()
	if !on || user == "" {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	shot, err := e.o.Helper.Screenshot(cctx, user, screenWidth, screenQuality)
	if err != nil {
		if e.gt.allow("shotfail|"+user, time.Minute, now) {
			slog.Debug("screenshot failed", "user", user, "err", err)
		}
		return
	}
	if err := e.o.Screens.SendScreen(proto.Screen{TS: now.UnixMilli(), W: shot.W, H: shot.H, JPEG: shot.JPEG}); err != nil {
		slog.Debug("cannot send screenshot", "err", err)
	}
}

// ------------------------------------------------------------------ usage

func (e *Enforcer) maybeFlushUsage(now time.Time) {
	if now.Sub(e.lastUsageFlush) >= usageFlush {
		e.flushUsageLocked(now)
	}
}

func (e *Enforcer) flushUsageLocked(now time.Time) {
	e.lastUsageFlush = now
	for u, us := range e.users {
		if us.unreported > 0 {
			e.o.Events.Emit(proto.KindUsage, u, proto.UsageData{Seconds: us.unreported})
			us.unreported = 0
		}
	}
}

func (e *Enforcer) maybePersist(now time.Time) {
	if e.usageDirty && now.Sub(e.lastPersist) >= usagePersist {
		e.persistLocked(now)
	}
}
