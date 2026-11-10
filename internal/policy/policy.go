// Package policy holds the pure decision logic shared by server (for tests and
// previews) and agent (for enforcement): domain matching, block/ask/allow
// decisions, schedule evaluation, search-query extraction and keyword matching.
package policy

import (
	"encoding/binary"
	"hash/fnv"
	"net"
	"net/url"
	"sort"
	"strings"
	"time"

	"harbor/internal/proto"
)

// ---------------------------------------------------------------- domains

// Normalize reduces a host to the form used for every comparison: lowercase,
// no port, no brackets, no trailing dot, no leading "*." or ".", and Unicode
// labels in their ASCII ("xn--") form.
func Normalize(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	host = strings.TrimLeft(strings.TrimPrefix(host, "*."), ".")
	return toASCIIHost(strings.TrimRight(host, "."))
}

// Parents yields host and each parent domain down to the registrable-looking
// two-label suffix: "a.b.example.com" -> a.b.example.com, b.example.com,
// example.com. Single labels are yielded as-is.
func Parents(host string, fn func(string) bool) {
	for {
		if fn(host) {
			return
		}
		i := strings.IndexByte(host, '.')
		if i < 0 {
			return
		}
		rest := host[i+1:]
		if !strings.Contains(rest, ".") {
			return // never match bare TLDs like "com"
		}
		host = rest
	}
}

// HashDomain is the 64-bit FNV-1a hash of the lowercase domain. Category
// lists are shipped to agents as sorted little-endian uint64 hashes.
func HashDomain(d string) uint64 {
	h := fnv.New64a()
	h.Write([]byte(strings.ToLower(d)))
	return h.Sum64()
}

// HashSet is a compact sorted set of domain hashes.
type HashSet struct{ h []uint64 }

// NewHashSet builds a set from domains (duplicates removed).
func NewHashSet(domains []string) *HashSet {
	hs := make([]uint64, 0, len(domains))
	for _, d := range domains {
		d = Normalize(d)
		if d != "" {
			hs = append(hs, HashDomain(d))
		}
	}
	return fromHashes(hs)
}

func fromHashes(hs []uint64) *HashSet {
	sort.Slice(hs, func(i, j int) bool { return hs[i] < hs[j] })
	out := hs[:0]
	for i, v := range hs {
		if i == 0 || v != hs[i-1] {
			out = append(out, v)
		}
	}
	return &HashSet{h: out}
}

// HashSetFromBytes parses the wire form (little-endian uint64s, sorted).
func HashSetFromBytes(b []byte) *HashSet {
	n := len(b) / 8
	hs := make([]uint64, n)
	for i := range n {
		hs[i] = binary.LittleEndian.Uint64(b[i*8:])
	}
	if !sort.SliceIsSorted(hs, func(i, j int) bool { return hs[i] < hs[j] }) {
		return fromHashes(hs)
	}
	return &HashSet{h: hs}
}

// Bytes is the wire form of the set.
func (s *HashSet) Bytes() []byte {
	b := make([]byte, len(s.h)*8)
	for i, v := range s.h {
		binary.LittleEndian.PutUint64(b[i*8:], v)
	}
	return b
}

func (s *HashSet) Len() int { return len(s.h) }

func (s *HashSet) hasHash(v uint64) bool {
	i := sort.Search(len(s.h), func(i int) bool { return s.h[i] >= v })
	return i < len(s.h) && s.h[i] == v
}

// Match reports whether host or any parent domain is in the set.
func (s *HashSet) Match(host string) bool {
	if s == nil || len(s.h) == 0 {
		return false
	}
	found := false
	Parents(Normalize(host), func(d string) bool {
		found = s.hasHash(HashDomain(d))
		return found
	})
	return found
}

// matchList reports whether host or a parent equals an entry of list.
func matchList(list []string, host string) bool {
	if len(list) == 0 {
		return false
	}
	found := false
	Parents(host, func(d string) bool {
		for _, e := range list {
			if covers(e, d) {
				found = true
				return true
			}
		}
		return false
	})
	return found
}

// ---------------------------------------------------------------- decisions

type Action string

const (
	Allow Action = "allow"
	Block Action = "block" // blocked, child may NOT ask
	Ask   Action = "ask"   // blocked, child may ask permission
)

// Kind is the kind of request being decided.
type Kind int

const (
	Navigation Kind = iota // top-level page load in a browser
	Resource               // sub-resource or XHR of a page
	Tunnel                 // opaque TLS tunnel (not decrypted) or non-browser traffic
	Frame                  // document embedded in a page: iframe, frame, embed or object
)

type Decision struct {
	Action   Action
	Reason   string // "granted" | "allowed" | "blacklist" | "category" | "ip-address" | "ask-list" | "not-approved" | "default"
	Category string // for "category" / "ask-list" via category
}

// Engine evaluates decisions against loaded category lists.
type Engine struct {
	Lists map[string]*HashSet // category -> set
}

// Decide evaluates one host for one profile. Order:
//  0. empty, local or private host -> allow
//  1. active grant            -> allow
//  2. profile allowed list    -> allow
//  3. public IP literal       -> block (never ask)
//  4. profile blocked list    -> block (never ask)
//  5. blocked category        -> block (never ask)
//  6. ask list / ask category -> ask
//  7. mode "approved" and Kind is Navigation or Frame -> ask
//  8. otherwise               -> allow
func (e *Engine) Decide(p *proto.Profile, host string, kind Kind, now time.Time) Decision {
	host = Normalize(host)
	if host == "" || isLocal(host) {
		return Decision{Action: Allow, Reason: "default"}
	}
	if matchGrants(p.Grants, host, now) {
		return Decision{Action: Allow, Reason: "granted"}
	}
	if matchList(p.Allowed, host) {
		return Decision{Action: Allow, Reason: "allowed"}
	}
	if IsBareAddress(host) {
		// a number instead of a name sidesteps every domain rule
		return Decision{Action: Block, Reason: "ip-address"}
	}
	if matchList(p.Blocked, host) {
		return Decision{Action: Block, Reason: "blacklist"}
	}
	for _, c := range p.Categories {
		if e.Lists[c].Match(host) {
			return Decision{Action: Block, Reason: "category", Category: c}
		}
	}
	if matchList(p.Ask, host) {
		return Decision{Action: Ask, Reason: "ask-list"}
	}
	for _, c := range p.AskCategories {
		if e.Lists[c].Match(host) {
			return Decision{Action: Ask, Reason: "ask-list", Category: c}
		}
	}
	if p.Mode == "approved" && (kind == Navigation || kind == Frame) {
		return Decision{Action: Ask, Reason: "not-approved"}
	}
	return Decision{Action: Allow, Reason: "default"}
}

// isLocal reports names and addresses on the child's own machine or network.
// They are never filtered. Only real IP addresses count as private: a host
// name that merely starts with digits ("10.example.com") is an ordinary site.
func isLocal(h string) bool {
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") {
		return true
	}
	ip := parseIP(h)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() || isCGNAT(ip))
}

func parseIP(h string) net.IP {
	if i := strings.IndexByte(h, '%'); i >= 0 {
		h = h[:i] // IPv6 zone
	}
	return net.ParseIP(h)
}

// isCGNAT reports 100.64.0.0/10, used by carrier NAT and tailnets.
func isCGNAT(ip net.IP) bool {
	ip4 := ip.To4()
	return ip4 != nil && ip4[0] == 100 && ip4[1]&0xC0 == 64
}

// IsBareAddress reports whether host is an internet address written as a
// number instead of a name: a public IPv4 or IPv6 literal, or one of the
// odd numeric spellings (decimal, hex, short forms such as "2130706433" or
// "0x7f.1") that resolvers also accept. Private, loopback and link-local
// addresses are not bare addresses in this sense. host must be normalized.
func IsBareAddress(host string) bool {
	if isLocal(host) {
		return false
	}
	if parseIP(host) != nil {
		return true
	}
	// no top-level domain is numeric, so a numeric last label is an address
	last := host[strings.LastIndexByte(host, '.')+1:]
	if last == "" {
		return false
	}
	digits, hex := last, false
	if len(last) > 2 && last[0] == '0' && last[1] == 'x' {
		digits, hex = last[2:], true
	}
	for _, c := range digits {
		if !(c >= '0' && c <= '9' || hex && c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func matchGrants(gs []proto.Grant, host string, now time.Time) bool {
	ms := now.UnixMilli()
	found := false
	Parents(host, func(d string) bool {
		for _, g := range gs {
			if covers(g.Host, d) && (g.Until == 0 || g.Until > ms) {
				found = true
				return true
			}
		}
		return false
	})
	return found
}

// ---------------------------------------------------------------- schedule

// ScheduleStatus is the result of evaluating a profile's schedule.
type ScheduleStatus struct {
	Allowed     bool
	Reason      string // "" | "schedule" (outside window / day off) | "limit" (daily limit reached)
	SecondsLeft int    // seconds until the soonest of window end / limit end; -1 = unbounded
}

// EvaluateSchedule decides whether computer use is permitted now. now must be
// in the policy's time zone. usedSec is active seconds already used today.
func EvaluateSchedule(p *proto.Profile, now time.Time, usedSec int) ScheduleStatus {
	if len(p.Schedule) != 7 {
		return ScheduleStatus{Allowed: true, SecondsLeft: -1}
	}
	r := p.Schedule[int(now.Weekday())]
	if r.Off {
		return ScheduleStatus{Allowed: false, Reason: "schedule"}
	}
	left := -1
	if r.From != "" && r.To != "" {
		from, ok1 := minutes(r.From)
		to, ok2 := minutes(r.To)
		if ok1 && ok2 {
			cur := now.Hour()*60 + now.Minute()
			if cur < from || cur >= to {
				return ScheduleStatus{Allowed: false, Reason: "schedule"}
			}
			left = (to-cur)*60 - now.Second()
		}
	}
	limit := r.LimitMin
	if p.BonusDate == now.Format("2006-01-02") {
		limit += p.BonusMinutes
	}
	if r.LimitMin > 0 {
		rem := limit*60 - usedSec
		if rem <= 0 {
			return ScheduleStatus{Allowed: false, Reason: "limit"}
		}
		if left < 0 || rem < left {
			left = rem
		}
	}
	return ScheduleStatus{Allowed: true, SecondsLeft: left}
}

func minutes(hhmm string) (int, bool) {
	t, err := time.Parse("15:04", hhmm)
	if err != nil {
		return 0, false
	}
	return t.Hour()*60 + t.Minute(), true
}

// ---------------------------------------------------------------- search

// ExtractSearch recognises search-engine result URLs and returns the engine
// name and the query.
func ExtractSearch(u *url.URL) (engine, query string, ok bool) {
	host := Normalize(u.Hostname())
	q := u.Query()
	get := func(keys ...string) string {
		for _, k := range keys {
			if v := strings.TrimSpace(q.Get(k)); v != "" {
				return v
			}
		}
		return ""
	}
	switch {
	case isHost(host, "google") && u.Path == "/search":
		engine, query = "Google", get("q")
	case host == "www.bing.com" || host == "bing.com":
		if u.Path == "/search" {
			engine, query = "Bing", get("q")
		}
	case host == "duckduckgo.com" || host == "html.duckduckgo.com":
		engine, query = "DuckDuckGo", get("q")
	case host == "search.brave.com" && u.Path == "/search":
		engine, query = "Brave", get("q")
	case host == "search.yahoo.com":
		engine, query = "Yahoo", get("p")
	case host == "www.ecosia.org" && u.Path == "/search":
		engine, query = "Ecosia", get("q")
	case host == "www.startpage.com" || host == "startpage.com":
		engine, query = "Startpage", get("query", "q")
	case host == "www.youtube.com" || host == "m.youtube.com" || host == "youtube.com":
		if u.Path == "/results" {
			engine, query = "YouTube", get("search_query")
		}
	}
	return engine, query, query != ""
}

// isHost matches www.google.com, google.co.uk, www.google.com.au, ...
func isHost(host, brand string) bool {
	for _, l := range strings.Split(host, ".") {
		if l == brand {
			return true
		}
	}
	return false
}

// ApplySafeSearch returns u with the engine's strict-safe-search parameter
// added, and whether it changed.
func ApplySafeSearch(u *url.URL) (*url.URL, bool) {
	host := Normalize(u.Hostname())
	var k, v string
	switch {
	case isHost(host, "google") && u.Path == "/search":
		k, v = "safe", "active"
	case host == "www.bing.com" && u.Path == "/search":
		k, v = "adlt", "strict"
	case host == "duckduckgo.com":
		k, v = "kp", "1"
	default:
		return u, false
	}
	q := u.Query()
	if q.Get(k) == v {
		return u, false
	}
	q.Set(k, v)
	c := *u
	c.RawQuery = q.Encode()
	return &c, true
}
