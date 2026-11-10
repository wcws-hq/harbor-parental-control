package server

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harbor/internal/proto"
)

type rawReply struct {
	status int
	header http.Header
	body   string
}

// getRaw fetches a path without any session cookie.
func (e *env) getRaw(path string, hdr map[string]string) rawReply {
	e.t.Helper()
	req, err := http.NewRequest("GET", e.ts.URL+path, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return rawReply{resp.StatusCode, resp.Header, string(b)}
}

type pairingReply struct {
	Code      string            `json:"code"`
	Downloads map[string]string `json:"downloads"`
	Install   map[string]string `json:"install"`
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// installEnv is a signed-in environment whose downloads directory holds every
// installer archive.
func installEnv(t *testing.T, names ...string) (*env, string) {
	t.Helper()
	dl := t.TempDir()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dl, n), []byte("archive "+n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e := newEnv(t, func(o *envOpts) { o.downloads = dl })
	e.setup()
	return e, dl
}

var allArchives = []string{
	"harbor-windows-amd64.zip", "harbor-windows-arm64.zip",
	"harbor-darwin-arm64.tar.gz", "harbor-darwin-amd64.tar.gz",
}

func TestPairingListsInstallLinksAndWindowsArm(t *testing.T) {
	e, _ := installEnv(t, allArchives...)
	var pc pairingReply
	e.mustCall("POST", "/api/pairing", nil, &pc)
	if len(pc.Downloads) != 4 || !strings.HasPrefix(pc.Downloads["windowsArm64"], "/downloads/harbor-windows-arm64.zip?v=") {
		t.Fatalf("downloads %v", pc.Downloads)
	}
	if pc.Install["windows"] != "/api/install/windows?code="+pc.Code || pc.Install["mac"] != "/api/install/mac?code="+pc.Code || len(pc.Install) != 2 {
		t.Fatalf("install links %v", pc.Install)
	}
}

func TestInstallWindowsScript(t *testing.T) {
	e, _ := installEnv(t, allArchives...)
	var pc pairingReply
	e.mustCall("POST", "/api/pairing", nil, &pc)

	r := e.getRaw(pc.Install["windows"], nil)
	if r.status != http.StatusOK {
		t.Fatalf("status %d: %s", r.status, r.body)
	}
	if cd := r.header.Get("Content-Disposition"); cd != `attachment; filename="harbor-install.cmd"` {
		t.Fatalf("Content-Disposition %q", cd)
	}
	if r.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control %q", r.header.Get("Cache-Control"))
	}
	if strings.Contains(strings.ReplaceAll(r.body, "\r\n", ""), "\n") {
		t.Fatal("every line break must be CRLF")
	}
	for i, c := range []byte(r.body) {
		if c >= 0x80 {
			t.Fatalf("non-ASCII byte at %d: cmd would misread it", i)
		}
	}
	if strings.Contains(r.body, "@@") {
		t.Fatal("a placeholder was left in the script")
	}
	if n := strings.Count(r.body, pc.Code); n != 1 {
		t.Fatalf("code appears %d times", n)
	}
	if !strings.Contains(r.body, "$Server = '"+e.ts.URL+"'") || !strings.Contains(r.body, "$Code = '"+pc.Code+"'") {
		t.Fatalf("server url or code missing:\n%s", r.body)
	}
	for _, want := range []string{
		"'amd64' = @{ Url = '" + e.ts.URL + pc.Downloads["windows"] + "'; Sha256 = '" + sha256Hex("archive harbor-windows-amd64.zip") + "' }",
		"'arm64' = @{ Url = '" + e.ts.URL + pc.Downloads["windowsArm64"] + "'; Sha256 = '" + sha256Hex("archive harbor-windows-arm64.zip") + "' }",
		"-Verb RunAs", "Net.WebClient", "SHA256]::Create()", "harbor-setup.exe", "Read-Host",
	} {
		if !strings.Contains(r.body, want) {
			t.Fatalf("script lacks %q", want)
		}
	}
	if strings.Contains(r.body, "darwin") {
		t.Fatal("the Windows script must not carry Mac archives")
	}
}

func TestInstallMacScript(t *testing.T) {
	e, _ := installEnv(t, allArchives...)
	var pc pairingReply
	e.mustCall("POST", "/api/pairing", nil, &pc)

	r := e.getRaw(pc.Install["mac"], nil)
	if r.status != http.StatusOK {
		t.Fatalf("status %d: %s", r.status, r.body)
	}
	if cd := r.header.Get("Content-Disposition"); cd != `attachment; filename="harbor-install.command"` {
		t.Fatalf("Content-Disposition %q", cd)
	}
	if r.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control %q", r.header.Get("Cache-Control"))
	}
	if !strings.HasPrefix(r.body, "#!/bin/bash\n") || strings.Contains(r.body, "\r") {
		t.Fatal("the Mac script must start with a bash shebang, have no BOM and use LF")
	}
	if strings.Contains(r.body, "@@") {
		t.Fatal("a placeholder was left in the script")
	}
	if n := strings.Count(r.body, pc.Code); n != 1 {
		t.Fatalf("code appears %d times", n)
	}
	for _, want := range []string{
		"SERVER='" + e.ts.URL + "'",
		"CODE='" + pc.Code + "'",
		"if [ \"$arch\" = arm64 ]; then archive_url='" + e.ts.URL + pc.Downloads["darwinArm64"] + "'; archive_sha='" + sha256Hex("archive harbor-darwin-arm64.tar.gz") + "'; archive_sig=''; fi",
		"if [ \"$arch\" = amd64 ]; then archive_url='" + e.ts.URL + pc.Downloads["darwinAmd64"] + "'; archive_sha='" + sha256Hex("archive harbor-darwin-amd64.tar.gz") + "'; archive_sig=''; fi",
		"sudo \"$work/files/harbor-setup\" install", "curl -q --fail", "mktemp -d", "uname -m", "Screen Recording",
	} {
		if !strings.Contains(r.body, want) {
			t.Fatalf("script lacks %q", want)
		}
	}
	if strings.Contains(r.body, "windows") {
		t.Fatal("the Mac script must not carry Windows archives")
	}
}

func TestInstallDoesNotUseUpTheCode(t *testing.T) {
	e, _ := installEnv(t, allArchives...)
	var pc pairingReply
	e.mustCall("POST", "/api/pairing", nil, &pc)

	for range 3 {
		for _, name := range []string{"windows", "mac"} {
			if r := e.getRaw(pc.Install[name], nil); r.status != http.StatusOK {
				t.Fatalf("%s: status %d", name, r.status)
			}
		}
	}
	var resp proto.PairResponse
	st := e.callWith(&http.Client{}, "POST", "/api/agent/pair",
		proto.PairRequest{Code: pc.Code, Hostname: "KID-PC", OS: "windows", Arch: "amd64", Version: "1.0.0"}, &resp, nil)
	if st != http.StatusOK || resp.DeviceID == "" {
		t.Fatalf("pairing after downloading the script: status %d", st)
	}
	// Used now.
	if r := e.getRaw(pc.Install["windows"], nil); r.status != http.StatusNotFound {
		t.Fatalf("used code: want 404, got %d", r.status)
	}
}

func TestInstallRejectsBadCodes(t *testing.T) {
	e, _ := installEnv(t, allArchives...)
	var pc pairingReply
	e.mustCall("POST", "/api/pairing", nil, &pc)
	var old pairingReply
	e.mustCall("POST", "/api/pairing", nil, &old)
	e.clock.Advance(pairCodeTTL + time.Minute)
	e.mustCall("POST", "/api/pairing", nil, &pc)

	for name, path := range map[string]string{
		"expired":        old.Install["windows"],
		"unknown":        "/api/install/windows?code=ZZZZ-ZZZZ",
		"missing":        "/api/install/windows",
		"empty":          "/api/install/windows?code=",
		"no dash":        "/api/install/windows?code=" + strings.ReplaceAll(pc.Code, "-", ""),
		"lower case":     "/api/install/mac?code=" + strings.ToLower(pc.Code),
		"quote":          "/api/install/windows?code=" + pc.Code[:4] + "-2%27%3Bcalc",
		"newline":        "/api/install/windows?code=" + pc.Code + "%0Acalc",
		"ampersand":      "/api/install/mac?code=" + pc.Code + "%26calc",
		"dollar":         "/api/install/mac?code=%24%28id%29-ABCD",
		"too long":       "/api/install/mac?code=" + pc.Code + "A",
		"two codes":      "/api/install/mac?code=" + pc.Code + "&code=" + old.Code,
		"unknown system": "/api/install/linux?code=" + pc.Code,
		"os with path":   "/api/install/windows%2F..%2Fmac?code=" + pc.Code,
	} {
		want := http.StatusNotFound
		if name == "two codes" {
			want = http.StatusOK // the first value is the one that is used
		}
		r := e.getRaw(path, nil)
		if r.status != want {
			t.Errorf("%s: want %d, got %d", name, want, r.status)
		}
		if want == http.StatusNotFound && (strings.Contains(r.body, "calc") || !strings.HasPrefix(r.header.Get("Content-Type"), "text/plain")) {
			t.Errorf("%s: the 404 must be plain text that echoes nothing: %q", name, r.body)
		}
	}
}

func TestInstallServerAddress(t *testing.T) {
	e, _ := installEnv(t, allArchives...)
	var pc pairingReply
	e.mustCall("POST", "/api/pairing", nil, &pc)

	// Without proxy trust the forwarded host is ignored.
	r := e.getRaw(pc.Install["mac"], map[string]string{"X-Forwarded-Host": "evil.example"})
	if r.status != http.StatusOK || strings.Contains(r.body, "evil.example") || !strings.Contains(r.body, "SERVER='"+e.ts.URL+"'") {
		t.Fatalf("untrusted forwarded host leaked: %d", r.status)
	}

	// With proxy trust a plain host is used, a hostile one is refused.
	e.srv.cfg.TrustProxy = true
	r = e.getRaw(pc.Install["mac"], map[string]string{"X-Forwarded-Host": "harbor.example.com"})
	if r.status != http.StatusOK || !strings.Contains(r.body, "SERVER='http://harbor.example.com'") {
		t.Fatalf("trusted forwarded host: %d %s", r.status, r.body)
	}
	for _, host := range []string{`h.example"&calc`, "h.example'; calc; '", "h.example$(id)", "h.example/path", "h.example%0acalc"} {
		r = e.getRaw(pc.Install["windows"], map[string]string{"X-Forwarded-Host": host})
		if r.status != http.StatusInternalServerError || strings.Contains(r.body, "calc") {
			t.Fatalf("host %q: want 500 without an echo, got %d", host, r.status)
		}
	}
	e.srv.cfg.TrustProxy = false

	// The configured public address wins over everything.
	e.srv.cfg.PublicURL = "https://harbor.example.org:8443"
	r = e.getRaw(pc.Install["windows"], map[string]string{"X-Forwarded-Host": "evil.example"})
	if !strings.Contains(r.body, "$Server = 'https://harbor.example.org:8443'") || !strings.Contains(r.body, "'https://harbor.example.org:8443/downloads/harbor-windows-amd64.zip?v=") {
		t.Fatalf("public url not used: %d", r.status)
	}
	for _, bad := range []string{"https://harbor.example.org/app", `https://h.example.org/"`, "https://h.example.org?x=1"} {
		e.srv.cfg.PublicURL = bad
		if r = e.getRaw(pc.Install["windows"], nil); r.status != http.StatusInternalServerError {
			t.Fatalf("public url %q: want 500, got %d", bad, r.status)
		}
	}
}

func TestInstallNeedsInstallerFiles(t *testing.T) {
	e, dl := installEnv(t, "harbor-darwin-arm64.tar.gz")
	var pc pairingReply
	e.mustCall("POST", "/api/pairing", nil, &pc)

	if r := e.getRaw(pc.Install["windows"], nil); r.status != http.StatusServiceUnavailable {
		t.Fatalf("no Windows installer: want 503, got %d", r.status)
	}
	r := e.getRaw(pc.Install["mac"], nil)
	if r.status != http.StatusOK || !strings.Contains(r.body, "arm64") || strings.Contains(r.body, "harbor-darwin-amd64") {
		t.Fatalf("mac with one archive: %d\n%s", r.status, r.body)
	}

	// A replaced installer gets its new hash.
	if err := os.WriteFile(filepath.Join(dl, "harbor-darwin-arm64.tar.gz"), []byte("a different archive"), 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(dl, "harbor-darwin-arm64.tar.gz"), later, later); err != nil {
		t.Fatal(err)
	}
	r = e.getRaw(pc.Install["mac"], nil)
	if !strings.Contains(r.body, sha256Hex("a different archive")) {
		t.Fatal("the hash of a replaced installer was not refreshed")
	}
}

func TestInstallGuessingIsThrottled(t *testing.T) {
	e, _ := installEnv(t, allArchives...)
	var pc pairingReply
	e.mustCall("POST", "/api/pairing", nil, &pc)

	for i := range 10 {
		if r := e.getRaw("/api/install/mac?code=ZZZZ-ZZZ"+string(rune('A'+i)), nil); r.status != http.StatusNotFound {
			t.Fatalf("guess %d: status %d", i, r.status)
		}
	}
	r := e.getRaw(pc.Install["mac"], nil)
	if r.status != http.StatusTooManyRequests || r.header.Get("Retry-After") == "" {
		t.Fatalf("after ten wrong codes: want 429 with Retry-After, got %d", r.status)
	}
}

func TestAddPageIsServedWithoutSession(t *testing.T) {
	e := newEnv(t)
	r := e.getRaw("/add?code=ABCD-2345", nil)
	if r.status != http.StatusOK || !strings.Contains(r.body, "<title>Harbor</title>") {
		t.Fatalf("/add must serve the app shell: %d %q", r.status, r.body)
	}
}
