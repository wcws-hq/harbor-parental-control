//go:build windows

package platform

import (
	"errors"
	"log/slog"
	"os"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"harbor/internal/proto"
)

// winSession is one interactive session with a signed in person.
type winSession struct {
	id     uint32
	user   string // lowercase, no domain
	active bool   // connected and showing on a display; false means disconnected
	since  int64  // unix ms, 0 if unknown
}

// serviceAccounts are the names Windows reports for sessions that are not people.
var serviceAccounts = map[string]bool{
	"system":          true,
	"local service":   true,
	"network service": true,
}

func isServiceAccount(name string) bool {
	return serviceAccounts[name] || strings.HasPrefix(name, "umfd-") || strings.HasPrefix(name, "dwm-")
}

// interactiveSessions lists sessions that are Active or Disconnected and have
// a real user. Session 0 and the listener are skipped.
func interactiveSessions() ([]winSession, error) {
	var info *windows.WTS_SESSION_INFO
	var count uint32
	if err := windows.WTSEnumerateSessions(0, 0, 1, &info, &count); err != nil {
		return nil, err
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(info)))

	var out []winSession
	for _, s := range unsafe.Slice(info, count) {
		if s.SessionID == 0 {
			continue
		}
		if s.State != windows.WTSActive && s.State != windows.WTSDisconnected {
			continue
		}
		name, err := wtsQueryString(s.SessionID, wtsUserName)
		if err != nil {
			continue
		}
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" || isServiceAccount(name) {
			continue
		}
		out = append(out, winSession{
			id:     s.SessionID,
			user:   name,
			active: s.State == windows.WTSActive,
			since:  wtsLogonTime(s.SessionID),
		})
	}
	return out, nil
}

// consoleSessionID is the session attached to the physical display and keyboard.
func consoleSessionID() (uint32, bool) {
	id := windows.WTSGetActiveConsoleSessionId()
	return id, id != 0xFFFFFFFF
}

func (winSystem) ActiveUser() (string, error) {
	id, ok := consoleSessionID()
	if !ok || id == 0 {
		return "", nil
	}
	sessions, err := interactiveSessions()
	if err != nil {
		return "", err
	}
	for _, s := range sessions {
		if s.id == id && s.active {
			return s.user, nil
		}
	}
	return "", nil
}

// Sessions reports Active and Disconnected sessions, then the enabled local
// accounts that have no session as disconnected with an unknown start. This
// list says nothing about locking: the core asks SessionState for the console
// session. Admin comes from the session's token. An account whose token or
// groups cannot be read is reported as a standard account.
func (winSystem) Sessions() ([]proto.Session, error) {
	sessions, err := interactiveSessions()
	if err != nil {
		return nil, err
	}
	forgetSessionAdmins(sessions)
	var adminErr error
	out := make([]proto.Session, 0, len(sessions))
	for _, s := range sessions {
		state := "disconnected"
		if s.active {
			state = "active"
		}
		admin, err := sessionIsAdmin(s)
		adminErr = errors.Join(adminErr, err)
		out = append(out, proto.Session{User: s.user, State: state, Since: s.since, Admin: admin})
	}
	scan, err := winAccounts.get(scanLocalAccounts)
	if err != nil {
		slog.Debug("cannot list local accounts", "err", err)
	}
	adminErr = errors.Join(adminErr, scan.adminErr)
	winAdminIssue.set(adminErr != nil, adminErr)
	return mergeAccounts(out, scan.accounts), nil
}

func (winSystem) AdminCheckIssue() string { return winAdminIssue.message() }

// helperGrace gives the logon scheduled task time to start the helper before
// the service does it too, which would leave two helpers in one session.
const helperGrace = 20 * time.Second

// EnsureHelpers starts the helper in every active session that has none, using
// the user's own token. The logon scheduled task normally does this; this call
// covers sessions where the task did not fire or the helper was killed. A
// session counts as having a helper only when a process runs the installed
// binary by its full path there; a look-alike with the same file name does
// not. A process that is present but silent is dealt with by RestartHelper.
func (winSystem) EnsureHelpers() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	procs, err := helperProcesses(exe)
	if err != nil {
		return err
	}
	running := map[uint32]bool{}
	for _, p := range procs {
		running[p.session] = true
	}
	sessions, err := interactiveSessions()
	if err != nil {
		return err
	}
	var firstErr error
	for _, s := range sessions {
		if !s.active || running[s.id] {
			continue
		}
		if s.since > 0 && time.Since(time.UnixMilli(s.since)) < helperGrace {
			continue
		}
		if err := startHelperInSession(exe, s.id, helperNonce); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// startHelperInSession runs "exe helper" on the interactive desktop of the
// session as the signed-in user, passing the service's nonce. WTSQueryUserToken
// needs SeTcbPrivilege, which the SYSTEM service has.
func startHelperInSession(exe string, session uint32, nonce string) error {
	var token windows.Token
	if err := windows.WTSQueryUserToken(session, &token); err != nil {
		return err
	}
	defer token.Close()

	var env *uint16
	if err := windows.CreateEnvironmentBlock(&env, token, false); err != nil {
		return err
	}
	defer windows.DestroyEnvironmentBlock(env)

	cmdline, err := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{exe, "helper", HelperNonceFlag + nonce}))
	if err != nil {
		return err
	}
	exePtr, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	desktop, err := windows.UTF16PtrFromString(`winsta0\default`)
	if err != nil {
		return err
	}
	si := windows.StartupInfo{Desktop: desktop}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	flags := uint32(windows.CREATE_NO_WINDOW | windows.CREATE_UNICODE_ENVIRONMENT)
	if err := windows.CreateProcessAsUser(token, exePtr, cmdline, nil, nil, false, flags, env, nil, &si, &pi); err != nil {
		return err
	}
	windows.CloseHandle(pi.Thread)
	windows.CloseHandle(pi.Process)
	return nil
}
