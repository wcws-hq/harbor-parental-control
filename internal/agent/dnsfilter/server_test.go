package dnsfilter

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"

	"harbor/internal/proto"
)

// fakeWriter is a dns.ResponseWriter that records what is written.
type fakeWriter struct {
	remote net.Addr
	mu     sync.Mutex
	msgs   []*dns.Msg
}

func (w *fakeWriter) LocalAddr() net.Addr  { return &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 53} }
func (w *fakeWriter) RemoteAddr() net.Addr { return w.remote }
func (w *fakeWriter) WriteMsg(m *dns.Msg) error {
	w.mu.Lock()
	w.msgs = append(w.msgs, m)
	w.mu.Unlock()
	return nil
}
func (w *fakeWriter) Write([]byte) (int, error) { return 0, nil }
func (w *fakeWriter) Close() error              { return nil }
func (w *fakeWriter) TsigStatus() error         { return nil }
func (w *fakeWriter) TsigTimersOnly(bool)       {}
func (w *fakeWriter) Hijack()                   {}

func (w *fakeWriter) written() []*dns.Msg {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]*dns.Msg(nil), w.msgs...)
}

func TestOnlyLoopbackSourcesAreAnswered(t *testing.T) {
	r := newRig(t, nil)
	for _, remote := range []net.Addr{
		&net.UDPAddr{IP: net.IPv4(192, 0, 2, 7), Port: 4000},
		&net.UDPAddr{IP: net.ParseIP("2001:db8::7"), Port: 4000},
		&net.TCPAddr{IP: net.IPv4(10, 0, 0, 5), Port: 4000},
		&net.UnixAddr{Name: "x", Net: "unix"},
	} {
		w := &fakeWriter{remote: remote}
		r.f.ServeDNS(w, query("ok.test", dns.TypeA))
		if n := len(w.written()); n != 0 {
			t.Errorf("%v: %d answers, a source that is not loopback must be dropped", remote, n)
		}
	}
	if r.up.total() != 0 {
		t.Fatal("a dropped query reached the upstream")
	}
	for _, remote := range []net.Addr{
		&net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 4000},
		&net.UDPAddr{IP: net.IPv6loopback, Port: 4000},
		&net.TCPAddr{IP: net.IPv4(127, 5, 5, 5), Port: 4000},
	} {
		w := &fakeWriter{remote: remote}
		r.f.ServeDNS(w, query("ok.test", dns.TypeA))
		if got := w.written(); len(got) != 1 || firstA(got[0]) == nil {
			t.Errorf("%v: answers %v, want one", remote, got)
		}
	}
}

func TestResponsesAreNotAnswered(t *testing.T) {
	r := newRig(t, nil)
	w := &fakeWriter{remote: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 4000}}
	q := query("ok.test", dns.TypeA)
	q.Response = true
	r.f.ServeDNS(w, q)
	if len(w.written()) != 0 {
		t.Fatal("a message that is itself a response must be dropped (reflection)")
	}
}

func fillSem(sem chan struct{}) {
	for range cap(sem) {
		sem <- struct{}{}
	}
}

func drainSem(sem chan struct{}) {
	for range cap(sem) {
		<-sem
	}
}

func TestOverloadDropsQueriesInsteadOfAnswering(t *testing.T) {
	r := newRig(t, nil)
	fillSem(r.f.sem)
	w := &fakeWriter{remote: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 4000}}
	start := time.Now()
	r.f.ServeDNS(w, query("ok.test", dns.TypeA))
	if got := w.written(); len(got) != 0 {
		t.Fatalf("answers = %v, want the query dropped", got)
	}
	if time.Since(start) > time.Second {
		t.Fatal("overload must not wait")
	}
	if r.f.shed.Load() != 1 {
		t.Fatalf("shed = %d", r.f.shed.Load())
	}
	drainSem(r.f.sem)
	if got := r.ask("ok.test", dns.TypeA); firstA(got) == nil {
		t.Fatal("the filter did not recover after the overload")
	}
}

func TestOverloadIsReportedOncePerWindow(t *testing.T) {
	r := newRig(t, nil)
	fillSem(r.f.sem)
	defer drainSem(r.f.sem)
	w := &fakeWriter{remote: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 4000}}
	for range 50 {
		r.f.ServeDNS(w, query("ok.test", dns.TypeA))
	}
	if n := len(r.ev.of(proto.KindTamper)); n != 1 {
		t.Fatalf("%d tamper events for one overload, want 1", n)
	}
	if r.f.shed.Load() != 50 {
		t.Fatalf("shed = %d, want 50", r.f.shed.Load())
	}
}

func TestProbeHasCapacityWhenTheFilterIsFull(t *testing.T) {
	r := newRig(t, nil)
	fillSem(r.f.sem)
	defer drainSem(r.f.sem)
	if err := probe(t.Context(), r.addr, r.f.probeKey); err != nil {
		t.Fatalf("the self-probe must not be shed by a flood of other queries: %v", err)
	}
	c := &dns.Client{Timeout: 300 * time.Millisecond}
	if _, _, err := c.Exchange(query("ok.test", dns.TypeA), r.addr); err == nil {
		t.Fatal("an ordinary query was answered while the filter was full")
	}
}

func TestProbeOptionWithoutTheKeyGainsNothing(t *testing.T) {
	r := newRig(t, nil)
	withKey := func(name string, key []byte) *dns.Msg {
		q := query(name, dns.TypeA)
		q.SetEdns0(ednsSize, false)
		opt := q.IsEdns0()
		opt.Option = append(opt.Option, &dns.EDNS0_LOCAL{Code: probeOption, Data: key})
		return q
	}
	// no reserved capacity
	fillSem(r.f.sem)
	w := &fakeWriter{remote: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 4000}}
	for _, key := range [][]byte{{1}, nil, make([]byte, probeKeyLen)} {
		r.f.ServeDNS(w, withKey(probeNames[0], key))
	}
	if got := w.written(); len(got) != 0 {
		t.Fatalf("a query with a wrong probe key used the reserve: %v", got)
	}
	drainSem(r.f.sem)
	// and no cache bypass: the second identical query is answered from the cache
	for range 2 {
		if resp := exchange(t, "udp", r.addr, withKey("ok.test", []byte{9})); firstA(resp) == nil {
			t.Fatal("no answer")
		}
	}
	if n := r.up.count("ok.test."); n != 1 {
		t.Fatalf("upstream saw %d queries, want 1: the option must not skip the cache", n)
	}
}

func TestListenBindsUDPAndTCPOnTheSamePort(t *testing.T) {
	s, err := Listen([]string{"127.0.0.1:0"}, dns.HandlerFunc(func(w dns.ResponseWriter, r *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(r)
		w.WriteMsg(m)
	}))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	for _, network := range []string{"udp", "tcp"} {
		if resp := exchange(t, network, s.Addr(), query("a.test", dns.TypeA)); resp.Rcode != dns.RcodeSuccess {
			t.Fatalf("%s: rcode %s", network, dns.RcodeToString[resp.Rcode])
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve after cancel: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not stop")
	}
	// every socket is closed again
	if l, err := net.Listen("tcp", s.Addr()); err != nil {
		t.Fatalf("tcp port still held: %v", err)
	} else {
		l.Close()
	}
	if c, err := net.ListenPacket("udp", s.Addr()); err != nil {
		t.Fatalf("udp port still held: %v", err)
	} else {
		c.Close()
	}
}

func TestListenFirstAddressIsRequiredOthersAreOptional(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()

	if _, err := Listen([]string{taken.Addr().String()}, nil); err == nil {
		t.Fatal("binding an address in use must fail")
	}
	// the failed first bind must leave nothing open
	if _, err := Listen([]string{taken.Addr().String(), "127.0.0.1:0"}, nil); err == nil {
		t.Fatal("the first address is required")
	}

	s, err := Listen([]string{"127.0.0.1:0", taken.Addr().String()}, dns.HandlerFunc(func(dns.ResponseWriter, *dns.Msg) {}))
	if err != nil {
		t.Fatalf("an optional address in use must be skipped: %v", err)
	}
	if len(s.udp) != 1 {
		t.Fatalf("bound %d addresses, want 1", len(s.udp))
	}
	s.close()
}

func TestServeReturnsTheFailureOfADeadSocket(t *testing.T) {
	s, err := Listen([]string{"127.0.0.1:0"}, dns.HandlerFunc(func(dns.ResponseWriter, *dns.Msg) {}))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(context.Background()) }()
	time.Sleep(50 * time.Millisecond)
	s.udp[0].Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a socket that died must be reported")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve kept running with a dead socket")
	}
}
