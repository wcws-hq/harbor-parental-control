//go:build windows

package platform

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

// RunService runs fn as the entry point of a Windows service when the Service
// Control Manager started the process, otherwise until SIGINT or SIGTERM.
func RunService(name string, fn func(ctx context.Context) error) error {
	isService, err := svc.IsWindowsService()
	if err != nil {
		return err
	}
	if !isService {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return fn(ctx)
	}
	h := &serviceHandler{fn: fn}
	if err := svc.Run(name, h); err != nil {
		return err
	}
	return h.err
}

// stopGrace is how long a service may take to return after Stop before the
// process gives up waiting and lets the SCM tear it down.
const stopGrace = 20 * time.Second

type serviceHandler struct {
	fn  func(ctx context.Context) error
	err error
}

func (h *serviceHandler) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	const accepted = svc.AcceptStop | svc.AcceptShutdown
	status <- svc.Status{State: svc.StartPending}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- h.fn(ctx) }()
	status <- svc.Status{State: svc.Running, Accepts: accepted}

	for {
		select {
		case req := <-requests:
			switch req.Cmd {
			case svc.Interrogate:
				status <- req.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending}
				cancel()
				select {
				case h.err = <-done:
				case <-time.After(stopGrace):
					h.err = errors.New("the agent did not stop in time")
				}
				return false, exitCode(h.err)
			}
		case err := <-done:
			// The agent returned by itself, for example after being unpaired.
			h.err = err
			status <- svc.Status{State: svc.StopPending}
			return false, exitCode(err)
		}
	}
}

func exitCode(err error) uint32 {
	if err != nil {
		return 1
	}
	return 0
}

// protectPath replaces the DACL of path with the one described by sddl, with
// inheritance from the parent cut off, and makes Administrators the owner.
// Existing children pick up the new inheritable entries.
func protectPath(path, sddl string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !fi.IsDir() || fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return fmt.Errorf("%s is not a plain directory", path)
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	info := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	var owner *windows.SID
	if !ownedByTrusted(path) {
		owner, err = windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
		if err != nil {
			return err
		}
		info |= windows.OWNER_SECURITY_INFORMATION
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, info, owner, nil, dacl, nil)
}

// ownedByTrusted reports whether SYSTEM or Administrators already own path. A
// directory owned by anyone else (for example one a user created before the
// install) can be re-permissioned by that owner, so ownership is taken over.
func ownedByTrusted(path string) bool {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return false
	}
	for _, kind := range []windows.WELL_KNOWN_SID_TYPE{windows.WinLocalSystemSid, windows.WinBuiltinAdministratorsSid} {
		sid, err := windows.CreateWellKnownSid(kind)
		if err == nil && owner.Equals(sid) {
			return true
		}
	}
	return false
}

// HardenInstallDir creates dir if needed and limits it to SYSTEM and
// Administrators for writing. Everyone can read and run what is inside, which
// the per-user helper needs.
func HardenInstallDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return protectPath(dir, installDirSDDL)
}

// programData is C:\ProgramData as the system reports it. The ProgramData
// environment variable is not used: a user can set their own copy of it, and
// it would send an administrator's install into a folder they control.
func programData() string {
	if p, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, windows.KF_FLAG_DEFAULT); err == nil && p != "" {
		return p
	}
	return `C:\ProgramData`
}

// programFilesDirs lists the Program Files directories of this machine without duplicates.
func programFilesDirs() []string {
	var dirs []string
	seen := map[string]bool{}
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432"} {
		d := os.Getenv(env)
		if d == "" || seen[filepath.Clean(d)] {
			continue
		}
		seen[filepath.Clean(d)] = true
		dirs = append(dirs, d)
	}
	return dirs
}
