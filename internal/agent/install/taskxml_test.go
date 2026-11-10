package install

import (
	"encoding/xml"
	"io"
	"strings"
	"testing"
	"unicode/utf16"
)

type taskDoc struct {
	XMLName    xml.Name `xml:"Task"`
	Principals struct {
		Principal struct {
			GroupID  string `xml:"GroupId"`
			RunLevel string `xml:"RunLevel"`
		} `xml:"Principal"`
	} `xml:"Principals"`
	Triggers struct {
		Logon *struct{} `xml:"LogonTrigger"`
	} `xml:"Triggers"`
	Settings struct {
		MultipleInstances string `xml:"MultipleInstancesPolicy"`
		Hidden            bool   `xml:"Hidden"`
		ExecutionLimit    string `xml:"ExecutionTimeLimit"`
		Restart           struct {
			Interval string `xml:"Interval"`
			Count    int    `xml:"Count"`
		} `xml:"RestartOnFailure"`
	} `xml:"Settings"`
	Actions struct {
		Exec struct {
			Command   string `xml:"Command"`
			Arguments string `xml:"Arguments"`
		} `xml:"Exec"`
	} `xml:"Actions"`
}

func TestHelperTaskXML(t *testing.T) {
	exe := `C:\Program Files\Harbor\harbor-agent.exe`
	text := helperTaskXML(exe)
	// The declaration says UTF-16 because the file is written that way; the
	// decoder works on a Go string, so it is told to take the text as is.
	dec := xml.NewDecoder(strings.NewReader(text))
	dec.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }
	var doc taskDoc
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("task XML is not well-formed: %v\n%s", err, text)
	}
	if doc.Principals.Principal.GroupID != "S-1-5-32-545" || doc.Principals.Principal.RunLevel != "LeastPrivilege" {
		t.Errorf("principal = %+v", doc.Principals.Principal)
	}
	if doc.Triggers.Logon == nil {
		t.Error("no logon trigger")
	}
	if doc.Settings.MultipleInstances != "IgnoreNew" || !doc.Settings.Hidden || doc.Settings.ExecutionLimit != "PT0S" {
		t.Errorf("settings = %+v", doc.Settings)
	}
	if doc.Settings.Restart.Interval != "PT1M" || doc.Settings.Restart.Count != 999 {
		t.Errorf("restart = %+v", doc.Settings.Restart)
	}
	if doc.Actions.Exec.Command != exe || doc.Actions.Exec.Arguments != "helper" {
		t.Errorf("exec = %+v", doc.Actions.Exec)
	}
}

func TestHelperTaskXMLEscapesPath(t *testing.T) {
	text := helperTaskXML(`C:\R&D <x>\agent.exe`)
	if !strings.Contains(text, `C:\R&amp;D &lt;x&gt;\agent.exe`) {
		t.Fatalf("path not escaped:\n%s", text)
	}
}

func TestUTF16LEWithBOM(t *testing.T) {
	b := utf16LEWithBOM("A\u00e9\U0001F600")
	if b[0] != 0xFF || b[1] != 0xFE {
		t.Fatalf("missing BOM: % x", b[:2])
	}
	units := make([]uint16, 0, len(b)/2)
	for i := 2; i+1 < len(b); i += 2 {
		units = append(units, uint16(b[i])|uint16(b[i+1])<<8)
	}
	if got := string(utf16.Decode(units)); got != "A\u00e9\U0001F600" {
		t.Fatalf("round trip gave %q", got)
	}
}
