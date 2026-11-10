package blockpage

import (
	"encoding/json"
	"html"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

var (
	tagRe     = regexp.MustCompile(`<[^>]*>`)
	h1Re      = regexp.MustCompile(`(?s)<h1[^>]*>(.*?)</h1>`)
	titleRe   = regexp.MustCompile(`(?s)<title>(.*?)</title>`)
	hostRe    = regexp.MustCompile(`<span class="host-name">(.*?)</span>`)
	payloadRe = regexp.MustCompile(`data-harbor="([^"]*)"`)
	scriptRe  = regexp.MustCompile(`(?s)<script>(.*?)</script>`)
	// payloadAttrRe matches the data attribute followed directly by the end of
	// its tag, which only holds when no payload closed the attribute early.
	payloadAttrRe = regexp.MustCompile(`data-harbor="[^"]*">\n`)
)

func render(t *testing.T, d Data) string {
	t.Helper()
	out := Render(d)
	if !utf8.Valid(out) {
		t.Fatalf("output is not valid UTF-8 for %+v", d)
	}
	return string(out)
}

func plainText(s string) string {
	return html.UnescapeString(tagRe.ReplaceAllString(s, ""))
}

func firstGroup(t *testing.T, re *regexp.Regexp, s string) string {
	t.Helper()
	m := re.FindStringSubmatch(s)
	if m == nil {
		t.Fatalf("pattern %v not found in output", re)
	}
	return m[1]
}

func heading(t *testing.T, page string) string {
	t.Helper()
	return plainText(firstGroup(t, h1Re, page))
}

func hostText(t *testing.T, page string) string {
	t.Helper()
	return html.UnescapeString(firstGroup(t, hostRe, page))
}

func decodePayload(t *testing.T, page string) payload {
	t.Helper()
	raw := html.UnescapeString(firstGroup(t, payloadRe, page))
	var p payload
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatalf("payload is not valid JSON: %v\n%s", err, raw)
	}
	return p
}

func TestVariants(t *testing.T) {
	tests := []struct {
		name       string
		data       Data
		title      string
		pageTitle  string
		wantAsk    bool
		wantReload bool
		wantScript bool
		contains   []string
	}{
		{
			name:      "blocked with detail",
			data:      Data{Variant: Blocked, Host: "example.com", Detail: "Adult sites"},
			title:     "This site is blocked",
			pageTitle: "Blocked - example.com",
			contains:  []string{"It is in the group: Adult sites.", "talk to a parent"},
		},
		{
			name:      "blocked without detail",
			data:      Data{Variant: Blocked, Host: "example.com"},
			title:     "This site is blocked",
			pageTitle: "Blocked - example.com",
			contains:  []string{"This site is not available on this computer.", "talk to a parent"},
		},
		{
			name:       "ask",
			data:       Data{Variant: Ask, Host: "example.com", URL: "https://example.com/a"},
			title:      "This page needs a grown-up's OK",
			pageTitle:  "Permission needed - example.com",
			wantAsk:    true,
			wantScript: true,
			contains:   []string{"Ask permission", "Add a short note (optional)", `maxlength="140"`},
		},
		{
			name:      "keyword",
			data:      Data{Variant: Keyword, Host: "www.google.com", Detail: "badword"},
			title:     "This search is blocked",
			pageTitle: "Search blocked - www.google.com",
			contains:  []string{"Some of the words in your search are not allowed here.", "talk to a parent"},
		},
		{
			name:       "unreachable",
			data:       Data{Variant: Unreachable, Host: "example.com", Detail: "The connection timed out"},
			title:      "We can't reach this site",
			pageTitle:  "Site unreachable - example.com",
			wantReload: true,
			wantScript: true,
			contains:   []string{"The connection timed out", "Try again", "location.reload()"},
		},
		{
			name:      "unknown variant behaves like blocked",
			data:      Data{Variant: Variant(42), Host: "example.com"},
			title:     "This site is blocked",
			pageTitle: "Blocked - example.com",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			page := render(t, tc.data)

			if got := heading(t, page); got != tc.title {
				t.Errorf("heading = %q, want %q", got, tc.title)
			}
			if got := html.UnescapeString(firstGroup(t, titleRe, page)); got != tc.pageTitle {
				t.Errorf("document title = %q, want %q", got, tc.pageTitle)
			}
			if got := hostText(t, page); got != tc.data.Host {
				t.Errorf("host = %q, want %q", got, tc.data.Host)
			}
			for _, want := range tc.contains {
				if !strings.Contains(page, want) {
					t.Errorf("output is missing %q", want)
				}
			}
			checks := []struct {
				marker string
				want   bool
			}{
				{`id="ask-btn"`, tc.wantAsk},
				{`id="note"`, tc.wantAsk},
				{`id="reload-btn"`, tc.wantReload},
				{"<script>", tc.wantScript},
			}
			for _, c := range checks {
				if got := strings.Contains(page, c.marker); got != c.want {
					t.Errorf("contains %q = %v, want %v", c.marker, got, c.want)
				}
			}
			if !strings.Contains(page, "Protected by Harbor") {
				t.Error("footer line is missing")
			}
			for _, meta := range []string{
				`<meta name="viewport"`,
				`<meta name="color-scheme" content="light dark">`,
				`<meta name="robots" content="noindex">`,
			} {
				if !strings.Contains(page, meta) {
					t.Errorf("missing %s", meta)
				}
			}
		})
	}
}

func TestKeywordNeverShowsDetail(t *testing.T) {
	page := render(t, Data{Variant: Keyword, Host: "www.google.com", Detail: "secretword", URL: "https://www.google.com/search?q=secretword"})
	if plain := plainText(page); strings.Contains(plain, "secretword") {
		t.Error("keyword page shows the search text")
	}
}

func TestAskScriptContract(t *testing.T) {
	page := render(t, Data{Variant: Ask, Host: "example.com", URL: "https://example.com/"})
	script := firstGroup(t, scriptRe, page)
	for _, want := range []string{
		"'/__harbor/ask'",
		"method: 'POST'",
		"'Content-Type': 'application/json'",
		"'/__harbor/status?id='",
		"textContent",
		"sessionStorage",
		"location.replace(",
		"history.back()",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("script is missing %q", want)
		}
	}
	if !strings.Contains(page, `aria-live="polite"`) {
		t.Error("page has no aria-live region")
	}
	for _, banned := range []string{"innerHTML", "outerHTML", "document.write", "eval(", "insertAdjacentHTML"} {
		if strings.Contains(script, banned) {
			t.Errorf("script uses %q", banned)
		}
	}
}

// The script must not contain any caller supplied data, which is what makes
// the contextual escaping airtight.
func TestScriptIsStatic(t *testing.T) {
	a := firstGroup(t, scriptRe, render(t, Data{Variant: Ask, Host: "a.example", URL: "https://a.example/", Name: "Ann", Detail: "x"}))
	b := firstGroup(t, scriptRe, render(t, Data{Variant: Ask, Host: `</script><script>alert(1)`, URL: `"');alert(1);//`, Name: "Bo", Detail: "y"}))
	if a != b {
		t.Error("inline script changes with caller supplied data")
	}
}

var payloads = []string{
	`<script>alert(1)</script>`,
	`"><img src=x onerror=alert(1)>`,
	`</script><script>`,
	`'`,
	`';alert(1);//`,
	"line\u2028separator\u2029here",
	"p\u00e9\u4e2d\u6587\u0645",
	"nul\x00bell\x07esc\x1b[31m",
	"bad\xff\xfeutf8",
	`{{.Payload}}`,
	`&lt;b&gt;&amp;`,
	"</style><style>*{display:none}</style>",
	"javascript:alert(1)",
}

// rawMarkers are strings that would only be present if a payload reached the
// page unescaped.
var rawMarkers = []string{
	"<script>alert(1)",
	"<img",
	"onerror=alert(1)>",
	"</style><style>",
	"<b>",
}

func TestEscaping(t *testing.T) {
	variants := []Variant{Blocked, Ask, Keyword, Unreachable}
	for _, p := range payloads {
		for _, v := range variants {
			wantScripts := 0
			if v == Ask || v == Unreachable {
				wantScripts = 1
			}
			inputs := map[string]Data{
				"host":   {Variant: v, Host: p, URL: "https://example.com/"},
				"url":    {Variant: v, Host: "example.com", URL: p},
				"detail": {Variant: v, Host: "example.com", Detail: p},
				"name":   {Variant: v, Host: "example.com", Name: p},
			}
			for field, d := range inputs {
				page := render(t, d)
				if got := strings.Count(page, "<script"); got != wantScripts {
					t.Errorf("variant %d %s %q: %d script elements, want %d", v, field, p, got, wantScripts)
				}
				if got := strings.Count(page, "</script>"); got != wantScripts {
					t.Errorf("variant %d %s %q: %d closing script tags, want %d", v, field, p, got, wantScripts)
				}
				if got := strings.Count(page, "<style"); got != 1 {
					t.Errorf("variant %d %s %q: %d style elements, want 1", v, field, p, got)
				}
				for _, marker := range rawMarkers {
					if strings.Contains(page, marker) {
						t.Errorf("variant %d %s %q: unescaped %q in output", v, field, p, marker)
					}
				}
				if !payloadAttrRe.MatchString(page) {
					t.Errorf("variant %d %s %q: data attribute is not a single closed attribute", v, field, p)
				}
				if strings.Contains(page, "\u2028") || strings.Contains(page, "\u2029") || strings.ContainsRune(page, 0) {
					t.Errorf("variant %d %s %q: raw separator or NUL in output", v, field, p)
				}
			}
		}
	}
}

func TestQuoteIsEscapedInText(t *testing.T) {
	page := render(t, Data{Variant: Blocked, Host: "it's", Detail: `say "hi"`})
	if strings.Contains(firstGroup(t, hostRe, page), "'") {
		t.Error("apostrophe in host is not escaped")
	}
	if got := hostText(t, page); got != "it's" {
		t.Errorf("host = %q", got)
	}
	if got := plainText(page); !strings.Contains(got, `It is in the group: say "hi".`) {
		t.Error("detail did not round-trip through escaping")
	}
}

func TestPayloadRoundTrip(t *testing.T) {
	for _, p := range payloads {
		page := render(t, Data{Variant: Ask, Host: "example.com", URL: p})
		got := decodePayload(t, page)
		want := string([]rune(p))
		if got.URL != want {
			t.Errorf("URL %q round-tripped as %q", p, got.URL)
		}
		if got.Variant != "ask" {
			t.Errorf("variant = %q", got.Variant)
		}
		if got.Host != "example.com" {
			t.Errorf("host = %q", got.Host)
		}
	}
}

func TestPayloadVariantNames(t *testing.T) {
	want := map[Variant]string{Blocked: "blocked", Ask: "ask", Keyword: "keyword", Unreachable: "unreachable"}
	for v, name := range want {
		if got := decodePayload(t, render(t, Data{Variant: v, Host: "h"})).Variant; got != name {
			t.Errorf("variant %d encoded as %q, want %q", v, got, name)
		}
	}
}

func TestHostDisplayCleaning(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"example.com", "example.com"},
		{"example.com:8443", "example.com:8443"},
		{"  spaced.example  ", "spaced.example"},
		{"m\u00fcnchen.example", "m\u00fcnchen.example"},
		{"\u6f22\u5b57.example", "\u6f22\u5b57.example"},
		{"a\u202eb.example", "ab.example"},
		{"a\u2028b", "ab"},
		{"tab\there\nnewline", "tabherenewline"},
		{"[2001:db8::1]:443", "[2001:db8::1]:443"},
	}
	for _, tc := range tests {
		page := render(t, Data{Variant: Blocked, Host: tc.in})
		if got := hostText(t, page); got != tc.want {
			t.Errorf("host %q displayed as %q, want %q", tc.in, got, tc.want)
		}
		if got := decodePayload(t, page).Host; got != tc.want {
			t.Errorf("host %q encoded as %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestEmptyHostOmitsHostBlock(t *testing.T) {
	page := render(t, Data{Variant: Blocked})
	if strings.Contains(page, `class="host"`) {
		t.Error("host block rendered for empty host")
	}
	if got := html.UnescapeString(firstGroup(t, titleRe, page)); got != "Blocked" {
		t.Errorf("document title = %q", got)
	}
}

func TestGreeting(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"short", "Maya", "Hi Maya"},
		{"exactly sixteen", "abcdefghijklmnop", "Hi abcdefghijklmnop"},
		{"seventeen", "abcdefghijklmnopq", ""},
		{"long", "Bartholomew-Alexander the Third", ""},
		{"empty", "", ""},
		{"only space", "   \t ", ""},
		{"trimmed to sixteen", "abcdefghijklmnop   ", "Hi abcdefghijklmnop"},
		{"sixteen multibyte runes", strings.Repeat("\u00e9", 16), "Hi " + strings.Repeat("\u00e9", 16)},
		{"seventeen multibyte runes", strings.Repeat("\u00e9", 17), ""},
		{"huge", strings.Repeat("x", 100000), ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			page := render(t, Data{Variant: Blocked, Host: "example.com", Name: tc.in})
			got := ""
			if strings.Contains(page, `class="greeting"`) {
				got = html.UnescapeString(firstGroup(t, regexp.MustCompile(`<p class="greeting">(.*?)</p>`), page))
			}
			if got != tc.want {
				t.Errorf("greeting = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTruncation(t *testing.T) {
	hugeHost := strings.Repeat("h", 100000)
	hugeURL := "https://example.com/" + strings.Repeat("\u00e9", 100000)
	hugeDetail := strings.Repeat("d", 100000)

	page := render(t, Data{Variant: Blocked, Host: hugeHost, URL: hugeURL, Detail: hugeDetail})
	if got := utf8.RuneCountInString(hostText(t, page)); got != 253 {
		t.Errorf("host has %d runes, want 253", got)
	}
	p := decodePayload(t, page)
	if got := utf8.RuneCountInString(p.Host); got != 253 {
		t.Errorf("payload host has %d runes, want 253", got)
	}
	if got := utf8.RuneCountInString(p.URL); got != 2048 {
		t.Errorf("payload URL has %d runes, want 2048", got)
	}
	if !strings.HasPrefix(hugeURL, p.URL) {
		t.Error("truncated URL is not a prefix of the original")
	}
	if len(page) > 20*1024 {
		t.Errorf("page is %d bytes for huge input", len(page))
	}

	boundary := "u" + strings.Repeat("x", 2047)
	if got := decodePayload(t, render(t, Data{Variant: Ask, Host: "h", URL: boundary})).URL; got != boundary {
		t.Error("URL of exactly 2048 runes was altered")
	}
}

func TestNoExternalResources(t *testing.T) {
	for _, v := range []Variant{Blocked, Ask, Keyword, Unreachable} {
		page := render(t, Data{Variant: v, Host: "example.com", Name: "Maya", Detail: "Adult sites"})
		for _, banned := range []string{
			"http://", "https://", "//cdn", "<link", "<img", "<iframe", "<object", "<embed", "<video", "<audio",
			"src=", "href=", "@import", "url(", "@font-face", "srcset", "xmlns",
		} {
			if strings.Contains(page, banned) {
				t.Errorf("variant %d contains %q", v, banned)
			}
		}
		if n := strings.Count(page, "<script"); n > 1 {
			t.Errorf("variant %d has %d scripts", v, n)
		}
	}
}

func TestNoEmDashOrEmoji(t *testing.T) {
	for _, v := range []Variant{Blocked, Ask, Keyword, Unreachable} {
		page := render(t, Data{Variant: v, Host: "example.com", URL: "https://example.com/", Name: "Maya", Detail: "Adult sites"})
		for i, r := range page {
			switch {
			case r == '\u2014' || r == '\u2013' || r == '\u2015':
				t.Errorf("variant %d has a dash character %U at byte %d", v, r, i)
			case r >= 0x1F000 && r <= 0x1FFFF, r >= 0x2600 && r <= 0x27BF, r >= 0x2B00 && r <= 0x2BFF, r == 0xFE0F, r == 0x200D:
				t.Errorf("variant %d has emoji-range character %U at byte %d", v, r, i)
			}
		}
	}
}

func TestDeterministic(t *testing.T) {
	d := Data{Variant: Ask, Host: "example.com", URL: "https://example.com/a?b=c", Name: "Maya", Detail: "x"}
	first := Render(d)
	for range 5 {
		if string(Render(d)) != string(first) {
			t.Fatal("Render output differs between calls")
		}
	}
}

func TestPageSize(t *testing.T) {
	const limit = 14 * 1024
	for _, v := range []Variant{Blocked, Ask, Keyword, Unreachable} {
		if n := len(Render(Data{Variant: v, Host: "example.com", URL: "https://example.com/", Name: "Maya", Detail: "Adult sites"})); n > limit {
			t.Errorf("variant %d page is %d bytes, limit %d", v, n, limit)
		}
	}
}

func TestDocumentShape(t *testing.T) {
	page := render(t, Data{Variant: Ask, Host: "example.com"})
	if !strings.HasPrefix(page, "<!DOCTYPE html>") {
		t.Error("missing doctype")
	}
	for _, want := range []string{
		`<html lang="en">`,
		"prefers-color-scheme:dark",
		"prefers-reduced-motion:reduce",
		":focus-visible",
		"min-height:52px",
		"overflow-wrap:anywhere",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func FuzzRender(f *testing.F) {
	for _, p := range payloads {
		f.Add(int(Ask), p, p, p, p)
	}
	f.Add(int(Unreachable), "", "", "", "")
	f.Add(-1, "h", "u", "n", "d")
	f.Fuzz(func(t *testing.T, variant int, host, url, name, detail string) {
		out := Render(Data{Variant: Variant(variant), Host: host, URL: url, Name: name, Detail: detail})
		if !utf8.Valid(out) {
			t.Fatal("invalid UTF-8 output")
		}
		page := string(out)
		if strings.Count(page, "<script") > 1 || strings.Count(page, "</script>") > 1 {
			t.Fatal("extra script element")
		}
		if string(Render(Data{Variant: Variant(variant), Host: host, URL: url, Name: name, Detail: detail})) != page {
			t.Fatal("not deterministic")
		}
	})
}
