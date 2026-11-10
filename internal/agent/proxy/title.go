package proxy

import (
	"bytes"
	"html"
	"io"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	titleScanMax = 64 << 10
	titleMaxRune = 200
)

// titleTee passes a response body through untouched while remembering its
// first 64 KiB. done is called once, with the page title or "" when none was
// found, as soon as the title is complete, the scan limit is hit, or the body
// ends.
type titleTee struct {
	rc   io.ReadCloser
	done func(title string)

	mu    sync.Mutex
	buf   []byte
	fired bool
}

func newTitleTee(rc io.ReadCloser, done func(string)) *titleTee {
	return &titleTee{rc: rc, done: done}
}

func (t *titleTee) Read(p []byte) (int, error) {
	n, err := t.rc.Read(p)
	if n > 0 {
		t.scan(p[:n])
	}
	if err != nil {
		t.finish()
	}
	return n, err
}

func (t *titleTee) Close() error {
	t.finish()
	return t.rc.Close()
}

func (t *titleTee) scan(chunk []byte) {
	t.mu.Lock()
	if t.fired {
		t.mu.Unlock()
		return
	}
	room := titleScanMax - len(t.buf)
	if len(chunk) > room {
		chunk = chunk[:room]
	}
	t.buf = append(t.buf, chunk...)
	complete := hasClosedTitle(t.buf) || len(t.buf) >= titleScanMax
	t.mu.Unlock()
	if complete {
		t.finish()
	}
}

func (t *titleTee) finish() {
	t.mu.Lock()
	if t.fired {
		t.mu.Unlock()
		return
	}
	t.fired = true
	title := extractTitle(t.buf)
	t.buf = nil
	t.mu.Unlock()
	t.done(title)
}

var (
	titleOpen  = []byte("<title")
	titleClose = []byte("</title")
)

func hasClosedTitle(b []byte) bool {
	l := asciiLower(b)
	i := bytes.Index(l, titleOpen)
	return i >= 0 && bytes.Contains(l[i:], titleClose)
}

// extractTitle returns the text of the first <title> element, with entities
// decoded and whitespace collapsed.
func extractTitle(b []byte) string {
	l := asciiLower(b)
	i := bytes.Index(l, titleOpen)
	if i < 0 {
		return ""
	}
	gt := bytes.IndexByte(b[i:], '>')
	if gt < 0 {
		return ""
	}
	start := i + gt + 1
	end := bytes.Index(l[start:], titleClose)
	var raw []byte
	if end < 0 {
		raw = b[start:] // truncated at the scan limit
	} else {
		raw = b[start : start+end]
	}
	s := strings.ToValidUTF8(string(raw), "")
	s = html.UnescapeString(s)
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > titleMaxRune {
		s = string([]rune(s)[:titleMaxRune])
	}
	return s
}

// asciiLower lowercases only A-Z so offsets stay valid for any UTF-8 input.
func asciiLower(b []byte) []byte {
	out := make([]byte, len(b))
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out[i] = c
	}
	return out
}
