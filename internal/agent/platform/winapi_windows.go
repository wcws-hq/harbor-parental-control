//go:build windows

package platform

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Win32 entry points that golang.org/x/sys/windows does not wrap. All of them
// are called with plain integer and pointer arguments.

var (
	modUser32   = windows.NewLazySystemDLL("user32.dll")
	modWtsapi32 = windows.NewLazySystemDLL("wtsapi32.dll")

	procGetWindowTextW             = modUser32.NewProc("GetWindowTextW")
	procGetWindowTextLengthW       = modUser32.NewProc("GetWindowTextLengthW")
	procOpenInputDesktop           = modUser32.NewProc("OpenInputDesktop")
	procCloseDesktop               = modUser32.NewProc("CloseDesktop")
	procLockWorkStation            = modUser32.NewProc("LockWorkStation")
	procSendMessageTimeoutW        = modUser32.NewProc("SendMessageTimeoutW")
	procSetProcessDPIAware         = modUser32.NewProc("SetProcessDPIAware")
	procSetProcessDpiAwarenessCtx  = modUser32.NewProc("SetProcessDpiAwarenessContext")
	procWTSQuerySessionInformation = modWtsapi32.NewProc("WTSQuerySessionInformationW")
)

// WTS_INFO_CLASS values used with WTSQuerySessionInformation.
const (
	wtsUserName     = 5
	wtsConnectState = 8
	wtsSessionInfo  = 24

	wtsCurrentSession = 0xFFFFFFFF
)

// wtsInfo mirrors WTSINFOW (the WTSSessionInfo class). Go's struct layout
// matches the C layout: the FILETIME fields are 8-byte aligned.
type wtsInfo struct {
	State                   int32
	SessionID               uint32
	IncomingBytes           uint32
	OutgoingBytes           uint32
	IncomingFrames          uint32
	OutgoingFrames          uint32
	IncomingCompressedBytes uint32
	OutgoingCompressedBytes uint32
	WinStationName          [32]uint16
	Domain                  [17]uint16
	UserName                [21]uint16
	ConnectTime             int64
	DisconnectTime          int64
	LastInputTime           int64
	LogonTime               int64
	CurrentTime             int64
}

// wtsQuery returns the buffer WTSQuerySessionInformation allocates. The caller
// frees it with wtsFree.
func wtsQuery(session uint32, class uint32) (buf unsafe.Pointer, size uint32, err error) {
	var p unsafe.Pointer
	r, _, e := procWTSQuerySessionInformation.Call(0, uintptr(session), uintptr(class),
		uintptr(unsafe.Pointer(&p)), uintptr(unsafe.Pointer(&size)))
	if r == 0 {
		return nil, 0, e
	}
	return p, size, nil
}

func wtsFree(p unsafe.Pointer) { windows.WTSFreeMemory(uintptr(p)) }

func wtsQueryString(session uint32, class uint32) (string, error) {
	p, _, err := wtsQuery(session, class)
	if err != nil {
		return "", err
	}
	defer wtsFree(p)
	return windows.UTF16PtrToString((*uint16)(p)), nil
}

func wtsConnectStateOf(session uint32) (int32, error) {
	p, size, err := wtsQuery(session, wtsConnectState)
	if err != nil {
		return 0, err
	}
	defer wtsFree(p)
	if size < 4 {
		return 0, errors.New("unexpected WTSConnectState size")
	}
	return *(*int32)(p), nil
}

// wtsLogonTime returns the session's logon time as unix milliseconds, or 0
// when it cannot be read.
func wtsLogonTime(session uint32) int64 {
	p, size, err := wtsQuery(session, wtsSessionInfo)
	if err != nil {
		return 0
	}
	defer wtsFree(p)
	if size < uint32(unsafe.Sizeof(wtsInfo{})) {
		return 0
	}
	ft := (*wtsInfo)(p).LogonTime
	if ft <= 0 {
		return 0
	}
	const unixEpochFiletime = 116444736000000000 // 1601-01-01 to 1970-01-01 in 100 ns units
	return (ft - unixEpochFiletime) / 10000
}
