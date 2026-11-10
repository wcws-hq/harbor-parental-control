package helper

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"time"

	"harbor/internal/agent/ipc"
	"harbor/internal/agent/platform"
	"harbor/internal/proto"
)

type fakeSide struct {
	mu      sync.Mutex
	user    string
	locked  bool
	fg      proto.Foreground
	lockN   int
	notes   []string
	shotErr error
}

func (f *fakeSide) CurrentUser() string { return f.user }
func (f *fakeSide) IsLocked() (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.locked, nil
}
func (f *fakeSide) Foreground() (proto.Foreground, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fg, nil
}
func (f *fakeSide) LockScreen() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lockN++
	f.locked = true
	return nil
}
func (f *fakeSide) Screenshot(w, q int) ([]byte, int, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.shotErr != nil {
		return nil, 0, 0, f.shotErr
	}
	return []byte{0xff, 0xd8, byte(w / 100), byte(q), 0xff, 0xd9}, w, 540, nil
}
func (f *fakeSide) Notify(title, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notes = append(f.notes, title+"|"+text)
	return nil
}
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

type rig struct {
	srv    *ipc.Server
	addr   string
	cancel context.CancelFunc
	done   chan struct{}
	active string
}

func newRig(t *testing.T, active string, opts ...func(*ipc.Options)) *rig {
	t.Helper()
	r := &rig{active: active}
	o := ipc.Options{
		Active: func() string { return r.active },
	}
	for _, f := range opts {
		f(&o)
	}
	r.srv = ipc.NewServer(o)
	ln, err := ipc.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r.addr = ln.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	r.done = make(chan struct{})
	go func() { r.srv.Serve(ctx, ln); close(r.done) }()
	t.Cleanup(func() { cancel(); <-r.done })
	return r
}

func (r *rig) runHelper(t *testing.T, side platform.UserSide, nonce ...string) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	o := Options{Side: side, Addr: r.addr, ReportEvery: 50 * time.Millisecond}
	if len(nonce) > 0 {
		o.Nonce = nonce[0]
	}
	go func() {
		Run(ctx, o)
		close(done)
	}()
	stopped := false
	stop = func() {
		if !stopped {
			stopped = true
			cancel()
			<-done
		}
	}
	t.Cleanup(stop)
	return stop
}

func TestReportAndCommands(t *testing.T) {
	r := newRig(t, "ayaan")
	side := &fakeSide{user: "Ayaan", fg: proto.Foreground{App: "chrome", Title: "Docs"}}
	r.runHelper(t, side)

	waitFor(t, "report", func() bool { _, ok := r.srv.Status("ayaan"); return ok })
	st, _ := r.srv.Status("ayaan")
	if st.User != "ayaan" || st.Foreground.App != "chrome" || st.Foreground.Title != "Docs" {
		t.Fatalf("status = %+v", st.Report)
	}

	ctx := context.Background()
	if err := r.srv.Lock(ctx, "ayaan"); err != nil {
		t.Fatal(err)
	}
	if side.lockN != 1 {
		t.Fatalf("lock calls = %d", side.lockN)
	}
	// the lock screen's window is never reported: the helper hides the
	// foreground while locked (the lock state itself is the service's to read)
	side.mu.Lock()
	side.locked = true
	side.mu.Unlock()
	waitFor(t, "foreground withheld while locked", func() bool { s, _ := r.srv.Status("ayaan"); return s.Foreground.App == "" })

	if err := r.srv.Notify(ctx, "ayaan", "Harbor", "5 minutes left"); err != nil {
		t.Fatal(err)
	}
	if len(side.notes) != 1 || side.notes[0] != "Harbor|5 minutes left" {
		t.Fatalf("notes = %v", side.notes)
	}

	shot, err := r.srv.Screenshot(ctx, "ayaan", 960, 55)
	if err != nil || shot.W != 960 || shot.H != 540 || len(shot.JPEG) != 6 || shot.JPEG[3] != 55 {
		t.Fatalf("shot = %+v err=%v", shot, err)
	}

	side.mu.Lock()
	side.shotErr = platform.ErrPermission{What: "Screen Recording permission missing"}
	side.mu.Unlock()
	if _, err := r.srv.Screenshot(ctx, "ayaan", 960, 55); err == nil {
		t.Fatal("expected permission error")
	}
	waitFor(t, "screen issue", func() bool {
		s, _ := r.srv.Status("ayaan")
		return s.ScreenIssue == "Screen Recording permission missing"
	})
}

func TestNoHelperForOtherUser(t *testing.T) {
	r := newRig(t, "ayaan")
	if err := r.srv.Lock(context.Background(), "ayaan"); !errors.Is(err, ipc.ErrNoHelper) {
		t.Fatalf("err = %v", err)
	}
	side := &fakeSide{user: "parent"}
	r.runHelper(t, side)
	time.Sleep(300 * time.Millisecond)
	if _, ok := r.srv.Status("parent"); ok {
		t.Fatal("a helper for a user who is not at the console must not be accepted")
	}
	r.active = "parent"
	waitFor(t, "helper accepted after switch", func() bool { _, ok := r.srv.Status("parent"); return ok })
}

func TestSecondHelperStandsBy(t *testing.T) {
	r := newRig(t, "ayaan")
	a := &fakeSide{user: "ayaan"}
	stopA := r.runHelper(t, a)
	waitFor(t, "first helper", func() bool { _, ok := r.srv.Status("ayaan"); return ok })
	b := &fakeSide{user: "ayaan"}
	r.runHelper(t, b)
	time.Sleep(300 * time.Millisecond)
	if err := r.srv.Lock(context.Background(), "ayaan"); err != nil {
		t.Fatal(err)
	}
	if a.lockN != 1 || b.lockN != 0 {
		t.Fatalf("lock went to a=%d b=%d", a.lockN, b.lockN)
	}
	stopA()
	waitFor(t, "second helper takes over", func() bool {
		time.Sleep(100 * time.Millisecond)
		return r.srv.Lock(context.Background(), "ayaan") == nil && b.lockN == 1
	})
}

func TestServiceRestartIsSurvived(t *testing.T) {
	r := newRig(t, "ayaan")
	side := &fakeSide{user: "ayaan"}
	r.runHelper(t, side)
	waitFor(t, "report", func() bool { _, ok := r.srv.Status("ayaan"); return ok })
	r.cancel()
	<-r.done

	ln, err := ipc.Listen(r.addr)
	if err != nil {
		t.Skipf("port not reusable: %v", err)
	}
	r.srv = ipc.NewServer(ipc.Options{Active: func() string { return "ayaan" }})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.srv.Serve(ctx, ln); close(done) }()
	defer func() { cancel(); <-done }()
	waitFor(t, "helper reconnects", func() bool { _, ok := r.srv.Status("ayaan"); return ok })
	if err := r.srv.Lock(context.Background(), "ayaan"); err != nil {
		t.Fatal(err)
	}
}

func TestHelperPresentsTheLaunchNonce(t *testing.T) {
	// the operating system cannot say who owns the connection, so only a
	// helper the service started (it has the nonce) is believed
	unknownPeer := func(o *ipc.Options) {
		o.Peer = func(netip.AddrPort, netip.AddrPort) (string, error) { return "", platform.ErrPeerUnknown }
		o.Nonce = "launch-nonce"
	}
	r := newRig(t, "ayaan", unknownPeer)
	r.runHelper(t, &fakeSide{user: "ayaan"})
	time.Sleep(300 * time.Millisecond)
	if _, ok := r.srv.Status("ayaan"); ok {
		t.Fatal("a helper without the nonce was accepted")
	}
	r.runHelper(t, &fakeSide{user: "ayaan"}, "launch-nonce")
	waitFor(t, "helper with the nonce", func() bool { _, ok := r.srv.Status("ayaan"); return ok })
}
