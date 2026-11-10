package dnsfilter

import (
	"net"

	"github.com/miekg/dns"
)

const (
	// blockTTL keeps a blocked answer short, so an approval takes effect fast.
	blockTTL = 5
	// localTTL is the lifetime of the answers given for names owned here.
	localTTL = 60
	// ednsSize is the UDP size this server advertises and uses upstream. It
	// stays below the path MTU so answers are not fragmented.
	ednsSize = 1232
)

// newReply starts an answer to r: same id, question, opcode and RD bit, RA set,
// and an OPT record when the client sent one (with its DO bit echoed).
func newReply(r *dns.Msg) *dns.Msg {
	m := new(dns.Msg)
	m.SetReply(r)
	m.RecursionAvailable = true
	if opt := r.IsEdns0(); opt != nil {
		m.SetEdns0(ednsSize, opt.Do())
	}
	return m
}

// rcodeReply answers r with only a response code.
func rcodeReply(r *dns.Msg, rcode int) *dns.Msg {
	m := newReply(r)
	m.Rcode = rcode
	return m
}

// noData is the "name exists, no such record type" answer. The SOA in the
// authority section carries the negative caching time, so resolvers do not
// ask again for a few seconds.
func noData(r *dns.Msg, ttl uint32) *dns.Msg {
	m := newReply(r)
	q := r.Question[0]
	m.Ns = []dns.RR{&dns.SOA{
		Hdr:     dns.RR_Header{Name: q.Name, Rrtype: dns.TypeSOA, Class: dns.ClassINET, Ttl: ttl},
		Ns:      "ns." + helpName + ".",
		Mbox:    "hostmaster." + helpName + ".",
		Serial:  1,
		Refresh: 3600,
		Retry:   600,
		Expire:  86400,
		Minttl:  ttl,
	}}
	return m
}

// addressReply answers A with v4 and AAAA with v6; every other type gets
// NODATA. HTTPS and SVCB records are the ones that matter: they can carry
// address hints and encrypted-hello keys that would let a program reach a
// blocked service without the A answer, so they are never passed on.
func addressReply(r *dns.Msg, v4, v6 net.IP, ttl uint32) *dns.Msg {
	q := r.Question[0]
	hdr := func(t uint16) dns.RR_Header {
		return dns.RR_Header{Name: q.Name, Rrtype: t, Class: dns.ClassINET, Ttl: ttl}
	}
	switch {
	case q.Qtype == dns.TypeA && v4 != nil:
		m := newReply(r)
		m.Answer = []dns.RR{&dns.A{Hdr: hdr(dns.TypeA), A: v4}}
		return m
	case q.Qtype == dns.TypeAAAA && v6 != nil:
		m := newReply(r)
		m.Answer = []dns.RR{&dns.AAAA{Hdr: hdr(dns.TypeAAAA), AAAA: v6}}
		return m
	}
	return noData(r, ttl)
}

// blockedReply is the answer for a blocked name: an address that goes nowhere,
// never NXDOMAIN (clients retry NXDOMAIN against other resolvers and search
// domains).
func blockedReply(r *dns.Msg) *dns.Msg {
	return addressReply(r, net.IPv4(0, 0, 0, 0).To4(), net.IPv6zero, blockTTL)
}
