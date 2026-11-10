package dnsfilter

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"time"

	"github.com/miekg/dns"
)

// probeOption is the EDNS0 local-use option code a self-probe carries. Its
// data is the filter's probeKey, a random value made when the filter starts.
// A query with the right key skips the cache, so the probe proves that an
// upstream answers right now, and may use the capacity kept back for probes.
// Without the key the option means nothing: a program that copies the option
// code gains no capacity and cannot starve the probe. The probe names are on
// the never-block list, so even the key gives no way around a rule.
const probeOption = 65001

// probeKeyLen is the length of the probe key in bytes.
const probeKeyLen = 16

// newProbeKey returns a fresh random probe key.
func newProbeKey() []byte {
	k := make([]byte, probeKeyLen)
	if _, err := rand.Read(k); err != nil {
		panic(err) // the system random source failing is not recoverable
	}
	return k
}

// probeNames are real, well-known names that are never blocked. A probe asks
// the first; only if that fails does it try the next.
var probeNames = []string{"www.msftconnecttest.com.", "captive.apple.com."}

// probeTimeout covers the filter's own two upstream attempts.
const probeTimeout = 5 * time.Second

// isProbe reports whether r is the manager's self-probe: it carries the probe
// option with exactly the filter's key.
func isProbe(r *dns.Msg, key []byte) bool {
	opt := r.IsEdns0()
	if opt == nil {
		return false
	}
	for _, o := range opt.Option {
		if l, ok := o.(*dns.EDNS0_LOCAL); ok && l.Code == probeOption && subtle.ConstantTimeCompare(l.Data, key) == 1 {
			return true
		}
	}
	return false
}

// probe asks the filter listening on addr for a real name over UDP and over TCP
// and reports whether it got an answer that came from an upstream resolver.
// key is the filter's probe key. It returns early when ctx ends.
func probe(ctx context.Context, addr string, key []byte) error {
	var err error
	for _, name := range probeNames {
		if err = probeOnce(ctx, addr, "udp", name, key); err == nil {
			return probeOnce(ctx, addr, "tcp", name, key)
		}
		if ctx.Err() != nil {
			break
		}
	}
	return err
}

func probeOnce(ctx context.Context, addr, network, name string, key []byte) error {
	q := new(dns.Msg)
	q.SetQuestion(name, dns.TypeA)
	q.RecursionDesired = true
	q.SetEdns0(ednsSize, false)
	opt := q.IsEdns0()
	opt.Option = append(opt.Option, &dns.EDNS0_LOCAL{Code: probeOption, Data: key})
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	c := &dns.Client{Net: network, Timeout: probeTimeout}
	r, _, err := c.ExchangeContext(ctx, q, addr)
	if err != nil {
		return fmt.Errorf("%s probe: %w", network, err)
	}
	if r.Rcode != dns.RcodeSuccess || len(r.Answer) == 0 {
		return fmt.Errorf("%s probe: answer %s with %d records", network, dns.RcodeToString[r.Rcode], len(r.Answer))
	}
	return nil
}
