package proxy

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"harbor/internal/proto"
)

// blocksSite fetches rawURL through the proxy as a page navigation and
// reports whether the child was stopped, either by a block page or by a
// refused CONNECT. It never counts an answer from the upstream as blocked.
func (f *fixture) blocksSite(c *http.Client, rawURL string) (blocked bool, body string) {
	f.t.Helper()
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Accept", "text/html")
	req.Header.Set("Sec-Fetch-Dest", "document")
	resp, err := c.Do(req)
	if err != nil {
		// a refused CONNECT, for ports the proxy cannot show a page on
		return strings.Contains(err.Error(), "Forbidden"), ""
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode == http.StatusForbidden && strings.Contains(string(b), "blocked"), string(b)
}

func TestBlockingADomainBlocksEverySpellingOverHTTPAndHTTPS(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open", Blocked: []string{"xyz.com"}, Categories: []string{"adult"}})
	c := f.client(f.proxyCA)

	hosts := []string{
		"xyz.com", "www.xyz.com", "a.b.c.xyz.com", "XYZ.COM", "xyz.com.", "xyz.com:8443", "www.xyz.com:8080",
		"porn.test", "www.PORN.test.", "x.porn.test:8443",
	}
	for _, h := range hosts {
		for _, scheme := range []string{"http", "https"} {
			if ok, _ := f.blocksSite(c, scheme+"://"+h+"/page"); !ok {
				t.Errorf("%s://%s was not blocked", scheme, h)
			}
		}
	}
	if hits := f.upstreamHits(); len(hits) != 0 {
		t.Fatalf("blocked traffic reached the upstream: %+v", hits)
	}
	f.dialMu.Lock()
	dials := append([]string(nil), f.dials...)
	f.dialMu.Unlock()
	if len(dials) != 0 {
		t.Fatalf("the proxy opened connections for blocked sites: %v", dials)
	}
}

func TestBlockedHostWithUserinfoInAbsoluteURI(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open", Blocked: []string{"xyz.com"}})
	for _, target := range []string{
		"http://user:pw@xyz.com/", "http://user@www.xyz.com:80/a", "http://:pw@XYZ.COM./", "http://u:p@a.b.c.xyz.com:8080/",
	} {
		conn, err := net.DialTimeout("tcp", f.proxyURL.Host, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		conn.SetDeadline(time.Now().Add(10 * time.Second))
		fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: allowed.test\r\nAccept: text/html\r\nConnection: close\r\n\r\n", target)
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		resp.Body.Close()
		conn.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s: status %d, want 403", target, resp.StatusCode)
		}
	}
	if hits := f.upstreamHits(); len(hits) != 0 {
		t.Fatalf("blocked traffic reached the upstream: %+v", hits)
	}
}

func TestBlockedIDNDomainInEitherSpelling(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open", Blocked: []string{"bücher.example"}})
	c := f.client(f.proxyCA)
	for _, h := range []string{"xn--bcher-kva.example", "www.xn--bcher-kva.example", "XN--BCHER-KVA.EXAMPLE", "xn--bcher-kva.example:8443"} {
		for _, scheme := range []string{"http", "https"} {
			if ok, _ := f.blocksSite(c, scheme+"://"+h+"/"); !ok {
				t.Errorf("%s://%s was not blocked", scheme, h)
			}
		}
	}
	if hits := f.upstreamHits(); len(hits) != 0 {
		t.Fatalf("blocked traffic reached the upstream: %+v", hits)
	}
}

func TestLookAlikeHostsAreNotBlocked(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open", Blocked: []string{"xyz.com"}})
	c := f.both()
	for _, h := range []string{"notxyz.com", "xyz.com.evil.org", "xyzcom.com", "xyz.co", "10.example.com"} {
		resp, body := f.get(c, "http://"+h+"/", nav)
		if resp.StatusCode != 200 || !strings.Contains(body, "welcome") {
			t.Errorf("http://%s: status %d", h, resp.StatusCode)
		}
		resp, body = f.get(c, "https://"+h+"/", nav)
		if resp.StatusCode != 200 || !strings.Contains(body, "welcome") {
			t.Errorf("https://%s: status %d", h, resp.StatusCode)
		}
	}
}

// rawMITM opens a CONNECT to target, then a TLS session with the given SNI,
// and returns the answer to one request with the given Host header.
func (f *fixture) rawMITM(target, sni, hostHeader string) (status int, body string) {
	f.t.Helper()
	conn, err := net.DialTimeout("tcp", f.proxyURL.Host, 5*time.Second)
	if err != nil {
		f.t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(15 * time.Second))
	fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != 200 {
		f.t.Fatalf("CONNECT %s: %v %v", target, resp, err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(f.proxyCA.Certificate())
	tc := tls.Client(&prefixConn{Conn: conn, br: br}, &tls.Config{ServerName: sni, RootCAs: pool, NextProtos: []string{"http/1.1"}})
	if err := tc.Handshake(); err != nil {
		f.t.Fatalf("TLS to %s with SNI %s: %v", target, sni, err)
	}
	fmt.Fprintf(tc, "GET / HTTP/1.1\r\nHost: %s\r\nAccept: text/html\r\nSec-Fetch-Dest: document\r\nConnection: close\r\n\r\n", hostHeader)
	r, err := http.ReadResponse(bufio.NewReader(tc), nil)
	if err != nil {
		f.t.Fatalf("response: %v", err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return r.StatusCode, string(b)
}

// prefixConn returns bytes a bufio.Reader already took from the connection.
type prefixConn struct {
	net.Conn
	br *bufio.Reader
}

func (c *prefixConn) Read(p []byte) (int, error) { return c.br.Read(p) }

func TestDecisionFollowsTheHostRequestedNotTheTunnelOrSNI(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open", Blocked: []string{"xyz.com"}}, func(p *proto.Policy) { p.Settings.InspectAllHTTPS = true })
	c := f.client(f.proxyCA)

	// a tunnel opened to an allowed host cannot carry a request for a blocked one
	for _, h := range []string{"xyz.com", "WWW.XYZ.COM", "xyz.com.", "xyz.com:443", "sub.xyz.com:8443"} {
		resp, body := f.get(c, "https://ok.test/", map[string]string{"Host": h, "Sec-Fetch-Dest": "document"})
		if resp.StatusCode != 403 || !strings.Contains(body, "blocked") {
			t.Errorf("Host %q through an allowed tunnel: status %d", h, resp.StatusCode)
		}
		resp, _ = f.get(c, "http://ok.test/", map[string]string{"Host": h, "Sec-Fetch-Dest": "document"})
		if resp.StatusCode != 403 {
			t.Errorf("plain HTTP with Host %q: status %d", h, resp.StatusCode)
		}
	}

	// SNI names one site, the tunnel another, the Host header a third: only the Host header decides
	if status, body := f.rawMITM("ok.test:443", "ok.test", "xyz.com"); status != 403 || !strings.Contains(body, "blocked") {
		t.Errorf("Host xyz.com, SNI ok.test: status %d", status)
	}
	if status, _ := f.rawMITM("ok.test:443", "other.test", "xyz.com"); status != 403 {
		t.Errorf("Host xyz.com, SNI other.test: status %d", status)
	}
	if hits := f.upstreamHits(); len(hits) != 0 {
		t.Fatalf("a blocked Host reached the upstream: %+v", hits)
	}

	// a blocked SNI name does not block a request whose Host is fine, and the reverse is the rule above
	if status, body := f.rawMITM("ok.test:443", "xyz.com", "ok.test"); status != 200 || !strings.Contains(body, "welcome") {
		t.Errorf("Host ok.test, SNI xyz.com: status %d", status)
	}
	hits := f.upstreamHits()
	if len(hits) != 1 || hits[0].Host != "ok.test" {
		t.Fatalf("upstream saw %+v", hits)
	}
}

func TestBlockedTunnelTargetWithAllowedHostHeader(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open", Blocked: []string{"xyz.com"}})
	// CONNECT to the blocked site is decrypted to show the page whatever Host says
	if status, _ := f.rawMITM("www.xyz.com:443", "www.xyz.com", "ok.test"); status != 200 && status != 403 {
		t.Fatalf("status %d", status)
	}
	if hits := f.upstreamHits(); len(hits) != 0 {
		t.Fatalf("the blocked tunnel target reached the upstream: %+v", hits)
	}
}

// ------------------------------------------------------------------ IP literals

func TestPublicIPLiteralsAreBlockedAndNotAskable(t *testing.T) {
	for _, mode := range []string{"open", "approved"} {
		f := newFixture(t)
		f.setPolicy(proto.Profile{Mode: mode})
		c := f.client(f.proxyCA)
		targets := []string{
			"http://8.8.8.8/", "http://8.8.8.8:8080/x", "https://8.8.8.8/", "https://8.8.8.8:8443/", "https://[2606:4700::1111]/",
			"http://[2606:4700::1111]:8080/", "http://2130706433/", "http://0x08080808/",
		}
		for _, u := range targets {
			ok, body := f.blocksSite(c, u)
			if !ok {
				t.Errorf("%s %s: not blocked", mode, u)
				continue
			}
			if strings.Contains(u, ":8443") {
				continue // a refused CONNECT has no page
			}
			if !strings.Contains(body, "Sites opened by number instead of a name are not allowed") || strings.Contains(body, "Ask permission") {
				t.Errorf("%s %s: wrong page: %.200s", mode, u, body)
			}
		}
		if hits := f.upstreamHits(); len(hits) != 0 {
			t.Fatalf("%s: an IP literal reached the upstream: %+v", mode, hits)
		}
		f.dialMu.Lock()
		dials := append([]string(nil), f.dials...)
		f.dialMu.Unlock()
		if len(dials) != 0 {
			t.Fatalf("%s: the proxy dialled for an IP literal: %v", mode, dials)
		}

		blocks := f.events.of(proto.KindBlock)
		if len(blocks) == 0 {
			t.Fatalf("%s: no block events", mode)
		}
		for _, b := range blocks {
			if d := decode[proto.BlockData](t, b); d.Reason != "ip-address" || d.Askable {
				t.Errorf("%s: block event %+v", mode, d)
			}
		}
	}
}

func TestIPLiteralResourcesAndTunnelsAreBlocked(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open"})
	c := f.client(f.proxyCA)

	// a sub-resource by address gets the small text answer
	resp, body := f.get(c, "http://8.8.8.8/app.js", res)
	if resp.StatusCode != 403 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/plain") || len(body) > 100 {
		t.Errorf("resource: %d %q", resp.StatusCode, body)
	}

	// a non-browser tunnel to an address, on any port, is refused or closed with no page
	for _, target := range []string{"8.8.8.8:443", "8.8.8.8:22", "[2606:4700::1111]:853", "2130706433:443"} {
		conn, err := net.DialTimeout("tcp", f.proxyURL.Host, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		conn.SetDeadline(time.Now().Add(10 * time.Second))
		fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		conn.Close()
		if err != nil {
			t.Fatalf("CONNECT %s: %v", target, err)
		}
		if strings.HasSuffix(target, ":443") && !strings.HasPrefix(target, "[") {
			// port 443 is decrypted so the child sees why; the tunnel never reaches the address
			if resp.StatusCode != 200 {
				t.Errorf("CONNECT %s: %d", target, resp.StatusCode)
			}
			continue
		}
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("CONNECT %s: %d, want 403", target, resp.StatusCode)
		}
	}
	if hits := f.upstreamHits(); len(hits) != 0 {
		t.Fatalf("an IP literal reached the upstream: %+v", hits)
	}
	f.dialMu.Lock()
	defer f.dialMu.Unlock()
	if len(f.dials) != 0 {
		t.Fatalf("the proxy dialled for an IP literal: %v", f.dials)
	}
}

func TestPrivateAddressesAndNumericNamesStayReachable(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open"})
	c := f.both()
	for _, u := range []string{"http://192.168.1.20/", "http://10.0.0.5/", "http://172.16.4.4/", "http://169.254.1.1/", "http://10.example.com/", "http://[fd00::5]/"} {
		resp, body := f.get(c, u, nav)
		if resp.StatusCode != 200 || !strings.Contains(body, "welcome") {
			t.Errorf("%s: %d", u, resp.StatusCode)
		}
	}
}

func TestIPLiteralsNotBlockedForUnmonitoredUsers(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open"})
	f.active = "parent"
	c := f.both()
	resp, body := f.get(c, "http://8.8.8.8/", nav)
	if resp.StatusCode != 200 || !strings.Contains(body, "welcome") {
		t.Fatalf("unmonitored user: %d", resp.StatusCode)
	}
}

func TestParentCanAllowAnAddressOnPurpose(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open", Allowed: []string{"8.8.8.8"}})
	resp, body := f.get(f.both(), "http://8.8.8.8/", nav)
	if resp.StatusCode != 200 || !strings.Contains(body, "welcome") {
		t.Fatalf("allowed address: %d", resp.StatusCode)
	}
}
