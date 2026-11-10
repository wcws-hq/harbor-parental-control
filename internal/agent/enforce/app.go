package enforce

import (
	"time"

	"harbor/internal/agent/ipc"
	"harbor/internal/agent/throttle"
	"harbor/internal/proto"
)

const appFlush = time.Minute

type gates struct{ g *throttle.Gate }

func newGates() *gates { return &gates{g: throttle.New()} }

func (g *gates) allow(key string, ttl time.Duration, now time.Time) bool {
	return g.g.Allow(key, ttl, now)
}

// appAccum collects time spent in one foreground application.
type appAccum struct {
	user    string
	app     string
	titles  map[string]float64 // window title -> seconds
	seconds float64
	started time.Time
}

// trackApp folds one sample of the foreground window into app events. An event
// is sent when the app changes or after a minute. Time is only counted while
// the child is actually there (unlocked and not idle).
func (e *Enforcer) trackApp(now time.Time, dt time.Duration, user string, present bool, st ipc.Status, haveStatus bool) {
	if !present || !haveStatus || st.Foreground.App == "" {
		e.flushApp()
		return
	}
	fg := st.Foreground
	if e.app != nil && (e.app.app != fg.App || e.app.user != user) {
		e.flushApp()
	}
	if e.app == nil {
		e.app = &appAccum{user: user, app: fg.App, titles: map[string]float64{}, started: now}
	}
	e.app.seconds += dt.Seconds()
	if fg.Title != "" {
		e.app.titles[fg.Title] += dt.Seconds()
	}
	if now.Sub(e.app.started) >= appFlush {
		app, user := e.app.app, e.app.user
		e.flushApp()
		e.app = &appAccum{user: user, app: app, titles: map[string]float64{}, started: now}
	}
}

// flushApp sends the accumulated foreground time, if at least a second.
func (e *Enforcer) flushApp() {
	a := e.app
	e.app = nil
	if a == nil || a.seconds < 1 {
		return
	}
	title, best := "", -1.0
	for t, s := range a.titles {
		if s > best || (s == best && len(t) > len(title)) {
			title, best = t, s
		}
	}
	e.o.Events.Emit(proto.KindApp, a.user, proto.AppData{App: a.app, Title: title, Seconds: int(a.seconds + 0.5)})
}
