package platform

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestManagedPlistContent(t *testing.T) {
	s := string(managedPlist(browserPlistEntries()))
	for _, want := range []string{
		"<key>ProxyMode</key>\n\t<string>fixed_servers</string>",
		"<key>QuicAllowed</key>\n\t<false/>",
		"<key>BuiltInDnsClientEnabled</key>\n\t<false/>",
		"<key>DnsOverHttpsMode</key>\n\t<string>off</string>",
		plistMarker,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("plist lacks %q:\n%s", want, s)
		}
	}
}

func TestManagedPlistEscapesAndTypes(t *testing.T) {
	s := string(managedPlist([]plistEntry{{"a&b", "<x>"}, {"n", 42}, {"t", true}}))
	for _, want := range []string{"<key>a&amp;b</key>", "<string>&lt;x&gt;</string>", "<integer>42</integer>", "<true/>"} {
		if !strings.Contains(s, want) {
			t.Errorf("plist lacks %q:\n%s", want, s)
		}
	}
}

func TestManagedPlistIsValidPlist(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("plutil is macOS only")
	}
	path := filepath.Join(t.TempDir(), "p.plist")
	if err := os.WriteFile(path, managedPlist(browserPlistEntries()), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/usr/bin/plutil", "-lint", path).CombinedOutput(); err != nil {
		t.Fatalf("plutil rejected the plist: %v\n%s", err, out)
	}
}

func TestManagedPlistFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "com.google.Chrome.plist")
	orig := []byte("original managed preferences")

	// Fresh install and removal.
	if changed, err := applyManagedPlist(path); err != nil || !changed {
		t.Fatalf("fresh apply: changed=%v err=%v", changed, err)
	}
	if changed, err := applyManagedPlist(path); err != nil || changed {
		t.Fatalf("second apply must change nothing: changed=%v err=%v", changed, err)
	}
	if err := revertManagedPlist(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("plist should be gone: %v", err)
	}

	// A foreign file is backed up and restored.
	if err := os.WriteFile(path, orig, 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := applyManagedPlist(path); err != nil || !changed {
		t.Fatalf("apply over a foreign file: changed=%v err=%v", changed, err)
	}
	if b, _ := os.ReadFile(path + plistBackupSuffix); string(b) != string(orig) {
		t.Fatalf("backup = %q", b)
	}
	if _, err := applyManagedPlist(path); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path + plistBackupSuffix); string(b) != string(orig) {
		t.Fatalf("re-apply must keep the backup, got %q", b)
	}
	if err := revertManagedPlist(path); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != string(orig) {
		t.Fatalf("original not restored: %q", b)
	}

	// Removal never touches a file Harbor did not write.
	if err := revertManagedPlist(path); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != string(orig) {
		t.Fatalf("foreign file was modified: %q", b)
	}
}
