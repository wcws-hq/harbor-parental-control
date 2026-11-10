package server

import (
	"crypto/ed25519"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"harbor/internal/signing"
)

// The scripts are templates. Every value that replaces a placeholder is
// checked first (see installCodeRe, installServerRe, the signing key in
// ConfigFromEnv) or comes from the server itself (file names, hashes, the
// embedded checkers), so no request data reaches a script unvalidated.
var (
	//go:embed installers/windows.cmd
	windowsInstaller string
	//go:embed installers/mac.command
	macInstaller string
	// ed25519CS is the signature checker PowerShell compiles; verifySh and
	// ed25519BC are the shell function and bc program the Mac script runs.
	//go:embed installers/ed25519.cs
	ed25519CS string
	//go:embed installers/verify.sh
	verifySh string
	//go:embed installers/ed25519.bc
	ed25519BC string
)

// macVerifyShell is the signature check with the bc program filled in.
var macVerifyShell = strings.TrimRight(strings.Replace(verifySh, "@@ED25519_BC@@", strings.TrimRight(ed25519BC, "\n"), 1), "\n")

// installTarget describes the script handed to one kind of computer.
type installTarget struct {
	template string
	filename string
	crlf     bool
}

var installTargets = map[string]installTarget{
	"windows": {template: windowsInstaller, filename: "harbor-install.cmd", crlf: true},
	"mac":     {template: macInstaller, filename: "harbor-install.command"},
}

var (
	// installCodeRe is the shape of a pairing code as the phone app shows it.
	installCodeRe = regexp.MustCompile(`^[A-Z0-9]{4}-[A-Z0-9]{4}$`)
	// installServerRe admits scheme, host and port only: nothing that means
	// anything to cmd, PowerShell or bash.
	installServerRe = regexp.MustCompile(`^https?://(?:[A-Za-z0-9.-]+|\[[0-9A-Fa-f:.]+\])(?::[0-9]{1,5})?$`)
)

// signingPubKeyFromEnv reads HARBOR_SIGNING_PUBKEY or HARBOR_SIGNING_PUBKEY_FILE
// (not both) and returns the validated key, or "" when neither is set.
func signingPubKeyFromEnv(getenv func(string) string) (string, error) {
	raw, file := strings.TrimSpace(getenv("HARBOR_SIGNING_PUBKEY")), strings.TrimSpace(getenv("HARBOR_SIGNING_PUBKEY_FILE"))
	if raw != "" && file != "" {
		return "", errors.New("set only one of HARBOR_SIGNING_PUBKEY and HARBOR_SIGNING_PUBKEY_FILE")
	}
	if file != "" {
		data, err := os.ReadFile(file)
		if err != nil {
			return "", fmt.Errorf("HARBOR_SIGNING_PUBKEY_FILE: %w", err)
		}
		raw = strings.TrimSpace(string(data))
	}
	if raw == "" {
		return "", nil
	}
	if _, err := signing.ParsePublicKey(raw); err != nil {
		return "", fmt.Errorf("the installer signing key: %w", err)
	}
	return raw, nil
}

// errBadSignature means an installer archive does not verify against the
// signing key this server publishes.
var errBadSignature = errors.New("installer signature does not verify")

// installURLs are the script download links for one pairing code, relative to
// the server.
func installURLs(code string) map[string]string {
	out := make(map[string]string, len(installTargets))
	for name := range installTargets {
		out[name] = "/api/install/" + name + "?code=" + code
	}
	return out
}

func plain(w http.ResponseWriter, status int, msg string) {
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, msg+"\n")
}

// handleInstall serves GET /api/install/{os}?code=: a script that downloads
// the installer for the computer it runs on and pairs it with this server.
// The pairing code is only checked, never used up; the installer uses it.
func (s *Server) handleInstall(w http.ResponseWriter, r *http.Request) {
	target, ok := installTargets[r.PathValue("os")]
	if !ok {
		plain(w, http.StatusNotFound, "Unknown computer type. Use windows or mac.")
		return
	}
	const gone = "This link has expired or was already used. Open Add a computer in the Harbor app to get a new one."
	code := r.URL.Query().Get("code")
	if !installCodeRe.MatchString(code) {
		plain(w, http.StatusNotFound, gone)
		return
	}
	ip, now := s.clientIP(r), s.now()
	if wait, blocked := s.pairThrottle.blocked(ip, now); blocked {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		plain(w, http.StatusTooManyRequests, "Too many attempts. Try again later.")
		return
	}
	usable, err := s.store.PairingCodeUsable(r.Context(), hashToken(strings.ReplaceAll(code, "-", "")), ms(now))
	if err != nil {
		s.respondErr(w, r, err)
		return
	}
	if !usable {
		s.pairThrottle.fail(ip, now) // a well-formed code that does not exist is a guess
		plain(w, http.StatusNotFound, gone)
		return
	}
	server := s.baseURL(r)
	if !installServerRe.MatchString(server) {
		plain(w, http.StatusInternalServerError, "This server does not know its own address. Set HARBOR_PUBLIC_URL to https://host (no path) and try again.")
		return
	}
	archives, err := s.installArchives(r.PathValue("os"), server)
	if errors.Is(err, errBadSignature) {
		plain(w, http.StatusServiceUnavailable, "The installer files on this Harbor server are not signed with its signing key. Ask whoever runs it to run the build again with the right key.")
		return
	}
	if err != nil {
		s.respondErr(w, r, err)
		return
	}
	if archives == "" {
		plain(w, http.StatusServiceUnavailable, "This Harbor server has no installer for that kind of computer yet. Ask whoever runs it to add the installer files.")
		return
	}

	body := renderInstallScript(target, installScriptValues{server: server, code: code, archives: archives, publicKey: s.cfg.SigningPubKey})
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", `attachment; filename="`+target.filename+`"`)
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = io.WriteString(w, body)
}

// installScriptValues are the values that fill a script template.
type installScriptValues struct {
	server, code, archives string
	publicKey              string // hex; empty when the server publishes no signing key
}

// renderInstallScript fills a template. Windows scripts get CRLF line ends.
func renderInstallScript(target installTarget, v installScriptValues) string {
	body := strings.NewReplacer(
		"@@SERVER@@", v.server,
		"@@CODE@@", v.code,
		"@@PUBKEY@@", v.publicKey,
		"@@ARCHIVES@@", v.archives,
		"@@ED25519_CS@@", strings.TrimRight(ed25519CS, "\r\n"),
		"@@VERIFY@@", macVerifyShell,
	).Replace(target.template)
	if target.crlf {
		body = strings.ReplaceAll(body, "\n", "\r\n")
	}
	return body
}

// installArchives renders the part of a script that tells it where to get the
// installer for each processor type, what the file must hash to and, when the
// server publishes a signing key, where its signature is. It is empty when the
// server has no installer for the operating system.
func (s *Server) installArchives(osName, server string) (string, error) {
	var pub ed25519.PublicKey
	if s.cfg.SigningPubKey != "" {
		var err error
		if pub, err = signing.ParsePublicKey(s.cfg.SigningPubKey); err != nil {
			return "", err
		}
	}
	var b strings.Builder
	for _, f := range downloadFiles {
		if f.os != osName {
			continue
		}
		link, ok := s.downloadLink(f.file)
		if !ok {
			continue
		}
		path := filepath.Join(s.cfg.DownloadsDir, f.file)
		sum, err := s.sums.of(path)
		if err != nil {
			return "", err
		}
		sigURL := ""
		if pub != nil {
			sigLink, ok := s.downloadLink(f.file + ".sig")
			if !ok {
				return "", fmt.Errorf("%w: %s.sig is missing", errBadSignature, f.file)
			}
			if err := s.sums.verify(pub, path, path+".sig"); err != nil {
				return "", fmt.Errorf("%w: %s: %v", errBadSignature, f.file, err)
			}
			sigURL = server + sigLink
		}
		if osName == "windows" {
			if sigURL != "" {
				fmt.Fprintf(&b, "    '%s' = @{ Url = '%s'; Sha256 = '%s'; Sig = '%s' }\n", f.arch, server+link, sum, sigURL)
			} else {
				fmt.Fprintf(&b, "    '%s' = @{ Url = '%s'; Sha256 = '%s' }\n", f.arch, server+link, sum)
			}
		} else {
			fmt.Fprintf(&b, "if [ \"$arch\" = %s ]; then archive_url='%s'; archive_sha='%s'; archive_sig='%s'; fi\n", f.arch, server+link, sum, sigURL)
		}
	}
	if b.Len() > 0 && osName == "windows" {
		return "$Archives = @{\n" + b.String() + "}\n", nil
	}
	return b.String(), nil
}

// sumCache remembers installer hashes and signature checks until the files
// change, so serving a script does not read a few tens of megabytes each time.
type sumCache struct {
	mu   sync.Mutex
	m    map[string]cachedSum
	sigs map[string]cachedSig
}

type cachedSum struct {
	size int64
	mod  time.Time
	hex  string
}

type cachedSig struct {
	size, sigSize int64
	mod, sigMod   time.Time
	key           string
	err           error
}

// of returns the hex SHA-256 of the file at path.
func (c *sumCache) of(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.m[path]; ok && e.size == st.Size() && e.mod.Equal(st.ModTime()) {
		return e.hex, nil
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if c.m == nil {
		c.m = map[string]cachedSum{}
	}
	c.m[path] = cachedSum{size: st.Size(), mod: st.ModTime(), hex: sum}
	return sum, nil
}

// verify checks that the signature file at sigPath is a valid signature by pub
// over the file at path. The answer is remembered until either file changes.
func (c *sumCache) verify(pub ed25519.PublicKey, path, sigPath string) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	sst, err := os.Stat(sigPath)
	if err != nil {
		return err
	}
	key := hex.EncodeToString(pub)
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.sigs[path]; ok && e.key == key && e.size == st.Size() && e.mod.Equal(st.ModTime()) &&
		e.sigSize == sst.Size() && e.sigMod.Equal(sst.ModTime()) {
		return e.err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	sig, err := os.ReadFile(sigPath)
	if err != nil {
		return err
	}
	verr := signing.Verify(pub, data, string(sig))
	if c.sigs == nil {
		c.sigs = map[string]cachedSig{}
	}
	c.sigs[path] = cachedSig{size: st.Size(), mod: st.ModTime(), sigSize: sst.Size(), sigMod: sst.ModTime(), key: key, err: verr}
	return verr
}
