package server

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"harbor/internal/signing"
)

// signedDownloads writes every archive and its signature into a directory and
// returns it with the public key (hex) and the private key.
func signedDownloads(t *testing.T) (dir, pub string, priv ed25519.PrivateKey) {
	t.Helper()
	dir = t.TempDir()
	p, k, err := signing.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range allArchives {
		data := []byte("archive " + n)
		if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n+".sig"), []byte(signing.Sign(k, data)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir, signing.EncodePublicKey(p), k
}

func signedServer(dir, pub string) *Server {
	return &Server{cfg: Config{DownloadsDir: dir, SigningPubKey: pub}}
}

func TestInstallArchivesCarrySignatureLinks(t *testing.T) {
	dir, pub, _ := signedDownloads(t)
	s := signedServer(dir, pub)

	win, err := s.installArchives("windows", "https://h.example")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(win, "Sig = 'https://h.example/downloads/harbor-windows-amd64.zip.sig?v=") {
		t.Fatalf("windows archives lack a signature link:\n%s", win)
	}
	mac, err := s.installArchives("mac", "https://h.example")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(mac, "archive_sig='https://h.example/downloads/harbor-darwin-arm64.tar.gz.sig?v=") {
		t.Fatalf("mac archives lack a signature link:\n%s", mac)
	}
}

func TestInstallArchivesRefuseBadOrMissingSignatures(t *testing.T) {
	dir, pub, _ := signedDownloads(t)
	s := signedServer(dir, pub)

	// Replace one signature with one from another key.
	_, other, _ := signing.GenerateKey()
	if err := os.WriteFile(filepath.Join(dir, "harbor-windows-amd64.zip.sig"), []byte(signing.Sign(other, []byte("archive harbor-windows-amd64.zip"))), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.installArchives("windows", "https://h.example"); !errors.Is(err, errBadSignature) {
		t.Fatalf("bad signature: err = %v", err)
	}

	if err := os.Remove(filepath.Join(dir, "harbor-darwin-arm64.tar.gz.sig")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.installArchives("mac", "https://h.example"); !errors.Is(err, errBadSignature) {
		t.Fatalf("missing signature: err = %v", err)
	}
}

func TestInstallArchivesRecheckAfterFileChange(t *testing.T) {
	dir, pub, priv := signedDownloads(t)
	s := signedServer(dir, pub)
	if _, err := s.installArchives("mac", "https://h.example"); err != nil {
		t.Fatal(err)
	}
	// A different archive under the old signature must not ride on the cache.
	if err := os.WriteFile(filepath.Join(dir, "harbor-darwin-arm64.tar.gz"), []byte("tampered archive contents"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.installArchives("mac", "https://h.example"); !errors.Is(err, errBadSignature) {
		t.Fatalf("tampered archive: err = %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "harbor-darwin-arm64.tar.gz.sig"), []byte(signing.Sign(priv, []byte("tampered archive contents"))), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.installArchives("mac", "https://h.example"); err != nil {
		t.Fatalf("re-signed archive: %v", err)
	}
}

func TestUnsignedServerOmitsSignatureLinks(t *testing.T) {
	dir, _, _ := signedDownloads(t)
	s := signedServer(dir, "")
	mac, err := s.installArchives("mac", "https://h.example")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(mac, ".sig") || !strings.Contains(mac, "archive_sig=''") {
		t.Fatalf("unsigned server must not link signatures:\n%s", mac)
	}
}

func TestRenderEmbedsPublicKeyAndCheckers(t *testing.T) {
	_, pub, _ := signedDownloads(t)
	v := installScriptValues{server: "https://h.example", code: "ABCD-1234", archives: "ARCHIVES\n", publicKey: pub}

	win := renderInstallScript(installTargets["windows"], v)
	if !strings.Contains(win, "$PublicKey = '"+pub+"'") || !strings.Contains(win, "public static class HarborEd25519") {
		t.Fatal("the Windows script lacks the public key or the signature checker")
	}
	mac := renderInstallScript(installTargets["mac"], v)
	if !strings.Contains(mac, "PUBLIC_KEY='"+pub+"'") || !strings.Contains(mac, "harbor_verify_signature()") || !strings.Contains(mac, "define add(z)") {
		t.Fatal("the Mac script lacks the public key or the signature checker")
	}
	for _, body := range []string{win, mac} {
		if strings.Contains(body, "@@") {
			t.Fatal("a placeholder was left in the script")
		}
	}
	if strings.Contains(mac, "\r") {
		t.Fatal("the Mac script must use LF")
	}
	if strings.Contains(strings.ReplaceAll(win, "\r\n", ""), "\n") {
		t.Fatal("the Windows script must use CRLF")
	}
	for i, c := range []byte(win) {
		if c >= 0x80 {
			t.Fatalf("non-ASCII byte at %d in the Windows script", i)
		}
	}
}

// The elevated stage must run the bytes that were read before the prompt and
// must never open the downloaded file again.
func TestWindowsScriptNeverRereadsItself(t *testing.T) {
	v := installScriptValues{server: "https://h.example", code: "ABCD-1234", archives: "$Archives = @{}\n"}
	body := renderInstallScript(installTargets["windows"], v)

	head, payload, ok := strings.Cut(body, "\r\n#HARBOR-POWERSHELL-BEGIN\r\n")
	if !ok {
		t.Fatal("marker line missing")
	}
	if strings.Contains(head, "\n") {
		t.Fatalf("the batch part must be one line so cmd never reads the file again:\n%s", head)
	}
	if !strings.HasSuffix(head, "& exit /b") || strings.Count(head, "ReadAllText") != 1 {
		t.Fatalf("the batch line must read the file once and then exit:\n%s", head)
	}
	for _, banned := range []string{"ReadAllText", "Get-Content", "ReadAllLines", "Expand-Archive", "Invoke-WebRequest", "Get-FileHash", "$env:ProgramData", "$env:TEMP", "$env:SystemRoot"} {
		if strings.Contains(payload, banned) {
			t.Errorf("the script payload uses %q", banned)
		}
	}
	for _, want := range []string{
		"$PayloadText = $args[0]",
		"-Verb RunAs",
		"-EncodedCommand",
		"if($h -ne '",           // the elevated loader pins the handed-over bytes
		"$HarborElevatedChild=", // and marks itself as the elevated copy
		"GetFolderPath('CommonApplicationData')",
		"O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)", // admin-only work folder, explicit DACL
		"-ne $archive.Sha256",
		"ExtractToDirectory",
		"Remove-Item -LiteralPath $work",
	} {
		if !strings.Contains(payload, want) {
			t.Errorf("the script payload lacks %q", want)
		}
	}
	// Run from a folder users can write to as administrator: refuse.
	if !strings.Contains(payload, "will not run as administrator") {
		t.Error("the script must refuse to run as administrator from a user-writable folder")
	}
}

func TestMacScriptRunsFromRootOnlyFolder(t *testing.T) {
	v := installScriptValues{server: "https://h.example", code: "ABCD-1234", archives: "archive_url='u'; archive_sha='s'; archive_sig=''\n"}
	body := renderInstallScript(installTargets["mac"], v)
	for _, want := range []string{
		"PATH=/usr/bin:/bin:/usr/sbin:/sbin",
		"sudo /usr/bin/mktemp -d /private/tmp/harbor.",
		"sudo /bin/chmod 700 \"$work\"",
		"sudo /usr/bin/curl -q --fail",
		"sudo /bin/cat \"$archive\" | shasum -a 256",
		"sudo \"$work/files/harbor-setup\" install",
		"FileVault",
		"firmware password",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the Mac script lacks %q", want)
		}
	}
	for _, banned := range []string{"cd \"$work", "mktemp -d \"${TMPDIR", "\nsudo ./harbor-setup"} {
		if strings.Contains(body, banned) {
			t.Errorf("the Mac script contains %q", banned)
		}
	}
}

func TestMacScriptParses(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	_, pub, _ := signedDownloads(t)
	body := renderInstallScript(installTargets["mac"], installScriptValues{server: "https://h.example", code: "ABCD-1234", archives: "archive_url='u'\n", publicKey: pub})
	path := filepath.Join(t.TempDir(), "harbor-install.command")
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bash, "-n", path).CombinedOutput(); err != nil {
		t.Fatalf("bash -n: %v\n%s", err, out)
	}
}

// shellVerify runs the shipped harbor_verify_signature function.
func shellVerify(t *testing.T, pub, sig string, data []byte) bool {
	t.Helper()
	cmd := exec.Command("bash", "-c", macVerifyShell+"\nharbor_verify_signature \"$1\" \"$2\"", "bash", pub, sig)
	cmd.Stdin = bytes.NewReader(data)
	return cmd.Run() == nil
}

func TestMacShellSignatureCheck(t *testing.T) {
	for _, tool := range []string{"bash", "bc", "xxd", "shasum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not available", tool)
		}
	}
	pubKey, priv, err := signing.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	pub := signing.EncodePublicKey(pubKey)
	data := bytes.Repeat([]byte("harbor archive bytes\n"), 5000)
	sig := strings.TrimSpace(signing.Sign(priv, data))

	if !shellVerify(t, pub, sig, data) {
		t.Fatal("a valid signature was refused")
	}
	if shellVerify(t, pub, sig, append([]byte("x"), data...)) {
		t.Error("tampered data was accepted")
	}
	otherPub, _, _ := signing.GenerateKey()
	if shellVerify(t, signing.EncodePublicKey(otherPub), sig, data) {
		t.Error("another key was accepted")
	}
	flipped := []byte(sig)
	flipped[3] ^= 1 // still hex; the point or the equation no longer holds
	if shellVerify(t, pub, string(flipped), data) {
		t.Error("a damaged signature was accepted")
	}
	for _, bad := range []string{"", "zz", sig[:127], strings.ToUpper(sig)} {
		if shellVerify(t, pub, bad, data) {
			t.Errorf("signature %q was accepted", bad)
		}
	}
	// S must be below the group order: S + L is the same point but not canonical.
	nonCanonical := []byte(sig)
	copy(nonCanonical[64:], strings.Repeat("f", 64))
	if shellVerify(t, pub, string(nonCanonical), data) {
		t.Error("a non-canonical S was accepted")
	}
}

// csharpVerifier compiles the PowerShell checker with mcs and runs it with mono.
func TestWindowsCSharpSignatureCheck(t *testing.T) {
	mcs, err := exec.LookPath("mcs")
	if err != nil {
		t.Skip("mcs not available")
	}
	mono, err := exec.LookPath("mono")
	if err != nil {
		t.Skip("mono not available")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "ed25519.cs")
	main := filepath.Join(dir, "main.cs")
	exe := filepath.Join(dir, "verify.exe")
	if err := os.WriteFile(src, []byte(ed25519CS), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(main, []byte("public static class Program { public static int Main(string[] a) { return HarborEd25519.Verify(a[0], a[1], a[2]) ? 0 : 1; } }"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(mcs, "-r:System.Numerics", "-out:"+exe, src, main).CombinedOutput(); err != nil {
		t.Fatalf("compile: %v\n%s", err, out)
	}

	pubKey, priv, _ := signing.GenerateKey()
	pub := signing.EncodePublicKey(pubKey)
	data := bytes.Repeat([]byte("harbor archive bytes\n"), 5000)
	file := filepath.Join(dir, "archive")
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
	sig := strings.TrimSpace(signing.Sign(priv, data))
	verify := func(pub, sig, path string) bool {
		return exec.Command(mono, exe, pub, sig, path).Run() == nil
	}
	if !verify(pub, sig, file) {
		t.Fatal("a valid signature was refused")
	}
	tampered := filepath.Join(dir, "tampered")
	if err := os.WriteFile(tampered, append([]byte("x"), data...), 0o644); err != nil {
		t.Fatal(err)
	}
	if verify(pub, sig, tampered) {
		t.Error("tampered data was accepted")
	}
	otherPub, _, _ := signing.GenerateKey()
	if verify(signing.EncodePublicKey(otherPub), sig, file) {
		t.Error("another key was accepted")
	}
	if verify(pub, sig[:126], file) || verify(pub[:62], sig, file) {
		t.Error("a short key or signature was accepted")
	}
	nonCanonical := sig[:64] + strings.Repeat("f", 64)
	if verify(pub, nonCanonical, file) {
		t.Error("a non-canonical S was accepted")
	}
}

func TestSigningPubKeyFromEnv(t *testing.T) {
	pub, _, _ := signing.GenerateKey()
	good := signing.EncodePublicKey(pub)
	file := filepath.Join(t.TempDir(), "pub")
	if err := os.WriteFile(file, []byte(good+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

	if got, err := signingPubKeyFromEnv(env(nil)); err != nil || got != "" {
		t.Fatalf("unset: %q %v", got, err)
	}
	if got, err := signingPubKeyFromEnv(env(map[string]string{"HARBOR_SIGNING_PUBKEY": " " + good + " "})); err != nil || got != good {
		t.Fatalf("env: %q %v", got, err)
	}
	if got, err := signingPubKeyFromEnv(env(map[string]string{"HARBOR_SIGNING_PUBKEY_FILE": file})); err != nil || got != good {
		t.Fatalf("file: %q %v", got, err)
	}
	for name, m := range map[string]map[string]string{
		"both":    {"HARBOR_SIGNING_PUBKEY": good, "HARBOR_SIGNING_PUBKEY_FILE": file},
		"bad key": {"HARBOR_SIGNING_PUBKEY": "abcd"},
		"missing": {"HARBOR_SIGNING_PUBKEY_FILE": file + ".nope"},
	} {
		if _, err := signingPubKeyFromEnv(env(m)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
