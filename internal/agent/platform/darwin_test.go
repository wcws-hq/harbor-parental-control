//go:build darwin

package platform

import (
	"bytes"
	"errors"
	"image/jpeg"
	"net/netip"
	"os"
	"testing"
)

func TestDarwinUserReadOnly(t *testing.T) {
	u := NewUserSide()
	if u.CurrentUser() == "" {
		t.Error("CurrentUser is empty")
	}
	fg, err := u.Foreground()
	if err != nil || fg.App == "" {
		t.Errorf("Foreground = %+v, %v", fg, err)
	}
	t.Logf("foreground=%+v", fg)
	if _, err := u.IsLocked(); err != nil {
		t.Errorf("IsLocked: %v", err)
	}
}

func TestDarwinSystemReadOnly(t *testing.T) {
	s := NewSystemSide()
	if s.DataDir() != "/Library/Application Support/Harbor" {
		t.Errorf("DataDir = %q", s.DataDir())
	}
	if _, err := s.ActiveUser(); err != nil {
		t.Errorf("ActiveUser: %v", err)
	}
	sessions, err := s.Sessions()
	if err != nil {
		t.Fatalf("Sessions: %v", err)
	}
	active := 0
	for _, se := range sessions {
		if se.User == "" || se.State != "active" && se.State != "disconnected" {
			t.Errorf("bad session %+v", se)
		}
		if se.State == "active" {
			active++
		}
	}
	if active > 1 {
		t.Errorf("more than one active session: %+v", sessions)
	}
	t.Logf("sessions=%+v", sessions)
	if console, _ := s.ActiveUser(); console != "" {
		st, err := s.SessionState(console)
		if err != nil || st.IdleSec < 0 {
			t.Errorf("SessionState(%s) = %+v, %v", console, st, err)
		}
		t.Logf("session state of %s: %+v", console, st)
	}
	if msg := s.AdminCheckIssue(); msg != "" {
		t.Errorf("the admin group must be readable on a Mac: %q", msg)
	}

	if s.SystemProxyOK(59999) {
		t.Error("no proxy on port 59999 is configured, SystemProxyOK must be false")
	}
	path, _ := writeTestCert(t)
	if s.CAInstalled(path) {
		t.Error("a freshly generated certificate cannot be installed")
	}
	if s.CAInstalled(path + ".missing") {
		t.Error("a missing certificate file cannot be installed")
	}
	t.Logf("quicBlocked=%v", s.QUICBlocked())
	// Read-only checks of the DNS side. Nothing here changes system DNS settings.
	if s.SystemDNSOK() {
		t.Error("this Mac is not pointed at Harbor's filter, SystemDNSOK must be false")
	}
	for _, hp := range s.(darwinSystem).liveUpstream() {
		if ap, err := netip.ParseAddrPort(hp); err != nil || ap.Port() != 53 || ap.Addr().IsLoopback() {
			t.Errorf("bad upstream %q (%v)", hp, err)
		}
	}
	t.Logf("upstream=%v", s.(darwinSystem).liveUpstream())
}

// The tests below touch macOS permission prompts, so they only run on request.

func TestDarwinLive(t *testing.T) {
	if os.Getenv("HARBOR_LIVE") != "1" {
		t.Skip("set HARBOR_LIVE=1 to run (may show macOS permission prompts)")
	}
	u := NewUserSide()
	data, w, h, err := u.Screenshot(800, 70)
	var perm ErrPermission
	switch {
	case errors.As(err, &perm):
		t.Logf("screenshot permission path: %v", err)
	case err != nil:
		t.Fatalf("Screenshot: %v", err)
	default:
		cfg, derr := jpeg.DecodeConfig(bytes.NewReader(data))
		if derr != nil || cfg.Width != w || cfg.Height != h || w > 800 {
			t.Fatalf("bad screenshot %dx%d (%+v, %v)", w, h, cfg, derr)
		}
		t.Logf("screenshot ok: %dx%d, %d bytes", w, h, len(data))
	}
}
