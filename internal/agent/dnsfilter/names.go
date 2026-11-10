package dnsfilter

import (
	"strings"
)

// helpName is the pseudo-host of the computer time page. Lookups for it are
// answered here with the loopback address and never leave the machine.
const helpName = "harbor.help"

// dohCanary is the name Firefox asks to learn whether the network wants
// browser-level encrypted DNS switched off. NXDOMAIN means "keep it off".
const dohCanary = "use-application-dns.net"

// dohDetail marks a block of a public encrypted-DNS resolver in the event.
const dohDetail = "doh"

// neverBlock lists names (and everything below them) that are answered
// whatever the rules say: reverse zones, the checks an operating system uses to
// decide whether it is online, and time synchronisation. Blocking any of these
// makes a computer look broken without protecting anyone.
var neverBlock = set(
	"arpa",
	// Windows connectivity checks
	"msftconnecttest.com", "msftncsi.com",
	// macOS and iOS captive portal probes
	"captive.apple.com", "www.appleiphonecell.com", "www.itools.info",
	"www.ibook.info", "www.airport.us", "www.thinkdifferent.us",
	// browser captive portal probes
	"detectportal.firefox.com", "connectivitycheck.gstatic.com",
	// time synchronisation
	"time.windows.com", "time.apple.com", "time-ios.apple.com", "time-macos.apple.com",
)

// publicResolvers lists well-known public DNS-over-HTTPS and DNS-over-TLS
// resolver names (and everything below them). A program that reaches one of
// these skips the DNS filter entirely, so for monitored users they do not
// resolve at all.
var publicResolvers = set(
	"dns.google",
	"cloudflare-dns.com",
	"one.one.one.one",
	"dns.cloudflare.com",
	"dns.quad9.net", "dns9.quad9.net", "dns10.quad9.net", "dns11.quad9.net", "dns12.quad9.net",
	"doh.opendns.com", "dns.opendns.com",
	"dns.adguard.com", "dns.adguard-dns.com", "dns-unfiltered.adguard.com",
	"doh.dns.sb", "dns.sb",
	"dns.nextdns.io",
	"doh.cleanbrowsing.org",
	"doh.libredns.gr",
	"dns.mullvad.net", "doh.mullvad.net",
	"dns.controld.com", "freedns.controld.com",
	"doh.pub", "dns.alidns.com",
	"doh.applied-privacy.net",
	"dns.digitale-gesellschaft.ch",
	"doh.li",
	"public.dns.iij.jp",
	"dns.twnic.tw",
)

func set(names ...string) map[string]struct{} {
	m := make(map[string]struct{}, len(names))
	for _, n := range names {
		m[n] = struct{}{}
	}
	return m
}

// inSet reports whether name, or any domain above it, is in s.
func inSet(s map[string]struct{}, name string) bool {
	for {
		if _, ok := s[name]; ok {
			return true
		}
		i := strings.IndexByte(name, '.')
		if i < 0 {
			return false
		}
		name = name[i+1:]
	}
}

// isLocalhost reports "localhost" and every name below it (RFC 6761).
func isLocalhost(name string) bool {
	return name == "localhost" || strings.HasSuffix(name, ".localhost")
}
