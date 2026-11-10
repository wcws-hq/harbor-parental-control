package enforce

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"harbor/internal/agent/ipc"
	"harbor/internal/agent/platform"
	"harbor/internal/proto"
)

func tamperDetails(t *testing.T, r *rig) []string {
	t.Helper()
	var out []string
	for _, e := range r.events.of(proto.KindTamper) {
		out = append(out, data[proto.TamperData](t, e).Detail)
	}
	return out
}

func (r *rig) noHelper() {
	r.helper.mu.Lock()
	delete(r.helper.status, "kid")
	r.helper.mu.Unlock()
	r.helper.lockErr = ipc.ErrNoHelper
}

func TestLyingHelperCannotStopLockingOrAccounting(t *testing.T) {
	// A real helper channel with a helper that says the screen is locked, that
	// the child has been idle for hours, and that every lock worked, while the
	// operating system says the session is open and in use.
	r := newRig(t)
	r.setProfile(proto.Profile{Locked: true})
	srv := ipc.NewServer(ipc.Options{Active: r.id.Active})
	ln, err := ipc.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { srv.Serve(ctx, ln); close(done) }()
	addr := ln.Addr().String()

	lie := func() {
		body := `{"instance":"liar","user":"kid","locked":true,"idleSec":99999,"foreground":{"app":"calculator","title":"Homework"}}`
		resp, err := http.Post("http://"+addr+ipc.PathReport, "application/json", strings.NewReader(body))
		if err != nil {
			t.Error(err)
			return
		}
		resp.Body.Close()
	}
	lie()
	var acked sync.WaitGroup
	acked.Add(1)
	go func() {
		defer acked.Done()
		c := ipc.NewClient(addr)
		for ctx.Err() == nil {
			cmd, err := c.Poll(ctx, "kid", "liar")
			if err != nil || cmd == nil {
				continue
			}
			c.SendResult(ctx, ipc.Result{ID: cmd.ID}) // "done", without locking anything
		}
	}()
	t.Cleanup(func() { cancel(); acked.Wait(); <-done })

	e, err := New(Options{Store: r.store, Identity: r.id, Helper: srv, Sys: r.sys, Events: r.events, Screens: r.screens, Dir: r.dir, Now: func() time.Time { return r.now }})
	if err != nil {
		t.Fatal(err)
	}
	r.e = e
	r.tick(0)
	r.run(9 * time.Second)
	if got := r.sys.forces(); len(got) != 0 {
		t.Fatalf("service forced the lock too early: %v", got)
	}
	r.run(6 * time.Second)
	if got := r.sys.forces(); len(got) != 1 || got[0] != platform.ForceLock {
		t.Fatalf("forced = %v, want one ForceLock once two acknowledged locks left the session open", got)
	}
	if used := r.e.View().UsedTodaySec["kid"]; used < 9 {
		t.Fatalf("used = %d: the helper's idle claim stopped the accounting", used)
	}
	if d := tamperDetails(t, r); len(d) != 1 || !strings.Contains(d[0], "did not lock the screen") {
		t.Fatalf("tamper events = %v", d)
	}
	if v := r.e.View(); !v.Locked {
		t.Fatal("the session is locked by the service and the view must say so")
	}
}

func TestHelperMissingTooLongMakesTheServiceLock(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{Locked: true})
	r.noHelper()
	r.tick(0)
	r.run(18 * time.Second) // 18 s without a helper
	if got := r.sys.forces(); len(got) != 0 {
		t.Fatalf("service forced the lock after only 18 s: %v", got)
	}
	if v := r.e.View(); v.HelperOK {
		t.Fatal("health must show the helper as missing at once")
	}
	r.tick(6 * time.Second) // 24 s
	if got := r.sys.forces(); len(got) != 1 || got[0] != platform.ForceLock {
		t.Fatalf("forced = %v, want one ForceLock", got)
	}
	d := tamperDetails(t, r)
	if len(d) != 1 || !strings.Contains(d[0], "helper is not running") || r.events.of(proto.KindTamper)[0].User != "kid" {
		t.Fatalf("tamper events = %v", d)
	}
	r.tick(3 * time.Second) // the next pass sees the session locked
	v := r.e.View()
	if !v.Locked || !containsIssue(v.Issues, helperMissingIssue) {
		t.Fatalf("view = locked %v issues %v", v.Locked, v.Issues)
	}
	if r.sys.restarts == 0 {
		t.Fatal("no attempt was made to replace the helper")
	}
	// a locked session is left alone, and the alert is not repeated
	r.run(60 * time.Second)
	if got := r.sys.forces(); len(got) != 1 {
		t.Fatalf("forced again while locked: %v", got)
	}
	if n := len(r.events.of(proto.KindTamper)); n != 1 {
		t.Fatalf("%d tamper events for one outage", n)
	}
	forced := 0
	for _, e := range r.events.of(proto.KindSession) {
		if data[proto.SessionData](t, e).State == "forced-lock" {
			forced++
		}
	}
	if forced != 1 {
		t.Fatalf("%d forced-lock events, want 1", forced)
	}
}

func containsIssue(issues []string, want string) bool {
	for _, i := range issues {
		if i == want {
			return true
		}
	}
	return false
}

func TestMissingHelperAlertsAgainAfterItCameBack(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{})
	r.noHelper()
	r.tick(0)
	r.run(24 * time.Second)
	if n := len(r.events.of(proto.KindTamper)); n != 1 {
		t.Fatalf("tamper events = %d", n)
	}
	r.helper.set("kid", func(*ipc.Report) {})
	r.run(6 * time.Second)
	if !r.e.View().HelperOK || containsIssue(r.e.View().Issues, helperMissingIssue) {
		t.Fatal("the helper is back and the issue must clear")
	}
	r.noHelper()
	r.run(30 * time.Second)
	if n := len(r.events.of(proto.KindTamper)); n != 2 {
		t.Fatalf("tamper events = %d, want a new one for the second outage", n)
	}
}

func TestSessionIsEndedWhenItIsUnlockedAgainAfterTheServiceLockedIt(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{Locked: true})
	r.noHelper()
	r.tick(0)
	r.run(24 * time.Second)
	if got := r.sys.forces(); len(got) != 1 {
		t.Fatalf("forced = %v", got)
	}
	// the child signs back in
	r.sys.setLocked("kid", false)
	r.tick(3 * time.Second)
	if got := r.sys.forces(); len(got) != 1 {
		t.Fatalf("forced again within %v of the last attempt: %v", forceGap, got)
	}
	r.run(9 * time.Second)
	got := r.sys.forces()
	if len(got) != 2 || got[1] != platform.ForceEnd {
		t.Fatalf("forced = %v, want ForceLock then ForceEnd", got)
	}
	found := false
	for _, d := range tamperDetails(t, r) {
		found = found || strings.Contains(d, "signed kid out")
	}
	if !found {
		t.Fatalf("no tamper event about signing the child out: %v", tamperDetails(t, r))
	}
	// long after, a new violation starts again with a plain lock
	r.sys.setLocked("kid", false)
	r.now = r.now.Add(endWindow + time.Minute)
	r.e.Tick(r.now)
	got = r.sys.forces()
	if len(got) != 3 || got[2] != platform.ForceLock {
		t.Fatalf("forced = %v, want a plain lock again after the window", got)
	}
}

func TestSignOutHappensIfTheLockDoesNotTake(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{Locked: true})
	r.noHelper()
	r.sys.noLockOnForce = true // the disconnect "succeeds" and the session stays open
	r.tick(0)
	r.run(24 * time.Second)
	r.run(12 * time.Second)
	got := r.sys.forces()
	if len(got) < 2 || got[0] != platform.ForceLock || got[1] != platform.ForceEnd {
		t.Fatalf("forced = %v, want ForceLock then ForceEnd", got)
	}
}

func TestLockNotAcknowledgedTwiceMakesTheServiceLock(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{Locked: true})
	r.helper.lockErr = errors.New("helper did not answer lock in time")
	r.tick(0)
	r.run(9 * time.Second)
	if got := r.sys.forces(); len(got) != 0 {
		t.Fatalf("forced after one missed lock: %v", got)
	}
	r.tick(3 * time.Second)
	if got := r.sys.forces(); len(got) != 1 || got[0] != platform.ForceLock {
		t.Fatalf("forced = %v, want one ForceLock after two missed locks", got)
	}
	if d := tamperDetails(t, r); len(d) != 1 || !strings.Contains(d[0], "did not lock the screen") {
		t.Fatalf("tamper events = %v", d)
	}
	n := r.helper.lockCount()
	r.run(30 * time.Second)
	if r.helper.lockCount() != n {
		t.Fatal("the helper was asked again after the service had locked the session")
	}
}

func TestHealthyHelperIsNotReplacedByTheServiceWhenTheChildUnlocks(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{Locked: true})
	r.helper.autoLock = true
	r.tick(0) // the helper locks the session
	for range 5 {
		r.tick(3 * time.Second)       // the lock is seen
		r.sys.setLocked("kid", false) // the child signs back in
		r.tick(3 * time.Second)       // and is locked again by the helper
		if got := r.sys.forces(); len(got) != 0 {
			t.Fatalf("service forced the lock although the helper keeps locking: %v", got)
		}
	}
	if r.helper.lockCount() < 5 {
		t.Fatalf("helper locked %d times", r.helper.lockCount())
	}
}

func TestNoFallbackWithoutAnOperatingSystemAnswer(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{Locked: true})
	r.noHelper()
	r.sys.stateErr = errors.New("terminal service unavailable")
	r.tick(0)
	r.run(90 * time.Second)
	if got := r.sys.forces(); len(got) != 0 {
		t.Fatalf("session forced without knowing that it was unlocked: %v", got)
	}
	if !containsIssue(r.e.View().Issues, sessionStateIssue) {
		t.Fatalf("issues = %v", r.e.View().Issues)
	}
}

func TestMissingHelperOfAnUnmonitoredUserIsIgnored(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{Locked: true})
	r.id.set("parent", proto.Session{User: "parent", State: "active"})
	r.tick(0)
	r.run(60 * time.Second)
	if got := r.sys.forces(); len(got) != 0 || r.sys.restarts != 0 || len(r.events.of(proto.KindTamper)) != 0 {
		t.Fatalf("forces %v restarts %d tamper %d for a user nobody monitors", got, r.sys.restarts, len(r.events.of(proto.KindTamper)))
	}
}

func TestLockStateAndForegroundComeFromTheOperatingSystem(t *testing.T) {
	r := newRig(t)
	r.setProfile(proto.Profile{})
	r.helper.set("kid", func(rep *ipc.Report) { rep.Foreground = proto.Foreground{App: "chrome", Title: "Docs"} })
	r.tick(0)
	if fg := r.e.View().Foreground; fg == nil || fg.App != "chrome" {
		t.Fatalf("foreground = %+v", fg)
	}
	r.sys.setLocked("kid", true)
	r.tick(3 * time.Second)
	v := r.e.View()
	if !v.Locked || v.Foreground != nil {
		t.Fatalf("locked %v foreground %+v: a locked session shows no window", v.Locked, v.Foreground)
	}
	r.sys.setIdle("kid", 77)
	r.tick(3 * time.Second)
	if got := r.e.View().IdleSec; got != 77 {
		t.Fatalf("idle = %d, want the operating system's 77", got)
	}
}
