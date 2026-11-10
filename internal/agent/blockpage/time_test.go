package blockpage

import (
	"strings"
	"testing"
)

func TestMinutesText(t *testing.T) {
	for _, tc := range []struct {
		sec  int
		want string
	}{
		{-5, "0 min"}, {0, "0 min"}, {1, "Under 1 min"}, {59, "Under 1 min"}, {60, "1 min"},
		{25 * 60, "25 min"}, {25*60 + 59, "25 min"}, {59 * 60, "59 min"}, {3600, "1 h"},
		{3600 + 5*60, "1 h 5 min"}, {2 * 3600, "2 h"}, {10*3600 + 59*60, "10 h 59 min"},
	} {
		if got := minutesText(tc.sec); got != tc.want {
			t.Errorf("minutesText(%d) = %q, want %q", tc.sec, got, tc.want)
		}
	}
	if got := leftText(-1); got != "No limit" {
		t.Errorf("leftText(-1) = %q", got)
	}
	if got := leftText(90 * 60); got != "1 h 30 min" {
		t.Errorf("leftText(90m) = %q", got)
	}
}

func TestTimePageContent(t *testing.T) {
	page := string(RenderTime(TimeData{Name: "Maya", UsedSec: 50 * 60, LeftSec: 10 * 60}))
	for _, want := range []string{
		"<!DOCTYPE html>", `<html lang="en">`, "Hi Maya", "Your computer time today",
		"<dd>50 min</dd>", "<dd>10 min</dd>",
		`data-minutes="15"`, `data-minutes="30"`, `data-minutes="60"`,
		"Ask for 15 more minutes", "Ask for 30 more minutes", "Ask for 60 more minutes",
		`id="note"`, `maxlength="140"`, "/__harbor/ask", "/__harbor/status",
		"prefers-color-scheme:dark", "prefers-reduced-motion:reduce", ":focus-visible", "min-height:52px",
		"Approved", "Not this time", "We could not reach your parent",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("time page does not contain %q", want)
		}
	}
	if got := decodePayload(t, page).Variant; got != "time" {
		t.Errorf("payload variant = %q", got)
	}
	if !strings.Contains(string(RenderTime(TimeData{UsedSec: 0, LeftSec: -1})), "<dd>No limit</dd>") {
		t.Error("unlimited time is not shown")
	}
}

func TestTimePageSharesTheBlockPageStyle(t *testing.T) {
	ask := render(t, Data{Variant: Ask, Host: "example.com"})
	timePage := string(RenderTime(TimeData{}))
	if strings.TrimSpace(styleSource) == "" || !strings.Contains(ask, strings.TrimSpace(styleSource)) || !strings.Contains(timePage, strings.TrimSpace(styleSource)) {
		t.Fatal("both pages must carry the shared stylesheet")
	}
}

func TestTimePageSelfContainedAndPlain(t *testing.T) {
	page := string(RenderTime(TimeData{Name: "Maya", UsedSec: 3700, LeftSec: 600}))
	for _, banned := range []string{
		"http://", "https://", "//cdn", "<link", "<img", "<iframe", "<object", "<embed", "<video", "<audio",
		"src=", "href=", "@import", "url(", "@font-face", "srcset", "xmlns",
	} {
		if strings.Contains(page, banned) {
			t.Errorf("time page contains %q", banned)
		}
	}
	if n := strings.Count(page, "<script"); n != 1 {
		t.Errorf("%d scripts", n)
	}
	for i, r := range page {
		switch {
		case r == '\u2014' || r == '\u2013' || r == '\u2015':
			t.Errorf("dash character %U at byte %d", r, i)
		case r >= 0x1F000 && r <= 0x1FFFF, r >= 0x2600 && r <= 0x27BF, r >= 0x2B00 && r <= 0x2BFF, r == 0xFE0F, r == 0x200D:
			t.Errorf("emoji-range character %U at byte %d", r, i)
		}
	}
	if n := len(page); n > 14*1024 {
		t.Errorf("time page is %d bytes", n)
	}
	if string(RenderTime(TimeData{Name: "Maya", UsedSec: 3700, LeftSec: 600})) != page {
		t.Error("not deterministic")
	}
}

func TestTimePageEscapesName(t *testing.T) {
	for _, name := range []string{`<script>alert(1)</script>`, `"><img src=x>`, "a\u202eb"} {
		page := string(RenderTime(TimeData{Name: name, UsedSec: 1, LeftSec: 1}))
		if strings.Contains(page, "<img") || strings.Count(page, "<script") != 1 || strings.Contains(page, "\u202e") {
			t.Errorf("name %q was not neutralised", name)
		}
	}
	if strings.Contains(string(RenderTime(TimeData{Name: "A very long child name"})), "Hi A very") {
		t.Error("a long name must not be used as a greeting")
	}
}
