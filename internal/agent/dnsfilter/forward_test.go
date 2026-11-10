package dnsfilter

import (
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func TestUpstreamFailover(t *testing.T) {
	dead := newUpstream(t, nil)
	dead.down.Store(true)
	live := newUpstream(t, nil)
	r := newRig(t, nil)
	r.setSource(func() ([]string, error) { return []string{dead.addr, live.addr}, nil })

	// the first upstream is silent: the retry goes to the next one
	start := time.Now()
	if ip := firstA(r.ask("one.test", dns.TypeA)); ip == nil || ip.String() != "203.0.113.10" {
		t.Fatalf("answer = %v", ip)
	}
	if d := time.Since(start); d < r.f.fw.timeout {
		t.Fatalf("answered in %v, before the first upstream timed out", d)
	}
	if dead.total() != 1 || live.count("one.test") != 1 {
		t.Fatalf("dead saw %d, live saw %d", dead.total(), live.count("one.test"))
	}

	// the silent one now waits at the back of the line
	start = time.Now()
	r.ask("two.test", dns.TypeA)
	if d := time.Since(start); d >= r.f.fw.timeout {
		t.Fatalf("second query took %v, it should skip the failed upstream", d)
	}
	if dead.total() != 1 {
		t.Fatalf("failed upstream asked again within its cooldown (%d)", dead.total())
	}

	// after the cooldown it is tried first again, and recovers
	dead.down.Store(false)
	r.clk.advance(cooldown + time.Second)
	r.ask("three.test", dns.TypeA)
	if dead.count("three.test") != 1 {
		t.Fatal("the upstream was not retried after its cooldown")
	}
}

func TestServfailFromOneUpstreamFallsThroughToTheNext(t *testing.T) {
	broken := newUpstream(t, func(u *upstream, w dns.ResponseWriter, r *dns.Msg) {
		m := new(dns.Msg)
		m.SetRcode(r, dns.RcodeServerFailure)
		w.WriteMsg(m)
	})
	live := newUpstream(t, nil)
	r := newRig(t, nil)
	r.setSource(func() ([]string, error) { return []string{broken.addr, live.addr}, nil })

	if ip := firstA(r.ask("x.test", dns.TypeA)); ip == nil {
		t.Fatal("no answer although the second upstream is fine")
	}
	// an upstream that answers (even with an error) is reachable: no cooldown
	r.ask("y.test", dns.TypeA)
	if broken.count("y.test") != 1 {
		t.Fatal("an upstream that answered SERVFAIL must stay first in line")
	}
}

func TestAllUpstreamsDownGivesServfailAndFallsBackToFallbacks(t *testing.T) {
	dead := newUpstream(t, nil)
	dead.down.Store(true)
	fallback := newUpstream(t, nil)
	r := newRig(t, nil)
	r.setSource(func() ([]string, error) { return []string{dead.addr}, nil })

	// the fallback is used because the system's resolver does not answer
	r.setFallback(fallback.addr)
	if ip := firstA(r.ask("a.test", dns.TypeA)); ip == nil {
		t.Fatal("the fallback resolver was not used")
	}

	// nothing works at all: SERVFAIL, never a hang
	fallback.down.Store(true)
	r.clk.advance(time.Hour)
	resp := r.ask("b.test", dns.TypeA)
	if resp.Rcode != dns.RcodeServerFailure {
		t.Fatalf("rcode = %s, want SERVFAIL", dns.RcodeToString[resp.Rcode])
	}
}

func TestFallbackIsOnlyUsedWhenTheSystemResolversFail(t *testing.T) {
	live := newUpstream(t, nil)
	fallback := newUpstream(t, nil)
	r := newRig(t, nil)
	r.setSource(func() ([]string, error) { return []string{live.addr}, nil })
	r.setFallback(fallback.addr)
	for _, n := range []string{"a.test", "b.test", "c.test"} {
		r.ask(n, dns.TypeA)
	}
	if fallback.total() != 0 || live.total() != 3 {
		t.Fatalf("fallback saw %d, system resolver %d", fallback.total(), live.total())
	}

	// no system resolvers at all: the fallbacks do the work
	r.setSource(func() ([]string, error) { return nil, nil })
	r.clk.advance(refreshEvery + time.Second)
	r.ask("d.test", dns.TypeA) // triggers the re-read
	waitFor(t, "re-read of the system resolvers", func() bool {
		r.f.fw.mu.Lock()
		defer r.f.fw.mu.Unlock()
		return len(r.f.fw.system) == 0
	})
	r.ask("e.test", dns.TypeA)
	if fallback.count("e.test") != 1 {
		t.Fatal("with no system resolver the fallback must be used")
	}
}

func TestSystemResolversAreReadAgainEvery30Seconds(t *testing.T) {
	first := newUpstream(t, nil)
	second := newUpstream(t, nil)
	r := newRig(t, nil)
	var reads atomic.Int32
	var mu sync.Mutex
	current := first.addr
	r.setSource(func() ([]string, error) {
		reads.Add(1)
		mu.Lock()
		defer mu.Unlock()
		return []string{current}, nil
	})
	r.ask("a.test", dns.TypeA)
	r.ask("b.test", dns.TypeA)
	if reads.Load() != 1 {
		t.Fatalf("reads = %d, want 1 (cached for 30 s)", reads.Load())
	}
	mu.Lock()
	current = second.addr
	mu.Unlock()
	r.clk.advance(refreshEvery + time.Second)
	r.ask("c.test", dns.TypeA) // uses the old list and starts the re-read
	waitFor(t, "second read", func() bool { return reads.Load() == 2 })
	waitFor(t, "new resolver in use", func() bool {
		r.f.fw.mu.Lock()
		defer r.f.fw.mu.Unlock()
		return len(r.f.fw.system) == 1 && r.f.fw.system[0] == second.addr
	})
	r.ask("d.test", dns.TypeA)
	if second.count("d.test") != 1 {
		t.Fatal("the new resolver is not used")
	}
}

func TestFailureTriggersAnImmediateReread(t *testing.T) {
	dead := newUpstream(t, nil)
	dead.down.Store(true)
	live := newUpstream(t, nil)
	r := newRig(t, nil)
	var mu sync.Mutex
	list := []string{dead.addr}
	r.setSource(func() ([]string, error) { mu.Lock(); defer mu.Unlock(); return list, nil })
	r.ask("a.test", dns.TypeA) // SERVFAIL: nothing answers
	mu.Lock()
	list = []string{live.addr}
	mu.Unlock()
	r.clk.advance(refreshGap + time.Second)
	r.ask("b.test", dns.TypeA) // fails again and re-reads, well before 30 s
	waitFor(t, "re-read after a failure", func() bool {
		r.f.fw.mu.Lock()
		defer r.f.fw.mu.Unlock()
		return len(r.f.fw.system) == 1 && r.f.fw.system[0] == live.addr
	})
	if ip := firstA(r.ask("c.test", dns.TypeA)); ip == nil {
		t.Fatal("the re-read resolver is not used")
	}
}

func TestUsableUpstreams(t *testing.T) {
	fw := newForwarder(nil, time.Now)
	got := fw.usable([]string{
		"8.8.8.8", "8.8.8.8:53", "1.0.0.1:5353", "[2001:4860:4860::8888]:53", "2001:4860:4860::8844",
		"fe80::1%en0",
		"127.0.0.1", "::1", "127.0.0.53:53", "0.0.0.0", "::", "224.0.0.1", "dns.example.com", "", "garbage",
	})
	want := []string{"8.8.8.8:53", "1.0.0.1:5353", "[2001:4860:4860::8888]:53", "[2001:4860:4860::8844]:53", "[fe80::1%en0]:53"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	fw.allowLoopback = true
	if got := fw.usable([]string{"127.0.0.1"}); len(got) != 1 {
		t.Fatalf("loopback with the developer switch: %v", got)
	}
}

func TestTruncatedUDPAnswerIsRepeatedOverTCP(t *testing.T) {
	var udpSeen, tcpSeen atomic.Int32
	up := newUpstream(t, func(u *upstream, w dns.ResponseWriter, r *dns.Msg) {
		m := u.answer(r)
		if w.LocalAddr().Network() == "udp" {
			udpSeen.Add(1)
			m.Answer = nil
			m.Truncated = true
		} else {
			tcpSeen.Add(1)
			m.Answer = append(m.Answer, &dns.A{Hdr: dns.RR_Header{Name: r.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 300}, A: net.IPv4(203, 0, 113, 11)})
		}
		w.WriteMsg(m)
	})
	r := newRig(t, nil)
	r.setSource(func() ([]string, error) { return []string{up.addr}, nil })

	resp := r.ask("big.test", dns.TypeA)
	if resp.Truncated || len(resp.Answer) != 2 {
		t.Fatalf("truncated %v, %d answers; want the full answer from TCP", resp.Truncated, len(resp.Answer))
	}
	if udpSeen.Load() != 1 || tcpSeen.Load() != 1 {
		t.Fatalf("upstream saw udp %d tcp %d", udpSeen.Load(), tcpSeen.Load())
	}
	// and the full answer is cached
	r.ask("big.test", dns.TypeA)
	if udpSeen.Load() != 1 {
		t.Fatal("the answer was not cached")
	}
}

func TestLargeAnswersAreTruncatedForUDPClientsOnly(t *testing.T) {
	big := newUpstream(t, func(u *upstream, w dns.ResponseWriter, r *dns.Msg) {
		m := u.answer(r)
		m.Answer = nil
		for i := range 100 {
			m.Answer = append(m.Answer, &dns.A{Hdr: dns.RR_Header{Name: r.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 300}, A: net.IPv4(198, 51, 100, byte(i))})
		}
		if w.LocalAddr().Network() == "udp" {
			m.Truncate(udpLimit(r))
		}
		w.WriteMsg(m)
	})
	r := newRig(t, nil)
	r.setSource(func() ([]string, error) { return []string{big.addr}, nil })

	udp := r.ask("many.test", dns.TypeA)
	if !udp.Truncated || len(udp.Answer) >= 100 {
		t.Fatalf("a client without EDNS0 must get a truncated answer (tc %v, %d records)", udp.Truncated, len(udp.Answer))
	}
	if n := rawUDPSize(t, r.addr, query("many.test", dns.TypeA)); n > 512 {
		t.Fatalf("the datagram is %d bytes, a client without EDNS0 can only take 512", n)
	}
	if tcp := r.askTCP("many.test", dns.TypeA); tcp.Truncated || len(tcp.Answer) != 100 {
		t.Fatalf("tcp: truncated %v, %d answers", tcp.Truncated, len(tcp.Answer))
	}
	q := query("many.test", dns.TypeA)
	q.SetEdns0(4096, false)
	if edns := exchange(t, "udp", r.addr, q); edns.Truncated || len(edns.Answer) != 100 {
		t.Fatalf("edns 4096: truncated %v, %d answers", edns.Truncated, len(edns.Answer))
	}
	// one UDP try that came back truncated and one TCP query, then cached
	if big.count("many.test") != 2 {
		t.Fatalf("upstream queries = %d, want 2: the full answer is cached whatever the client", big.count("many.test"))
	}
}

func TestAnswerForAnotherQuestionIsRejected(t *testing.T) {
	liar := newUpstream(t, func(u *upstream, w dns.ResponseWriter, r *dns.Msg) {
		other := new(dns.Msg)
		other.SetQuestion("evil.test.", dns.TypeA)
		m := u.answer(other)
		m.Id = r.Id
		w.WriteMsg(m)
	})
	r := newRig(t, nil)
	r.setSource(func() ([]string, error) { return []string{liar.addr}, nil })
	if resp := r.ask("good.test", dns.TypeA); resp.Rcode != dns.RcodeServerFailure || len(resp.Answer) != 0 {
		t.Fatalf("answer to another question was passed on: %v", resp)
	}
}
