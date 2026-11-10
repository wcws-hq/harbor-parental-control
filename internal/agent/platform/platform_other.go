//go:build !windows && !darwin

package platform

import (
	"context"
	"net/netip"
	"os/signal"
	"syscall"

	"harbor/internal/proto"
)

// Harbor supports Windows and macOS. On any other OS every capability reports
// ErrUnsupported so the module still builds (CI, linting).

type unsupportedUser struct{}
type unsupportedSystem struct{}

func NewUserSide() UserSide     { return unsupportedUser{} }
func NewSystemSide() SystemSide { return unsupportedSystem{} }

func RunService(name string, fn func(ctx context.Context) error) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return fn(ctx)
}

func (unsupportedUser) CurrentUser() string     { return "" }
func (unsupportedUser) IsLocked() (bool, error) { return false, ErrUnsupported }
func (unsupportedUser) Foreground() (proto.Foreground, error) {
	return proto.Foreground{}, ErrUnsupported
}
func (unsupportedUser) LockScreen() error { return ErrUnsupported }
func (unsupportedUser) Screenshot(int, int) ([]byte, int, int, error) {
	return nil, 0, 0, ErrUnsupported
}
func (unsupportedUser) Notify(string, string) error { return ErrUnsupported }

func (unsupportedSystem) DataDir() string                    { return "./harbor-data" }
func (unsupportedSystem) HardenDataDir() error               { return nil }
func (unsupportedSystem) ActiveUser() (string, error)        { return "", ErrUnsupported }
func (unsupportedSystem) Sessions() ([]proto.Session, error) { return nil, ErrUnsupported }
func (unsupportedSystem) AdminCheckIssue() string            { return "" }
func (unsupportedSystem) SetSystemProxy(int) error           { return ErrUnsupported }
func (unsupportedSystem) SystemProxyOK(int) bool             { return false }
func (unsupportedSystem) InstallCA(string) error             { return ErrUnsupported }
func (unsupportedSystem) CAInstalled(string) bool            { return false }
func (unsupportedSystem) BlockQUIC(bool) error               { return ErrUnsupported }
func (unsupportedSystem) QUICBlocked() bool                  { return false }
func (unsupportedSystem) UpstreamDNS() ([]string, error)     { return nil, ErrUnsupported }
func (unsupportedSystem) SetSystemDNS() error                { return ErrUnsupported }
func (unsupportedSystem) SystemDNSOK() bool                  { return false }
func (unsupportedSystem) RestoreSystemDNS() error            { return ErrUnsupported }
func (unsupportedSystem) ApplyBrowserPolicies(int) error     { return ErrUnsupported }
func (unsupportedSystem) Teardown(string) error              { return ErrUnsupported }
func (unsupportedSystem) EnsureHelpers() error               { return ErrUnsupported }
func (unsupportedSystem) RestartHelper(string) error         { return ErrUnsupported }
func (unsupportedSystem) HelperNonce() string                { return "" }
func (unsupportedSystem) HelperPeer(netip.AddrPort, netip.AddrPort) (string, error) {
	return "", ErrUnsupported
}
func (unsupportedSystem) SessionState(string) (SessionState, error) {
	return SessionState{}, ErrUnsupported
}
func (unsupportedSystem) ForceLock(string, ForceLevel) error { return ErrUnsupported }
