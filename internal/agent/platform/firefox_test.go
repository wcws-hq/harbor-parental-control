package platform

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func decodeJSON(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, b)
	}
	return m
}

func TestMergeFirefoxIntoEmpty(t *testing.T) {
	out, err := mergeFirefoxPolicies(nil)
	if err != nil {
		t.Fatal(err)
	}
	doc := decodeJSON(t, out)
	pol := doc["policies"].(map[string]any)
	if got := pol["Proxy"]; !reflect.DeepEqual(got, map[string]any{"Mode": "system", "Locked": true}) {
		t.Errorf("Proxy = %v", got)
	}
	if got := pol["Certificates"]; !reflect.DeepEqual(got, map[string]any{"ImportEnterpriseRoots": true}) {
		t.Errorf("Certificates = %v", got)
	}
	if got := pol["DNSOverHTTPS"]; !reflect.DeepEqual(got, map[string]any{"Enabled": false, "Locked": true}) {
		t.Errorf("DNSOverHTTPS = %v", got)
	}
	if doc[firefoxMarker] == nil {
		t.Error("marker missing")
	}
}

func TestFirefoxRoundTripRestoresOriginal(t *testing.T) {
	original := []byte(`{
  "policies": {
    "DisableTelemetry": true,
    "Proxy": {"Mode": "manual", "HTTPProxy": "proxy.example:8080"},
    "Certificates": {"Install": ["corp.crt"], "ImportEnterpriseRoots": false},
    "BlockAboutConfig": true
  },
  "other": {"keep": 12345678901234567890}
}`)
	merged, err := mergeFirefoxPolicies(original)
	if err != nil {
		t.Fatal(err)
	}
	doc := decodeJSON(t, merged)
	proxy := doc["policies"].(map[string]any)["Proxy"].(map[string]any)
	if proxy["Mode"] != "system" || proxy["HTTPProxy"] != "proxy.example:8080" {
		t.Fatalf("merge must override Mode and keep other keys: %v", proxy)
	}

	again, err := mergeFirefoxPolicies(merged)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(merged) {
		t.Fatalf("merge is not idempotent:\n%s\n---\n%s", merged, again)
	}

	reverted, remove, err := revertFirefoxPolicies(again)
	if err != nil || remove {
		t.Fatalf("revert: remove=%v err=%v", remove, err)
	}
	if !reflect.DeepEqual(decodeJSON(t, reverted), decodeJSON(t, original)) {
		t.Fatalf("revert did not restore the original:\n%s", reverted)
	}
	if !json.Valid(reverted) || !strings.Contains(string(reverted), "12345678901234567890") {
		t.Fatalf("large numbers must survive: %s", reverted)
	}
}

func TestFirefoxRevertRemovesFileWeCreated(t *testing.T) {
	merged, err := mergeFirefoxPolicies(nil)
	if err != nil {
		t.Fatal(err)
	}
	out, remove, err := revertFirefoxPolicies(merged)
	if err != nil || !remove || out != nil {
		t.Fatalf("remove=%v out=%s err=%v", remove, out, err)
	}
}

func TestFirefoxRevertIgnoresForeignFile(t *testing.T) {
	foreign := []byte(`{"policies":{"Proxy":{"Mode":"manual"}}}`)
	out, remove, err := revertFirefoxPolicies(foreign)
	if err != nil || remove || string(out) != string(foreign) {
		t.Fatalf("foreign file must be left alone: remove=%v out=%s err=%v", remove, out, err)
	}
}

func TestFirefoxRejectsMalformed(t *testing.T) {
	for _, in := range []string{`{`, `{"policies": []}`, `{"policies":{"Proxy": 3}}`} {
		if _, err := mergeFirefoxPolicies([]byte(in)); err == nil {
			t.Errorf("merge accepted %q", in)
		}
	}
}

func TestFirefoxFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "distribution")
	path := filepath.Join(dir, "policies.json")
	if err := applyFirefoxFile(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if err := applyFirefoxFile(path); err != nil {
		t.Fatal(err)
	}
	if err := revertFirefoxFile(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("file should be gone: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("empty distribution dir should be gone: %v", err)
	}
	if err := revertFirefoxFile(path); err != nil {
		t.Fatalf("revert of a missing file must succeed: %v", err)
	}
}
