package install

import (
	"bytes"
	"encoding/xml"
	"strconv"
)

// launchdJob describes the few launchd keys Harbor uses.
type launchdJob struct {
	Label            string
	Program          string   // absolute path of the executable
	Args             []string // arguments after the program
	KeepAlive        bool
	StdoutPath       string // empty: launchd discards output
	StderrPath       string
	AquaOnly         bool // LaunchAgent that only loads into graphical login sessions
	Interactive      bool // ProcessType Interactive: never throttled in the background
	ThrottleInterval int  // seconds between restarts, 0 for the launchd default
}

func xmlText(b *bytes.Buffer, s string) {
	_ = xml.EscapeText(b, []byte(s))
}

func plistString(b *bytes.Buffer, key, value string) {
	b.WriteString("\t<key>" + key + "</key>\n\t<string>")
	xmlText(b, value)
	b.WriteString("</string>\n")
}

func plistBool(b *bytes.Buffer, key string, value bool) {
	b.WriteString("\t<key>" + key + "</key>\n")
	if value {
		b.WriteString("\t<true/>\n")
	} else {
		b.WriteString("\t<false/>\n")
	}
}

// plist renders the job as a launchd property list.
func (j launchdJob) plist() []byte {
	var b bytes.Buffer
	b.WriteString(xml.Header)
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString(`<plist version="1.0">` + "\n<dict>\n")
	plistString(&b, "Label", j.Label)
	b.WriteString("\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, a := range append([]string{j.Program}, j.Args...) {
		b.WriteString("\t\t<string>")
		xmlText(&b, a)
		b.WriteString("</string>\n")
	}
	b.WriteString("\t</array>\n")
	plistBool(&b, "RunAtLoad", true)
	plistBool(&b, "KeepAlive", j.KeepAlive)
	if j.AquaOnly {
		plistString(&b, "LimitLoadToSessionType", "Aqua")
	}
	if j.Interactive {
		plistString(&b, "ProcessType", "Interactive")
	}
	if j.ThrottleInterval > 0 {
		b.WriteString("\t<key>ThrottleInterval</key>\n\t<integer>" + strconv.Itoa(j.ThrottleInterval) + "</integer>\n")
	}
	if j.StdoutPath != "" {
		plistString(&b, "StandardOutPath", j.StdoutPath)
	}
	if j.StderrPath != "" {
		plistString(&b, "StandardErrorPath", j.StderrPath)
	}
	b.WriteString("</dict>\n</plist>\n")
	return b.Bytes()
}
