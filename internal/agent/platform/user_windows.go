//go:build windows

package platform

import (
	"errors"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"harbor/internal/proto"
)

const (
	desktopSwitchDesktop = 0x0100 // DESKTOP_SWITCHDESKTOP

	mbIconInformation = 0x00000040
	mbSetForeground   = 0x00010000
	mbTopmost         = 0x00040000

	maxTitleRunes = 120
	maxTextRunes  = 1000

	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 is the handle value -4.
	dpiAwarenessPerMonitorV2 = ^uintptr(3)
)

type winUser struct {
	messages messageSlots
}

var dpiOnce sync.Once

// NewUserSide returns the helper-side implementation. The first call makes the
// process DPI aware, which is required for screenshots to cover the real pixels
// of a scaled display instead of a virtualised size.
func NewUserSide() UserSide {
	dpiOnce.Do(func() {
		if r, _, _ := procSetProcessDpiAwarenessCtx.Call(dpiAwarenessPerMonitorV2); r == 0 {
			procSetProcessDPIAware.Call()
		}
	})
	return &winUser{messages: newMessageSlots()}
}

// accountName reduces DOMAIN\user or user@domain to a lowercase account name.
func accountName(username string) string {
	if i := strings.LastIndexByte(username, '\\'); i >= 0 {
		username = username[i+1:]
	}
	if i := strings.IndexByte(username, '@'); i >= 0 {
		username = username[:i]
	}
	return strings.ToLower(username)
}

func (*winUser) CurrentUser() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	return accountName(u.Username)
}

// IsLocked is true while the Winlogon desktop (lock screen, sign-in screen,
// UAC prompt) is the input desktop or the session is not attached to a display.
// OpenInputDesktop with SWITCHDESKTOP access is denied to a normal process in
// exactly those cases.
func (*winUser) IsLocked() (bool, error) {
	if state, err := wtsConnectStateOf(wtsCurrentSession); err == nil && state != windows.WTSActive {
		return true, nil
	}
	h, _, _ := procOpenInputDesktop.Call(0, 0, desktopSwitchDesktop)
	if h == 0 {
		return true, nil
	}
	procCloseDesktop.Call(h)
	return false, nil
}

func windowText(hwnd windows.HWND) string {
	n, _, _ := procGetWindowTextLengthW.Call(uintptr(hwnd))
	if n == 0 {
		return ""
	}
	buf := make([]uint16, n+1)
	got, _, _ := procGetWindowTextW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16ToString(buf[:got])
}

// processName returns the executable name without directory or ".exe".
func processName(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return ""
	}
	base := filepath.Base(windows.UTF16ToString(buf[:size]))
	return strings.TrimSuffix(base, filepath.Ext(base))
}

// UWP and Settings windows are hosted in ApplicationFrameHost.exe; the app that
// owns the content is a child window created by another process.
var (
	childMu     sync.Mutex
	childHostID uint32
	childAppID  uint32
	childEnumCB = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		var pid uint32
		if _, err := windows.GetWindowThreadProcessId(windows.HWND(hwnd), &pid); err == nil && pid != 0 && pid != childHostID {
			childAppID = pid
			return 0 // stop enumerating
		}
		return 1
	})
)

func hostedAppProcess(hwnd windows.HWND, hostPID uint32) uint32 {
	childMu.Lock()
	defer childMu.Unlock()
	childHostID, childAppID = hostPID, 0
	windows.EnumChildWindows(hwnd, childEnumCB, nil)
	return childAppID
}

func (*winUser) Foreground() (proto.Foreground, error) {
	hwnd := windows.GetForegroundWindow()
	if hwnd == 0 {
		return proto.Foreground{}, nil
	}
	var pid uint32
	if _, err := windows.GetWindowThreadProcessId(hwnd, &pid); err != nil || pid == 0 {
		return proto.Foreground{}, errors.New("the foreground window has no process")
	}
	app := processName(pid)
	if strings.EqualFold(app, "ApplicationFrameHost") {
		if inner := hostedAppProcess(hwnd, pid); inner != 0 {
			if name := processName(inner); name != "" {
				app = name
			}
		}
	}
	return proto.Foreground{App: app, Title: windowText(hwnd)}, nil
}

func (*winUser) LockScreen() error {
	if r, _, err := procLockWorkStation.Call(); r == 0 {
		return err
	}
	return nil
}

func (u *winUser) Screenshot(maxWidth, quality int) ([]byte, int, int, error) {
	if locked, _ := u.IsLocked(); locked {
		return nil, 0, 0, errors.New("the screen is locked")
	}
	img, err := capturePrimaryDisplay()
	if err != nil {
		return nil, 0, 0, err
	}
	return encodeScreenshot(img, maxWidth, quality)
}

// Notify shows a topmost message box on its own goroutine and returns at once.
// The box stays until the child closes it.
func (u *winUser) Notify(title, text string) error {
	titlePtr, err := windows.UTF16PtrFromString(clipRunes(title, maxTitleRunes))
	if err != nil {
		return err
	}
	textPtr, err := windows.UTF16PtrFromString(clipRunes(text, maxTextRunes))
	if err != nil {
		return err
	}
	return u.messages.start(func() {
		// A message box belongs to the thread that creates it.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		_, _ = windows.MessageBox(0, textPtr, titlePtr, mbIconInformation|mbSetForeground|mbTopmost)
	})
}

// clipRunes shortens s to at most n characters. UTF16PtrFromString also rejects
// embedded NULs, which are removed first.
func clipRunes(s string, n int) string {
	s = strings.ReplaceAll(s, "\x00", "")
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
