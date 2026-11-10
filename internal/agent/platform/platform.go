// Package platform is the operating-system boundary of the Harbor agent.
//
// The agent runs as two processes from one binary:
//
//   - service: runs as SYSTEM (Windows service) or root (launchd daemon). Owns the
//     server connection, the filtering proxy, policy, schedules and tamper repair.
//     Uses SystemSide.
//   - helper:  runs inside each signed-in child's desktop session as that user.
//     Does the things that need an interactive session: lock screen, screenshots,
//     foreground window, on-screen messages. Uses UserSide. The service never
//     trusts what a helper says about lock state or idle time: it asks the
//     operating system itself (SystemSide.SessionState).
//
// Per-OS implementations live in platform_windows.go and platform_darwin.go.
// platform_other.go returns ErrUnsupported so the module still compiles elsewhere.
package platform

import (
	"errors"
	"net/netip"

	"harbor/internal/proto"
)

var ErrUnsupported = errors.New("not supported on this operating system")

// HelperNonceFlag prefixes the nonce argument of a helper the service starts:
// "helper --nonce=<value>".
const HelperNonceFlag = "--nonce="

// ErrPeerUnknown means the operating system could not say which process owns a
// loopback connection. It is a failure of the lookup, not a verdict about the
// peer.
var ErrPeerUnknown = errors.New("cannot tell which process owns the connection")

// ErrNotHelper means the process on the other end of a connection is not a
// Harbor helper: wrong program, wrong session or wrong user.
var ErrNotHelper = errors.New("the peer is not the installed Harbor helper")

// SessionState is what the operating system itself says about a user's
// session. The service takes lock and idle state from here and never from a
// helper, which runs as the person being supervised and can say anything.
type SessionState struct {
	Locked  bool // lock screen, sign-in screen, or no display attached
	IdleSec int  // seconds since the last keyboard or mouse input; 0 when the system cannot say
}

// ForceLevel is how hard the service ends a session when it cannot rely on the
// helper to lock it.
type ForceLevel int

const (
	// ForceLock locks the session. Windows disconnects it, which leaves the
	// sign-in screen. macOS sleeps the display and then asks for the screen
	// lock from inside the user's login context.
	ForceLock ForceLevel = iota + 1
	// ForceEnd signs the user out and closes their programs. Windows logs the
	// session off. macOS boots the user's graphical login out of launchd.
	ForceEnd
)

// ErrPermission means the OS denied a capability the user must grant manually
// (macOS Screen Recording). The message is shown to the parent.
type ErrPermission struct{ What string }

func (e ErrPermission) Error() string { return e.What }

// UserSide runs in the user's own session. All methods must be safe for concurrent use.
type UserSide interface {
	CurrentUser() string                                                 // lowercase account name, no domain/machine prefix
	IsLocked() (bool, error)                                             // screen locked or at the login screen
	Foreground() (proto.Foreground, error)                               // frontmost app (exe name without .exe on Windows) and window title
	LockScreen() error                                                   // lock this session immediately
	Screenshot(maxWidth, quality int) (jpeg []byte, w, h int, err error) // primary display, JPEG
	Notify(title, text string) error                                     // visible, non-blocking, topmost message; returns immediately
}

// SystemSide runs as SYSTEM/root.
type SystemSide interface {
	DataDir() string                    // C:\ProgramData\Harbor or /Library/Application Support/Harbor
	HardenDataDir() error               // only SYSTEM/Administrators/root may read it
	ActiveUser() (string, error)        // user at the physical console, "" if none; lowercase
	Sessions() ([]proto.Session, error) // every interactive session plus local accounts that have not signed in yet (disconnected, since 0); lowercase user names; Admin set per account
	AdminCheckIssue() string            // "" while administrators can be told apart; otherwise the health issue to show (accounts that cannot be checked count as standard)
	SetSystemProxy(port int) error      // machine-wide HTTP+HTTPS proxy 127.0.0.1:port (all network services on macOS; HKLM + ProxySettingsPerUser=0 on Windows)
	SystemProxyOK(port int) bool
	InstallCA(certPEMPath string) error // trust the local root CA system-wide
	CAInstalled(certPEMPath string) bool
	BlockQUIC(on bool) error // block outbound UDP/443 (Windows Firewall rule / macOS pf anchor)
	QUICBlocked() bool
	UpstreamDNS() ([]string, error)                                   // resolver addresses the OS used before Harbor's DNS filter, host:port, never loopback; empty if unknown
	SetSystemDNS() error                                              // send all name lookups to 127.0.0.1:53 (Windows: NRPT catch-all rule; macOS: networksetup DNS servers); idempotent; remembers originals
	SystemDNSOK() bool                                                // lookups currently go to Harbor's filter
	RestoreSystemDNS() error                                          // put the original DNS settings back
	ApplyBrowserPolicies(proxyPort int) error                         // Chrome/Edge/Firefox: system proxy locked, DoH off, QUIC off, Firefox trusts OS roots
	Teardown(certPEMPath string) error                                // undo everything above: proxy, DNS, CA trust, QUIC rule, browser policies (used by uninstall)
	EnsureHelpers() error                                             // start the helper for every active session that lacks one (best effort)
	RestartHelper(user string) error                                  // replace the helper of user's console session: stop whatever runs there under the installed binary's path and start a fresh one
	HelperNonce() string                                              // random per-service-run value handed to the helpers the service starts itself; "" when the platform cannot pass one
	HelperPeer(remote, local netip.AddrPort) (user string, err error) // the user whose installed helper owns the loopback connection remote->local; ErrNotHelper for any other process, ErrPeerUnknown when the lookup itself failed
	SessionState(user string) (SessionState, error)                   // lock and idle state of user's console session as the OS reports it
	ForceLock(user string, level ForceLevel) error                    // lock or end user's session without the helper
}

// Factory functions, implemented per OS.
//   func NewUserSide() UserSide
//   func NewSystemSide() SystemSide
//   // RunService runs fn as the OS service entry point. On Windows, when started by the Service
//   // Control Manager it registers with SCM and cancels ctx on stop; elsewhere it just calls fn
//   // with a context cancelled on SIGINT/SIGTERM.
//   func RunService(name string, fn func(ctx context.Context) error) error
