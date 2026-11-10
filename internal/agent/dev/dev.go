// Package dev is the developer mode of the agent. With HARBOR_DEV=1 the agent
// runs against these stand-ins instead of the real operating system layer, so
// the whole stack can be exercised on a developer machine without changing
// anything on it: no system proxy, no certificate trust, no firewall rules, no
// browser policies, no real screen lock and no screenshots of the real screen.
//
// Nothing here is reachable unless the environment variable is set; the
// constructors refuse to work otherwise.
package dev

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"log/slog"
	"net/netip"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"harbor/internal/agent/platform"
	"harbor/internal/proto"
)

// EnvVar switches developer mode on when set to "1".
const EnvVar = "HARBOR_DEV"

// lockFor is how long a simulated lock lasts before the "user" unlocks again.
const lockFor = 8 * time.Second

// ErrNotEnabled is returned when developer mode was not switched on.
var ErrNotEnabled = errors.New("developer mode needs " + EnvVar + "=1")

// Enabled reports whether developer mode is switched on.
func Enabled() bool { return os.Getenv(EnvVar) == "1" }

func currentUser() string {
	u, err := user.Current()
	if err != nil {
		return "devuser"
	}
	name := u.Username
	if i := strings.LastIndexAny(name, `\/`); i >= 0 {
		name = name[i+1:]
	}
	return strings.ToLower(name)
}

// ------------------------------------------------------------------ system side

type system struct {
	dir   string
	user  string
	start time.Time

	mu    sync.Mutex
	dnsOn bool // the simulated "system DNS points at the filter" setting
}

// NewSystemSide returns a SystemSide that changes nothing on the machine. The
// active user is the user running the process.
func NewSystemSide(dataDir string) (platform.SystemSide, error) {
	if !Enabled() {
		return nil, ErrNotEnabled
	}
	return &system{dir: dataDir, user: currentUser(), start: time.Now()}, nil
}

func (s *system) note(what string) {
	slog.Debug("developer mode: not changing the machine", "action", what)
}

func (s *system) DataDir() string { return s.dir }
func (s *system) HardenDataDir() error {
	s.note("harden data dir")
	return nil
}
func (s *system) ActiveUser() (string, error) { return s.user, nil }
func (s *system) Sessions() ([]proto.Session, error) {
	return []proto.Session{{User: s.user, State: "active", Since: s.start.UnixMilli()}}, nil
}
func (s *system) AdminCheckIssue() string { return "" }
func (s *system) SetSystemProxy(port int) error {
	s.note(fmt.Sprintf("set system proxy to 127.0.0.1:%d", port))
	return nil
}
func (s *system) SystemProxyOK(int) bool { return true }
func (s *system) InstallCA(path string) error {
	s.note("trust " + path)
	return nil
}
func (s *system) CAInstalled(string) bool { return true }
func (s *system) BlockQUIC(on bool) error {
	s.note(fmt.Sprintf("block QUIC=%v", on))
	return nil
}
func (s *system) QUICBlocked() bool { return true }

// UpstreamDNS reads the machine's resolvers from /etc/resolv.conf. Reading is
// all developer mode does with the system's DNS.
func (s *system) UpstreamDNS() ([]string, error) {
	b, err := os.ReadFile("/etc/resolv.conf")
	if err != nil {
		return nil, nil
	}
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "nameserver" {
			out = append(out, f[1])
		}
	}
	return out, nil
}

// SetSystemDNS only records that the setting would have been changed.
func (s *system) SetSystemDNS() error {
	s.note("send name lookups to the DNS filter")
	s.mu.Lock()
	s.dnsOn = true
	s.mu.Unlock()
	return nil
}

func (s *system) SystemDNSOK() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dnsOn
}

func (s *system) RestoreSystemDNS() error {
	s.note("restore the system DNS settings")
	s.mu.Lock()
	s.dnsOn = false
	s.mu.Unlock()
	return nil
}
func (s *system) ApplyBrowserPolicies(int) error {
	s.note("apply browser policies")
	return nil
}
func (s *system) Teardown(string) error {
	s.note("teardown")
	return nil
}
func (s *system) EnsureHelpers() error { return nil }
func (s *system) RestartHelper(string) error {
	s.note("restart the helper")
	return nil
}
func (s *system) HelperNonce() string { return "" }

// HelperPeer trusts any loopback connection: in developer mode the helper is
// whichever copy of the binary the developer started, as the same user.
func (s *system) HelperPeer(netip.AddrPort, netip.AddrPort) (string, error) { return s.user, nil }

// SessionState reports the simulated lock the helper side leaves in the data
// directory, as the real operating system would report the real one.
func (s *system) SessionState(string) (platform.SessionState, error) {
	until := readLockMarker(s.dir)
	return platform.SessionState{Locked: time.Now().Before(until)}, nil
}

// ForceLock simulates the service locking the session itself.
func (s *system) ForceLock(user string, level platform.ForceLevel) error {
	s.note(fmt.Sprintf("force-lock %s at level %d", user, level))
	writeLockMarker(s.dir, time.Now().Add(lockFor))
	return nil
}

const lockMarker = "dev-lock"

func writeLockMarker(dir string, until time.Time) {
	if err := os.WriteFile(filepath.Join(dir, lockMarker), []byte(strconv.FormatInt(until.UnixMilli(), 10)), 0o600); err != nil {
		slog.Warn("developer mode: cannot write the simulated lock", "err", err)
	}
}

// readLockMarker returns when the simulated lock ends; the zero time when there is none.
func readLockMarker(dir string) time.Time {
	b, err := os.ReadFile(filepath.Join(dir, lockMarker))
	if err != nil {
		return time.Time{}
	}
	ms, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

// ------------------------------------------------------------------ user side

type userSide struct {
	user string
	log  string

	mu          sync.Mutex
	lockedUntil time.Time
}

// NewUserSide returns a UserSide with fake values. LockScreen and Notify calls
// are appended to the file at logPath instead of touching the desktop. A
// simulated lock ends on its own after a few seconds, as if the child had
// signed back in.
func NewUserSide(logPath string) (platform.UserSide, error) {
	if !Enabled() {
		return nil, ErrNotEnabled
	}
	return &userSide{user: currentUser(), log: logPath}, nil
}

func (u *userSide) record(format string, args ...any) {
	line := fmt.Sprintf("%s %s\n", time.Now().Format(time.RFC3339), fmt.Sprintf(format, args...))
	f, err := os.OpenFile(u.log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		slog.Warn("developer mode: cannot write the action log", "err", err)
		return
	}
	defer f.Close()
	f.WriteString(line)
}

func (u *userSide) CurrentUser() string { return u.user }

func (u *userSide) IsLocked() (bool, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return time.Now().Before(u.lockedUntil), nil
}

func (u *userSide) Foreground() (proto.Foreground, error) {
	return proto.Foreground{App: "DevApp", Title: "Harbor developer mode"}, nil
}

func (u *userSide) LockScreen() error {
	until := time.Now().Add(lockFor)
	u.mu.Lock()
	u.lockedUntil = until
	u.mu.Unlock()
	writeLockMarker(filepath.Dir(u.log), until)
	u.record("LockScreen")
	return nil
}

func (u *userSide) Notify(title, text string) error {
	u.record("Notify %q %q", title, text)
	return nil
}

// Screenshot returns a generated frame, not the real screen.
func (u *userSide) Screenshot(maxWidth, quality int) ([]byte, int, int, error) {
	w := min(max(maxWidth, 160), 640)
	h := w * 9 / 16
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	phase := int(time.Now().UnixMilli()/40) % w
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.RGBA{R: uint8(20 + 40*y/h), G: uint8(90 + 60*x/w), B: uint8(110 + 40*y/h), A: 255}
			if x >= phase && x < phase+6 {
				c = color.RGBA{R: 235, G: 240, B: 240, A: 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: min(max(quality, 10), 95)}); err != nil {
		return nil, 0, 0, err
	}
	return buf.Bytes(), w, h, nil
}
