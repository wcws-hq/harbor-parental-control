package platform

import "strings"

// Marked blocks let Harbor add lines to a shared text file (for example
// /etc/pf.conf) and later remove exactly those lines.

const (
	harborBegin = "# BEGIN HARBOR"
	harborEnd   = "# END HARBOR"
)

// withMarkedBlock returns conf with a Harbor block holding body. An existing
// block is replaced, so calling it twice gives the same text.
func withMarkedBlock(conf string, body []string) string {
	conf = withoutMarkedBlock(conf)
	if conf != "" && !strings.HasSuffix(conf, "\n") {
		conf += "\n"
	}
	var b strings.Builder
	b.WriteString(conf)
	if conf != "" {
		b.WriteString("\n")
	}
	b.WriteString(harborBegin + "\n")
	for _, l := range body {
		b.WriteString(l + "\n")
	}
	b.WriteString(harborEnd + "\n")
	return b.String()
}

// withoutMarkedBlock removes the Harbor block, and the blank separator line
// withMarkedBlock put in front of it. Text without a block is returned as is.
func withoutMarkedBlock(conf string) string {
	lines := strings.SplitAfter(conf, "\n")
	start, end := -1, -1
	for i, l := range lines {
		switch strings.TrimSpace(l) {
		case harborBegin:
			if start < 0 {
				start = i
			}
		case harborEnd:
			if start >= 0 && end < 0 {
				end = i
			}
		}
	}
	if start < 0 || end < 0 {
		return conf
	}
	if start > 0 && strings.TrimSpace(lines[start-1]) == "" {
		start--
	}
	return strings.Join(lines[:start], "") + strings.Join(lines[end+1:], "")
}

func hasMarkedBlock(conf string) bool {
	return withoutMarkedBlock(conf) != conf
}
