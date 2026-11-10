package platform

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Firefox reads enterprise policy from distribution/policies.json inside the
// install directory. Harbor merges four settings into that file and records
// the values it replaced under a top level "_harbor" key (Firefox ignores
// unknown top level keys), so removal restores exactly what was there before
// and never touches settings that belong to someone else.

const firefoxMarker = "_harbor"

type firefoxSetting struct {
	group, key string
	value      any
}

var firefoxSettings = []firefoxSetting{
	{"Proxy", "Mode", "system"},
	{"Proxy", "Locked", true},
	{"Certificates", "ImportEnterpriseRoots", true},
	{"DNSOverHTTPS", "Enabled", false},
	{"DNSOverHTTPS", "Locked", true},
}

func parseFirefoxDoc(existing []byte) (map[string]any, error) {
	doc := map[string]any{}
	if len(bytes.TrimSpace(existing)) == 0 {
		return doc, nil
	}
	dec := json.NewDecoder(bytes.NewReader(existing))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("policies.json is not valid JSON: %w", err)
	}
	return doc, nil
}

func objectAt(parent map[string]any, key string, create bool) (map[string]any, error) {
	v, ok := parent[key]
	if !ok || v == nil {
		if !create {
			return nil, nil
		}
		m := map[string]any{}
		parent[key] = m
		return m, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("policies.json has %q but it is not an object", key)
	}
	return m, nil
}

func marshalFirefoxDoc(doc map[string]any) ([]byte, error) {
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// mergeFirefoxPolicies returns the policies.json content with Harbor's
// settings applied. It is idempotent: applying twice records the original
// values only once.
func mergeFirefoxPolicies(existing []byte) ([]byte, error) {
	doc, err := parseFirefoxDoc(existing)
	if err != nil {
		return nil, err
	}
	policies, err := objectAt(doc, "policies", true)
	if err != nil {
		return nil, err
	}
	marker, err := objectAt(doc, firefoxMarker, true)
	if err != nil {
		return nil, err
	}
	previous, err := objectAt(marker, "previous", true)
	if err != nil {
		return nil, err
	}
	for _, s := range firefoxSettings {
		group, err := objectAt(policies, s.group, true)
		if err != nil {
			return nil, err
		}
		id := s.group + "." + s.key
		if _, recorded := previous[id]; !recorded {
			old, had := group[s.key]
			rec := map[string]any{"had": had}
			if had {
				rec["value"] = old
			}
			previous[id] = rec
		}
		group[s.key] = s.value
	}
	return marshalFirefoxDoc(doc)
}

// revertFirefoxPolicies undoes mergeFirefoxPolicies. remove is true when
// nothing is left in the file and it should be deleted. Content without the
// Harbor marker is returned unchanged.
func revertFirefoxPolicies(existing []byte) (out []byte, remove bool, err error) {
	doc, err := parseFirefoxDoc(existing)
	if err != nil {
		return nil, false, err
	}
	marker, err := objectAt(doc, firefoxMarker, false)
	if err != nil {
		return nil, false, err
	}
	if marker == nil {
		return existing, false, nil
	}
	policies, err := objectAt(doc, "policies", true)
	if err != nil {
		return nil, false, err
	}
	previous, err := objectAt(marker, "previous", false)
	if err != nil {
		return nil, false, err
	}
	ids := make([]string, 0, len(previous))
	for id := range previous {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		groupName, key, ok := strings.Cut(id, ".")
		if !ok {
			continue
		}
		rec, _ := previous[id].(map[string]any)
		group, err := objectAt(policies, groupName, false)
		if err != nil {
			return nil, false, err
		}
		if group == nil {
			if had, _ := rec["had"].(bool); !had {
				continue
			}
			group = map[string]any{}
			policies[groupName] = group
		}
		if had, _ := rec["had"].(bool); had {
			group[key] = rec["value"]
		} else {
			delete(group, key)
		}
		if len(group) == 0 {
			delete(policies, groupName)
		}
	}
	delete(doc, firefoxMarker)
	if len(policies) == 0 {
		delete(doc, "policies")
	}
	if len(doc) == 0 {
		return nil, true, nil
	}
	out, err = marshalFirefoxDoc(doc)
	return out, false, err
}

// applyFirefoxFile merges Harbor's policy into the policies.json at path,
// creating the file and its directory when needed. The directory must be the
// distribution folder of an existing Firefox install.
func applyFirefoxFile(path string) error {
	existing, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	out, err := mergeFirefoxPolicies(existing)
	if err != nil {
		return err
	}
	if bytes.Equal(out, existing) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return writeFileAtomic(path, out, 0o644)
}

// revertFirefoxFile removes Harbor's policy from path. A missing file is fine.
func revertFirefoxFile(path string) error {
	existing, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	out, remove, err := revertFirefoxPolicies(existing)
	if err != nil {
		return err
	}
	if remove {
		if err := os.Remove(path); err != nil {
			return err
		}
		_ = os.Remove(filepath.Dir(path)) // only succeeds when the directory is now empty
		return nil
	}
	if bytes.Equal(out, existing) {
		return nil
	}
	return writeFileAtomic(path, out, 0o644)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp := path + ".harbor-tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
