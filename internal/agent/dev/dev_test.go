package dev

import (
	"bytes"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harbor/internal/agent/platform"
)

func TestRefusesWithoutEnvVar(t *testing.T) {
	t.Setenv(EnvVar, "")
	if Enabled() {
		t.Fatal("enabled without the variable")
	}
	if _, err := NewSystemSide(t.TempDir()); err != ErrNotEnabled {
		t.Fatalf("system side err = %v", err)
	}
	if _, err := NewUserSide(filepath.Join(t.TempDir(), "x.log")); err != ErrNotEnabled {
		t.Fatalf("user side err = %v", err)
	}
	t.Setenv(EnvVar, "true")
	if Enabled() {
		t.Fatal("only the value 1 switches developer mode on")
	}
}

func TestSystemDNSIsOnlySimulated(t *testing.T) {
	t.Setenv(EnvVar, "1")
	s, err := NewSystemSide(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if s.SystemDNSOK() {
		t.Fatal("the simulated DNS setting starts off")
	}
	if err := s.SetSystemDNS(); err != nil || !s.SystemDNSOK() {
		t.Fatalf("after SetSystemDNS: ok=%v err=%v", s.SystemDNSOK(), err)
	}
	if err := s.RestoreSystemDNS(); err != nil || s.SystemDNSOK() {
		t.Fatalf("after RestoreSystemDNS: ok=%v err=%v", s.SystemDNSOK(), err)
	}
	// reading the resolvers must work whether or not the file exists
	if _, err := s.UpstreamDNS(); err != nil {
		t.Fatal(err)
	}
}

func TestSystemSideChangesNothingAndReportsHealthy(t *testing.T) {
	t.Setenv(EnvVar, "1")
	dir := t.TempDir()
	s, err := NewSystemSide(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s.DataDir() != dir {
		t.Fatal("data dir")
	}
	u, err := s.ActiveUser()
	if err != nil || u == "" || u != strings.ToLower(u) {
		t.Fatalf("active user %q %v", u, err)
	}
	ss, _ := s.Sessions()
	if len(ss) != 1 || ss[0].User != u || ss[0].State != "active" || ss[0].Since == 0 {
		t.Fatalf("sessions = %+v", ss)
	}
	if !s.SystemProxyOK(1) || !s.CAInstalled("x") || !s.QUICBlocked() {
		t.Fatal("dev side must report the setup as in place")
	}
	for _, err := range []error{s.HardenDataDir(), s.SetSystemProxy(1), s.InstallCA("x"), s.BlockQUIC(true), s.ApplyBrowserPolicies(1), s.Teardown("x"), s.EnsureHelpers()} {
		if err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("dev system side wrote files: %v", entries)
	}
}

func TestUserSideRecordsActionsAndLockExpires(t *testing.T) {
	t.Setenv(EnvVar, "1")
	logPath := filepath.Join(t.TempDir(), "actions.log")
	us, err := NewUserSide(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if locked, _ := us.IsLocked(); locked {
		t.Fatal("locked at start")
	}
	if err := us.LockScreen(); err != nil {
		t.Fatal(err)
	}
	if locked, _ := us.IsLocked(); !locked {
		t.Fatal("not locked after LockScreen")
	}
	us.(*userSide).lockedUntil = time.Now().Add(-time.Second)
	if locked, _ := us.IsLocked(); locked {
		t.Fatal("simulated lock never ends")
	}
	if err := us.Notify("Harbor", "5 minutes left"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(logPath)
	log := string(b)
	if !strings.Contains(log, "LockScreen") || !strings.Contains(log, `Notify "Harbor" "5 minutes left"`) {
		t.Fatalf("log = %q", log)
	}
	fg, _ := us.Foreground()
	if fg.App == "" {
		t.Fatal("no foreground")
	}
	jpg, w, h, err := us.Screenshot(960, 55)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(jpg))
	if err != nil || img.Bounds().Dx() != w || img.Bounds().Dy() != h {
		t.Fatalf("screenshot not a valid jpeg of %dx%d: %v", w, h, err)
	}
}

func TestSimulatedLockIsVisibleToTheServiceSide(t *testing.T) {
	t.Setenv(EnvVar, "1")
	dir := t.TempDir()
	sys, err := NewSystemSide(dir)
	if err != nil {
		t.Fatal(err)
	}
	us, err := NewUserSide(filepath.Join(dir, "dev-actions.log"))
	if err != nil {
		t.Fatal(err)
	}
	user, _ := sys.ActiveUser()
	if st, err := sys.SessionState(user); err != nil || st.Locked {
		t.Fatalf("state before any lock = %+v, %v", st, err)
	}
	if err := us.LockScreen(); err != nil {
		t.Fatal(err)
	}
	if st, _ := sys.SessionState(user); !st.Locked {
		t.Fatal("the helper's simulated lock is not reported by the service side")
	}
	writeLockMarker(dir, time.Now().Add(-time.Second))
	if st, _ := sys.SessionState(user); st.Locked {
		t.Fatal("the simulated lock never ends")
	}
	if err := sys.ForceLock(user, platform.ForceLock); err != nil {
		t.Fatal(err)
	}
	if st, _ := sys.SessionState(user); !st.Locked {
		t.Fatal("a forced lock is not reported")
	}
}
