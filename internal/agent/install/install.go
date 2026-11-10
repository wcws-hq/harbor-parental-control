// Package install puts the Harbor agent on a computer and takes it off again.
//
// The steps that differ per operating system (services, scheduled tasks,
// launchd plists, permissions) live in install_windows.go and
// install_darwin.go. Everything in this file is shared: checking the command
// line values, pairing with the server, copying files and the order of steps.
package install

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"harbor/internal/agent/config"
	"harbor/internal/agent/pki"
	"harbor/internal/agent/platform"
	"harbor/internal/proto"
)

// Options is what the parent types on the command line.
type Options struct {
	Server    string // https://harbor.example.com
	Code      string // pairing code shown in the phone app
	AgentPath string // agent binary to install; default is the one next to the setup program
	Version   string // version string reported to the server
}

// ParseServer checks a server address and reduces it to scheme and host. The
// agent sends a device token to this address, so plain http is only accepted
// for a loopback host (local testing).
func ParseServer(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("the server address is required, for example --server https://harbor.example.com")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("the server address is not valid: %w", err)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", errors.New("the server address has no host name")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", errors.New("give the server address without a path, user name or query, for example https://harbor.example.com")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopback(host) {
			return "", errors.New("the server address must start with https:// (plain http is only allowed for localhost)")
		}
	default:
		return "", errors.New("the server address must start with https://")
	}
	hostPort := host
	if strings.Contains(host, ":") {
		hostPort = "[" + host + "]" // IPv6 literal
	}
	if p := u.Port(); p != "" {
		hostPort += ":" + p
	}
	return u.Scheme + "://" + hostPort, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

var codeRe = regexp.MustCompile(`^[A-Z0-9]{4}-?[A-Z0-9]{4}$`)

// NormalizeCode accepts a pairing code with or without the dash and in any
// case, and returns it as ABCD-1234.
func NormalizeCode(raw string) (string, error) {
	code := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(raw), " ", ""))
	if !codeRe.MatchString(code) {
		return "", errors.New("the pairing code looks like ABCD-1234; copy it from the Harbor app (Add a computer)")
	}
	if !strings.Contains(code, "-") {
		code = code[:4] + "-" + code[4:]
	}
	return code, nil
}

// Pair exchanges the pairing code for a device identity.
func Pair(ctx context.Context, server, code, version string) (*config.Config, error) {
	host, _ := os.Hostname()
	body, err := json.Marshal(proto.PairRequest{
		Code:     code,
		Hostname: host,
		OS:       runtime.GOOS,
		Arch:     runtime.GOARCH,
		Version:  version,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server+"/api/agent/pair", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{
		Timeout: 30 * time.Second,
		// A redirect would turn the POST into a GET and drop the code.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach the Harbor server at %s: %w", server, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, fmt.Errorf("reading the server reply: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, pairingError(resp.StatusCode, data)
	}
	var pr proto.PairResponse
	if err := json.Unmarshal(data, &pr); err != nil || pr.DeviceID == "" || pr.Token == "" {
		return nil, errors.New("the server sent an unexpected reply to the pairing request")
	}
	return &config.Config{Server: server, DeviceID: pr.DeviceID, Token: pr.Token}, nil
}

func pairingError(status int, body []byte) error {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error != "" {
		return fmt.Errorf("the server refused the pairing code: %s", e.Error)
	}
	if status >= 300 && status < 400 {
		return errors.New("the server redirected the request; use the exact address the Harbor app shows")
	}
	return fmt.Errorf("the server refused the pairing code (HTTP %d)", status)
}

// agentSource finds the agent binary to install.
func agentSource(opts Options) (string, error) {
	path := opts.AgentPath
	if path == "" {
		self, err := os.Executable()
		if err != nil {
			return "", err
		}
		path = filepath.Join(filepath.Dir(self), agentFileName)
	}
	fi, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("the agent program was not found at %s (use --agent to point at harbor-agent): %w", path, err)
	}
	if !fi.Mode().IsRegular() || fi.Size() == 0 {
		return "", fmt.Errorf("%s is not a usable agent program", path)
	}
	return path, nil
}

// Install pairs this computer and installs, registers and starts the agent.
// It can be run again at any time; the agent and its registration are replaced.
func Install(ctx context.Context, opts Options, out io.Writer) error {
	server, err := ParseServer(opts.Server)
	if err != nil {
		return err
	}
	code, err := NormalizeCode(opts.Code)
	if err != nil {
		return err
	}
	if err := requireElevated(); err != nil {
		return err
	}
	src, err := agentSource(opts)
	if err != nil {
		return err
	}

	fmt.Fprintf(out, "Pairing with %s ...\n", server)
	cfg, err := Pair(ctx, server, code, opts.Version)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "Paired.")

	sys := platform.NewSystemSide()
	fmt.Fprintln(out, "Stopping any earlier Harbor agent ...")
	if err := stopAgent(out); err != nil {
		return err
	}
	// With the old agent stopped nothing answers on Harbor's DNS address. Put
	// the original DNS settings back so the computer stays online while the
	// files are replaced; the new agent sets its own again when it starts.
	if err := sys.RestoreSystemDNS(); err != nil {
		fmt.Fprintf(out, "Could not restore the earlier DNS settings (%v); the new agent will fix them when it starts.\n", err)
	}

	dataDir := sys.DataDir()
	// A folder somebody else prepared before the install (on Windows an ordinary
	// user can create C:\ProgramData\Harbor) must not carry its files and access
	// entries into the protected one.
	moved, warn, err := platform.QuarantineDataDir(dataDir)
	if err != nil {
		return fmt.Errorf("the data folder %s was not created by Harbor and could not be moved aside: %w", dataDir, err)
	}
	if moved != "" {
		fmt.Fprintf(out, "The existing folder %s was not safe to reuse. It was moved to %s and locked down; you can delete it.\n", dataDir, moved)
		if warn != nil {
			fmt.Fprintf(out, "Some of its entries could not be locked down: %v\n", warn)
		}
	}
	fmt.Fprintf(out, "Preparing the protected data folder %s ...\n", dataDir)
	if err := sys.HardenDataDir(); err != nil {
		return fmt.Errorf("securing the data folder: %w", err)
	}
	if err := config.Save(dataDir, cfg); err != nil {
		return fmt.Errorf("saving the pairing identity: %w", err)
	}

	dir := installDir()
	if err := prepareInstallDir(dir); err != nil {
		return fmt.Errorf("preparing %s: %w", dir, err)
	}
	dst := filepath.Join(dir, agentFileName)
	fmt.Fprintf(out, "Installing the agent to %s ...\n", dst)
	if err := copyFileAtomic(src, dst, 0o755); err != nil {
		return fmt.Errorf("copying the agent: %w", err)
	}

	if err := registerAgent(out, dst); err != nil {
		return err
	}
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Harbor is installed and running.")
	fmt.Fprintln(out, "Harbor now filters website lookups for apps as well as browsers.")
	printNextSteps(out, dst)
	return nil
}

// Uninstall stops the agent, undoes every system change it made and deletes
// its files. Problems are reported but do not stop the rest of the cleanup.
func Uninstall(ctx context.Context, out io.Writer) error {
	if err := requireElevated(); err != nil {
		return err
	}
	var errs []error

	fmt.Fprintln(out, "Stopping the Harbor agent ...")
	if err := unregisterAgent(out); err != nil {
		errs = append(errs, err)
	}

	sys := platform.NewSystemSide()
	dataDir := sys.DataDir()
	fmt.Fprintln(out, "Restoring proxy, DNS, certificate, firewall and browser settings ...")
	if err := sys.Teardown(filepath.Join(dataDir, pki.CertFile)); err != nil {
		errs = append(errs, fmt.Errorf("undoing system settings: %w", err))
	}

	for _, dir := range []string{installDir(), dataDir} {
		fmt.Fprintf(out, "Removing %s ...\n", dir)
		if err := removeAll(dir); err != nil {
			errs = append(errs, err)
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("uninstall finished with problems:\n%w", errors.Join(errs...))
	}
	fmt.Fprintln(out, "Harbor has been removed from this computer.")
	return nil
}

// Status prints what is installed and whether the system settings are in place.
func Status(out io.Writer) error {
	sys := platform.NewSystemSide()
	dataDir := sys.DataDir()
	cfg, err := config.Load(dataDir)
	switch {
	case err == nil:
		fmt.Fprintf(out, "Paired with:     %s\n", cfg.Server)
		fmt.Fprintf(out, "Device id:       %s\n", cfg.DeviceID)
	case errors.Is(err, os.ErrNotExist):
		fmt.Fprintln(out, "Paired with:     not paired (Harbor is not installed)")
	default:
		fmt.Fprintf(out, "Paired with:     unreadable (%v). Run this as an administrator.\n", err)
	}
	agentStatus(out)
	fmt.Fprintf(out, "System proxy:    %s\n", yesNo(sys.SystemProxyOK(proto.ProxyPort)))
	fmt.Fprintf(out, "Certificate:     %s\n", yesNo(sys.CAInstalled(filepath.Join(dataDir, pki.CertFile))))
	fmt.Fprintf(out, "QUIC blocked:    %s\n", yesNo(sys.QUICBlocked()))
	fmt.Fprintf(out, "DNS filter:      %s\n", yesNo(sys.SystemDNSOK()))
	return nil
}

func yesNo(ok bool) string {
	if ok {
		return "yes"
	}
	return "no"
}

// copyFileAtomic writes src to dst through a temporary file in the same
// directory so a failed copy never leaves a truncated program behind.
func copyFileAtomic(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".new"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return replaceFile(tmp, dst)
}

// replaceFile renames tmp over dst. Virus scanners and Explorer sometimes hold
// a freshly stopped program for a moment on Windows, so a few retries are made.
func replaceFile(tmp, dst string) error {
	var err error
	for range 10 {
		if err = os.Rename(tmp, dst); err == nil {
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	os.Remove(tmp)
	return err
}

// removeAll deletes a directory tree, retrying briefly because the files of a
// program that has just stopped can stay locked for a moment.
func removeAll(dir string) error {
	var err error
	for range 10 {
		if err = os.RemoveAll(dir); err == nil {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("removing %s: %w", dir, err)
}
