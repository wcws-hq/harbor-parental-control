package install

import (
	"encoding/xml"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLaunchdDaemonPlist(t *testing.T) {
	job := launchdJob{
		Label:            "com.harbor.agent",
		Program:          "/Library/Harbor/bin/harbor-agent",
		Args:             []string{"service"},
		KeepAlive:        true,
		StdoutPath:       "/Library/Application Support/Harbor/agent.log",
		StderrPath:       "/Library/Application Support/Harbor/agent.log",
		ThrottleInterval: 5,
	}
	s := string(job.plist())
	for _, want := range []string{
		"<key>Label</key>\n\t<string>com.harbor.agent</string>",
		"<string>/Library/Harbor/bin/harbor-agent</string>\n\t\t<string>service</string>",
		"<key>RunAtLoad</key>\n\t<true/>",
		"<key>KeepAlive</key>\n\t<true/>",
		"<key>ThrottleInterval</key>\n\t<integer>5</integer>",
		"<key>StandardOutPath</key>\n\t<string>/Library/Application Support/Harbor/agent.log</string>",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("plist lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "LimitLoadToSessionType") || strings.Contains(s, "ProcessType") {
		t.Errorf("daemon plist must not carry agent-only keys:\n%s", s)
	}
}

func TestLaunchdAgentPlist(t *testing.T) {
	job := launchdJob{
		Label:       "com.harbor.helper",
		Program:     "/Library/Harbor/bin/harbor-agent",
		Args:        []string{"helper"},
		KeepAlive:   true,
		AquaOnly:    true,
		Interactive: true,
	}
	s := string(job.plist())
	for _, want := range []string{
		"<key>LimitLoadToSessionType</key>\n\t<string>Aqua</string>",
		"<key>ProcessType</key>\n\t<string>Interactive</string>",
		"<string>helper</string>",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("plist lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "StandardOutPath") {
		t.Errorf("no log path was requested:\n%s", s)
	}
}

func TestLaunchdPlistEscapes(t *testing.T) {
	s := string(launchdJob{Label: "a&b", Program: "/x/<y>", KeepAlive: false}.plist())
	if !strings.Contains(s, "a&amp;b") || !strings.Contains(s, "/x/&lt;y&gt;") || !strings.Contains(s, "<key>KeepAlive</key>\n\t<false/>") {
		t.Fatalf("escaping or bool wrong:\n%s", s)
	}
	if err := xml.Unmarshal([]byte(s), new(struct{})); err != nil {
		t.Fatalf("not well-formed XML: %v", err)
	}
}

func TestLaunchdPlistPassesPlutil(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("plutil is macOS only")
	}
	for _, job := range []launchdJob{
		{Label: "com.harbor.agent", Program: "/Library/Harbor/bin/harbor-agent", Args: []string{"service"}, KeepAlive: true, StdoutPath: "/tmp/x.log", ThrottleInterval: 5},
		{Label: "com.harbor.helper", Program: "/Library/Harbor/bin/harbor-agent", Args: []string{"helper"}, KeepAlive: true, AquaOnly: true, Interactive: true},
	} {
		path := filepath.Join(t.TempDir(), job.Label+".plist")
		if err := os.WriteFile(path, job.plist(), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("/usr/bin/plutil", "-lint", path).CombinedOutput(); err != nil {
			t.Errorf("plutil rejected %s: %v\n%s", job.Label, err, out)
		}
	}
}
