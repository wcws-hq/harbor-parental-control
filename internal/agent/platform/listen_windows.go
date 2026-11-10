//go:build windows

package platform

import (
	"net"
	"syscall"

	"golang.org/x/sys/windows"
)

// soExclusiveAddrUse is SO_EXCLUSIVEADDRUSE, defined by winsock as ~SO_REUSEADDR.
// golang.org/x/sys/windows does not export it. The value is passed through an
// int, so the 32-bit pattern 0xFFFFFFFB is written as its signed form.
const soExclusiveAddrUse = -5

// ListenConfig returns the configuration every Harbor loopback listener uses.
// On Windows a socket bound without SO_EXCLUSIVEADDRUSE can be shadowed by
// another user's socket on the same port when that one sets SO_REUSEADDR; the
// exclusive option makes the bind fail for them instead.
func ListenConfig() net.ListenConfig {
	return net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var serr error
		if err := c.Control(func(fd uintptr) {
			serr = windows.SetsockoptInt(windows.Handle(fd), windows.SOL_SOCKET, soExclusiveAddrUse, 1)
		}); err != nil {
			return err
		}
		return serr
	}}
}
