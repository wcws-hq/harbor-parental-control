//go:build darwin

package install

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"harbor/internal/agent/platform"
)

const (
	agentFileName = "harbor-agent"
	daemonLabel   = "com.harbor.agent"
	daemonPath    = "/Library/LaunchDaemons/" + daemonLabel + ".plist"
	launchctl     = "/bin/launchctl"
	logFile       = "agent.log"
)

func requireElevated() error {
	if os.Geteuid() != 0 {
		return errors.New("this must be run as an administrator: put sudo in front of the command and run it again")
	}
	return nil
}

func installDir() string {
	return filepath.Join(platform.NewSystemSide().DataDir(), "bin")
}

func prepareInstallDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.Chown(dir, 0, 0); err != nil {
		return err
	}
	return os.Chmod(dir, 0o755)
}

func run(name string, args ...string) ([]byte, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("%s %s: %w: %s", filepath.Base(name), strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

// loaded reports whether launchd knows the job in the domain.
func loaded(domain, label string) bool {
	_, err := run(launchctl, "print", domain+"/"+label)
	return err == nil
}

func guiDomains() []string {
	uids, err := platform.GUIUserIDs()
	if err != nil {
		return nil
	}
	d := make([]string, len(uids))
	for i, uid := range uids {
		d[i] = "gui/" + strconv.Itoa(uid)
	}
	return d
}

func stopAgent(out io.Writer) error {
	return unloadAll()
}

// unloadAll boots out the daemon and every user's helper. Jobs that are not
// loaded are skipped.
func unloadAll() error {
	var errs []error
	for _, domain := range guiDomains() {
		if loaded(domain, platform.HelperLabel) {
			if _, err := run(launchctl, "bootout", domain+"/"+platform.HelperLabel); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if loaded("system", daemonLabel) {
		if _, err := run(launchctl, "bootout", "system/"+daemonLabel); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// writePlist writes a root-owned, world-readable property list. launchd
// refuses plists that anyone else can modify.
func writePlist(path string, job launchdJob) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, job.plist(), 0o644); err != nil {
		return err
	}
	if err := os.Chown(path, 0, 0); err != nil {
		return err
	}
	return os.Chmod(path, 0o644)
}

func registerAgent(out io.Writer, exe string) error {
	// The downloaded program carries a quarantine flag that makes Gatekeeper
	// block it; the administrator has chosen to install it.
	_, _ = run("/usr/bin/xattr", "-dr", "com.apple.quarantine", exe)
	if err := os.Chown(exe, 0, 0); err != nil {
		return err
	}

	log := filepath.Join(platform.NewSystemSide().DataDir(), logFile)
	// launchd creates the output file itself, readable by everyone, before the
	// agent can open it with its own mode. Create it first, root-only.
	if err := prepareLogFile(log, 0, 0); err != nil {
		return err
	}
	daemon := launchdJob{
		Label:            daemonLabel,
		Program:          exe,
		Args:             []string{"service"},
		KeepAlive:        true,
		StdoutPath:       log,
		StderrPath:       log,
		ThrottleInterval: 5,
	}
	helper := launchdJob{
		Label:       platform.HelperLabel,
		Program:     exe,
		Args:        []string{"helper"},
		KeepAlive:   true,
		AquaOnly:    true,
		Interactive: true,
	}
	fmt.Fprintln(out, "Registering the Harbor launch daemon and helper ...")
	if err := writePlist(daemonPath, daemon); err != nil {
		return err
	}
	if err := writePlist(platform.HelperLaunchAgentPath, helper); err != nil {
		return err
	}
	if _, err := run(launchctl, "bootstrap", "system", daemonPath); err != nil {
		return err
	}
	// The daemon's own EnsureHelpers loads the helper for the signed-in user;
	// doing it here as well makes it start without waiting for the first check.
	if err := platform.NewSystemSide().EnsureHelpers(); err != nil {
		fmt.Fprintf(out, "The helper will start at the next sign in (%v).\n", err)
	}
	return nil
}

func unregisterAgent(out io.Writer) error {
	errs := []error{unloadAll()}
	for _, p := range []string{daemonPath, platform.HelperLaunchAgentPath} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	// A helper that was not loaded through launchd, or that outlived its job,
	// still holds the screen; make sure none remain.
	_, _ = run("/usr/bin/pkill", "-f", filepath.Join(installDir(), agentFileName))
	time.Sleep(200 * time.Millisecond)
	return errors.Join(errs...)
}

func agentStatus(out io.Writer) {
	state := "not installed"
	if _, err := os.Stat(daemonPath); err == nil {
		state = "installed but not running"
		if loaded("system", daemonLabel) {
			state = "running"
		}
	}
	fmt.Fprintf(out, "Agent daemon:    %s\n", state)
	helper := "not running"
	for _, d := range guiDomains() {
		if loaded(d, platform.HelperLabel) {
			helper = "running"
		}
	}
	fmt.Fprintf(out, "Helper:          %s\n", helper)
}

func printNextSteps(out io.Writer, exe string) {
	fmt.Fprintln(out)
	fmt.Fprintln(out, "One step is left on this Mac. Open System Settings, Privacy & Security,")
	fmt.Fprintln(out, "Screen Recording, and turn on harbor-agent. Without it Harbor cannot take")
	fmt.Fprintln(out, "screenshots or read window titles.")
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Starting a Mac in Safe Mode turns off programs like Harbor, so Harbor cannot")
	fmt.Fprintln(out, "run there. To keep Safe Mode and other startup tricks out of reach, turn on")
	fmt.Fprintln(out, "FileVault (System Settings, Privacy & Security) and, on a Mac with an Intel")
	fmt.Fprintln(out, "chip, set a firmware password. Without them anyone at the keyboard can start")
	fmt.Fprintln(out, "the Mac in Safe Mode.")
	fmt.Fprintln(out, "Check it any time with: sudo harbor-setup status")
}

// prepareLogFile creates the agent log with mode 0600 owned by uid and gid, or
// tightens one that already exists. launchd would otherwise create the file
// itself, readable by everyone, before the agent can open it.
func prepareLogFile(path string, uid, gid int) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Chown(uid, gid); err != nil {
		return err
	}
	return f.Chmod(0o600)
}
