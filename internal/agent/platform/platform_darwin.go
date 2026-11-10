//go:build darwin

package platform

import (
	"context"
	"os"
	"os/signal"
	"os/user"
	"strconv"
	"strings"
	"syscall"
)

const (
	macDataDir = "/Library/Application Support/Harbor"

	// HelperLabel is the launchd label of the per-user helper.
	HelperLabel = "com.harbor.helper"
	// HelperLaunchAgentPath is where the installer writes the helper's LaunchAgent.
	HelperLaunchAgentPath = "/Library/LaunchAgents/" + HelperLabel + ".plist"
)

// RunService runs fn until SIGINT or SIGTERM. launchd stops the daemon with SIGTERM.
func RunService(name string, fn func(ctx context.Context) error) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return fn(ctx)
}

// consoleUID returns the uid that owns /dev/console, which is the user at the
// keyboard. At the login window it is root.
func consoleUID() (int, bool) {
	fi, err := os.Stat("/dev/console")
	if err != nil {
		return 0, false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Uid == 0 {
		return 0, false
	}
	return int(st.Uid), true
}

// accountName resolves a uid to a lowercase account name. System accounts
// (underscore prefix, root, loginwindow) are not people and give "".
func accountName(uid int) string {
	u, err := user.LookupId(strconv.Itoa(uid))
	if err != nil {
		return ""
	}
	name := u.Username
	if name == "" || name == "root" || name == "loginwindow" || name[0] == '_' {
		return ""
	}
	return strings.ToLower(name)
}

// GUIUserIDs lists the uids with a graphical login session on this Mac,
// including users who are switched away. The installer uses it to stop every
// user's helper.
func GUIUserIDs() ([]int, error) {
	out, err := runCmd("/bin/ps", "-Axo", "uid=,comm=")
	if err != nil {
		return nil, err
	}
	return parseLoginWindowUIDs(string(out)), nil
}
