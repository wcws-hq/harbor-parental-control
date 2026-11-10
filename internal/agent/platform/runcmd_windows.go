//go:build windows

package platform

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

// hideConsole keeps console tools from flashing a window on the user's desktop.
func hideConsole(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
}

// system32 is the full path of a Windows tool. The directory comes from the
// system, not from the SystemRoot variable, which a user can override.
func system32(exe string) string {
	dir, err := windows.GetSystemDirectory()
	if err != nil || dir == "" {
		dir = `C:\Windows\System32`
	}
	return filepath.Join(dir, exe)
}

// netsh runs netsh with a command line written exactly as netsh documents it
// (name="Harbor QUIC"). Go's argument escaping would instead wrap the whole
// name=value pair in quotes.
func netsh(args string) ([]byte, error) {
	exe := system32("netsh.exe")
	ctx, cancel := context.WithTimeout(context.Background(), cmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
		CmdLine:       `"` + exe + `" ` + args,
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("netsh %s: %w: %s", args, err, string(out))
	}
	return out, nil
}
