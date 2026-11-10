package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"

	"harbor/internal/lists"
)

const (
	fetchTimeout  = 5 * time.Minute
	fetchMaxBytes = 64 << 20
	fetchMaxHops  = 3
)

var errBlockedAddress = errors.New("address is on a private or local network")

var carrierGradeNAT = netip.MustParsePrefix("100.64.0.0/10")

// blockedAddr reports whether a connection to ip must be refused: loopback,
// RFC 1918 and other private ranges, link-local (including cloud metadata
// endpoints), carrier-grade NAT, multicast and unspecified addresses.
func blockedAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || carrierGradeNAT.Contains(ip)
}

// refuseBlocked runs for every outgoing connection after DNS resolution, so it
// also covers redirects and names that resolve to internal addresses.
func refuseBlocked(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	if blockedAddr(ip) {
		return errBlockedAddress
	}
	return nil
}

// guardedFetch downloads a domain list over https from a public address only
// and parses it. It is the production implementation of Options.Fetch.
func guardedFetch(ctx context.Context, rawURL string) ([]string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return nil, errors.New("only plain https addresses can be imported")
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && blockedAddr(ip) {
		return nil, errBlockedAddress
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: refuseBlocked}
	client := &http.Client{
		Timeout: fetchTimeout,
		Transport: &http.Transport{
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 20 * time.Second,
			DisableKeepAlives:     true,
			ForceAttemptHTTP2:     true,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > fetchMaxHops {
				return errors.New("the address redirects too many times")
			}
			if req.URL.Scheme != "https" {
				return errors.New("the address redirects to a non-https address")
			}
			return nil
		},
	}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, errBlockedAddress) {
			return nil, errBlockedAddress
		}
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("could not reach that address: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the server answered with status %d", resp.StatusCode)
	}
	domains, err := lists.Parse(&cappedReader{r: resp.Body, left: fetchMaxBytes})
	if err != nil {
		return nil, err
	}
	return domains, nil
}

// cappedReader fails once more than left bytes were read.
type cappedReader struct {
	r    io.Reader
	left int64
}

func (c *cappedReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.left -= int64(n)
	if c.left < 0 {
		return n, errors.New("the list is larger than 64 MiB")
	}
	return n, err
}
