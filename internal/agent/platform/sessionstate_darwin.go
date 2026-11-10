//go:build darwin

package platform

/*
#include <stdlib.h>
#include "native_darwin.h"
*/
import "C"

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"
)

const (
	ioreg = "/usr/sbin/ioreg"
	lsof  = "/usr/sbin/lsof"
	pmset = "/usr/bin/pmset"

	// helperLockCommand is the agent subcommand that locks the screen of the
	// session it runs in. The service runs it inside the user's login context
	// with launchctl asuser.
	helperLockCommand = "lock-screen"

	toolTimeout = 10 * time.Second
	// displayLockWait is how long a sleeping display gets to lock the screen
	// (it only does when macOS asks for the password immediately) before the
	// service asks for the lock directly.
	displayLockWait = 10 * time.Second
	directLockWait  = 5 * time.Second
)

// runOutput runs a tool and returns what it wrote to stdout. Anything on stderr
// is ignored, so a warning cannot break a parser. When the tool exits non-zero
// but still printed something, the output is returned with the error.
func runOutput(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), toolTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return out, fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return out, nil
}

func (darwinSystem) HelperNonce() string { return "" }

// SessionState reads the console session from the I/O Registry, which the
// window server keeps up to date: IOConsoleUsers has one entry per graphical
// login with the lock flag, and IOHIDSystem reports the nanoseconds since the
// last keyboard or mouse event. The service is root and asks the kernel; no
// process of the user is involved.
func (darwinSystem) SessionState(user string) (SessionState, error) {
	out, err := runOutput(ioreg, "-n", "Root", "-d1", "-a")
	if err != nil {
		return SessionState{}, err
	}
	users, err := parseConsoleUsers(out)
	if err != nil {
		return SessionState{}, err
	}
	var st SessionState
	found := false
	for _, u := range users {
		if u.onConsole && strings.EqualFold(u.name, user) {
			st.Locked, found = u.locked, true
			break
		}
	}
	if !found {
		return SessionState{}, fmt.Errorf("%s has no login session on the console", user)
	}
	// An unreadable idle time is reported as 0: the child then counts as present.
	if hid, err := runOutput(ioreg, "-c", "IOHIDSystem"); err == nil {
		if idle, ok := parseHIDIdle(string(hid)); ok {
			st.IdleSec = idle
		}
	}
	return st, nil
}

func userUID(name string) (int, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(u.Uid)
}

// waitLocked polls the session until it is locked or d has passed.
func (s darwinSystem) waitLocked(name string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		if st, err := s.SessionState(name); err == nil && st.Locked {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(time.Second)
	}
}

// ForceLock locks the console session without the helper. ForceLock sleeps
// the display and, if the screen is still unlocked after ten seconds, runs the
// agent's own lock command inside the user's login context (launchctl asuser).
// ForceEnd boots the user's graphical login domain out of launchd, which
// closes every program of that login: it is the last resort.
func (s darwinSystem) ForceLock(name string, level ForceLevel) error {
	uid, err := userUID(name)
	if err != nil {
		return err
	}
	if level == ForceEnd {
		_, err := runCmd(launchctl, "bootout", "gui/"+strconv.Itoa(uid))
		return err
	}
	_, sleepErr := runCmd(pmset, "displaysleepnow")
	if s.waitLocked(name, displayLockWait) {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if _, err := runCmd(launchctl, "asuser", strconv.Itoa(uid), exe, helperLockCommand); err != nil {
		return errors.Join(sleepErr, err)
	}
	if !s.waitLocked(name, directLockWait) {
		return errors.Join(sleepErr, errors.New("the screen is still unlocked"))
	}
	return nil
}

// RestartHelper restarts the helper's launchd job in the user's login domain.
// The job is enabled first: a user can disable it for their own domain, and
// launchd refuses to start a disabled job until root enables it again.
func (darwinSystem) RestartHelper(name string) error {
	uid, err := userUID(name)
	if err != nil {
		return err
	}
	domain := "gui/" + strconv.Itoa(uid)
	_, _ = runCmd(launchctl, "enable", domain+"/"+HelperLabel)
	if _, err := runCmd(launchctl, "kickstart", "-k", domain+"/"+HelperLabel); err == nil {
		return nil
	}
	_, err = runCmd(launchctl, "bootstrap", domain, HelperLaunchAgentPath)
	return err
}

// processOf returns the executable path and user id of a process.
func processOf(pid int) (path string, uid int, err error) {
	buf := make([]byte, 4096) // PROC_PIDPATHINFO_MAXSIZE
	var u C.uint
	if C.harbor_process_info(C.int(pid), (*C.char)(unsafe.Pointer(&buf[0])), C.int(len(buf)), &u) != 0 {
		return "", 0, fmt.Errorf("cannot inspect process %d", pid)
	}
	n := bytes.IndexByte(buf, 0)
	if n < 0 {
		n = len(buf)
	}
	return string(buf[:n]), int(u), nil
}

// HelperPeer finds the process behind a loopback connection with lsof and
// checks it with libproc: it must run the installed binary, and the user it
// runs as is the helper's user.
func (darwinSystem) HelperPeer(remote, local netip.AddrPort) (string, error) {
	if !remote.Addr().Is4() || !local.Addr().Is4() {
		return "", fmt.Errorf("%w: not an IPv4 connection", ErrPeerUnknown)
	}
	out, err := runOutput(lsof, "-nP", "-iTCP:"+strconv.Itoa(int(local.Port())), "-sTCP:ESTABLISHED", "-Fpn")
	if len(out) == 0 {
		return "", fmt.Errorf("%w: %v", ErrPeerUnknown, err)
	}
	pid, ok := parseLsofOwner(string(out), remote, local)
	if !ok {
		return "", fmt.Errorf("%w: no process holds %s", ErrPeerUnknown, remote)
	}
	path, uid, err := processOf(pid)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrPeerUnknown, err)
	}
	exe, err := installedBinary()
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrPeerUnknown, err)
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	if path != exe {
		return "", fmt.Errorf("%w: %s", ErrNotHelper, path)
	}
	name := accountName(uid)
	if name == "" {
		return "", fmt.Errorf("%w: user id %d is not a person", ErrNotHelper, uid)
	}
	return name, nil
}

// installedBinary is the service's own executable with symlinks resolved.
func installedBinary() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}
