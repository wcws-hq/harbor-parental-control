package dnsfilter

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"

	"harbor/internal/agent/state"
	"harbor/internal/policy"
	"harbor/internal/proto"
)

// ------------------------------------------------------------------ fake upstream

// upstream is an in-process DNS server on loopback (UDP and TCP, one port).
type upstream struct {
	t    *testing.T
	addr string
	srvs []*dns.Server

	// handle answers one query. The default answers A, AAAA and NXDOMAIN
	// (for "nx.test").
	handle func(u *upstream, w dns.ResponseWriter, r *dns.Msg)

	mu    sync.Mutex
	seen  []*dns.Msg
	names map[string]int
	ttl   map[string]uint32 // answer TTL per name; 300 when absent
	down  atomic.Bool       // drop every query
	drop  atomic.Int32      // drop this many more queries, then answer again
}

func newUpstream(t *testing.T, handle func(u *upstream, w dns.ResponseWriter, r *dns.Msg)) *upstream {
	t.Helper()
	u := &upstream{t: t, handle: handle, names: map[string]int{}, ttl: map[string]uint32{}}
	udp, tcp, err := bind("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	u.addr = udp.LocalAddr().String()
	started := make(chan struct{}, 2)
	notify := func() { started <- struct{}{} }
	u.srvs = []*dns.Server{
		{PacketConn: udp, Handler: u, NotifyStartedFunc: notify},
		{Listener: tcp, Handler: u, NotifyStartedFunc: notify},
	}
	for _, s := range u.srvs {
		go s.ActivateAndServe()
	}
	<-started
	<-started
	t.Cleanup(func() {
		for _, s := range u.srvs {
			s.Shutdown()
		}
	})
	return u
}

func (u *upstream) ServeDNS(w dns.ResponseWriter, r *dns.Msg) {
	u.mu.Lock()
	u.seen = append(u.seen, r.Copy())
	if len(r.Question) == 1 {
		u.names[strings.ToLower(r.Question[0].Name)]++
	}
	u.mu.Unlock()
	if u.down.Load() {
		return
	}
	for {
		n := u.drop.Load()
		if n <= 0 {
			break
		}
		if u.drop.CompareAndSwap(n, n-1) {
			return
		}
	}
	if u.handle != nil {
		u.handle(u, w, r)
		return
	}
	w.WriteMsg(u.answer(r))
}

// answer is the default reply.
func (u *upstream) answer(r *dns.Msg) *dns.Msg {
	m := new(dns.Msg)
	m.SetReply(r)
	m.RecursionAvailable = true
	if opt := r.IsEdns0(); opt != nil {
		m.SetEdns0(1232, opt.Do())
		m.AuthenticatedData = opt.Do()
	}
	q := r.Question[0]
	name := strings.ToLower(q.Name)
	u.mu.Lock()
	ttl, ok := u.ttl[name]
	u.mu.Unlock()
	if !ok {
		ttl = 300
	}
	hdr := dns.RR_Header{Name: q.Name, Class: dns.ClassINET, Ttl: ttl}
	if name == "nx.test." {
		m.Rcode = dns.RcodeNameError
		m.Ns = []dns.RR{&dns.SOA{Hdr: dns.RR_Header{Name: "test.", Rrtype: dns.TypeSOA, Class: dns.ClassINET, Ttl: 300}, Ns: "ns.test.", Mbox: "h.test.", Minttl: 300}}
		return m
	}
	switch q.Qtype {
	case dns.TypeA:
		hdr.Rrtype = dns.TypeA
		m.Answer = []dns.RR{&dns.A{Hdr: hdr, A: net.IPv4(203, 0, 113, 10)}}
	case dns.TypeAAAA:
		hdr.Rrtype = dns.TypeAAAA
		m.Answer = []dns.RR{&dns.AAAA{Hdr: hdr, AAAA: net.ParseIP("2001:db8::10")}}
	}
	return m
}

func (u *upstream) count(name string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.names[strings.ToLower(dns.Fqdn(name))]
}

func (u *upstream) total() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.seen)
}

func (u *upstream) last() *dns.Msg {
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.seen) == 0 {
		return nil
	}
	return u.seen[len(u.seen)-1]
}

func (u *upstream) setTTL(name string, ttl uint32) {
	u.mu.Lock()
	u.ttl[strings.ToLower(dns.Fqdn(name))] = ttl
	u.mu.Unlock()
}

// ------------------------------------------------------------------ events

type event struct {
	kind string
	user string
	data json.RawMessage
}

type events struct {
	mu   sync.Mutex
	list []event
}

func (e *events) Emit(kind, user string, data any) {
	raw, _ := json.Marshal(data)
	e.mu.Lock()
	e.list = append(e.list, event{kind, user, raw})
	e.mu.Unlock()
}

func (e *events) of(kind string) []event {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []event
	for _, ev := range e.list {
		if ev.kind == kind {
			out = append(out, ev)
		}
	}
	return out
}

func (e *events) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.list)
}

func blockData(t *testing.T, ev event) proto.BlockData {
	t.Helper()
	var d proto.BlockData
	if err := json.Unmarshal(ev.data, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func decodeTamper(t *testing.T, ev event) proto.TamperData {
	t.Helper()
	var d proto.TamperData
	if err := json.Unmarshal(ev.data, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

// ------------------------------------------------------------------ clock

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2026, 11, 9, 16, 0, 0, 0, time.UTC)} }

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// setSource replaces the function that names the system's resolvers.
func (r *rig) setSource(src func() ([]string, error)) {
	r.f.fw.loadMu.Lock()
	r.f.fw.src = src
	r.f.fw.loadMu.Unlock()
}

// setFallback replaces the fallback resolvers.
func (r *rig) setFallback(addrs ...string) {
	r.f.fw.mu.Lock()
	r.f.fw.fallback = addrs
	r.f.fw.mu.Unlock()
}

// rawUDPSize sends q over UDP and returns the size of the datagram that comes back.
func rawUDPSize(t *testing.T, addr string, q *dns.Msg) int {
	t.Helper()
	wire, err := q.Pack()
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("udp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Write(wire); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 65535)
	n, err := c.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// ------------------------------------------------------------------ rig

// rig is a filter listening on loopback in front of a fake upstream, with a
// monitored child "kid" at the console.
type rig struct {
	t     *testing.T
	f     *Filter
	up    *upstream
	ev    *events
	clk   *clock
	store *state.Store
	srv   *Server
	addr  string

	mu      sync.Mutex
	active  string
	granted map[string]bool
}

const testServerHost = "harbor.example.com"

func childProfile() *proto.Profile {
	return &proto.Profile{
		ID: "p1", Name: "Kid", Mode: "open",
		Blocked:    []string{"bad.test", "youtube.com"},
		Categories: []string{"adult"},
		Ask:        []string{"ask.test"},
	}
}

func newRig(t *testing.T, mutate func(*proto.Profile)) *rig {
	t.Helper()
	r := &rig{t: t, ev: &events{}, clk: newClock(), active: "kid", granted: map[string]bool{}}
	r.up = newUpstream(t, nil)
	r.store = state.NewStore(t.TempDir())
	r.setPolicy(1, mutate)

	r.f = New(Config{
		Store:  r.store,
		Active: func() string { r.mu.Lock(); defer r.mu.Unlock(); return r.active },
		Events: r.ev,
		Granted: func(host string, now time.Time) bool {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.granted[host]
		},
		ServerHost:            func() string { return testServerHost },
		Upstreams:             func() ([]string, error) { return []string{r.up.addr}, nil },
		AllowLoopbackUpstream: true,
		Now:                   r.clk.now,
	})
	r.f.fw.fallback = nil
	r.f.fw.timeout = 300 * time.Millisecond

	srv, err := Listen([]string{"127.0.0.1:0"}, r.f)
	if err != nil {
		t.Fatal(err)
	}
	r.srv, r.addr = srv, srv.Addr()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { srv.Serve(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return r
}

// setPolicy installs the child's policy at revision rev.
func (r *rig) setPolicy(rev int64, mutate func(*proto.Profile)) {
	r.t.Helper()
	p := childProfile()
	if mutate != nil {
		mutate(p)
	}
	pol := &proto.Policy{
		Rev: rev, TZ: "UTC",
		Accounts: map[string]string{"kid": "p1"},
		Profiles: map[string]*proto.Profile{"p1": p},
		Lists:    map[string]proto.ListInfo{"adult": {Hash: "h", Count: 1}},
	}
	lists := map[string]state.ListEntry{"adult": {Hash: "h", Set: policy.NewHashSet([]string{"adult.test"})}}
	if err := r.store.Set(pol, lists); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) setActive(user string) {
	r.mu.Lock()
	r.active = user
	r.mu.Unlock()
}

func (r *rig) setGranted(host string) {
	r.mu.Lock()
	r.granted[host] = true
	r.mu.Unlock()
}

func exchange(t *testing.T, network, addr string, q *dns.Msg) *dns.Msg {
	t.Helper()
	c := &dns.Client{Net: network, Timeout: 3 * time.Second}
	resp, _, err := c.Exchange(q, addr)
	if err != nil {
		t.Fatalf("%s query %q: %v", network, q.Question[0].Name, err)
	}
	return resp
}

func query(name string, qtype uint16) *dns.Msg {
	q := new(dns.Msg)
	q.SetQuestion(dns.Fqdn(name), qtype)
	return q
}

func (r *rig) ask(name string, qtype uint16) *dns.Msg {
	r.t.Helper()
	return exchange(r.t, "udp", r.addr, query(name, qtype))
}

func (r *rig) askTCP(name string, qtype uint16) *dns.Msg {
	r.t.Helper()
	return exchange(r.t, "tcp", r.addr, query(name, qtype))
}

// a returns the single A record of resp, or nil.
func firstA(resp *dns.Msg) net.IP {
	for _, rr := range resp.Answer {
		if a, ok := rr.(*dns.A); ok {
			return a.A
		}
	}
	return nil
}

func firstAAAA(resp *dns.Msg) net.IP {
	for _, rr := range resp.Answer {
		if a, ok := rr.(*dns.AAAA); ok {
			return a.AAAA
		}
	}
	return nil
}

func hostname(t *testing.T) string {
	t.Helper()
	h, err := os.Hostname()
	if err != nil {
		t.Skip("no host name")
	}
	return policy.Normalize(h)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
