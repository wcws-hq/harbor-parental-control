package dnsfilter

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/miekg/dns"
)

const (
	upstreamTimeout = 2 * time.Second
	// refreshEvery is how often the operating system's resolvers are re-read.
	refreshEvery = 30 * time.Second
	// refreshGap keeps a failing network from triggering a re-read per query.
	refreshGap = 2 * time.Second
	// cooldown is how long an upstream that did not answer goes to the back
	// of the line.
	cooldown = 30 * time.Second
	// maxAttempts is the first try and one retry on the next upstream.
	maxAttempts = 2
)

// fallbackUpstreams are used when the operating system names no usable
// resolver, and after the ones it names.
var fallbackUpstreams = []string{"1.1.1.1:53", "9.9.9.9:53"}

var errMismatch = errors.New("answer is for another question")

// forwarder sends allowed names to the real resolvers and caches the answers.
type forwarder struct {
	src   func() ([]string, error)
	now   func() time.Time
	cache *cache

	// settings; tests shorten them
	timeout       time.Duration
	refreshEvery  time.Duration
	fallback      []string
	allowLoopback bool

	loadMu sync.Mutex // serialises reads of src

	mu          sync.Mutex
	system      []string             // resolvers named by the operating system
	loaded      bool                 // system holds a first reading
	refreshedAt time.Time            // last read of src, successful or not
	cool        map[string]time.Time // upstream -> end of its cooldown
	refreshing  atomic.Bool

	cacheHits atomic.Int64
}

func newForwarder(src func() ([]string, error), now func() time.Time) *forwarder {
	return &forwarder{
		src:          src,
		now:          now,
		cache:        newCache(cacheMax),
		timeout:      upstreamTimeout,
		refreshEvery: refreshEvery,
		fallback:     fallbackUpstreams,
		cool:         map[string]time.Time{},
	}
}

// resolve answers r from the cache or an upstream. The result is private to
// the caller and carries no OPT record. It is nil when no upstream answered.
// bypass skips the cache in both directions (used by the self-probe).
func (fw *forwarder) resolve(r *dns.Msg, bypass bool) *dns.Msg {
	opt := r.IsEdns0()
	key := cacheKey(r.Question[0], opt != nil && opt.Do(), r.CheckingDisabled)
	now := fw.now()
	if !bypass {
		if m := fw.cache.get(key, now); m != nil {
			fw.cacheHits.Add(1)
			return m
		}
	}
	m := fw.query(upstreamQuery(r))
	if m == nil {
		return nil
	}
	stripOPT(m)
	if !bypass {
		fw.cache.put(key, m.Copy(), now)
	}
	return m
}

// upstreamQuery is what goes upstream for the client's question: recursion
// wanted, the DNSSEC bits as the client set them, and EDNS0 (with the DO bit)
// when the client used it. Other EDNS0 options such as cookies or client
// subnet are not forwarded: answers are shared through the cache.
func upstreamQuery(r *dns.Msg) *dns.Msg {
	q := new(dns.Msg)
	q.Question = r.Question
	q.RecursionDesired = true
	q.CheckingDisabled = r.CheckingDisabled
	q.AuthenticatedData = r.AuthenticatedData
	if opt := r.IsEdns0(); opt != nil {
		q.SetEdns0(ednsSize, opt.Do())
	}
	return q
}

func stripOPT(m *dns.Msg) {
	keep := m.Extra[:0]
	for _, rr := range m.Extra {
		if rr.Header().Rrtype != dns.TypeOPT {
			keep = append(keep, rr)
		}
	}
	m.Extra = keep
}

// query tries the best upstream and, if it fails, the next one. An upstream
// that answers SERVFAIL or REFUSED counts as reachable but unable to help, so
// the next one gets a chance and its answer wins; only if every try fails that
// way is the error passed on.
func (fw *forwarder) query(q *dns.Msg) *dns.Msg {
	var last *dns.Msg
	tried := false
	for i, addr := range fw.candidates() {
		if i >= maxAttempts {
			break
		}
		tried = true
		q.Id = dns.Id()
		r, err := fw.exchange(addr, q)
		switch {
		case err != nil:
			fw.markFailed(addr)
			slog.Debug("dns upstream did not answer", "upstream", addr, "err", err)
		case r.Rcode == dns.RcodeServerFailure || r.Rcode == dns.RcodeRefused:
			last = r
		default:
			fw.markOK(addr)
			return r
		}
	}
	if last == nil && tried {
		fw.requestRefresh()
	}
	return last
}

// exchange asks one upstream over UDP and repeats over TCP when the answer is
// truncated. The timeout covers both.
func (fw *forwarder) exchange(addr string, q *dns.Msg) (*dns.Msg, error) {
	ctx, cancel := context.WithTimeout(context.Background(), fw.timeout)
	defer cancel()
	c := &dns.Client{Net: "udp", Timeout: fw.timeout}
	r, _, err := c.ExchangeContext(ctx, q, addr)
	if err == nil && r.Truncated {
		c.Net = "tcp"
		r, _, err = c.ExchangeContext(ctx, q, addr)
	}
	if err != nil {
		return nil, err
	}
	if len(r.Question) != 1 || !strings.EqualFold(r.Question[0].Name, q.Question[0].Name) ||
		r.Question[0].Qtype != q.Question[0].Qtype || r.Question[0].Qclass != q.Question[0].Qclass {
		return nil, errMismatch
	}
	return r, nil
}

// candidates lists the upstreams in the order to try: the system's resolvers,
// then the fallbacks, with any that failed recently moved to the end.
func (fw *forwarder) candidates() []string {
	now := fw.now()
	fw.mu.Lock()
	loaded, stale := fw.loaded, now.Sub(fw.refreshedAt) >= fw.refreshEvery
	fw.mu.Unlock()
	switch {
	case !loaded:
		fw.refreshNow(false)
	case stale:
		fw.refreshAsync()
	}

	fw.mu.Lock()
	defer fw.mu.Unlock()
	all := make([]string, 0, len(fw.system)+len(fw.fallback))
	all = append(append(all, fw.system...), fw.fallback...)
	var healthy []string
	var cooling []string
	for _, a := range all {
		if until, ok := fw.cool[a]; ok && now.Before(until) {
			cooling = append(cooling, a)
		} else {
			healthy = append(healthy, a)
		}
	}
	return append(healthy, cooling...)
}

func (fw *forwarder) markFailed(addr string) {
	fw.mu.Lock()
	fw.cool[addr] = fw.now().Add(cooldown)
	fw.mu.Unlock()
}

func (fw *forwarder) markOK(addr string) {
	fw.mu.Lock()
	delete(fw.cool, addr)
	fw.mu.Unlock()
}

// requestRefresh re-reads the system's resolvers after a failure, at most
// once per refreshGap.
func (fw *forwarder) requestRefresh() {
	fw.mu.Lock()
	recent := fw.now().Sub(fw.refreshedAt) < refreshGap
	fw.mu.Unlock()
	if !recent {
		fw.refreshAsync()
	}
}

func (fw *forwarder) refreshAsync() {
	if !fw.refreshing.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer fw.refreshing.Store(false)
		fw.refreshNow(true)
	}()
}

// refreshNow reads the system's resolvers. Unless force is set it does nothing
// when another caller has just done it. A failed read keeps the previous list.
func (fw *forwarder) refreshNow(force bool) {
	fw.loadMu.Lock()
	defer fw.loadMu.Unlock()
	fw.mu.Lock()
	skip := !force && fw.loaded
	fw.mu.Unlock()
	if skip {
		return
	}
	list, err := fw.src()
	clean := fw.usable(list)
	fw.mu.Lock()
	fw.refreshedAt = fw.now()
	fw.loaded = true
	if err == nil {
		fw.system = clean
	} else {
		slog.Debug("cannot read the system DNS servers", "err", err)
	}
	fw.mu.Unlock()
}

// usable turns the system's list into upstream addresses. Names are skipped
// (resolving them would go through this filter) and so are loopback and
// unspecified addresses, which would send queries back to ourselves.
func (fw *forwarder) usable(list []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range list {
		addr, ok := fw.upstreamAddr(s)
		if ok && !seen[addr] {
			seen[addr] = true
			out = append(out, addr)
		}
	}
	return out
}

func (fw *forwarder) upstreamAddr(s string) (string, bool) {
	s = strings.TrimSpace(s)
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		host, port = strings.Trim(s, "[]"), "53"
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || ip.IsUnspecified() || ip.IsMulticast() || (ip.IsLoopback() && !fw.allowLoopback) {
		return "", false
	}
	return net.JoinHostPort(host, port), true
}
