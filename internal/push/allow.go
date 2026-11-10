package push

import (
	"net"
	"net/url"
	"strings"
)

// builtinHosts are the push services browsers use. A host is allowed when it
// equals one of these or is a subdomain of one: wns2-*.notify.windows.com and
// the regional hosts under push.apple.com are covered by their parent.
var builtinHosts = []string{
	"fcm.googleapis.com",
	"updates.push.services.mozilla.com",
	"push.apple.com",
	"web.push.apple.com",
	"notify.windows.com",
}

// ValidHostSuffix reports whether s can be configured as an extra push host:
// a plain lower case DNS name, not an address.
func ValidHostSuffix(s string) bool {
	if s == "" || len(s) > 253 || strings.HasPrefix(s, ".") || strings.HasSuffix(s, ".") || net.ParseIP(s) != nil {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

// EndpointAllowed reports whether endpoint may be used as a push endpoint: an
// https address without credentials, on the default port, whose host is a push
// service in the built-in list or in extra. Anything else, an internal host
// included, is refused before a request is made.
func EndpointAllowed(endpoint string, extra []string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" {
		return false
	}
	if p := u.Port(); p != "" && p != "443" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || net.ParseIP(host) != nil {
		return false
	}
	for _, list := range [][]string{builtinHosts, extra} {
		for _, h := range list {
			if host == h || strings.HasSuffix(host, "."+h) {
				return true
			}
		}
	}
	return false
}
