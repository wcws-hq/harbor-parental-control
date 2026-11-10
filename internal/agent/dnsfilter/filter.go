// Package dnsfilter is the second layer of Harbor's web filtering: a DNS server
// on the loopback address that the operating system is pointed at. Programs
// that ignore the browser proxy (games, launchers, chat apps) still have to
// look a name up before they can connect, so a blocked name is stopped here
// with the same rules and the same per-child decisions as in the proxy.
//
// Safety comes first. A broken DNS filter takes the child's whole internet
// down, so the filter only ever sits in the system's path while it has just
// proven that it works (Manager), and the system is put back the moment it
// stops answering.
package dnsfilter

import (
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/miekg/dns"

	"harbor/internal/agent/safego"
	"harbor/internal/agent/state"
	"harbor/internal/agent/throttle"
	"harbor/internal/policy"
	"harbor/internal/proto"
)

const (
	// blockEventTTL keeps one block event per (user, name, reason) per 30 s.
	blockEventTTL = 30 * time.Second
	// maxInflight is the number of ordinary queries handled at once; more are
	// dropped instead of piling up.
	maxInflight = 512
	// probeReserve is the capacity only the self-probe may use.
	probeReserve = 4
	// shedAlertTTL keeps the overload event to one per ten minutes while it lasts.
	shedAlertTTL = 10 * time.Minute
	// serverHostTTL is how long the configured server host is remembered.
	serverHostTTL = 30 * time.Second
	// maxUDPReply caps the UDP size a client may ask for.
	maxUDPReply = 4096
)

// Config wires the filter to the rest of the agent.
type Config struct {
	// Store holds the policy and category lists, shared with the proxy.
	Store *state.Store
	// Active returns the user at the console. Queries are attributed to that
	// user: the operating system resolver does not say who is asking.
	Active func() string
	// Events receives block events.
	Events state.Emitter
	// Granted reports a parent's answer that has not reached the policy yet
	// (the proxy's local overlay). Nil means none.
	Granted func(host string, now time.Time) bool
	// ServerHost returns the Harbor server address or host name. That one host
	// is never blocked, so the agent can always reach its server. Nil or empty
	// means none.
	ServerHost func() string
	// Upstreams returns the resolvers the system used before the filter, as
	// host or host:port. They are read again every 30 seconds and after a
	// failure.
	Upstreams func() ([]string, error)
	// AllowLoopbackUpstream lets resolvers on a loopback address be used. It
	// is for developer mode and tests: when the system is really pointed at
	// the filter, a loopback upstream could be the filter itself.
	AllowLoopbackUpstream bool
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

// Filter answers DNS queries. It is a dns.Handler.
type Filter struct {
	cfg Config
	now func() time.Time
	fw  *forwarder
	own map[string]struct{} // this machine's own host names

	gate     *throttle.Gate
	sem      chan struct{} // capacity for ordinary queries
	probeSem chan struct{} // capacity kept back for the manager's self-probe
	probeKey []byte        // secret the self-probe carries; see isProbe

	hostMu   sync.Mutex
	host     string
	hostRead time.Time

	allowed atomic.Int64 // queries forwarded or answered from cache
	blocked atomic.Int64 // queries answered with a blocked answer
	shed    atomic.Int64 // queries dropped because the filter was full
}

// New builds a filter.
func New(cfg Config) *Filter {
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	upstreams := cfg.Upstreams
	if upstreams == nil {
		upstreams = func() ([]string, error) { return nil, nil }
	}
	fw := newForwarder(upstreams, now)
	fw.allowLoopback = cfg.AllowLoopbackUpstream
	return &Filter{
		cfg:      cfg,
		now:      now,
		fw:       fw,
		own:      ownNames(),
		gate:     throttle.New(),
		sem:      make(chan struct{}, maxInflight),
		probeSem: make(chan struct{}, probeReserve),
		probeKey: newProbeKey(),
	}
}

// ownNames are the names this computer knows itself by.
func ownNames() map[string]struct{} {
	own := map[string]struct{}{}
	h, err := os.Hostname()
	if err != nil {
		return own
	}
	h = policy.Normalize(h)
	if h == "" {
		return own
	}
	own[h] = struct{}{}
	if i := strings.IndexByte(h, '.'); i > 0 {
		own[h[:i]] = struct{}{}
	}
	return own
}

// ServeDNS implements dns.Handler.
//
// When too many queries are in flight the extra ones are dropped without an
// answer. Answering them (SERVFAIL) costs work and invites instant retries, and
// a flood must never be able to make the filter look broken: the manager
// switches the system's DNS off when its own probe gets no answer, and the probe
// has capacity of its own, so a flood only hurts the queries that caused it.
func (f *Filter) ServeDNS(w dns.ResponseWriter, r *dns.Msg) {
	if r.Response || !fromLoopback(w.RemoteAddr()) {
		return
	}
	sem := f.sem
	if isProbe(r, f.probeKey) {
		sem = f.probeSem
	}
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	default:
		f.shedQuery()
		return
	}
	var resp *dns.Msg
	// a bug in one answer must not take the agent down
	safego.Run("dns-query", func() { resp = f.answer(r, isUDP(w.LocalAddr())) })
	if resp == nil {
		resp = rcodeReply(r, dns.RcodeServerFailure)
	}
	if err := w.WriteMsg(resp); err != nil {
		slog.Debug("cannot write a DNS answer", "err", err)
	}
}

// shedQuery counts a dropped query and tells the parent about the overload, at
// most once per shedAlertTTL.
func (f *Filter) shedQuery() {
	f.shed.Add(1)
	if f.cfg.Events != nil && f.gate.Allow("shed", shedAlertTTL, f.now()) {
		slog.Warn("DNS filter is overloaded, dropping queries")
		f.cfg.Events.Emit(proto.KindTamper, "", proto.TamperData{Detail: "The DNS filter is overloaded and is dropping lookups. Something on this computer is sending far more lookups than normal"})
	}
}

// fromLoopback reports whether a query came from this computer. The filter is
// only ever bound to loopback; this is the second lock on that door.
func fromLoopback(a net.Addr) bool {
	var ip net.IP
	switch a := a.(type) {
	case *net.UDPAddr:
		ip = a.IP
	case *net.TCPAddr:
		ip = a.IP
	default:
		return false
	}
	return ip.IsLoopback()
}

func isUDP(a net.Addr) bool {
	_, ok := a.(*net.UDPAddr)
	return ok
}

// answer decides what to say to one query.
func (f *Filter) answer(r *dns.Msg, udp bool) *dns.Msg {
	if len(r.Question) != 1 {
		return rcodeReply(r, dns.RcodeFormatError)
	}
	q := r.Question[0]
	switch {
	case r.Opcode != dns.OpcodeQuery:
		return rcodeReply(r, dns.RcodeNotImplemented)
	case q.Qclass != dns.ClassINET, q.Qtype == dns.TypeAXFR, q.Qtype == dns.TypeIXFR:
		return rcodeReply(r, dns.RcodeRefused)
	}
	name := policy.Normalize(q.Name)
	if resp := f.local(r, name); resp != nil {
		return resp
	}
	if !f.neverBlocked(name) {
		if resp := f.filtered(r, name); resp != nil {
			return resp
		}
	}
	return f.forward(r, udp)
}

// local answers the names that belong to this computer without asking anyone.
func (f *Filter) local(r *dns.Msg, name string) *dns.Msg {
	switch {
	case name == helpName:
		return addressReply(r, net.IPv4(127, 0, 0, 1).To4(), nil, localTTL)
	case isLocalhost(name):
		return addressReply(r, net.IPv4(127, 0, 0, 1).To4(), net.IPv6loopback, localTTL)
	}
	return nil
}

// neverBlocked reports the names no rule may touch. The server host is matched
// exactly: allowing its parent domain would allow far more than the agent needs.
func (f *Filter) neverBlocked(name string) bool {
	if name == "" || inSet(neverBlock, name) {
		return true
	}
	if _, ok := f.own[name]; ok {
		return true
	}
	return name == f.serverHost()
}

func (f *Filter) serverHost() string {
	if f.cfg.ServerHost == nil {
		return ""
	}
	now := f.now()
	f.hostMu.Lock()
	defer f.hostMu.Unlock()
	if f.hostRead.IsZero() || now.Sub(f.hostRead) >= serverHostTTL {
		f.host = policy.Normalize(f.cfg.ServerHost())
		f.hostRead = now
	}
	return f.host
}

// filtered applies the active user's rules. It returns the answer for a
// blocked name, or nil when the query should be forwarded.
func (f *Filter) filtered(r *dns.Msg, name string) *dns.Msg {
	user := f.cfg.Active()
	snap := f.cfg.Store.Snapshot()
	prof := snap.ProfileFor(user)
	if prof == nil {
		return nil // nobody is monitored: forward everything, log nothing
	}
	if name == dohCanary {
		return rcodeReply(r, dns.RcodeNameError)
	}
	now := f.now()
	var d policy.Decision
	if inSet(publicResolvers, name) {
		d = policy.Decision{Action: policy.Block, Reason: "blacklist", Category: dohDetail}
	} else {
		// Tunnel: approval mode only gates browser page loads, never lookups
		d = snap.Engine.Decide(prof, name, policy.Tunnel, now)
		if d.Action == policy.Ask && f.cfg.Granted != nil && f.cfg.Granted(name, now) {
			return nil
		}
	}
	if d.Action == policy.Allow {
		return nil
	}
	// A program cannot ask a parent, so "ask" is a plain block here; the
	// browser block page is where a child can ask.
	f.blocked.Add(1)
	f.emitBlock(user, name, d)
	return blockedReply(r)
}

func (f *Filter) emitBlock(user, name string, d policy.Decision) {
	if f.cfg.Events == nil || !f.gate.Allow("block|"+user+"|"+name+"|"+d.Reason, blockEventTTL, f.now()) {
		return
	}
	f.cfg.Events.Emit(proto.KindBlock, user, proto.BlockData{
		Host: name, Reason: d.Reason, Detail: d.Category, Source: "dns",
	})
}

// forward answers from the cache or the upstream resolvers.
func (f *Filter) forward(r *dns.Msg, udp bool) *dns.Msg {
	m := f.fw.resolve(r, isProbe(r, f.probeKey))
	if m == nil {
		return rcodeReply(r, dns.RcodeServerFailure)
	}
	f.allowed.Add(1)
	m.Id = r.Id
	m.Question = r.Question // keeps the client's letter case
	m.Response = true
	m.Authoritative = false
	m.RecursionDesired = r.RecursionDesired
	m.RecursionAvailable = true
	m.Compress = true
	if opt := r.IsEdns0(); opt != nil {
		m.SetEdns0(ednsSize, opt.Do())
	}
	if udp {
		m.Truncate(udpLimit(r))
	}
	return m
}

// udpLimit is the largest UDP answer the client said it accepts.
func udpLimit(r *dns.Msg) int {
	if opt := r.IsEdns0(); opt != nil {
		return min(int(opt.UDPSize()), maxUDPReply)
	}
	return dns.MinMsgSize
}
