package policy

import (
	"net/url"
	"testing"
	"time"

	"harbor/internal/proto"
)

var blockNow = time.Date(2026, 11, 9, 16, 0, 0, 0, time.UTC)

// blockedWholeSite are spellings that must all reach the same rule as xyz.com.
var blockedWholeSite = []string{
	"xyz.com", "www.xyz.com", "a.b.c.xyz.com", "XYZ.COM", "Www.Xyz.Com", "xyz.com.", "xyz.com..",
	"xyz.com:8443", "xyz.com:80", "WWW.XYZ.COM.:443", "sub.xyz.com:8080", "10.xyz.com", "192.168.1.xyz.com",
	"\t xyz.com ", "xyz\u3002com", "xyz\uff0ecom", "xyz\uff61com",
}

var notBlockedByXYZ = []string{
	"notxyz.com", "xyz.com.evil.org", "xyz.com.evil.org:443", "xyzcom.com", "xyz.co", "xyz.org", "myxyz.com", "com", "evil-xyz.com",
}

func TestBlockingADomainBlocksTheWholeSite(t *testing.T) {
	e := &Engine{Lists: map[string]*HashSet{"cat": NewHashSet([]string{"xyz.com"})}}
	profiles := map[string]*proto.Profile{
		"blacklist":          {Mode: "open", Blocked: []string{"xyz.com"}},
		"category":           {Mode: "open", Categories: []string{"cat"}},
		"approved":           {Mode: "approved", Blocked: []string{"xyz.com"}},
		"entry-typed-loudly": {Mode: "open", Blocked: []string{" WWW-less.example", "XYZ.COM.", "*.other.test"}},
	}
	for name, p := range profiles {
		for _, kind := range []Kind{Navigation, Resource, Tunnel} {
			for _, host := range blockedWholeSite {
				d := e.Decide(p, host, kind, blockNow)
				if d.Action != Block {
					t.Errorf("%s/%d: %q got %+v, want block", name, kind, host, d)
				}
			}
			for _, host := range notBlockedByXYZ {
				if d := e.Decide(p, host, kind, blockNow); d.Action == Block && name != "approved" {
					t.Errorf("%s/%d: %q wrongly blocked: %+v", name, kind, host, d)
				}
			}
		}
	}
	// the typed-in "*.other.test" entry works like other.test
	if d := e.Decide(profiles["entry-typed-loudly"], "a.other.test", Navigation, blockNow); d.Action != Block {
		t.Errorf("wildcard entry: %+v", d)
	}
}

func TestBlockedHostFromAURL(t *testing.T) {
	e := &Engine{}
	p := &proto.Profile{Mode: "open", Blocked: []string{"xyz.com"}}
	for _, raw := range []string{
		"http://xyz.com/", "https://www.xyz.com/a?b=c", "http://user:pw@xyz.com/", "http://user:pw@xyz.com:8080/x",
		"https://XYZ.COM./", "http://a.b.c.xyz.com:81/", "https://xyz.com:8443/",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if d := e.Decide(p, u.Host, Navigation, blockNow); d.Action != Block {
			t.Errorf("%s (host %q): %+v", raw, u.Host, d)
		}
		if d := e.Decide(p, u.Hostname(), Navigation, blockNow); d.Action != Block {
			t.Errorf("%s (hostname %q): %+v", raw, u.Hostname(), d)
		}
	}
}

func TestInternationalDomainsMatchInEitherSpelling(t *testing.T) {
	e := &Engine{Lists: map[string]*HashSet{"cat": NewHashSet([]string{"bücher.example"})}}
	for _, entry := range []string{"bücher.example", "BÜCHER.example", "xn--bcher-kva.example"} {
		for name, p := range map[string]*proto.Profile{
			"blacklist": {Blocked: []string{entry}},
			"ask":       {Ask: []string{entry}},
		} {
			want := Block
			if name == "ask" {
				want = Ask
			}
			for _, host := range []string{"bücher.example", "BÜCHER.EXAMPLE", "xn--bcher-kva.example", "www.xn--bcher-kva.example:443", "shop.bücher.example."} {
				if d := e.Decide(p, host, Navigation, blockNow); d.Action != want {
					t.Errorf("%s entry %q host %q: %+v", name, entry, host, d)
				}
			}
			if d := e.Decide(p, "xn--bcher-kvb.example", Navigation, blockNow); d.Action != Allow {
				t.Errorf("%s entry %q: a different punycode name was caught: %+v", name, entry, d)
			}
		}
	}
	cat := &proto.Profile{Categories: []string{"cat"}}
	for _, host := range []string{"bücher.example", "xn--bcher-kva.example", "a.b.xn--bcher-kva.example"} {
		if d := e.Decide(cat, host, Navigation, blockNow); d.Action != Block || d.Reason != "category" {
			t.Errorf("category host %q: %+v", host, d)
		}
	}
}

func TestPunycode(t *testing.T) {
	for in, want := range map[string]string{
		"bücher.example":     "xn--bcher-kva.example",
		"münchen.de":         "xn--mnchen-3ya.de",
		"mañana.es":          "xn--maana-pta.es",
		"例え.jp":              "xn--r8jz45g.jp",
		"日本語.jp":             "xn--wgv71a119e.jp",
		"WWW.BÜCHER.EXAMPLE": "www.xn--bcher-kva.example",
		"xn--bcher-kva.de":   "xn--bcher-kva.de",
		"plain.example.com":  "plain.example.com",
		"a.ü.b":              "a.xn--tda.b",
		"xyz。com":            "xyz.com",
	} {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPublicIPLiteralsAreBlocked(t *testing.T) {
	e := &Engine{}
	profiles := map[string]*proto.Profile{
		"open":     {Mode: "open"},
		"approved": {Mode: "approved"},
		"nothing":  {},
	}
	blocked := []string{
		"8.8.8.8", "8.8.8.8:443", "1.1.1.1:8080", "203.0.113.7", "93.184.216.34.", "172.32.0.1", "11.0.0.1",
		"2606:4700::1111", "[2606:4700::1111]:443", "2001:db8::1", "::ffff:8.8.8.8",
		// numeric spellings resolvers accept for the same address
		"134744072", "0x08080808", "0x8.0x8.0x8.0x8", "8.8.2056", "010.8.8.8", "8.8.8.0x8",
	}
	for name, p := range profiles {
		for _, kind := range []Kind{Navigation, Resource, Tunnel} {
			for _, host := range blocked {
				d := e.Decide(p, host, kind, blockNow)
				if d.Action != Block || d.Reason != "ip-address" {
					t.Errorf("%s/%d: %q got %+v, want hard block ip-address", name, kind, host, d)
				}
			}
		}
	}
}

func TestLocalAndPrivateAddressesStayAllowed(t *testing.T) {
	e := &Engine{}
	p := &proto.Profile{Mode: "open"}
	for _, host := range []string{
		"localhost", "127.0.0.1", "127.1.2.3", "::1", "[::1]:3000", "10.0.0.1", "10.255.255.255:8080", "172.16.0.1", "172.31.255.255",
		"192.168.1.1", "192.168.0.10:8000", "169.254.169.254", "fe80::1", "fe80::1%eth0", "fd12:3456::1", "100.64.0.1", "100.127.255.255",
		"0.0.0.0", "224.0.0.1", "printer.local", "app.localhost",
	} {
		for _, kind := range []Kind{Navigation, Resource, Tunnel} {
			if d := e.Decide(p, host, kind, blockNow); d.Action != Allow {
				t.Errorf("%d: %q got %+v, want allow", kind, host, d)
			}
		}
	}
	// names that only look like addresses are ordinary sites
	for _, host := range []string{"10.example.com", "192.168.1.example.com", "1.2.3.4.example.com", "127.0.0.1.nip.example", "8.8.8.8.example.org:443"} {
		if d := e.Decide(p, host, Navigation, blockNow); d.Action != Allow || d.Reason != "default" {
			t.Errorf("%q got %+v, want an ordinary allow", host, d)
		}
	}
}

func TestIPLiteralRulesAndTheParentsLists(t *testing.T) {
	e := &Engine{}
	// the parent can still allow an address on purpose
	p := &proto.Profile{Mode: "approved", Allowed: []string{"8.8.8.8"}}
	if d := e.Decide(p, "8.8.8.8", Navigation, blockNow); d.Action != Allow || d.Reason != "allowed" {
		t.Errorf("allowed address: %+v", d)
	}
	// a grant does too
	p = &proto.Profile{Grants: []proto.Grant{{Host: "8.8.4.4"}}}
	if d := e.Decide(p, "8.8.4.4", Navigation, blockNow); d.Action != Allow || d.Reason != "granted" {
		t.Errorf("granted address: %+v", d)
	}
	// never askable, even when listed as askable
	p = &proto.Profile{Mode: "approved", Ask: []string{"8.8.8.8"}}
	if d := e.Decide(p, "8.8.8.8", Navigation, blockNow); d.Action != Block {
		t.Errorf("ask-listed address: %+v", d)
	}
}

func TestIsBareAddress(t *testing.T) {
	for host, want := range map[string]bool{
		"8.8.8.8": true, "2606:4700::1111": true, "2130706433": true, "0x7f000001": true,
		"10.0.0.1": false, "127.0.0.1": false, "::1": false, "example.com": false, "a.b.c": false,
		"example.123": true, "": false, "xyz.0xzz": false, "x.0x": false, "x.0xg1": false,
	} {
		if got := IsBareAddress(host); got != want {
			t.Errorf("IsBareAddress(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestBlockingMainDomainBlocksTheWholeService(t *testing.T) {
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	e := &Engine{}
	p := &proto.Profile{Mode: "open", Blocked: []string{"youtube.com"}}
	for _, h := range []string{
		"www.youtube.com", "m.youtube.com", "youtu.be", "www.youtube-nocookie.com",
		"i.ytimg.com", "rr1---sn-ab5l6n7r.googlevideo.com", "youtubei.googleapis.com",
	} {
		if d := e.Decide(p, h, Resource, now); d.Action != Block || d.Reason != "blacklist" {
			t.Errorf("%s: %+v, want blacklist block", h, d)
		}
	}
	for _, h := range []string{"notyoutube.com", "youtube.com.evil.org", "googleapis.com", "www.google.com"} {
		if d := e.Decide(p, h, Resource, now); d.Action != Allow {
			t.Errorf("%s must stay reachable: %+v", h, d)
		}
	}
}

func TestSiblingEntriesDoNotExpand(t *testing.T) {
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	e := &Engine{}
	// Allowing only a CDN must not unlock the service it belongs to.
	p := &proto.Profile{Mode: "open", Blocked: []string{"youtube.com"}, Allowed: []string{"ytimg.com"}}
	if d := e.Decide(p, "www.youtube.com", Navigation, now); d.Action != Block {
		t.Errorf("youtube.com unlocked by allowing ytimg.com: %+v", d)
	}
	if d := e.Decide(p, "i.ytimg.com", Resource, now); d.Action != Allow || d.Reason != "allowed" {
		t.Errorf("explicit ytimg.com allow: %+v", d)
	}
}

func TestApprovingMainDomainUnlocksTheService(t *testing.T) {
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	e := &Engine{}
	p := &proto.Profile{Mode: "approved", Grants: []proto.Grant{{Host: "youtube.com", Until: now.Add(time.Hour).UnixMilli()}}}
	for _, h := range []string{"www.youtube.com", "rr1---sn-ab5l6n7r.googlevideo.com", "i.ytimg.com"} {
		if d := e.Decide(p, h, Navigation, now); d.Action != Allow || d.Reason != "granted" {
			t.Errorf("%s: %+v, want granted", h, d)
		}
	}
	// The grant expires for every member at once.
	if d := e.Decide(p, "i.ytimg.com", Navigation, now.Add(2*time.Hour)); d.Action == Allow {
		t.Errorf("expired grant still unlocks: %+v", d)
	}
}
