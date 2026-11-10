package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunWithoutArgumentsPrintsUsage(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(nil, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "harbor-setup install --server") {
		t.Fatalf("code %d, stderr %q", code, errOut.String())
	}
}

func TestRunHelpAndVersion(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"--help"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "harbor-setup uninstall") {
		t.Fatalf("help: code %d, stdout %q", code, out.String())
	}
	out.Reset()
	if code := run([]string{"version"}, &out, &errOut); code != 0 || strings.TrimSpace(out.String()) != version {
		t.Fatalf("version: code %d, stdout %q", code, out.String())
	}
}

func TestRunUnknownCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"frobnicate"}, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), `Unknown command "frobnicate"`) {
		t.Fatalf("code %d, stderr %q", code, errOut.String())
	}
}

// Every case here must be rejected before the installer pairs or changes anything.
func TestInstallRejectsBadInputFirst(t *testing.T) {
	cases := map[string]struct {
		args []string
		code int
	}{
		"no flags":     {[]string{"install"}, 2},
		"no server":    {[]string{"install", "--code", "ABCD-1234"}, 2},
		"no code":      {[]string{"install", "--server", "https://harbor.example.com"}, 2},
		"unknown flag": {[]string{"install", "--bogus"}, 2},
		"http server":  {[]string{"install", "--server", "http://harbor.example.com", "--code", "ABCD-1234"}, 1},
		"bad code":     {[]string{"install", "--server", "https://harbor.example.com", "--code", "nope"}, 1},
	}
	for name, c := range cases {
		var out, errOut bytes.Buffer
		if code := run(c.args, &out, &errOut); code != c.code {
			t.Errorf("%s: exit code %d, want %d (stderr %q)", name, code, c.code, errOut.String())
		}
		if strings.Contains(out.String(), "Pairing") {
			t.Errorf("%s: pairing started despite bad input", name)
		}
	}
}
