package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// newID returns a random opaque identifier (26 chars, 128 bits).
func newID() string { return strings.ToLower(rand.Text()) }

// newToken returns 32 random bytes, base64url without padding.
func newToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// hashToken is the stored form of any bearer secret (session cookie, device token).
func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

// apiError is an error that is shown to the caller with an HTTP status.
type apiError struct {
	status int
	msg    string
	code   string // machine readable reason, sent as "code" when set
}

func (e *apiError) Error() string { return e.msg }

func errf(status int, format string, a ...any) *apiError {
	return &apiError{status: status, msg: fmt.Sprintf(format, a...)}
}

var (
	errUnauthorized = &apiError{status: http.StatusUnauthorized, msg: "unauthorized"}
	errNotFound     = &apiError{status: http.StatusNotFound, msg: "That item was not found."}
	// errReauth asks the client to have the parent prove who they are again.
	errReauth = &apiError{status: http.StatusForbidden, msg: "Confirm it is you to continue.", code: codeReauth}
)

// codeReauth is the machine readable code of errReauth.
const codeReauth = "reauth_required"

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeOK(w http.ResponseWriter) { writeJSON(w, http.StatusOK, map[string]bool{"ok": true}) }

const (
	maxBody       = 1 << 20 // 1 MiB for phone and agent REST bodies
	maxEventsBody = 8 << 20 // 8 MiB for agent event batches
)

// decodeJSON reads a bounded JSON body into v.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(30 * time.Second))
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return errf(http.StatusRequestEntityTooLarge, "That request is too large.")
		}
		return errf(http.StatusBadRequest, "The request body is not valid JSON.")
	}
	return nil
}

// cleanText trims s and enforces a maximum length in characters.
func cleanText(s string, maxLen int) (string, bool) {
	s = strings.TrimSpace(s)
	return s, utf8.RuneCountInString(s) <= maxLen && !strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// truncate shortens s to at most n bytes without splitting a rune.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func ms(t time.Time) int64 { return t.UnixMilli() }

// cleanLogText makes text that came from a client safe to store and show:
// invalid UTF-8 is dropped, control and unprintable characters become spaces,
// runs of spaces collapse and the result is cut to at most n bytes.
func cleanLogText(s string, n int) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if r != ' ' && !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, s)
	return truncate(strings.Join(strings.Fields(s), " "), n)
}

// decodeOptionalJSON is decodeJSON for a request whose body may be absent.
func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	if r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 {
		return nil
	}
	return decodeJSON(w, r, v, limit)
}

// newKey returns 32 random bytes for an in-memory secret.
func newKey() []byte {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return b
}
