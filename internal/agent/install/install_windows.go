//go:build windows

package install

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"harbor/internal/agent/platform"
)

const (
	agentFileName  = "harbor-agent.exe"
	serviceName    = "HarborAgent"
	serviceDisplay = "Harbor Agent"
	taskName       = "Harbor Helper"
)

func requireElevated() error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("this must be run as an administrator: right-click Command Prompt or PowerShell, choose Run as administrator, then run the command again")
	}
	return nil
}

// installDir is Program Files as the system reports it. The ProgramFiles
// environment variable is not used: a user can set their own copy of it.
func installDir() string {
	base, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, windows.KF_FLAG_DEFAULT)
	if err != nil || base == "" {
		base = `C:\Program Files`
	}
	return filepath.Join(base, "Harbor")
}

func prepareInstallDir(dir string) error { return platform.HardenInstallDir(dir) }

// system32 returns the full path of a Windows tool so a planted copy earlier
// in PATH, or a SystemRoot variable a user set, is never used as administrator.
func system32(exe string) string {
	dir, err := windows.GetSystemDirectory()
	if err != nil || dir == "" {
		dir = `C:\Windows\System32`
	}
	return filepath.Join(dir, exe)
}

func run(exe string, args ...string) ([]byte, error) {
	cmd := exec.Command(system32(exe), args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("%s %s: %w: %s", exe, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

// stopAgent stops the service and any helper still running from an earlier install.
func stopAgent(out io.Writer) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("opening the service manager: %w", err)
	}
	defer m.Disconnect()
	if s, err := m.OpenService(serviceName); err == nil {
		defer s.Close()
		if err := stopService(s); err != nil {
			return err
		}
	}
	killHelpers()
	return nil
}

func stopService(s *mgr.Service) error {
	st, err := s.Query()
	if err != nil {
		return err
	}
	if st.State != svc.Stopped {
		if _, err := s.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
			return fmt.Errorf("stopping the Harbor Agent service: %w", err)
		}
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		st, err := s.Query()
		if err != nil {
			return err
		}
		if st.State == svc.Stopped {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("the Harbor Agent service did not stop within 30 seconds")
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// killHelpers ends every running harbor-agent.exe. The service is already
// stopped when this is called, so only helpers are left.
func killHelpers() {
	_, _ = run("taskkill.exe", "/F", "/T", "/IM", agentFileName)
}

func registerAgent(out io.Writer, exe string) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("opening the service manager: %w", err)
	}
	defer m.Disconnect()

	cfg := mgr.Config{
		ServiceType:      windows.SERVICE_WIN32_OWN_PROCESS,
		StartType:        mgr.StartAutomatic,
		ErrorControl:     mgr.ErrorNormal,
		DisplayName:      serviceDisplay,
		Description:      "Enforces the screen time and web rules set in the Harbor parent app.",
		DelayedAutoStart: false,
	}
	fmt.Fprintf(out, "Registering the %s service ...\n", serviceDisplay)
	s, err := m.OpenService(serviceName)
	if err == nil {
		defer s.Close()
		cfg.BinaryPathName = windows.ComposeCommandLine([]string{exe, "service"})
		if err := s.UpdateConfig(cfg); err != nil {
			return fmt.Errorf("updating the service: %w", err)
		}
	} else {
		s, err = m.CreateService(serviceName, exe, cfg, "service")
		if err != nil {
			return fmt.Errorf("creating the service: %w", err)
		}
		defer s.Close()
	}
	actions := []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
	}
	if err := s.SetRecoveryActions(actions, 86400); err != nil {
		return fmt.Errorf("setting the restart-on-failure rule: %w", err)
	}
	if err := s.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return fmt.Errorf("setting the restart-on-failure rule: %w", err)
	}
	if sddl, err := run("sc.exe", "sdshow", serviceName); err != nil {
		return err
	} else if bad := unsafeServiceACEs(string(sddl)); len(bad) > 0 {
		return fmt.Errorf("the service permissions allow non-administrators to stop it (%s); refusing to continue", strings.Join(bad, ""))
	}

	fmt.Fprintf(out, "Registering the %q logon task ...\n", taskName)
	if err := createHelperTask(exe); err != nil {
		return err
	}
	if err := registerSafeBoot(); err != nil {
		return err
	}

	fmt.Fprintln(out, "Starting the service ...")
	if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return fmt.Errorf("starting the service: %w", err)
	}
	return nil
}

// registerSafeBoot makes Windows start the agent service in Safe Mode and Safe
// Mode with Networking as well.
func registerSafeBoot() error {
	for _, path := range safeBootKeys(serviceName) {
		k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, path, registry.SET_VALUE)
		if err != nil {
			return fmt.Errorf("registering the service for Safe Mode: %w", err)
		}
		err = k.SetStringValue("", safeBootValue)
		k.Close()
		if err != nil {
			return fmt.Errorf("registering the service for Safe Mode: %w", err)
		}
	}
	return nil
}

// removeSafeBoot deletes the Safe Mode registration; keys that are already gone are fine.
func removeSafeBoot() error {
	var errs []error
	for _, path := range safeBootKeys(serviceName) {
		if err := registry.DeleteKey(registry.LOCAL_MACHINE, path); err != nil && !errors.Is(err, registry.ErrNotExist) {
			errs = append(errs, fmt.Errorf("removing the Safe Mode registration: %w", err))
		}
	}
	return errors.Join(errs...)
}

// safeBootRegistered reports whether both Safe Mode keys hold the expected value.
func safeBootRegistered() bool {
	for _, path := range safeBootKeys(serviceName) {
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.QUERY_VALUE)
		if err != nil {
			return false
		}
		v, _, err := k.GetStringValue("")
		k.Close()
		if err != nil || v != safeBootValue {
			return false
		}
	}
	return true
}

func createHelperTask(exe string) error {
	// The task definition goes into the protected data folder, not the temporary
	// folder: schtasks reads it after it is written, and nobody but SYSTEM and
	// administrators may change a file there in between.
	f, err := os.CreateTemp(platform.NewSystemSide().DataDir(), "harbor-task-*.xml")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(utf16LEWithBOM(helperTaskXML(exe))); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	_, err = run("schtasks.exe", "/Create", "/TN", taskName, "/XML", f.Name(), "/F")
	return err
}

func unregisterAgent(out io.Writer) error {
	var errs []error
	if taskExists() {
		if _, err := run("schtasks.exe", "/Delete", "/TN", taskName, "/F"); err != nil {
			errs = append(errs, err)
		}
	}
	m, err := mgr.Connect()
	if err != nil {
		return errors.Join(append(errs, fmt.Errorf("opening the service manager: %w", err))...)
	}
	defer m.Disconnect()
	if s, err := m.OpenService(serviceName); err == nil {
		defer s.Close()
		if err := stopService(s); err != nil {
			errs = append(errs, err)
		}
		if err := s.Delete(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
			errs = append(errs, fmt.Errorf("deleting the service: %w", err))
		}
	}
	errs = append(errs, removeSafeBoot())
	killHelpers()
	return errors.Join(errs...)
}

func taskExists() bool {
	_, err := run("schtasks.exe", "/Query", "/TN", taskName)
	return err == nil
}

func agentStatus(out io.Writer) {
	state := "not installed"
	if m, err := mgr.Connect(); err == nil {
		defer m.Disconnect()
		if s, err := m.OpenService(serviceName); err == nil {
			defer s.Close()
			state = "installed"
			if st, err := s.Query(); err == nil {
				state = serviceStateName(st.State)
			}
		}
	}
	fmt.Fprintf(out, "Agent service:   %s\n", state)
	fmt.Fprintf(out, "Helper task:     %s\n", yesNo(taskExists()))
	fmt.Fprintf(out, "Safe Mode:       %s\n", yesNo(safeBootRegistered()))
}

func serviceStateName(s svc.State) string {
	switch s {
	case svc.Running:
		return "running"
	case svc.Stopped:
		return "stopped"
	case svc.StartPending:
		return "starting"
	case svc.StopPending:
		return "stopping"
	default:
		return "installed"
	}
}

func printNextSteps(out io.Writer, exe string) {
	fmt.Fprintf(out, "The agent is in %s and starts by itself with Windows, including in Safe Mode.\n", filepath.Dir(exe))
	fmt.Fprintln(out, "Turn on BitLocker (or device encryption) so the disk cannot be changed from another system.")
	fmt.Fprintln(out, "Check it any time with: harbor-setup status")
}
