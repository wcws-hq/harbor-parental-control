package install

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"harbor/internal/proto"
)

func TestParseServer(t *testing.T) {
	good := map[string]string{
		"https://harbor.example.com":      "https://harbor.example.com",
		"Harbor.Example.com/":             "https://harbor.example.com",
		"https://harbor.example.com:8443": "https://harbor.example.com:8443",
		"http://localhost:8080":           "http://localhost:8080",
		"http://127.0.0.1:8080":           "http://127.0.0.1:8080",
	}
	for in, want := range good {
		if got, err := ParseServer(in); err != nil || got != want {
			t.Errorf("ParseServer(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "http://harbor.example.com", "ftp://x.com", "https://x.com/api", "https://u:p@x.com", "https://x.com?a=1", "https://"} {
		if got, err := ParseServer(in); err == nil {
			t.Errorf("ParseServer(%q) = %q, want an error", in, got)
		}
	}
}

func TestNormalizeCode(t *testing.T) {
	for in, want := range map[string]string{"abcd-1234": "ABCD-1234", "ABCD1234": "ABCD-1234", " ab cd-12 34 ": "ABCD-1234"} {
		if got, err := NormalizeCode(in); err != nil || got != want {
			t.Errorf("NormalizeCode(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "ABC-123", "ABCD-12345", "AB!D-1234"} {
		if _, err := NormalizeCode(in); err == nil {
			t.Errorf("NormalizeCode(%q) accepted", in)
		}
	}
}

func TestPair(t *testing.T) {
	var got proto.PairRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/agent/pair" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		if got.Code != "ABCD-1234" {
			http.Error(w, `{"error":"bad code"}`, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(proto.PairResponse{DeviceID: "dev1", Token: "tok"})
	}))
	defer srv.Close()

	cfg, err := Pair(context.Background(), srv.URL, "ABCD-1234", "1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DeviceID != "dev1" || cfg.Server != srv.URL || got.Version != "1.2.3" || got.Hostname == "" {
		t.Errorf("cfg=%+v request=%+v", cfg, got)
	}
	if _, err := Pair(context.Background(), srv.URL, "ZZZZ-0000", "1.2.3"); err == nil {
		t.Error("a rejected code must be an error")
	}
}

func TestCopyFileAtomic(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	dst := filepath.Join(dir, "sub", "dst")
	if err := os.WriteFile(src, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"one", "second version"} {
		if err := os.WriteFile(src, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := copyFileAtomic(src, dst, 0o755); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(dst); string(b) != body {
			t.Errorf("dst = %q, want %q", b, body)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(dst), "*.tmp*")); len(left) != 0 {
		t.Errorf("temporary files left behind: %v", left)
	}
}
