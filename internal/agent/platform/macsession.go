package platform

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

// Parsers for what the macOS service reads about a session and about the
// process behind a loopback connection. They are free of any OS call so they
// are tested on every platform.

// consoleUser is one entry of the IOConsoleUsers property of the I/O Registry
// root: a graphical login session that exists on this Mac.
type consoleUser struct {
	uid       int
	name      string
	onConsole bool // the session owns the display and keyboard right now
	locked    bool // CGSSessionScreenIsLocked
}

// parseConsoleUsers reads the output of `ioreg -n Root -d1 -a`, an XML
// property list, and returns the IOConsoleUsers entries.
func parseConsoleUsers(plist []byte) ([]consoleUser, error) {
	dec := xml.NewDecoder(bytes.NewReader(plist))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	var root any
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("property list: %w", err)
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "plist" {
			if root, err = plistNextValue(dec); err != nil {
				return nil, fmt.Errorf("property list: %w", err)
			}
			break
		}
	}
	users, ok := findKey(root, "IOConsoleUsers").([]any)
	if !ok {
		return nil, errors.New("property list has no IOConsoleUsers")
	}
	rootLocked, _ := findKey(root, "IOConsoleLocked").(bool)
	var out []consoleUser
	for _, u := range users {
		d, ok := u.(map[string]any)
		if !ok {
			continue
		}
		cu := consoleUser{uid: -1}
		if n, ok := d["kCGSSessionUserIDKey"].(int64); ok {
			cu.uid = int(n)
		}
		cu.name, _ = d["kCGSSessionUserNameKey"].(string)
		cu.onConsole, _ = d["kCGSSessionOnConsoleKey"].(bool)
		cu.locked, _ = d["CGSSessionScreenIsLocked"].(bool)
		// the registry root carries a console-wide lock flag as well
		cu.locked = cu.locked || (cu.onConsole && rootLocked)
		out = append(out, cu)
	}
	return out, nil
}

// findKey returns the value of the first dictionary key named key, searching
// nested arrays and dictionaries.
func findKey(v any, key string) any {
	switch v := v.(type) {
	case map[string]any:
		if x, ok := v[key]; ok {
			return x
		}
		for _, x := range v {
			if r := findKey(x, key); r != nil {
				return r
			}
		}
	case []any:
		for _, x := range v {
			if r := findKey(x, key); r != nil {
				return r
			}
		}
	}
	return nil
}

// plistNextValue skips to the next start element and reads the value it opens.
func plistNextValue(dec *xml.Decoder) (any, error) {
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			return plistValue(dec, t)
		case xml.EndElement:
			return nil, errors.New("missing value")
		}
	}
}

// plistValue reads the value opened by se: dict, array, integer, true, false,
// or text for every other type (string, real, data, date).
func plistValue(dec *xml.Decoder, se xml.StartElement) (any, error) {
	switch se.Name.Local {
	case "dict":
		m := map[string]any{}
		for {
			tok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			switch t := tok.(type) {
			case xml.EndElement:
				return m, nil
			case xml.StartElement:
				if t.Name.Local != "key" {
					return nil, fmt.Errorf("dictionary entry starts with <%s>", t.Name.Local)
				}
				key, err := plistText(dec)
				if err != nil {
					return nil, err
				}
				if m[key], err = plistNextValue(dec); err != nil {
					return nil, err
				}
			}
		}
	case "array":
		var a []any
		for {
			tok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			switch t := tok.(type) {
			case xml.EndElement:
				return a, nil
			case xml.StartElement:
				v, err := plistValue(dec, t)
				if err != nil {
					return nil, err
				}
				a = append(a, v)
			}
		}
	case "true":
		return true, dec.Skip()
	case "false":
		return false, dec.Skip()
	case "integer":
		s, err := plistText(dec)
		if err != nil {
			return nil, err
		}
		return strconv.ParseInt(strings.TrimSpace(s), 0, 64)
	}
	return plistText(dec)
}

// plistText reads character data up to the end of the current element.
func plistText(dec *xml.Decoder) (string, error) {
	var b strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.CharData:
			b.Write(t)
		case xml.EndElement:
			return b.String(), nil
		}
	}
}

var hidIdleRe = regexp.MustCompile(`"HIDIdleTime"\s*=\s*(\d+)`)

// parseHIDIdle reads `ioreg -c IOHIDSystem` and returns the shortest HIDIdleTime
// (nanoseconds since the last input event) in whole seconds.
func parseHIDIdle(out string) (int, bool) {
	best, found := uint64(0), false
	for _, m := range hidIdleRe.FindAllStringSubmatch(out, -1) {
		ns, err := strconv.ParseUint(m[1], 10, 64)
		if err != nil {
			continue
		}
		if !found || ns < best {
			best, found = ns, true
		}
	}
	if !found {
		return 0, false
	}
	return int(min(best/1_000_000_000, 1<<31-1)), true
}

// parseLsofOwner reads `lsof -nP -iTCP:<port> -sTCP:ESTABLISHED -Fpn` and
// returns the pid of the process that holds the client end of the loopback
// connection from remote (the helper's address) to local (the service's).
func parseLsofOwner(out string, remote, local netip.AddrPort) (int, bool) {
	want := remote.String() + "->" + local.String()
	pid := 0
	for _, line := range strings.FieldsFunc(out, func(r rune) bool { return r == '\n' || r == '\r' || r == 0 }) {
		switch line[0] {
		case 'p':
			n, err := strconv.Atoi(line[1:])
			if err != nil {
				n = 0
			}
			pid = n
		case 'n':
			if pid > 0 && line[1:] == want {
				return pid, true
			}
		}
	}
	return 0, false
}
