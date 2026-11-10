package lists

import (
	"bufio"
	"bytes"
	"io"
	"net/netip"
	"slices"
)

// Parse reads a domain list and returns the valid domains, lowercase, sorted
// and without duplicates. It accepts hosts format ("0.0.0.0 domain"), a plain
// domain per line, and Adblock "||domain^" rules. Comments, IP addresses,
// "localhost", cosmetic or path rules and invalid names are dropped. Names with
// non-ASCII characters are dropped as well, lists carry the punycode form that
// browsers send. The input is streamed, so very large lists are fine.
func Parse(r io.Reader) ([]string, error) {
	br := bufio.NewReaderSize(r, 256<<10)
	var out []string
	add := func(b []byte) {
		if d, ok := cleanDomain(b); ok {
			out = append(out, string(d))
		}
	}

	first, tooLong := true, false
	for {
		line, err := br.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			tooLong = true // no valid entry is this long, skip to the end of the line
			continue
		}
		if !tooLong {
			if first {
				line = bytes.TrimPrefix(line, []byte("\xef\xbb\xbf"))
				first = false
			}
			parseLine(line, add)
		}
		first, tooLong = false, false
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, err
		}
	}

	slices.Sort(out)
	return slices.Compact(out), nil
}

// parseLine extracts the host names from one line and passes them to add.
// add may modify the slice it is given.
func parseLine(line []byte, add func([]byte)) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return
	}
	switch line[0] {
	case '#', '!', '[':
		return
	}
	if line[0] == '|' {
		if d, ok := adblockDomain(line); ok {
			add(d)
		}
		return
	}
	if line[0] == '@' || line[0] == '/' {
		return
	}
	line = stripComment(line)

	f1, rest := nextField(line)
	if len(rest) == 0 {
		add(f1)
		return
	}
	if _, err := netip.ParseAddr(string(f1)); err != nil {
		return // two fields that are not "ip host" are not a host entry
	}
	for len(rest) > 0 {
		var f []byte
		f, rest = nextField(rest)
		add(f)
	}
}

// stripComment removes a trailing "# comment" that follows a space or tab.
func stripComment(line []byte) []byte {
	for i := 1; i < len(line); i++ {
		if line[i] == '#' && (line[i-1] == ' ' || line[i-1] == '\t') {
			return bytes.TrimRight(line[:i], " \t")
		}
	}
	return line
}

// nextField returns the first space or tab separated field and the remaining
// text with leading blanks removed.
func nextField(b []byte) (field, rest []byte) {
	i := bytes.IndexAny(b, " \t")
	if i < 0 {
		return b, nil
	}
	return b[:i], bytes.TrimLeft(b[i:], " \t")
}

// adblockDomain reads a "||domain^" rule. Rules that carry a path, a port or a
// wildcard only cover part of a site and are not domain entries.
func adblockDomain(line []byte) ([]byte, bool) {
	if !bytes.HasPrefix(line, []byte("||")) {
		return nil, false
	}
	rest := line[2:]
	end := bytes.IndexAny(rest, "^$/:*|")
	if end < 0 {
		return rest, true
	}
	switch rest[end] {
	case '^', '$':
		return rest[:end], true
	}
	return nil, false
}

// reservedNames are loopback and local names found in hosts files that have a dot.
var reservedNames = map[string]bool{
	"localhost.localdomain": true,
}

// cleanDomain lowercases b in place, drops one trailing dot and reports
// whether the result is a valid multi-label host name.
func cleanDomain(b []byte) ([]byte, bool) {
	if n := len(b); n > 0 && b[n-1] == '.' {
		b = b[:n-1]
	}
	if len(b) < 4 || len(b) > 253 {
		return nil, false
	}
	labelStart := 0
	labels := 0
	for i := 0; i <= len(b); i++ {
		if i < len(b) && b[i] != '.' {
			c := b[i]
			switch {
			case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_':
			case c >= 'A' && c <= 'Z':
				b[i] = c + ('a' - 'A')
			default:
				return nil, false
			}
			continue
		}
		n := i - labelStart
		if n == 0 || n > 63 || b[labelStart] == '-' || b[i-1] == '-' {
			return nil, false
		}
		labels++
		labelStart = i + 1
	}
	if labels < 2 {
		return nil, false
	}
	tld := b[bytes.LastIndexByte(b, '.')+1:]
	if len(tld) < 2 || isDigits(tld) || bytes.IndexByte(tld, '_') >= 0 {
		return nil, false
	}
	if reservedNames[string(b)] {
		return nil, false
	}
	return b, true
}

func isDigits(b []byte) bool {
	for _, c := range b {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
