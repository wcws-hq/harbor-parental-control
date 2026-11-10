package platform

import (
	"encoding/json"
	"errors"
	"os"
)

// Chrome and Edge read their enterprise policy from the registry on Windows.
// The logic below is independent of the registry API so it can be tested on any
// OS: a regStore does the actual reads and writes, and the undo records kept
// on disk let Teardown restore exactly the values Harbor replaced.

type regKind uint8

const (
	regString regKind = iota + 1
	regDWord
)

type regEntry struct {
	Key   string  `json:"key"` // under HKLM
	Name  string  `json:"name"`
	Kind  regKind `json:"kind"`
	Str   string  `json:"str,omitempty"`
	DWord uint32  `json:"dword,omitempty"`
}

type regUndo struct {
	Key  string   `json:"key"`
	Name string   `json:"name"`
	Had  bool     `json:"had"`
	Prev regEntry `json:"prev,omitempty"`
}

type regStore interface {
	Get(key, name string) (entry regEntry, found bool, err error)
	Set(e regEntry) error
	Delete(key, name string) error
	DeleteKeyIfEmpty(key string) error
}

var browserPolicyKeys = []string{
	`SOFTWARE\Policies\Google\Chrome`,
	`SOFTWARE\Policies\Microsoft\Edge`,
}

// browserRegistryPolicies lists what Harbor sets for Chromium browsers: use
// Harbor's proxy directly (Windows' own proxy setting is not reliable for
// browsers), no QUIC, no browser-internal DNS or DNS over HTTPS (both would
// bypass the proxy's view of hostnames), and no background mode or startup
// boost, which keep a browser process alive with old settings after its
// windows are closed. Browsers show a policy-set proxy as locked.
func browserRegistryPolicies() []regEntry {
	var out []regEntry
	for _, key := range browserPolicyKeys {
		out = append(out,
			regEntry{Key: key, Name: "ProxyMode", Kind: regString, Str: "fixed_servers"},
			regEntry{Key: key, Name: "ProxyServer", Kind: regString, Str: browserProxyServer},
			regEntry{Key: key, Name: "ProxyBypassList", Kind: regString, Str: browserProxyBypass},
			regEntry{Key: key, Name: "QuicAllowed", Kind: regDWord, DWord: 0},
			regEntry{Key: key, Name: "BuiltInDnsClientEnabled", Kind: regDWord, DWord: 0},
			regEntry{Key: key, Name: "DnsOverHttpsMode", Kind: regString, Str: "off"},
			regEntry{Key: key, Name: "BackgroundModeEnabled", Kind: regDWord, DWord: 0},
			regEntry{Key: key, Name: "StartupBoostEnabled", Kind: regDWord, DWord: 0},
		)
	}
	return out
}

// applyRegPolicies writes entries and returns the undo records, keeping the
// records already present so a repeated apply never records Harbor's own
// values as the originals.
func applyRegPolicies(s regStore, entries []regEntry, undo []regUndo) ([]regUndo, error) {
	for _, e := range entries {
		if !hasUndo(undo, e.Key, e.Name) {
			prev, found, err := s.Get(e.Key, e.Name)
			if err != nil {
				return undo, err
			}
			rec := regUndo{Key: e.Key, Name: e.Name, Had: found}
			if found {
				rec.Prev = prev
			}
			undo = append(undo, rec)
		}
		if err := s.Set(e); err != nil {
			return undo, err
		}
	}
	return undo, nil
}

func hasUndo(undo []regUndo, key, name string) bool {
	for _, u := range undo {
		if u.Key == key && u.Name == name {
			return true
		}
	}
	return false
}

// revertRegPolicies restores or deletes every recorded value, then removes
// policy keys Harbor created and that are now empty. It keeps going after an
// error so one stuck value does not leave the rest in place.
func revertRegPolicies(s regStore, undo []regUndo) error {
	var errs []error
	keys := map[string]bool{}
	for _, u := range undo {
		keys[u.Key] = true
		if u.Had {
			errs = append(errs, s.Set(u.Prev))
		} else {
			errs = append(errs, s.Delete(u.Key, u.Name))
		}
	}
	for key := range keys {
		errs = append(errs, s.DeleteKeyIfEmpty(key))
	}
	return errors.Join(errs...)
}

func loadRegUndo(path string) ([]regUndo, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var undo []regUndo
	if err := json.Unmarshal(b, &undo); err != nil {
		return nil, err
	}
	return undo, nil
}

func saveRegUndo(path string, undo []regUndo) error {
	b, err := json.MarshalIndent(undo, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, b, 0o600)
}
