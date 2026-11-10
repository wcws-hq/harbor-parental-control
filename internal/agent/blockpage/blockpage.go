// Package blockpage renders the self-contained HTML page the local filtering
// proxy shows when a page load is blocked or the upstream site cannot be
// reached.
//
// The page uses inline CSS, inline SVG and one inline script only, so it never
// touches the network on its own. The Ask variant talks to the proxy on the
// same origin through /__harbor/ask and /__harbor/status.
package blockpage

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"html/template"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Variant selects which page is rendered.
type Variant int

const (
	// Blocked is a blacklist or category block. There is no way to ask.
	Blocked Variant = iota
	// Ask is shown for sites that are not approved yet. The child can ask a
	// parent for permission.
	Ask
	// Keyword is shown when a search was blocked because of its words. There is
	// no way to ask and the search text is never shown.
	Keyword
	// Unreachable is shown when the upstream site could not be reached. It is
	// not a block, so the page is calm and offers a Try again button.
	Unreachable
	// Address is shown when a site was opened by a bare IP address instead of a
	// name, which sidesteps the domain rules. There is no way to ask.
	Address
)

// Data is everything the page needs to render.
type Data struct {
	Variant Variant
	// Host is shown prominently, for example "example.com". It may be an IDN or
	// carry a port.
	Host string
	// URL is the full URL the child asked for. The page uses it to reload after
	// approval and sends it with the ask request.
	URL string
	// Name is the child's display name. The page greets the child only when it
	// is non-empty and at most 16 runes long.
	Name string
	// Detail is a category label for Blocked, or a short error text for
	// Unreachable. It is ignored by Ask and Keyword, and may be empty.
	Detail string
}

const (
	maxHostRunes     = 253
	maxURLRunes      = 2048
	maxNameRunes     = 16
	maxDetailRunes   = 200
	fallbackDocument = "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>Blocked</title></head><body><p>This page is blocked.</p></body></html>"
)

//go:embed style.css
var styleSource string

//go:embed page.html
var pageSource string

//go:embed time.html
var timeSource string

// style is the stylesheet shared by every page. It is trusted, embedded text.
var style = template.CSS(styleSource)

var (
	pageTemplate = template.Must(template.New("page").Parse(pageSource))
	timeTemplate = template.Must(template.New("time").Parse(timeSource))
)

// view is what the template sees. Every string reaches the output through
// html/template contextual escaping.
type view struct {
	Kind     string
	Host     string
	Greeting string
	Detail   string
	Style    template.CSS
	// Used and Left are the time page's figures, already worded.
	Used string
	Left string
	// Payload is the JSON read by the page script from a data attribute.
	Payload string
}

// payload is the JSON document embedded in the page.
type payload struct {
	Variant string `json:"variant"`
	Host    string `json:"host"`
	URL     string `json:"url"`
}

// Render returns the full HTML document for d. The output is deterministic and
// safe for any input.
func Render(d Data) []byte {
	kind := d.Variant.kind()
	host := displayText(d.Host, maxHostRunes)

	v := view{
		Kind:     kind,
		Host:     host,
		Greeting: greeting(d.Name),
		Style:    style,
		Payload:  encodePayload(payload{Variant: kind, Host: host, URL: truncateRunes(d.URL, maxURLRunes)}),
	}
	if d.Variant == Blocked || d.Variant == Unreachable {
		v.Detail = displayText(d.Detail, maxDetailRunes)
	}

	var buf bytes.Buffer
	if err := pageTemplate.Execute(&buf, v); err != nil {
		return []byte(fallbackDocument)
	}
	return buf.Bytes()
}

// TimeData is what the computer time page needs.
type TimeData struct {
	// Name is the child's display name, used like Data.Name.
	Name string
	// UsedSec is the active time used today, in seconds.
	UsedSec int
	// LeftSec is the time left today in seconds. A negative value means there
	// is no limit.
	LeftSec int
}

// RenderTime returns the computer time page, where a child sees today's time
// and can ask a parent for more. It talks to the proxy on the same origin
// through /__harbor/ask and /__harbor/status.
func RenderTime(d TimeData) []byte {
	v := view{
		Kind:     "time",
		Greeting: greeting(d.Name),
		Style:    style,
		Used:     minutesText(d.UsedSec),
		Left:     leftText(d.LeftSec),
		Payload:  encodePayload(payload{Variant: "time"}),
	}
	var buf bytes.Buffer
	if err := timeTemplate.Execute(&buf, v); err != nil {
		return []byte(fallbackDocument)
	}
	return buf.Bytes()
}

func leftText(sec int) string {
	if sec < 0 {
		return "No limit"
	}
	return minutesText(sec)
}

// minutesText words a duration in whole minutes, for example "1 h 5 min".
func minutesText(sec int) string {
	if sec <= 0 {
		return "0 min"
	}
	if sec < 60 {
		return "Under 1 min"
	}
	m := sec / 60
	switch {
	case m < 60:
		return strconv.Itoa(m) + " min"
	case m%60 == 0:
		return strconv.Itoa(m/60) + " h"
	}
	return strconv.Itoa(m/60) + " h " + strconv.Itoa(m%60) + " min"
}

func (v Variant) kind() string {
	switch v {
	case Ask:
		return "ask"
	case Keyword:
		return "keyword"
	case Address:
		return "address"
	case Unreachable:
		return "unreachable"
	default:
		return "blocked"
	}
}

func encodePayload(p payload) string {
	b, err := json.Marshal(p)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func greeting(name string) string {
	name = strings.TrimSpace(displayText(name, maxNameRunes+1))
	if name == "" || utf8.RuneCountInString(name) > maxNameRunes {
		return ""
	}
	return name
}

// displayText prepares text for showing to a person. It drops control,
// invisible formatting (including bidirectional overrides), line separator and
// invalid characters, trims surrounding space, and keeps at most limit runes.
func displayText(s string, limit int) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n == limit {
			break
		}
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			continue
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

// truncateRunes keeps at most limit runes of s.
func truncateRunes(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	n := 0
	for i := range s {
		if n == limit {
			return s[:i]
		}
		n++
	}
	return s
}
