package platform

import (
	"bytes"
	"encoding/xml"
	"errors"
	"os"
	"strconv"
)

// Chrome and Edge on macOS read enterprise policy from a plist in
// /Library/Managed Preferences. Harbor writes a small file there. A file that
// already exists and was not written by Harbor is moved aside to a backup and
// put back on removal.

const (
	plistMarker       = "<!-- Managed by Harbor. Removing Harbor restores the backup next to this file. -->"
	plistBackupSuffix = ".harbor-orig"
)

type plistEntry struct {
	key   string
	value any // string, bool or int
}

func browserPlistEntries() []plistEntry {
	return []plistEntry{
		{"BackgroundModeEnabled", false},
		{"BuiltInDnsClientEnabled", false},
		{"DnsOverHttpsMode", "off"},
		{"ProxyBypassList", browserProxyBypass},
		{"ProxyMode", "fixed_servers"},
		{"ProxyServer", browserProxyServer},
		{"QuicAllowed", false},
		{"StartupBoostEnabled", false},
	}
}

func managedPlist(entries []plistEntry) []byte {
	var b bytes.Buffer
	b.WriteString(xml.Header)
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString(plistMarker + "\n")
	b.WriteString(`<plist version="1.0">` + "\n<dict>\n")
	for _, e := range entries {
		b.WriteString("\t<key>")
		_ = xml.EscapeText(&b, []byte(e.key))
		b.WriteString("</key>\n")
		switch v := e.value.(type) {
		case string:
			b.WriteString("\t<string>")
			_ = xml.EscapeText(&b, []byte(v))
			b.WriteString("</string>\n")
		case bool:
			if v {
				b.WriteString("\t<true/>\n")
			} else {
				b.WriteString("\t<false/>\n")
			}
		case int:
			b.WriteString("\t<integer>" + strconv.Itoa(v) + "</integer>\n")
		default:
			panic("managedPlist: unsupported value type")
		}
	}
	b.WriteString("</dict>\n</plist>\n")
	return b.Bytes()
}

// applyManagedPlist installs Harbor's plist at path and reports whether the
// file changed.
func applyManagedPlist(path string) (changed bool, err error) {
	want := managedPlist(browserPlistEntries())
	existing, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return false, err
	case bytes.Equal(existing, want):
		return false, nil
	case !bytes.Contains(existing, []byte(plistMarker)):
		if err := os.Rename(path, path+plistBackupSuffix); err != nil {
			return false, err
		}
	}
	if err := writeFileAtomic(path, want, 0o644); err != nil {
		return false, err
	}
	return true, nil
}

// revertManagedPlist removes Harbor's plist and restores a backup if one was
// made. A file that Harbor did not write is left alone.
func revertManagedPlist(path string) error {
	existing, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil {
		if !bytes.Contains(existing, []byte(plistMarker)) {
			return nil
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	if err := os.Rename(path+plistBackupSuffix, path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
