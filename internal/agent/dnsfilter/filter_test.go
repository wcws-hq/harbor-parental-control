package dnsfilter

import (
	"net"
	"testing"
	"time"

	"github.com/miekg/dns"

	"harbor/internal/proto"
)

func assertBlockedA(t *testing.T, resp *dns.Msg) {
	t.Helper()
	if resp.Rcode != dns.RcodeSuccess {
		t.Fatalf("rcode = %s, want NOERROR (never NXDOMAIN)", dns.RcodeToString[resp.Rcode])
	}
	if ip := firstA(resp); ip == nil || !ip.Equal(net.IPv4zero) {
		t.Fatalf("answer = %v, want 0.0.0.0", resp.Answer)
	}
	if ttl := resp.Answer[0].Header().Ttl; ttl != 5 {
		t.Fatalf("ttl = %d, want 5", ttl)
	}
}

func assertNoData(t *testing.T, resp *dns.Msg) {
	t.Helper()
	if resp.Rcode != dns.RcodeSuccess || len(resp.Answer) != 0 {
		t.Fatalf("want NODATA, got rcode %s answers %v", dns.RcodeToString[resp.Rcode], resp.Answer)
	}
}

func TestBlockedNameAnswersNowhereAddresses(t *testing.T) {
	r := newRig(t, nil)

	assertBlockedA(t, r.ask("bad.test", dns.TypeA))
	aaaa := r.ask("bad.test", dns.TypeAAAA)
	if ip := firstAAAA(aaaa); ip == nil || !ip.Equal(net.IPv6zero) || aaaa.Answer[0].Header().Ttl != 5 {
		t.Fatalf("AAAA answer = %v, want :: with ttl 5", aaaa.Answer)
	}
	// HTTPS (65), SVCB (64) and everything else: NODATA, so no hint can leak
	for _, qt := range []uint16{dns.TypeHTTPS, dns.TypeSVCB, dns.TypeTXT, dns.TypeMX, dns.TypeCNAME, dns.TypeANY} {
		assertNoData(t, r.ask("bad.test", qt))
	}
	assertBlockedA(t, r.askTCP("bad.test", dns.TypeA))
	if n := r.up.total(); n != 0 {
		t.Fatalf("a blocked name reached the upstream %d times", n)
	}
	if r.f.blocked.Load() == 0 || r.f.allowed.Load() != 0 {
		t.Fatalf("counters: blocked %d allowed %d", r.f.blocked.Load(), r.f.allowed.Load())
	}
}

func TestBlockedAnswerKeepsEDNSAndCase(t *testing.T) {
	r := newRig(t, nil)
	q := query("BaD.TeSt", dns.TypeA)
	q.SetEdns0(4096, true)
	resp := exchange(t, "udp", r.addr, q)
	if resp.Question[0].Name != "BaD.TeSt." {
		t.Fatalf("question = %q, the client's letter case must be kept", resp.Question[0].Name)
	}
	opt := resp.IsEdns0()
	if opt == nil || !opt.Do() {
		t.Fatalf("EDNS0 with DO must be echoed, got %v", resp.Extra)
	}
	assertBlockedA(t, resp)
}

func TestFamilySiblingsAreBlockedWithTheMainDomain(t *testing.T) {
	r := newRig(t, nil)
	for _, name := range []string{"youtube.com", "www.youtube.com", "rr1---sn-x.googlevideo.com", "i.ytimg.com", "youtu.be"} {
		assertBlockedA(t, r.ask(name, dns.TypeA))
	}
	if ip := firstA(r.ask("example.test", dns.TypeA)); ip == nil || ip.String() != "203.0.113.10" {
		t.Fatalf("an unrelated name must resolve, got %v", ip)
	}
}

func TestCategoryBlockEventCarriesCategory(t *testing.T) {
	r := newRig(t, nil)
	assertBlockedA(t, r.ask("cdn.adult.test", dns.TypeA))
	evs := r.ev.of(proto.KindBlock)
	if len(evs) != 1 {
		t.Fatalf("events = %d", len(evs))
	}
	d := blockData(t, evs[0])
	if evs[0].user != "kid" || d.Host != "cdn.adult.test" || d.Reason != "category" || d.Detail != "adult" || d.Source != "dns" || d.Askable {
		t.Fatalf("event = %+v user %q", d, evs[0].user)
	}
}

func TestAllowedNameIsForwardedAndCached(t *testing.T) {
	r := newRig(t, nil)
	first := r.ask("ok.test", dns.TypeA)
	if ip := firstA(first); ip == nil || ip.String() != "203.0.113.10" {
		t.Fatalf("answer = %v", first.Answer)
	}
	if !first.RecursionAvailable || first.Authoritative {
		t.Fatalf("flags: ra %v aa %v", first.RecursionAvailable, first.Authoritative)
	}
	r.clk.advance(100 * time.Second)
	second := r.ask("ok.test", dns.TypeA)
	if r.up.count("ok.test") != 1 || r.f.fw.cacheHits.Load() != 1 {
		t.Fatalf("upstream queries %d cache hits %d, want 1 and 1", r.up.count("ok.test"), r.f.fw.cacheHits.Load())
	}
	if ttl := second.Answer[0].Header().Ttl; ttl != 200 {
		t.Fatalf("cached ttl = %d, want 300-100", ttl)
	}
	// after the TTL the upstream is asked again
	r.clk.advance(201 * time.Second)
	r.ask("ok.test", dns.TypeA)
	if r.up.count("ok.test") != 2 {
		t.Fatalf("upstream queries = %d after expiry, want 2", r.up.count("ok.test"))
	}
	if len(r.ev.of(proto.KindBlock)) != 0 {
		t.Fatal("an allowed name must not log a block")
	}
}

func TestCacheTTLRules(t *testing.T) {
	r := newRig(t, nil)

	// a 1 second TTL is kept for the 10 second minimum
	r.up.setTTL("short.test", 1)
	r.ask("short.test", dns.TypeA)
	r.clk.advance(9 * time.Second)
	r.ask("short.test", dns.TypeA)
	if r.up.count("short.test") != 1 {
		t.Fatalf("short ttl: upstream queries = %d, want 1 within 10 s", r.up.count("short.test"))
	}
	r.clk.advance(2 * time.Second)
	r.ask("short.test", dns.TypeA)
	if r.up.count("short.test") != 2 {
		t.Fatalf("short ttl: upstream queries = %d, want 2 after 10 s", r.up.count("short.test"))
	}

	// NXDOMAIN is kept for 30 seconds
	if resp := r.ask("nx.test", dns.TypeA); resp.Rcode != dns.RcodeNameError {
		t.Fatalf("rcode = %s", dns.RcodeToString[resp.Rcode])
	}
	r.clk.advance(29 * time.Second)
	r.ask("nx.test", dns.TypeA)
	if r.up.count("nx.test") != 1 {
		t.Fatalf("negative cache: upstream queries = %d, want 1", r.up.count("nx.test"))
	}
	r.clk.advance(2 * time.Second)
	r.ask("nx.test", dns.TypeA)
	if r.up.count("nx.test") != 2 {
		t.Fatalf("negative cache: upstream queries = %d, want 2", r.up.count("nx.test"))
	}
}

func TestCacheIsBoundedAndDropsNothingValid(t *testing.T) {
	c := newCache(100)
	now := time.Now()
	for i := range 1000 {
		m := new(dns.Msg)
		m.SetQuestion("x.test.", dns.TypeA)
		m.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: "x.test.", Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60}, A: net.IPv4(1, 1, 1, 1)}}
		c.put(string(rune('a'+i%26))+string(rune(i)), m, now)
		if c.len() > 100 {
			t.Fatalf("cache holds %d entries, limit 100", c.len())
		}
	}
	if cacheMax != 20000 {
		t.Fatalf("cacheMax = %d, want 20000", cacheMax)
	}
}

func TestCacheNeverStoresErrorsOrTruncatedAnswers(t *testing.T) {
	for name, m := range map[string]*dns.Msg{
		"servfail":  {MsgHdr: dns.MsgHdr{Rcode: dns.RcodeServerFailure}},
		"refused":   {MsgHdr: dns.MsgHdr{Rcode: dns.RcodeRefused}},
		"truncated": {MsgHdr: dns.MsgHdr{Truncated: true}},
	} {
		if _, ok := cacheTTL(m); ok {
			t.Errorf("%s answer must not be cached", name)
		}
	}
}

func TestAskListNameIsBlockedAtDNSAndGrantUnlocksIt(t *testing.T) {
	r := newRig(t, nil)
	assertBlockedA(t, r.ask("ask.test", dns.TypeA))
	d := blockData(t, r.ev.of(proto.KindBlock)[0])
	if d.Reason != "ask-list" || d.Askable {
		t.Fatalf("event = %+v, a program cannot ask so it must not be askable", d)
	}

	// the parent approves: the answer reaches the proxy's local overlay first
	r.setGranted("ask.test")
	if ip := firstA(r.ask("ask.test", dns.TypeA)); ip == nil || ip.String() != "203.0.113.10" {
		t.Fatalf("approved name did not resolve: %v", ip)
	}
}

func TestPolicyGrantUnlocksImmediately(t *testing.T) {
	r := newRig(t, nil)
	assertBlockedA(t, r.ask("bad.test", dns.TypeA))
	r.setPolicy(2, func(p *proto.Profile) { p.Grants = []proto.Grant{{Host: "bad.test"}} })
	if ip := firstA(r.ask("bad.test", dns.TypeA)); ip == nil || ip.String() != "203.0.113.10" {
		t.Fatalf("granted name did not resolve: %v", ip)
	}
	// and a revoked grant blocks again straight away, even though cached
	r.setPolicy(3, nil)
	assertBlockedA(t, r.ask("bad.test", dns.TypeA))
}

func TestApprovedModeDoesNotBlockLookups(t *testing.T) {
	r := newRig(t, func(p *proto.Profile) { p.Mode = "approved" })
	if ip := firstA(r.ask("anything.test", dns.TypeA)); ip == nil || ip.String() != "203.0.113.10" {
		t.Fatalf("approved mode must not block at DNS, got %v", ip)
	}
	assertBlockedA(t, r.ask("bad.test", dns.TypeA))
}

func TestUnmonitoredUsersAreForwardedAndNotLogged(t *testing.T) {
	r := newRig(t, nil)
	for _, user := range []string{"dad", ""} {
		r.setActive(user)
		resp := r.ask("bad.test", dns.TypeA)
		if ip := firstA(resp); ip == nil || ip.String() != "203.0.113.10" {
			t.Fatalf("user %q: answer = %v, want the real address", user, resp.Answer)
		}
		if resp := r.ask("use-application-dns.net", dns.TypeA); resp.Rcode == dns.RcodeNameError {
			t.Fatalf("user %q: the DoH canary is only answered for monitored users", user)
		}
		if ip := firstA(r.ask("dns.google", dns.TypeA)); ip == nil {
			t.Fatalf("user %q: public resolver names must resolve for unmonitored users", user)
		}
	}
	if r.ev.count() != 0 {
		t.Fatalf("unmonitored lookups logged %d events", r.ev.count())
	}
	if r.f.blocked.Load() != 0 {
		t.Fatal("nothing may be blocked for an unmonitored user")
	}
	// the child is monitored again when they are back at the console
	r.setActive("kid")
	assertBlockedA(t, r.ask("bad.test", dns.TypeA))
}

func TestNeverBlockedNames(t *testing.T) {
	own := hostname(t)
	r := newRig(t, func(p *proto.Profile) {
		p.Blocked = []string{
			"example.com", "harbor.help", "msftconnecttest.com", "msftncsi.com", "apple.com",
			"windows.com", "localhost", "arpa", own,
		}
	})

	// the Harbor server host: exact match only; its parent chain is filtered
	if ip := firstA(r.ask(testServerHost, dns.TypeA)); ip == nil || ip.String() != "203.0.113.10" {
		t.Fatalf("server host: %v", ip)
	}
	assertBlockedA(t, r.ask("example.com", dns.TypeA))
	assertBlockedA(t, r.ask("www.example.com", dns.TypeA))
	assertBlockedA(t, r.ask("api."+testServerHost, dns.TypeA))

	for _, name := range []string{
		"www.msftconnecttest.com", "dns.msftncsi.com", "www.msftncsi.com",
		"captive.apple.com", "time.apple.com", "time.windows.com", own,
	} {
		if ip := firstA(r.ask(name, dns.TypeA)); ip == nil || ip.String() != "203.0.113.10" {
			t.Errorf("%s must never be blocked, got %v", name, ip)
		}
	}
	ptr := r.ask("10.0.0.127.in-addr.arpa", dns.TypePTR)
	if ptr.Rcode != dns.RcodeSuccess {
		t.Fatalf("reverse lookup rcode = %s", dns.RcodeToString[ptr.Rcode])
	}
	if r.f.blocked.Load() != 3 {
		t.Fatalf("blocked = %d, want exactly the three filtered names", r.f.blocked.Load())
	}
}

func TestHarborHelpAndLocalhostAreAnsweredLocally(t *testing.T) {
	r := newRig(t, func(p *proto.Profile) { p.Blocked = append(p.Blocked, "harbor.help") })
	before := r.up.total()

	if ip := firstA(r.ask("harbor.help", dns.TypeA)); ip == nil || !ip.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Fatalf("harbor.help A = %v", ip)
	}
	assertNoData(t, r.ask("harbor.help", dns.TypeAAAA))
	assertNoData(t, r.ask("harbor.help", dns.TypeHTTPS))

	if ip := firstA(r.ask("localhost", dns.TypeA)); ip == nil || !ip.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Fatalf("localhost A = %v", ip)
	}
	if ip := firstAAAA(r.ask("app.localhost", dns.TypeAAAA)); ip == nil || !ip.Equal(net.IPv6loopback) {
		t.Fatalf("app.localhost AAAA = %v", ip)
	}
	if r.up.total() != before {
		t.Fatal("local names must not be sent upstream")
	}
	// harbor.help for an unmonitored user is answered the same way
	r.setActive("dad")
	if ip := firstA(r.ask("harbor.help", dns.TypeA)); ip == nil || !ip.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Fatalf("harbor.help A for dad = %v", ip)
	}
	if r.ev.count() != 0 {
		t.Fatalf("%d events, local names are never logged", r.ev.count())
	}
}

func TestDoHCanaryAndPublicResolvers(t *testing.T) {
	r := newRig(t, nil)

	canary := r.ask("use-application-dns.net", dns.TypeA)
	if canary.Rcode != dns.RcodeNameError {
		t.Fatalf("canary rcode = %s, want NXDOMAIN", dns.RcodeToString[canary.Rcode])
	}
	for _, name := range []string{
		"dns.google", "dns64.dns.google", "cloudflare-dns.com", "mozilla.cloudflare-dns.com",
		"dns.quad9.net", "doh.opendns.com", "dns.adguard.com", "doh.dns.sb", "dns.nextdns.io",
		"abc123.dns.nextdns.io", "doh.cleanbrowsing.org", "one.one.one.one",
	} {
		assertBlockedA(t, r.ask(name, dns.TypeA))
	}
	d := blockData(t, r.ev.of(proto.KindBlock)[0])
	if d.Reason != "blacklist" || d.Detail != "doh" || d.Source != "dns" {
		t.Fatalf("event = %+v", d)
	}
	// near misses are ordinary names
	for _, name := range []string{"google.com", "notdns.google.com", "quad9.net"} {
		if ip := firstA(r.ask(name, dns.TypeA)); ip == nil || ip.String() != "203.0.113.10" {
			t.Errorf("%s must resolve, got %v", name, ip)
		}
	}
}

func TestBlockEventsAreThrottledPerUserNameAndReason(t *testing.T) {
	r := newRig(t, nil)
	for _, qt := range []uint16{dns.TypeA, dns.TypeAAAA, dns.TypeHTTPS, dns.TypeA, dns.TypeAAAA} {
		r.ask("bad.test", qt)
	}
	if n := len(r.ev.of(proto.KindBlock)); n != 1 {
		t.Fatalf("events = %d, want one per 30 s", n)
	}
	r.ask("worse.test", dns.TypeA) // not blocked, no event
	r.ask("bad.test", dns.TypeA)
	r.clk.advance(29 * time.Second)
	r.ask("bad.test", dns.TypeA)
	if n := len(r.ev.of(proto.KindBlock)); n != 1 {
		t.Fatalf("events = %d after 29 s, want 1", n)
	}
	r.clk.advance(2 * time.Second)
	r.ask("bad.test", dns.TypeA)
	if n := len(r.ev.of(proto.KindBlock)); n != 2 {
		t.Fatalf("events = %d after 31 s, want 2", n)
	}
	// another name, and the same name for another reason, are separate keys
	r.ask("youtube.com", dns.TypeA)
	if n := len(r.ev.of(proto.KindBlock)); n != 3 {
		t.Fatalf("events = %d, want 3 after a second name", n)
	}
}

func TestDNSSECBitsAndEDNSReachTheUpstream(t *testing.T) {
	r := newRig(t, nil)
	q := query("signed.test", dns.TypeA)
	q.SetEdns0(4096, true)
	q.CheckingDisabled = true
	resp := exchange(t, "udp", r.addr, q)

	seen := r.up.last()
	opt := seen.IsEdns0()
	if opt == nil || !opt.Do() || !seen.CheckingDisabled {
		t.Fatalf("upstream saw opt %v cd %v, want DO and CD passed on", opt, seen.CheckingDisabled)
	}
	if opt.UDPSize() != ednsSize {
		t.Fatalf("upstream udp size = %d, want %d", opt.UDPSize(), ednsSize)
	}
	if !resp.AuthenticatedData {
		t.Fatal("the AD bit from the upstream must reach the client")
	}
	if o := resp.IsEdns0(); o == nil || !o.Do() {
		t.Fatal("the client sent EDNS0 and must get it back")
	}

	// a client without EDNS0 gets none, and none goes upstream
	plain := r.ask("plain.test", dns.TypeA)
	if plain.IsEdns0() != nil || r.up.last().IsEdns0() != nil {
		t.Fatal("EDNS0 must not be added for a client that did not use it")
	}

	// DO and CD are part of the cache key
	q2 := query("signed.test", dns.TypeA)
	exchange(t, "udp", r.addr, q2)
	if r.up.count("signed.test") != 2 {
		t.Fatalf("upstream queries = %d, a plain query must not be answered from the signed one", r.up.count("signed.test"))
	}
}

func TestUnsupportedQueriesAreRefused(t *testing.T) {
	r := newRig(t, nil)
	for _, qt := range []uint16{dns.TypeAXFR, dns.TypeIXFR} {
		if resp := r.ask("ok.test", qt); resp.Rcode != dns.RcodeRefused {
			t.Errorf("type %d: rcode = %s, want REFUSED", qt, dns.RcodeToString[resp.Rcode])
		}
	}
	chaos := query("version.bind", dns.TypeTXT)
	chaos.Question[0].Qclass = dns.ClassCHAOS
	if resp := exchange(t, "udp", r.addr, chaos); resp.Rcode != dns.RcodeRefused {
		t.Errorf("CHAOS: rcode = %s, want REFUSED", dns.RcodeToString[resp.Rcode])
	}
	notify := query("ok.test", dns.TypeSOA)
	notify.Opcode = dns.OpcodeUpdate
	if resp := exchange(t, "udp", r.addr, notify); resp.Rcode != dns.RcodeNotImplemented {
		t.Errorf("UPDATE: rcode = %s, want NOTIMP", dns.RcodeToString[resp.Rcode])
	}
	if r.up.total() != 0 {
		t.Fatal("refused queries must not reach the upstream")
	}
}

func TestProbeSkipsTheCache(t *testing.T) {
	r := newRig(t, nil)
	if err := probe(t.Context(), r.addr, r.f.probeKey); err != nil {
		t.Fatal(err)
	}
	if err := probe(t.Context(), r.addr, r.f.probeKey); err != nil {
		t.Fatal(err)
	}
	// each probe is a UDP and a TCP query, and none comes from the cache
	if n := r.up.count(probeNames[0]); n != 4 {
		t.Fatalf("upstream saw %d probe queries, want 4", n)
	}
	if r.ev.count() != 0 {
		t.Fatalf("probes logged %d events", r.ev.count())
	}
}
