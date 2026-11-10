package proxy

import (
	"net"
	"net/http"
	"strings"

	"harbor/internal/policy"
)

// inspectHosts are decrypted even when full inspection is off, so search
// queries can be read and safe search applied.
var inspectHosts = map[string]bool{
	"bing.com": true, "www.bing.com": true,
	"duckduckgo.com": true, "html.duckduckgo.com": true,
	"search.brave.com": true, "search.yahoo.com": true,
	"www.ecosia.org": true, "www.startpage.com": true, "startpage.com": true,
	"youtube.com": true, "www.youtube.com": true, "m.youtube.com": true,
}

// isSearchHost reports whether host is a search engine or YouTube front end.
// Google is matched by its country domains (google.com, www.google.co.uk).
func isSearchHost(host string) bool {
	if inspectHosts[host] {
		return true
	}
	labels := strings.Split(strings.TrimPrefix(host, "www."), ".")
	return len(labels) >= 2 && len(labels) <= 3 && labels[0] == "google"
}

// requestKind tells a page navigation, an embedded document and a
// sub-resource apart. Browsers send Sec-Fetch-Dest on secure origins; plain
// HTTP falls back to what the browser asks for. Requests that say nothing (any
// program that is not a browser) are resources: approved-sites mode cannot
// allow-list them by page type, only by what the browser declares.
func requestKind(r *http.Request) policy.Kind {
	switch strings.ToLower(r.Header.Get("Sec-Fetch-Dest")) {
	case "document":
		return policy.Navigation
	case "iframe", "frame", "embed", "object":
		return policy.Frame
	case "":
		if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") {
			return policy.Navigation
		}
	}
	return policy.Resource
}

// splitHost splits an authority into a normalized host and a port, applying
// defPort when none is given. IPv6 literals work with or without brackets.
func splitHost(authority, defPort string) (host, port string, ok bool) {
	authority = strings.TrimSpace(authority)
	if authority == "" {
		return "", "", false
	}
	h, p, err := net.SplitHostPort(authority)
	if err != nil {
		h, p = strings.Trim(authority, "[]"), defPort
		if strings.Contains(h, ":") && net.ParseIP(h) == nil {
			return "", "", false
		}
	}
	h = policy.Normalize(h)
	if h == "" || p == "" {
		return "", "", false
	}
	return h, p, true
}

// strictest returns the more restrictive of two decisions: block, then ask,
// then allow.
func strictest(a, b policy.Decision) policy.Decision {
	rank := func(d policy.Decision) int {
		switch d.Action {
		case policy.Block:
			return 2
		case policy.Ask:
			return 1
		}
		return 0
	}
	if rank(b) > rank(a) {
		return b
	}
	return a
}

var categoryLabels = map[string]string{
	"adult":     "Adult sites",
	"gambling":  "Gambling sites",
	"malware":   "Harmful sites",
	"proxy-vpn": "Proxy and VPN sites",
	"social":    "Social media",
	"games":     "Games",
	"video":     "Video sites",
}

// categoryLabel turns a category id into words a child can read.
func categoryLabel(c string) string {
	if c == "" {
		return ""
	}
	if l, ok := categoryLabels[c]; ok {
		return l
	}
	w := strings.NewReplacer("-", " ", "_", " ").Replace(c)
	return strings.ToUpper(w[:1]) + w[1:] + " sites"
}
