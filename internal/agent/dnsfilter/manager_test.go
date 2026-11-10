package dnsfilter

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"harbor/internal/agent/state"
	"harbor/internal/proto"
)

// fakeSystem is the operating system's DNS setting.
type fakeSystem struct {
	mu          sync.Mutex
	on          bool // the system sends lookups to the filter
	sets        int
	restores    int
	setErr      error
	restoreFail int // this many restores fail, then they work
	onSet       func()
	onRestore   func()
}

func (s *fakeSystem) SetSystemDNS() error {
	s.mu.Lock()
	s.sets++
	err, hook := s.setErr, s.onSet
	if err == nil {
		s.on = true
	}
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	return err
}

func (s *fakeSystem) SystemDNSOK() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.on
}

func (s *fakeSystem) RestoreSystemDNS() error {
	s.mu.Lock()
	s.restores++
	hook := s.onRestore
	fail := s.restoreFail > 0
	if fail {
		s.restoreFail--
	} else {
		s.on = false
	}
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	if fail {
		return errors.New("restore failed")
	}
	return nil
}

func (s *fakeSystem) counts() (sets, restores int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sets, s.restores
}

func (s *fakeSystem) setOn(v bool) {
	s.mu.Lock()
	s.on = v
	s.mu.Unlock()
}

// mgrRig is a Manager running in front of a fake upstream, with short timings.
type mgrRig struct {
	t       *testing.T
	m       *Manager
	up      *upstream
	sys     *fakeSystem
	ev      *events
	changed atomic.Int32
	cancel  context.CancelFunc
	done    chan struct{}
}

type mgrOpts struct {
	addr       string
	retryAfter time.Duration
	probeEvery time.Duration
	noRun      bool
}

func newMgrRig(t *testing.T, o mgrOpts) *mgrRig {
	t.Helper()
	if o.addr == "" {
		o.addr = "127.0.0.1:0"
	}
	if o.retryAfter == 0 {
		o.retryAfter = 60 * time.Millisecond
	}
	if o.probeEvery == 0 {
		o.probeEvery = 30 * time.Millisecond
	}
	r := &mgrRig{t: t, up: newUpstream(t, nil), sys: &fakeSystem{}, ev: &events{}, done: make(chan struct{})}
	f := New(Config{
		Store:                 state.NewStore(t.TempDir()),
		Active:                func() string { return "kid" },
		Events:                r.ev,
		Upstreams:             func() ([]string, error) { return []string{r.up.addr}, nil },
		AllowLoopbackUpstream: true,
	})
	f.fw.fallback = nil
	f.fw.timeout = 200 * time.Millisecond
	r.m = NewManager(f, ManagerOptions{
		Addrs: []string{o.addr}, Sys: r.sys, Events: r.ev,
		Changed:    func() { r.changed.Add(1) },
		ProbeEvery: o.probeEvery, ReprobeAfter: 20 * time.Millisecond,
		RetryAfter: o.retryAfter, MaxRetry: o.retryAfter, StableAfter: time.Hour,
	})
	if o.noRun {
		close(r.done)
		return r
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	go func() { r.m.Run(ctx); close(r.done) }()
	t.Cleanup(r.stop)
	return r
}

// stop ends Run and waits for it.
func (r *mgrRig) stop() {
	if r.cancel != nil {
		r.cancel()
	}
	select {
	case <-r.done:
	case <-time.After(10 * time.Second):
		r.t.Error("manager did not stop")
	}
}

// addr is the address the filter listens on.
func (r *mgrRig) addr() string {
	r.m.opMu.Lock()
	defer r.m.opMu.Unlock()
	if r.m.srv == nil {
		return ""
	}
	return r.m.srv.Addr()
}

func (r *mgrRig) tampers() int { return len(r.ev.of(proto.KindTamper)) }

func TestSystemIsOnlyPointedAtAFilterThatAnswered(t *testing.T) {
	r := newMgrRig(t, mgrOpts{})
	var seenAtSet int
	r.sys.onSet = func() { seenAtSet = r.up.total() }
	r.up.down.Store(true)

	// no upstream answers: the filter runs but the system is left alone
	waitFor(t, "a failed probe", func() bool { return r.m.Issue() != "" })
	time.Sleep(150 * time.Millisecond)
	if sets, _ := r.sys.counts(); sets != 0 || r.m.Active() {
		t.Fatalf("sets = %d active = %v, nothing may be switched before a probe passes", sets, r.m.Active())
	}
	if !strings.Contains(r.m.Issue(), "could not get an answer") {
		t.Fatalf("issue = %q", r.m.Issue())
	}

	r.up.down.Store(false)
	waitFor(t, "enabled", r.m.Active)
	sets, restores := r.sys.counts()
	if sets != 1 || restores != 0 {
		t.Fatalf("sets %d restores %d", sets, restores)
	}
	if seenAtSet < 2 {
		t.Fatalf("the upstream had seen %d queries when the system was switched, want the probe's UDP and TCP", seenAtSet)
	}
	if r.m.Issue() != "" || r.tampers() != 0 {
		t.Fatalf("issue %q tampers %d after a clean start", r.m.Issue(), r.tampers())
	}
	waitFor(t, "state change callback", func() bool { return r.changed.Load() >= 1 })
}

func TestFailOpenAfterTwoFailedProbesThenRecovers(t *testing.T) {
	r := newMgrRig(t, mgrOpts{})
	waitFor(t, "enabled", r.m.Active)

	r.up.down.Store(true)
	waitFor(t, "system DNS restored", func() bool { _, rs := r.sys.counts(); return rs >= 1 })
	waitFor(t, "inactive", func() bool { return !r.m.Active() })
	if r.sys.SystemDNSOK() {
		t.Fatal("the system must not point at a filter that stopped answering")
	}
	if !strings.Contains(r.m.Issue(), "switched off") {
		t.Fatalf("issue = %q", r.m.Issue())
	}
	if r.tampers() != 1 {
		t.Fatalf("tamper events = %d, want exactly one", r.tampers())
	}
	var td proto.TamperData
	if raw := r.ev.of(proto.KindTamper)[0]; raw.user != "" {
		t.Fatalf("tamper user = %q", raw.user)
	} else {
		td = decodeTamper(t, raw)
	}
	if !strings.Contains(td.Detail, "DNS filter") {
		t.Fatalf("detail = %q", td.Detail)
	}

	// the filter heals: enabling is retried and succeeds, with no new alarm
	r.up.down.Store(false)
	waitFor(t, "re-enabled", r.m.Active)
	if sets, _ := r.sys.counts(); sets != 2 {
		t.Fatalf("sets = %d, want 2", sets)
	}
	if r.m.Issue() != "" || r.tampers() != 1 {
		t.Fatalf("issue %q tampers %d after recovery", r.m.Issue(), r.tampers())
	}
	if r.changed.Load() < 3 {
		t.Fatalf("changed fired %d times, want on, off and on", r.changed.Load())
	}
}

func TestOneFailedProbeDoesNotRestore(t *testing.T) {
	r := newMgrRig(t, mgrOpts{probeEvery: 50 * time.Millisecond})
	waitFor(t, "enabled", r.m.Active)
	before := r.up.total()

	// swallow both probe names once: one failed probe, then service resumes
	r.up.drop.Store(2)
	waitFor(t, "the failed probe", func() bool { return r.up.total() >= before+2 })
	waitFor(t, "probing continues", func() bool { return r.up.total() >= before+6 })
	if _, restores := r.sys.counts(); restores != 0 || !r.m.Active() {
		t.Fatalf("restores %d active %v: a single failed probe must not switch the filter off", restores, r.m.Active())
	}
}

func TestStaleSystemSettingIsRestoredWhenTheFilterCannotRun(t *testing.T) {
	r := newMgrRig(t, mgrOpts{noRun: true})
	r.sys.setOn(true) // left behind by a previous run that was killed
	r.up.down.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.m.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	waitFor(t, "stale setting restored", func() bool { _, rs := r.sys.counts(); return rs >= 1 })
	if r.sys.SystemDNSOK() {
		t.Fatal("the system still points at a filter that does not work")
	}
	if sets, _ := r.sys.counts(); sets != 0 {
		t.Fatalf("sets = %d", sets)
	}
}

func TestBindFailureKeepsTheSystemAloneAndRetries(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	r := newMgrRig(t, mgrOpts{addr: taken.Addr().String()})

	waitFor(t, "start-up issue", func() bool { return strings.HasPrefix(r.m.Issue(), "DNS filter could not start: ") })
	time.Sleep(200 * time.Millisecond) // several retries
	if sets, _ := r.sys.counts(); sets != 0 || r.m.Active() {
		t.Fatalf("sets %d active %v: the system must never be switched without a filter", sets, r.m.Active())
	}
	if r.tampers() != 0 {
		t.Fatal("not being able to start is reported as an issue, not as tampering")
	}

	taken.Close() // whoever held the port lets go
	waitFor(t, "enabled after the port came free", r.m.Active)
	if r.m.Issue() != "" {
		t.Fatalf("issue = %q", r.m.Issue())
	}
}

func TestShutdownRestoresBeforeTheSocketsClose(t *testing.T) {
	r := newMgrRig(t, mgrOpts{})
	waitFor(t, "enabled", r.m.Active)
	addr := r.addr()
	var answering atomic.Bool
	r.sys.onRestore = func() { answering.Store(probe(context.Background(), addr, r.m.f.probeKey) == nil) }

	r.cancel()
	<-r.done
	if _, restores := r.sys.counts(); restores < 1 {
		t.Fatal("shutdown did not restore the system DNS")
	}
	if !answering.Load() {
		t.Fatal("the filter was already gone when the settings were restored: lookups would fail in between")
	}
	if r.m.Active() || r.sys.SystemDNSOK() {
		t.Fatal("still active after shutdown")
	}
	if l, err := net.Listen("tcp", addr); err != nil {
		t.Fatalf("the filter's port is still held: %v", err)
	} else {
		l.Close()
	}
}

func TestShutdownWithoutEverTouchingTheSystemChangesNothing(t *testing.T) {
	r := newMgrRig(t, mgrOpts{})
	r.up.down.Store(true)
	waitFor(t, "a failed probe", func() bool { return r.m.Issue() != "" })
	r.stop()
	if sets, restores := r.sys.counts(); sets != 0 || restores != 0 {
		t.Fatalf("sets %d restores %d, the system was never touched", sets, restores)
	}
}

func TestDeadListenerIsFailOpenAtOnce(t *testing.T) {
	r := newMgrRig(t, mgrOpts{probeEvery: time.Hour})
	waitFor(t, "enabled", r.m.Active)

	r.m.opMu.Lock()
	r.m.srv.udp[0].Close() // the socket dies underneath the filter
	r.m.opMu.Unlock()

	waitFor(t, "restore", func() bool { _, rs := r.sys.counts(); return rs >= 1 })
	waitFor(t, "inactive", func() bool { return !r.m.Active() })
	if r.tampers() != 1 {
		t.Fatalf("tamper events = %d", r.tampers())
	}
	// it binds again and is switched back on
	waitFor(t, "re-enabled", r.m.Active)
	if sets, _ := r.sys.counts(); sets != 2 {
		t.Fatalf("sets = %d", sets)
	}
}

func TestSetSystemDNSFailureLeavesTheFilterInactive(t *testing.T) {
	r := newMgrRig(t, mgrOpts{noRun: true})
	r.sys.setErr = errors.New("access denied")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.m.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	waitFor(t, "failed attempt", func() bool { sets, rs := r.sys.counts(); return sets >= 1 && rs >= 1 })
	if r.m.Active() || !strings.Contains(r.m.Issue(), "could not change the system DNS") {
		t.Fatalf("active %v issue %q", r.m.Active(), r.m.Issue())
	}
	r.sys.mu.Lock()
	r.sys.setErr = nil
	r.sys.mu.Unlock()
	waitFor(t, "enabled once allowed", r.m.Active)
}

func TestFailedRestoreIsRetriedWithoutWaitingForTheBackoff(t *testing.T) {
	// the back-off is 5 s; three failed restores would need 15 s
	r := newMgrRig(t, mgrOpts{retryAfter: 5 * time.Second})
	waitFor(t, "enabled", r.m.Active)
	r.sys.mu.Lock()
	r.sys.restoreFail = 3
	r.sys.mu.Unlock()

	r.up.down.Store(true)
	waitFor(t, "restore finally worked", func() bool {
		_, rs := r.sys.counts()
		return rs >= 4 && !r.sys.SystemDNSOK()
	})
	if r.m.Active() {
		t.Fatal("must be inactive")
	}
}

func TestReapplyChecksTheFilterFirst(t *testing.T) {
	r := newMgrRig(t, mgrOpts{probeEvery: time.Hour})
	if err := r.m.Reapply(); err == nil {
		// the filter may already be active here; only an inactive one must refuse
		if !r.m.Active() {
			t.Fatal("Reapply must refuse while the filter is not active")
		}
	}
	waitFor(t, "enabled", r.m.Active)

	r.sys.setOn(false) // someone changed the DNS setting
	if err := r.m.Reapply(); err != nil {
		t.Fatal(err)
	}
	if !r.sys.SystemDNSOK() {
		t.Fatal("the setting was not put back")
	}
	sets, _ := r.sys.counts()

	// when the filter does not answer, the setting is never put in front of it
	r.sys.setOn(false)
	r.up.down.Store(true)
	if err := r.m.Reapply(); err == nil {
		t.Fatal("Reapply must fail while the filter does not answer")
	}
	if after, _ := r.sys.counts(); after != sets || r.sys.SystemDNSOK() {
		t.Fatal("the system was pointed at a filter that does not answer")
	}
}

func TestRetryBackoffGrowsAndIsCapped(t *testing.T) {
	r := newMgrRig(t, mgrOpts{noRun: true})
	r.m.o.RetryAfter, r.m.o.MaxRetry = time.Minute, 10*time.Minute
	r.m.backoff = time.Minute
	var got []time.Duration
	for range 6 {
		got = append(got, r.m.nextBackoff())
	}
	want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 10 * time.Minute, 10 * time.Minute}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("backoff = %v, want %v", got, want)
		}
	}
	// good service resets it
	r.m.enabledAt = time.Now().Add(-time.Hour)
	r.m.o.StableAfter = 5 * time.Minute
	if d := r.m.afterFailure(); d != time.Minute {
		t.Fatalf("after a long healthy period the first retry is %v, want 1m", d)
	}
}

func TestEveryFailOpenIsReported(t *testing.T) {
	r := newMgrRig(t, mgrOpts{noRun: true})
	r.m.failOpen("test")
	r.m.failOpen("test")
	if r.tampers() != 2 {
		t.Fatalf("tamper events = %d, want one for each time the filter was switched off", r.tampers())
	}
}

func TestFloodOfLookupsDoesNotSwitchTheFilterOff(t *testing.T) {
	r := newMgrRig(t, mgrOpts{probeEvery: 20 * time.Millisecond})
	waitFor(t, "enabled", r.m.Active)
	fillSem(r.m.f.sem)
	defer drainSem(r.m.f.sem)
	// many probe rounds go by while ordinary queries have no capacity left
	time.Sleep(500 * time.Millisecond)
	if !r.m.Active() || r.m.Issue() != "" {
		t.Fatalf("a full filter was switched off: active=%v issue=%q", r.m.Active(), r.m.Issue())
	}
	if _, restores := r.sys.counts(); restores != 0 {
		t.Fatalf("the system DNS was restored %d times while only ordinary queries were shed", restores)
	}
}
