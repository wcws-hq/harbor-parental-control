package platform

import (
	"strings"
	"testing"
)

var pfBody = []string{`anchor "com.harbor"`, `load anchor "com.harbor" from "/etc/pf.anchors/com.harbor"`}

func TestMarkedBlockRoundTrip(t *testing.T) {
	for _, orig := range []string{
		"scrub-anchor \"com.apple/*\"\nanchor \"com.apple/*\"\n",
		"line without newline",
		"ends with blank\n\n",
		"",
	} {
		with := withMarkedBlock(orig, pfBody)
		if !hasMarkedBlock(with) {
			t.Fatalf("block missing from %q", with)
		}
		if !strings.Contains(with, harborBegin) || !strings.Contains(with, harborEnd) {
			t.Fatalf("markers missing: %q", with)
		}
		if withMarkedBlock(with, pfBody) != with {
			t.Fatalf("not idempotent for %q", orig)
		}
		wantBack := orig
		if orig != "" && !strings.HasSuffix(orig, "\n") {
			wantBack += "\n" // the missing final newline is added once
		}
		if got := withoutMarkedBlock(with); got != wantBack {
			t.Fatalf("round trip of %q gave %q", orig, got)
		}
	}
}

func TestMarkedBlockReplacesOldBody(t *testing.T) {
	first := withMarkedBlock("a\n", []string{"old"})
	second := withMarkedBlock(first, []string{"new"})
	if strings.Contains(second, "old") || !strings.Contains(second, "new") {
		t.Fatalf("body not replaced: %q", second)
	}
	if strings.Count(second, harborBegin) != 1 {
		t.Fatalf("duplicate block: %q", second)
	}
}

func TestWithoutMarkedBlockLeavesUnmarkedText(t *testing.T) {
	conf := "anchor \"com.harbor\"\n"
	if got := withoutMarkedBlock(conf); got != conf {
		t.Fatalf("text without markers must be untouched: %q", got)
	}
	if hasMarkedBlock(conf) {
		t.Fatal("no block expected")
	}
	broken := "x\n" + harborBegin + "\nno end marker\n"
	if got := withoutMarkedBlock(broken); got != broken {
		t.Fatalf("an unterminated block must not be cut: %q", got)
	}
}
