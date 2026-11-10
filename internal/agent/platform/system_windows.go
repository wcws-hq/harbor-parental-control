//go:build windows

package platform

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"harbor/internal/proto"
)

const (
	quicRuleName      = "Harbor QUIC"
	policyUndoFile    = "browser-policies.json"
	inetSettingsKey   = `SOFTWARE\Microsoft\Windows\CurrentVersion\Internet Settings`
	userInetSettings  = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`
	inetPolicyKey     = `SOFTWARE\Policies\Microsoft\Windows\CurrentVersion\Internet Settings`
	proxyBypassLocal  = "<local>"
	wmSettingChange   = 0x001A
	hwndBroadcast     = 0xFFFF
	smtoAbortIfHung   = 0x0002
	broadcastWaitMsec = 1000
)

type winSystem struct{}

func NewSystemSide() SystemSide { return winSystem{} }

func (winSystem) DataDir() string { return filepath.Join(programData(), "Harbor") }

// HardenDataDir creates the data directory and limits it to SYSTEM and
// Administrators, so the signed-in child cannot read the device token, the
// root CA key or the activity spool.
func (s winSystem) HardenDataDir() error {
	dir := s.DataDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return protectPath(dir, dataDirSDDL)
}

func proxyServer(port int) string { return fmt.Sprintf("127.0.0.1:%d", port) }

// loadedUserHives lists the SIDs of user profiles whose registry hive is
// currently loaded under HKEY_USERS (every signed-in user).
func loadedUserHives() ([]string, error) {
	names, err := registry.USERS.ReadSubKeyNames(-1)
	if err != nil {
		return nil, err
	}
	var sids []string
	for _, n := range names {
		if strings.HasPrefix(n, "S-1-5-21-") && !strings.HasSuffix(n, "_Classes") {
			sids = append(sids, n)
		}
	}
	return sids, nil
}

func setProxyValues(root registry.Key, path, server string) error {
	k, _, err := registry.CreateKey(root, path, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if err := k.SetDWordValue("ProxyEnable", 1); err != nil {
		return err
	}
	if err := k.SetStringValue("ProxyServer", server); err != nil {
		return err
	}
	if err := k.SetStringValue("ProxyOverride", proxyBypassLocal); err != nil {
		return err
	}
	// A PAC script would take precedence over the fixed proxy.
	if err := k.DeleteValue("AutoConfigURL"); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

// SetSystemProxy points WinINET and WinHTTP at the local proxy for the whole
// machine: HKLM with the ProxySettingsPerUser policy off, every loaded user
// hive, and the WinHTTP default. A WM_SETTINGCHANGE broadcast follows. A
// service cannot broadcast into interactive sessions, so running programs
// notice the change when they next open a connection or re-read their proxy
// settings (Chrome and Edge watch the registry and pick it up immediately).
func (winSystem) SetSystemProxy(port int) error {
	server := proxyServer(port)
	var errs []error

	errs = append(errs, setProxyValues(registry.LOCAL_MACHINE, inetSettingsKey, server))
	errs = append(errs, setPerUserPolicy(0))

	sids, err := loadedUserHives()
	errs = append(errs, err)
	for _, sid := range sids {
		errs = append(errs, setProxyValues(registry.USERS, sid+`\`+userInetSettings, server))
	}

	_, err = netsh(fmt.Sprintf(`winhttp set proxy proxy-server="%s" bypass-list="%s"`, server, proxyBypassLocal))
	errs = append(errs, err)

	broadcastSettingChange()
	return errors.Join(errs...)
}

func setPerUserPolicy(value uint32) error {
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, inetPolicyKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetDWordValue("ProxySettingsPerUser", value)
}

func broadcastSettingChange() {
	area, err := windows.UTF16PtrFromString("Internet Settings")
	if err != nil {
		return
	}
	var result uintptr
	procSendMessageTimeoutW.Call(hwndBroadcast, wmSettingChange, 0, uintptr(unsafe.Pointer(area)),
		smtoAbortIfHung, broadcastWaitMsec, uintptr(unsafe.Pointer(&result)))
}

func proxyValuesOK(root registry.Key, path, server string) bool {
	k, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	if enable, _, err := k.GetIntegerValue("ProxyEnable"); err != nil || enable != 1 {
		return false
	}
	if got, _, err := k.GetStringValue("ProxyServer"); err != nil || got != server {
		return false
	}
	if _, _, err := k.GetStringValue("AutoConfigURL"); err == nil {
		return false
	}
	return true
}

func (winSystem) SystemProxyOK(port int) bool {
	server := proxyServer(port)
	if !proxyValuesOK(registry.LOCAL_MACHINE, inetSettingsKey, server) {
		return false
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, inetPolicyKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	perUser, _, err := k.GetIntegerValue("ProxySettingsPerUser")
	k.Close()
	if err != nil || perUser != 0 {
		return false
	}
	sids, err := loadedUserHives()
	if err != nil {
		return false
	}
	for _, sid := range sids {
		if !proxyValuesOK(registry.USERS, sid+`\`+userInetSettings, server) {
			return false
		}
	}
	return true
}

func certutil(args ...string) ([]byte, error) {
	return runCmd(system32("certutil.exe"), args...)
}

// InstallCA trusts the root and then withdraws every older root with Harbor's
// name (a rotated root, or the root of a key that was lost), so two Harbor
// roots are never trusted at the same time for longer than this call.
func (winSystem) InstallCA(certPEMPath string) error {
	thumb, err := certThumbprint(certPEMPath)
	if err != nil {
		return err
	}
	if _, err := certutil("-addstore", "-f", "Root", certPEMPath); err != nil {
		return err
	}
	return removeHarborRoots(thumb)
}

// CAInstalled asks certutil for the certificate by thumbprint in the machine
// Root store. certutil exits non-zero when nothing matches.
func (winSystem) CAInstalled(certPEMPath string) bool {
	thumb, err := certThumbprint(certPEMPath)
	if err != nil {
		return false
	}
	_, err = certutil("-store", "Root", thumb)
	return err == nil
}

func (s winSystem) BlockQUIC(on bool) error {
	blocked := s.QUICBlocked()
	switch {
	case on && !blocked:
		_, err := netsh(fmt.Sprintf(`advfirewall firewall add rule name="%s" dir=out action=block protocol=UDP remoteport=443 enable=yes profile=any`, quicRuleName))
		return err
	case !on && blocked:
		_, err := netsh(fmt.Sprintf(`advfirewall firewall delete rule name="%s"`, quicRuleName))
		return err
	}
	return nil
}

// QUICBlocked relies on netsh's exit code (0 when a rule with that name exists),
// not on its text, which is translated.
func (winSystem) QUICBlocked() bool {
	_, err := netsh(fmt.Sprintf(`advfirewall firewall show rule name="%s"`, quicRuleName))
	return err == nil
}

// hklmStore is the regStore over HKEY_LOCAL_MACHINE.
type hklmStore struct{}

func (hklmStore) Get(key, name string) (regEntry, bool, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, key, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return regEntry{}, false, nil
	}
	if err != nil {
		return regEntry{}, false, err
	}
	defer k.Close()
	_, kind, err := k.GetValue(name, nil)
	if errors.Is(err, registry.ErrNotExist) {
		return regEntry{}, false, nil
	}
	if err != nil {
		return regEntry{}, false, err
	}
	e := regEntry{Key: key, Name: name}
	switch kind {
	case registry.SZ, registry.EXPAND_SZ:
		e.Kind = regString
		e.Str, _, err = k.GetStringValue(name)
	case registry.DWORD:
		e.Kind = regDWord
		var v uint64
		v, _, err = k.GetIntegerValue(name)
		e.DWord = uint32(v)
	default:
		return regEntry{}, false, fmt.Errorf("%s\\%s has an unsupported value type %d", key, name, kind)
	}
	return e, err == nil, err
}

func (hklmStore) Set(e regEntry) error {
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, e.Key, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if e.Kind == regDWord {
		return k.SetDWordValue(e.Name, e.DWord)
	}
	return k.SetStringValue(e.Name, e.Str)
}

func (hklmStore) Delete(key, name string) error {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, key, registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer k.Close()
	if err := k.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

// DeleteKeyIfEmpty removes the key when it holds no values and no subkeys.
// registry.DeleteKey itself refuses to delete a key that has subkeys.
func (hklmStore) DeleteKeyIfEmpty(key string) error {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, key, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	info, err := k.Stat()
	k.Close()
	if err != nil {
		return err
	}
	if info.ValueCount > 0 || info.SubKeyCount > 0 {
		return nil
	}
	if err := registry.DeleteKey(registry.LOCAL_MACHINE, key); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

func (s winSystem) policyUndoPath() string { return filepath.Join(s.DataDir(), policyUndoFile) }

func firefoxPolicyPaths() []string {
	var paths []string
	for _, pf := range programFilesDirs() {
		for _, name := range []string{"Mozilla Firefox", "Firefox Developer Edition"} {
			dir := filepath.Join(pf, name)
			if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
				paths = append(paths, filepath.Join(dir, "distribution", "policies.json"))
			}
		}
	}
	return paths
}

// ApplyBrowserPolicies writes Chrome and Edge policy to the registry and
// merges Firefox policy into each Firefox install. What was there before is
// recorded so Teardown can restore it.
func (s winSystem) ApplyBrowserPolicies(int) error {
	undo, err := loadRegUndo(s.policyUndoPath())
	if err != nil {
		return err
	}
	undo, applyErr := applyRegPolicies(hklmStore{}, browserRegistryPolicies(), undo)
	errs := []error{applyErr}
	// Save even after a partial failure: the records say which values to undo.
	errs = append(errs, saveRegUndo(s.policyUndoPath(), undo))
	for _, path := range firefoxPolicyPaths() {
		errs = append(errs, applyFirefoxFile(path))
	}
	return errors.Join(errs...)
}

func (s winSystem) Teardown(certPEMPath string) error {
	var errs []error
	errs = append(errs, s.RestoreSystemDNS())
	errs = append(errs, clearProxy())
	errs = append(errs, removeCA(certPEMPath))
	errs = append(errs, s.BlockQUIC(false))

	undo, err := loadRegUndo(s.policyUndoPath())
	errs = append(errs, err)
	if err == nil {
		if revertErr := revertRegPolicies(hklmStore{}, undo); revertErr != nil {
			errs = append(errs, revertErr)
		} else if rmErr := os.Remove(s.policyUndoPath()); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			errs = append(errs, rmErr)
		}
	}
	for _, pf := range programFilesDirs() {
		for _, name := range []string{"Mozilla Firefox", "Firefox Developer Edition"} {
			errs = append(errs, revertFirefoxFile(filepath.Join(pf, name, "distribution", "policies.json")))
		}
	}
	return errors.Join(errs...)
}

// clearProxy undoes SetSystemProxy: proxying off, Harbor's server string and
// bypass list removed, the per-user policy removed, WinHTTP reset.
func clearProxy() error {
	server := proxyServer(proto.ProxyPort)
	var errs []error
	errs = append(errs, clearProxyValues(registry.LOCAL_MACHINE, inetSettingsKey, server))
	sids, err := loadedUserHives()
	errs = append(errs, err)
	for _, sid := range sids {
		errs = append(errs, clearProxyValues(registry.USERS, sid+`\`+userInetSettings, server))
	}
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, inetPolicyKey, registry.SET_VALUE); err == nil {
		if err := k.DeleteValue("ProxySettingsPerUser"); err != nil && !errors.Is(err, registry.ErrNotExist) {
			errs = append(errs, err)
		}
		k.Close()
	} else if !errors.Is(err, registry.ErrNotExist) {
		errs = append(errs, err)
	}
	_, err = netsh("winhttp reset proxy")
	errs = append(errs, err)
	broadcastSettingChange()
	return errors.Join(errs...)
}

func clearProxyValues(root registry.Key, path, server string) error {
	k, err := registry.OpenKey(root, path, registry.SET_VALUE|registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer k.Close()
	var errs []error
	errs = append(errs, k.SetDWordValue("ProxyEnable", 0))
	if got, _, err := k.GetStringValue("ProxyServer"); err == nil && got == server {
		errs = append(errs, deleteValue(k, "ProxyServer"))
		if override, _, err := k.GetStringValue("ProxyOverride"); err == nil && override == proxyBypassLocal {
			errs = append(errs, deleteValue(k, "ProxyOverride"))
		}
	}
	return errors.Join(errs...)
}

func deleteValue(k registry.Key, name string) error {
	if err := k.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

// removeCA withdraws trust from every root named like Harbor's, the current one
// and any older one left by a rotation, and does not need the PEM file.
func removeCA(string) error { return removeHarborRoots("") }
