//go:build darwin

package platform

import (
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"harbor/internal/agent/pki"
	"harbor/internal/proto"
)

const (
	networksetup   = "/usr/sbin/networksetup"
	securityTool   = "/usr/bin/security"
	pfctl          = "/sbin/pfctl"
	launchctl      = "/bin/launchctl"
	systemKeychain = "/Library/Keychains/System.keychain"
	pfConfPath     = "/etc/pf.conf"
	pfAnchorName   = "com.harbor"
	pfAnchorPath   = "/etc/pf.anchors/com.harbor"
	pfRule         = "block drop out quick proto udp from any to any port 443"
	pfTokenFile    = "pf.token"
	managedPrefs   = "/Library/Managed Preferences"
)

var (
	managedPlists = []string{
		filepath.Join(managedPrefs, "com.google.Chrome.plist"),
		filepath.Join(managedPrefs, "com.microsoft.Edge.plist"),
	}
	firefoxApps = []string{
		"/Applications/Firefox.app",
		"/Applications/Firefox Developer Edition.app",
		"/Applications/Firefox Nightly.app",
	}
)

type darwinSystem struct{}

func NewSystemSide() SystemSide { return darwinSystem{} }

func (darwinSystem) DataDir() string { return macDataDir }

// HardenDataDir makes the data directory root-owned. It stays traversable (but
// not listable) by everyone because the per-user helper must reach bin/harbor-agent
// below it; every file the agent writes beside it is mode 0600 and owned by root.
func (darwinSystem) HardenDataDir() error {
	if err := os.MkdirAll(macDataDir, 0o711); err != nil {
		return err
	}
	if err := os.Chown(macDataDir, 0, 0); err != nil {
		return err
	}
	return os.Chmod(macDataDir, 0o711)
}

func (darwinSystem) ActiveUser() (string, error) {
	uid, ok := consoleUID()
	if !ok {
		return "", nil
	}
	return accountName(uid), nil
}

// macDirectory is the part of the local account database that changes rarely.
type macDirectory struct {
	uids   map[string]string // record name -> user id
	shells map[string]string // record name -> login shell
}

const dscl = "/usr/bin/dscl"

var (
	macAdmins     = ttlCache[map[string]bool]{ttl: directoryCache}
	macAccounts   = ttlCache[macDirectory]{ttl: directoryCache}
	macAdminIssue issueFlag
)

// loadMacAdmins reads the members of the admin group.
func loadMacAdmins() (map[string]bool, error) {
	out, err := runCmd(dscl, ".", "-read", "/Groups/admin", "GroupMembership")
	if err != nil {
		return nil, err
	}
	return parseGroupMembers(string(out)), nil
}

func loadMacDirectory() (macDirectory, error) {
	uids, err := runCmd(dscl, ".", "-list", "/Users", "UniqueID")
	if err != nil {
		return macDirectory{}, err
	}
	shells, err := runCmd(dscl, ".", "-list", "/Users", "UserShell")
	if err != nil {
		return macDirectory{}, err
	}
	return macDirectory{uids: parseDsclList(string(uids)), shells: parseDsclList(string(shells))}, nil
}

// Sessions reports the console user as active and every other logged in
// graphical user (Fast User Switching) as disconnected. This list says nothing
// about locking: the core asks SessionState for the console session.
// Accounts that can sign in but have not yet are added as disconnected. Admin
// comes from the members of the admin group; when that cannot be read, nobody
// is reported as an administrator.
func (s darwinSystem) Sessions() ([]proto.Session, error) {
	uids, err := GUIUserIDs()
	if err != nil {
		return nil, err
	}
	admins, adminErr := macAdmins.get(loadMacAdmins)
	macAdminIssue.set(adminErr != nil, adminErr)
	console, hasConsole := consoleUID()
	var out []proto.Session
	for _, uid := range uids {
		name := accountName(uid)
		if name == "" {
			continue
		}
		state := "disconnected"
		if hasConsole && uid == console {
			state = "active"
		}
		out = append(out, proto.Session{User: name, State: state, Admin: admins[name]})
	}
	dir, err := macAccounts.get(loadMacDirectory)
	if err != nil {
		slog.Debug("cannot list local accounts", "err", err)
		return out, nil
	}
	return mergeAccounts(out, macLocalAccounts(dir.uids, dir.shells, admins)), nil
}

func (darwinSystem) AdminCheckIssue() string { return macAdminIssue.message() }

func listServices() ([]string, error) {
	out, err := runCmd(networksetup, "-listallnetworkservices")
	if err != nil {
		return nil, err
	}
	return parseNetworkServices(string(out)), nil
}

func (darwinSystem) SetSystemProxy(port int) error {
	services, err := listServices()
	if err != nil {
		return err
	}
	p := strconv.Itoa(port)
	var errs []error
	for _, svc := range services {
		for _, args := range [][]string{
			{"-setwebproxy", svc, "127.0.0.1", p},
			{"-setsecurewebproxy", svc, "127.0.0.1", p},
			{"-setwebproxystate", svc, "on"},
			{"-setsecurewebproxystate", svc, "on"},
			{"-setproxybypassdomains", svc, "localhost", "127.0.0.1", "*.local"},
			{"-setautoproxystate", svc, "off"},
			{"-setproxyautodiscovery", svc, "off"},
		} {
			_, err := runCmd(networksetup, args...)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (darwinSystem) SystemProxyOK(port int) bool {
	services, err := listServices()
	if err != nil || len(services) == 0 {
		return false
	}
	for _, svc := range services {
		for _, get := range []string{"-getwebproxy", "-getsecurewebproxy"} {
			out, err := runCmd(networksetup, get, svc)
			if err != nil {
				return false
			}
			p := parseProxyInfo(string(out))
			if !p.enabled || p.server != "127.0.0.1" || p.port != port {
				return false
			}
		}
	}
	return true
}

// InstallCA trusts the root and then withdraws every older root with Harbor's
// name (a rotated root, or the root of a key that was lost), so two Harbor
// roots are never trusted at the same time for longer than this call.
func (darwinSystem) InstallCA(certPEMPath string) error {
	thumb, err := certThumbprint(certPEMPath)
	if err != nil {
		return err
	}
	if _, err := runCmd(securityTool, "add-trusted-cert", "-d", "-r", "trustRoot", "-k", systemKeychain, certPEMPath); err != nil {
		return err
	}
	return removeHarborRoots(thumb)
}

// keychainHas reports whether the System keychain holds a certificate with the thumbprint.
func keychainHas(thumbprint string) bool {
	out, err := runCmd(securityTool, "find-certificate", "-a", "-Z", systemKeychain)
	return err == nil && parseSecurityHashes(string(out))[thumbprint]
}

// CAInstalled is true when the certificate is in the System keychain and the
// system trust evaluation accepts it as a root.
func (darwinSystem) CAInstalled(certPEMPath string) bool {
	thumb, err := certThumbprint(certPEMPath)
	if err != nil || !keychainHas(thumb) {
		return false
	}
	_, err = runCmd(securityTool, "verify-cert", "-c", certPEMPath, "-L", "-q")
	return err == nil
}

func pfEnabled() bool {
	out, err := runCmd(pfctl, "-s", "info")
	return err == nil && strings.Contains(string(out), "Status: Enabled")
}

func (s darwinSystem) BlockQUIC(on bool) error {
	if on {
		return s.enableQUICBlock()
	}
	return s.disableQUICBlock()
}

func (s darwinSystem) enableQUICBlock() error {
	if s.QUICBlocked() {
		return nil
	}
	if err := os.WriteFile(pfAnchorPath, []byte(pfRule+"\n"), 0o644); err != nil {
		return err
	}
	conf, err := os.ReadFile(pfConfPath)
	if err != nil {
		return err
	}
	body := []string{
		fmt.Sprintf("anchor %q", pfAnchorName),
		fmt.Sprintf("load anchor %q from %q", pfAnchorName, pfAnchorPath),
	}
	if updated := withMarkedBlock(string(conf), body); updated != string(conf) {
		if err := writeFileAtomic(pfConfPath, []byte(updated), 0o644); err != nil {
			return err
		}
	}
	if _, err := runCmd(pfctl, "-f", pfConfPath); err != nil {
		return err
	}
	if pfEnabled() {
		return nil
	}
	out, err := runCmd(pfctl, "-E")
	if err != nil {
		return err
	}
	if token := parsePfToken(string(out)); token != "" {
		return os.WriteFile(filepath.Join(macDataDir, pfTokenFile), []byte(token), 0o600)
	}
	return nil
}

func (darwinSystem) disableQUICBlock() error {
	var errs []error
	if conf, err := os.ReadFile(pfConfPath); err == nil {
		if updated := withoutMarkedBlock(string(conf)); updated != string(conf) {
			errs = append(errs, writeFileAtomic(pfConfPath, []byte(updated), 0o644))
		}
	}
	if err := os.Remove(pfAnchorPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, err)
	}
	if _, err := os.Stat(pfConfPath); err == nil {
		_, err := runCmd(pfctl, "-f", pfConfPath)
		errs = append(errs, err)
	}
	_, _ = runCmd(pfctl, "-a", pfAnchorName, "-F", "all") // the anchor is already unreferenced; flush is belt and braces
	tokenPath := filepath.Join(macDataDir, pfTokenFile)
	if token, err := os.ReadFile(tokenPath); err == nil {
		if _, err := runCmd(pfctl, "-X", strings.TrimSpace(string(token))); err != nil {
			errs = append(errs, err)
		}
		errs = append(errs, os.Remove(tokenPath))
	}
	return errors.Join(errs...)
}

func (darwinSystem) QUICBlocked() bool {
	if !pfEnabled() {
		return false
	}
	out, err := runCmd(pfctl, "-a", pfAnchorName, "-sr")
	if err != nil {
		return false
	}
	rules := string(out)
	return strings.Contains(rules, "block") && strings.Contains(rules, "udp") && strings.Contains(rules, "443")
}

func (darwinSystem) ApplyBrowserPolicies(int) error {
	var errs []error
	changed := false
	if err := os.MkdirAll(managedPrefs, 0o755); err != nil {
		errs = append(errs, err)
	} else {
		for _, path := range managedPlists {
			c, err := applyManagedPlist(path)
			errs = append(errs, err)
			if err == nil {
				errs = append(errs, os.Chown(path, 0, 0))
			}
			changed = changed || c
		}
	}
	if changed {
		restartPrefsDaemon()
	}
	for _, app := range firefoxApps {
		if _, err := os.Stat(app); err != nil {
			continue
		}
		errs = append(errs, applyFirefoxFile(firefoxPolicyPath(app)))
	}
	return errors.Join(errs...)
}

func firefoxPolicyPath(app string) string {
	return filepath.Join(app, "Contents", "Resources", "distribution", "policies.json")
}

// restartPrefsDaemon makes cfprefsd re-read /Library/Managed Preferences.
// launchd starts it again on demand.
func restartPrefsDaemon() {
	_, _ = runCmd("/usr/bin/killall", "cfprefsd")
}

func (s darwinSystem) Teardown(certPEMPath string) error {
	var errs []error
	errs = append(errs, s.RestoreSystemDNS())

	if services, err := listServices(); err != nil {
		errs = append(errs, err)
	} else {
		for _, svc := range services {
			for _, args := range [][]string{
				{"-setwebproxystate", svc, "off"},
				{"-setsecurewebproxystate", svc, "off"},
			} {
				_, err := runCmd(networksetup, args...)
				errs = append(errs, err)
			}
		}
	}

	errs = append(errs, removeCA(certPEMPath))
	errs = append(errs, s.BlockQUIC(false))

	for _, path := range managedPlists {
		errs = append(errs, revertManagedPlist(path))
	}
	restartPrefsDaemon()
	for _, app := range firefoxApps {
		errs = append(errs, revertFirefoxFile(firefoxPolicyPath(app)))
	}
	return errors.Join(errs...)
}

// removeCA withdraws trust from every root named like Harbor's, the current one
// and any older one left by a rotation, and does not need the PEM file.
func removeCA(string) error { return removeHarborRoots("") }

// removeHarborRoots deletes every certificate named like Harbor's root from the
// System keychain, with its trust settings, except the one whose thumbprint is
// keep. An empty keep removes all of them (uninstall).
func removeHarborRoots(keep string) error {
	// find-certificate exits non-zero when nothing matches.
	out, err := runCmd(securityTool, "find-certificate", "-a", "-c", pki.CommonName, "-p", systemKeychain)
	if err != nil {
		return nil
	}
	var errs []error
	for _, r := range supersededRoots(harborRootsFromPEM(out), keep) {
		errs = append(errs, deleteKeychainRoot(r))
	}
	return errors.Join(errs...)
}

// deleteKeychainRoot removes the trust setting, which needs the certificate as a
// file, and then the keychain entry.
func deleteKeychainRoot(r harborRoot) error {
	dir, err := os.MkdirTemp("", "harbor-root-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "root.pem")
	if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: r.der}), 0o600); err != nil {
		return err
	}
	_, _ = runCmd(securityTool, "remove-trusted-cert", "-d", file) // fails harmlessly when no trust setting exists
	_, err = runCmd(securityTool, "delete-certificate", "-Z", r.thumb, systemKeychain)
	return err
}

// EnsureHelpers loads the helper LaunchAgent into the console user's GUI
// domain when it is missing, for example right after login before launchd has
// picked the plist up, or after the user removed it. A user can also switch the
// job off for their own domain (launchctl disable), after which launchd refuses
// to load it; root re-enables it first.
func (darwinSystem) EnsureHelpers() error {
	uid, ok := consoleUID()
	if !ok {
		return nil
	}
	if _, err := os.Stat(HelperLaunchAgentPath); err != nil {
		return err
	}
	domain := "gui/" + strconv.Itoa(uid)
	if _, err := runCmd(launchctl, "print", domain+"/"+HelperLabel); err == nil {
		return nil
	}
	_, _ = runCmd(launchctl, "enable", domain+"/"+HelperLabel)
	_, err := runCmd(launchctl, "bootstrap", domain, HelperLaunchAgentPath)
	return err
}
