package dnsfilter

import (
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"
)

const (
	cacheMax    = 20000
	cacheMinTTL = 10 * time.Second
	cacheMaxTTL = time.Hour
	cacheNegTTL = 30 * time.Second
	// sweepEvery bounds how often a full cache is scanned for expired entries.
	sweepEvery = time.Second
	// evictBatch is how many arbitrary entries go when a full cache holds
	// nothing expired.
	evictBatch = 64
)

type cacheEntry struct {
	msg     *dns.Msg
	stored  time.Time
	expires time.Time
}

// cache keeps upstream answers until their TTL runs out. It sits behind the
// block decision, so a rule change takes effect at once whatever is cached.
type cache struct {
	max int

	mu        sync.Mutex
	m         map[string]*cacheEntry
	lastSweep time.Time
}

func newCache(max int) *cache {
	return &cache{max: max, m: map[string]*cacheEntry{}}
}

// cacheKey identifies a question. The DO and CD bits change what an upstream
// answers (signatures, validation), so they are part of the key.
func cacheKey(q dns.Question, do, cd bool) string {
	var b strings.Builder
	b.WriteString(strings.ToLower(q.Name))
	b.WriteByte('|')
	b.WriteString(strconv.Itoa(int(q.Qtype)))
	b.WriteByte('|')
	b.WriteString(strconv.Itoa(int(q.Qclass)))
	if do {
		b.WriteString("|do")
	}
	if cd {
		b.WriteString("|cd")
	}
	return b.String()
}

// get returns a private copy of the cached answer with its TTLs reduced by the
// time it has been stored, or nil.
func (c *cache) get(key string, now time.Time) *dns.Msg {
	c.mu.Lock()
	e := c.m[key]
	if e != nil && !now.Before(e.expires) {
		delete(c.m, key)
		e = nil
	}
	c.mu.Unlock()
	if e == nil {
		return nil
	}
	m := e.msg.Copy()
	elapsed := uint32(now.Sub(e.stored) / time.Second)
	for _, section := range [][]dns.RR{m.Answer, m.Ns, m.Extra} {
		for _, rr := range section {
			h := rr.Header()
			if h.Ttl > elapsed {
				h.Ttl -= elapsed
			} else {
				h.Ttl = 1
			}
		}
	}
	return m
}

// put stores m for the time cacheTTL allows. m must not be modified afterwards.
func (c *cache) put(key string, m *dns.Msg, now time.Time) {
	ttl, ok := cacheTTL(m)
	if !ok {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.m[key]; !exists && len(c.m) >= c.max {
		c.makeRoom(now)
	}
	c.m[key] = &cacheEntry{msg: m, stored: now, expires: now.Add(ttl)}
}

// makeRoom frees space in a full cache: expired entries first, otherwise a
// few arbitrary ones. Caller holds c.mu.
func (c *cache) makeRoom(now time.Time) {
	if now.Sub(c.lastSweep) >= sweepEvery {
		c.lastSweep = now
		for k, e := range c.m {
			if !now.Before(e.expires) {
				delete(c.m, k)
			}
		}
	}
	if len(c.m) < c.max {
		return
	}
	n := 0
	for k := range c.m {
		delete(c.m, k)
		if n++; n >= evictBatch {
			break
		}
	}
}

func (c *cache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.m)
}

// cacheTTL is how long an upstream answer may be kept, and whether it may be
// kept at all. Answers with data live for their shortest TTL (at least ten
// seconds, at most an hour); NXDOMAIN and empty answers for 30 seconds or the
// SOA's TTL when that is shorter. Errors and truncated answers are never kept.
func cacheTTL(m *dns.Msg) (time.Duration, bool) {
	if m.Truncated || (m.Rcode != dns.RcodeSuccess && m.Rcode != dns.RcodeNameError) {
		return 0, false
	}
	var ttl time.Duration
	if m.Rcode == dns.RcodeNameError || len(m.Answer) == 0 {
		ttl = cacheNegTTL
		for _, rr := range m.Ns {
			if soa, ok := rr.(*dns.SOA); ok {
				ttl = min(ttl, time.Duration(soa.Hdr.Ttl)*time.Second)
			}
		}
	} else {
		ttl = cacheMaxTTL
		for _, rr := range m.Answer {
			ttl = min(ttl, time.Duration(rr.Header().Ttl)*time.Second)
		}
	}
	return max(ttl, cacheMinTTL), true
}
