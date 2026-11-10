//go:build windows

package platform

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modIphlpapi = windows.NewLazySystemDLL("iphlpapi.dll")

	procGetExtendedTcpTable  = modIphlpapi.NewProc("GetExtendedTcpTable")
	procWTSDisconnectSession = modWtsapi32.NewProc("WTSDisconnectSession")
	procWTSLogoffSession     = modWtsapi32.NewProc("WTSLogoffSession")
)

const (
	// wtsSessionInfoEx is WTS_INFO_CLASS WTSSessionInfoEx.
	wtsSessionInfoEx = 25

	// WTSINFOEX_LEVEL1 SessionFlags. Documented for Windows 8 and later;
	// Windows 7 and Server 2008 R2 report the two values the other way round.
	wtsSessionStateLock = 0

	// tcpTableOwnerPIDAll is TCP_TABLE_OWNER_PID_ALL.
	tcpTableOwnerPIDAll = 5
)

// wtsInfoExLevel1 mirrors WTSINFOEX_LEVEL1_W. The FILETIME values are 8-byte
// aligned in C and in Go alike.
type wtsInfoExLevel1 struct {
	SessionID               uint32
	SessionState            int32
	SessionFlags            int32
	WinStationName          [33]uint16
	UserName                [21]uint16
	DomainName              [18]uint16
	LogonTime               int64
	ConnectTime             int64
	DisconnectTime          int64
	LastInputTime           int64
	CurrentTime             int64
	IncomingBytes           uint32
	OutgoingBytes           uint32
	IncomingFrames          uint32
	OutgoingFrames          uint32
	IncomingCompressedBytes uint32
	OutgoingCompressedBytes uint32
}

// wtsInfoEx mirrors WTSINFOEXW: a level number and the union member for it.
type wtsInfoEx struct {
	Level uint32
	Data  wtsInfoExLevel1
}

// helperNonce is handed to every helper this process starts. A fresh value per
// service run means a helper that outlives a restart cannot present it.
var helperNonce = func() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err) // the system random source failing is not recoverable
	}
	return hex.EncodeToString(b)
}()

func (winSystem) HelperNonce() string { return helperNonce }

// filetimeTicks is how many 100 ns FILETIME ticks make a second.
const filetimeTicks = 10_000_000

// sessionStateOf asks the terminal service about one session. The lock flag
// comes from the session itself and the idle time from its last input time,
// both maintained by Windows, not by anything running as the user.
func sessionStateOf(id uint32) (SessionState, error) {
	p, size, err := wtsQuery(id, wtsSessionInfoEx)
	if err != nil {
		return SessionState{}, err
	}
	defer wtsFree(p)
	if size < uint32(unsafe.Sizeof(wtsInfoEx{})) {
		return SessionState{}, errors.New("unexpected WTSSessionInfoEx size")
	}
	info := (*wtsInfoEx)(p)
	if info.Level != 1 {
		return SessionState{}, fmt.Errorf("unexpected WTSSessionInfoEx level %d", info.Level)
	}
	d := &info.Data
	st := SessionState{
		// A session that is not Active has no display attached, which counts
		// as locked: nobody is using it.
		Locked: d.SessionState != windows.WTSActive || d.SessionFlags == wtsSessionStateLock,
	}
	if d.LastInputTime > 0 && d.CurrentTime > d.LastInputTime {
		st.IdleSec = int(min((d.CurrentTime-d.LastInputTime)/filetimeTicks, 1<<31-1))
	}
	return st, nil
}

// consoleSessionOf returns the id of the console session when user is signed
// in there.
func consoleSessionOf(user string) (uint32, error) {
	id, ok := consoleSessionID()
	if !ok || id == 0 {
		return 0, errors.New("nobody is at the console")
	}
	sessions, err := interactiveSessions()
	if err != nil {
		return 0, err
	}
	for _, s := range sessions {
		if s.id == id && s.user == user {
			return id, nil
		}
	}
	return 0, fmt.Errorf("%s is not signed in at the console", user)
}

func (winSystem) SessionState(user string) (SessionState, error) {
	id, err := consoleSessionOf(user)
	if err != nil {
		return SessionState{}, err
	}
	return sessionStateOf(id)
}

// ForceLock disconnects the session (ForceLock) or logs it off (ForceEnd).
// Both run from the service, so they do not depend on anything the user can
// stop. A disconnected session keeps its programs and shows the sign-in screen.
func (winSystem) ForceLock(user string, level ForceLevel) error {
	id, err := consoleSessionOf(user)
	if err != nil {
		return err
	}
	proc := procWTSDisconnectSession
	if level == ForceEnd {
		proc = procWTSLogoffSession
	}
	// WTS_CURRENT_SERVER_HANDLE is NULL; bWait is FALSE.
	if r, _, e := proc.Call(0, uintptr(id), 0); r == 0 {
		return fmt.Errorf("%s: %w", proc.Name, e)
	}
	return nil
}

// ---------------------------------------------------------------- helpers

// processImagePath returns the full path of the program a process runs.
func processImagePath(pid uint32) (string, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf[:n]), nil
}

func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// helperProc is a running copy of the installed agent binary inside a user
// session.
type helperProc struct {
	pid     uint32
	session uint32
}

// helperProcesses lists the processes outside session 0 whose image is exactly
// exePath. The name is only a first filter: a copy of some other program
// renamed to the same file name runs from another path and does not count. The
// service itself lives in session 0, so every match is a helper.
func helperProcesses(exePath string) ([]helperProc, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)

	name := filepath.Base(exePath)
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	var found []helperProc
	for err = windows.Process32First(snap, &entry); err == nil; err = windows.Process32Next(snap, &entry) {
		if !strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), name) {
			continue
		}
		var session uint32
		if windows.ProcessIdToSessionId(entry.ProcessID, &session) != nil || session == 0 {
			continue
		}
		if path, err := processImagePath(entry.ProcessID); err != nil || !samePath(path, exePath) {
			continue
		}
		found = append(found, helperProc{pid: entry.ProcessID, session: session})
	}
	if err != syscall.ERROR_NO_MORE_FILES {
		return nil, err
	}
	return found, nil
}

// RestartHelper ends every process that runs the installed binary in the
// user's console session and starts a fresh helper there. A helper that was
// suspended, frozen or never reports is replaced instead of being waited for.
func (winSystem) RestartHelper(user string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	id, err := consoleSessionOf(user)
	if err != nil {
		return err
	}
	procs, err := helperProcesses(exe)
	if err != nil {
		return err
	}
	for _, p := range procs {
		if p.session != id {
			continue
		}
		h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, p.pid)
		if err != nil {
			continue
		}
		windows.TerminateProcess(h, 1)
		windows.CloseHandle(h)
	}
	return startHelperInSession(exe, id, helperNonce)
}

// HelperPeer names the user whose helper owns the connection remote -> local.
// It reads the IPv4 TCP table for the owning process id, then requires the
// process to run the installed binary and to live in a user session; the user
// is the one signed in to that session.
func (winSystem) HelperPeer(remote, local netip.AddrPort) (string, error) {
	if !remote.Addr().Is4() || !local.Addr().Is4() {
		return "", fmt.Errorf("%w: not an IPv4 connection", ErrPeerUnknown)
	}
	pid, err := connectionOwner(remote, local)
	if err != nil {
		return "", err
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrPeerUnknown, err)
	}
	path, err := processImagePath(pid)
	if err != nil {
		return "", fmt.Errorf("%w: process %d: %v", ErrPeerUnknown, pid, err)
	}
	if !samePath(path, exe) {
		return "", fmt.Errorf("%w: %s", ErrNotHelper, path)
	}
	var session uint32
	if err := windows.ProcessIdToSessionId(pid, &session); err != nil {
		return "", fmt.Errorf("%w: process %d: %v", ErrPeerUnknown, pid, err)
	}
	if session == 0 {
		return "", fmt.Errorf("%w: runs in session 0", ErrNotHelper)
	}
	name, err := wtsQueryString(session, wtsUserName)
	if err != nil {
		return "", fmt.Errorf("%w: session %d: %v", ErrPeerUnknown, session, err)
	}
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || isServiceAccount(name) {
		return "", fmt.Errorf("%w: session %d has no user", ErrNotHelper, session)
	}
	return name, nil
}

// connectionOwner returns the pid that owns the client end of remote -> local.
func connectionOwner(remote, local netip.AddrPort) (uint32, error) {
	var buf []byte
	size := uint32(0)
	for range 4 {
		var p *byte
		if len(buf) > 0 {
			p = &buf[0]
		}
		// bOrder FALSE, AF_INET, TCP_TABLE_OWNER_PID_ALL
		r, _, _ := procGetExtendedTcpTable.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&size)),
			0, windows.AF_INET, tcpTableOwnerPIDAll, 0)
		switch syscall.Errno(r) {
		case 0:
			rows, err := parseTCPOwnerTable(buf[:size])
			if err != nil {
				return 0, fmt.Errorf("%w: %v", ErrPeerUnknown, err)
			}
			pid, ok := clientPID(rows, remote, local)
			if !ok {
				return 0, fmt.Errorf("%w: no process holds %s", ErrPeerUnknown, remote)
			}
			return pid, nil
		case windows.ERROR_INSUFFICIENT_BUFFER:
			buf = make([]byte, size+size/8+4096) // the table can grow between the two calls
			size = uint32(len(buf))
		default:
			return 0, fmt.Errorf("%w: GetExtendedTcpTable: %v", ErrPeerUnknown, syscall.Errno(r))
		}
	}
	return 0, fmt.Errorf("%w: the TCP table kept changing", ErrPeerUnknown)
}
