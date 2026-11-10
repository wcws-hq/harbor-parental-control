package platform

import (
	"encoding/json"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"slices"
)

// The DNS filter listens on these loopback addresses and the operating system
// is pointed at them. They are never offered as an upstream resolver: the
// filter would forward to itself.
var harborDNSServers = []string{"127.0.0.1", "::1"}

const (
	dnsPort           = "53"
	upstreamCacheFile = "dns-upstream.json"
)

// usableUpstream reports whether addr can be a resolver the filter forwards to.
// Loopback (our own filter), unspecified and multicast addresses are out. So are
// link-local addresses, which cannot be reached without an interface zone, and
// site-local fec0::/10, which Windows publishes as placeholder resolvers
// (fec0:0:0:ffff::1 to ::3) on adapters that have no IPv6 DNS configured.
func usableUpstream(addr netip.Addr) bool {
	if !addr.IsValid() || addr.IsUnspecified() || addr.IsLoopback() || addr.IsMulticast() || addr.IsLinkLocalUnicast() {
		return false
	}
	if b := addr.As16(); addr.Is6() && b[0] == 0xfe && b[1]&0xc0 == 0xc0 {
		return false
	}
	return true
}

// filterUpstream turns resolver addresses into host:53 strings. Addresses that
// are not usable are dropped, duplicates are removed and the order is kept.
func filterUpstream(addrs []netip.Addr) []string {
	var out []string
	for _, a := range addrs {
		a = a.Unmap().WithZone("")
		if !usableUpstream(a) {
			continue
		}
		hp := net.JoinHostPort(a.String(), dnsPort)
		if !slices.Contains(out, hp) {
			out = append(out, hp)
		}
	}
	return out
}

// adapterMetric is the route metric that ranks an adapter: the lower of its
// IPv4 and IPv6 metrics, ignoring one that is not set.
func adapterMetric(v4, v6 uint32) uint32 {
	if v4 == 0 || (v6 != 0 && v6 < v4) {
		return v6
	}
	return v4
}

// adapterDNS is the resolver list of one network adapter and its route metric
// (lower is preferred).
type adapterDNS struct {
	Metric  uint32
	Servers []netip.Addr
}

// upstreamFromAdapters lists the resolvers of every adapter, most preferred
// adapter first.
func upstreamFromAdapters(adapters []adapterDNS) []string {
	sorted := slices.Clone(adapters)
	slices.SortStableFunc(sorted, func(a, b adapterDNS) int {
		switch {
		case a.Metric < b.Metric:
			return -1
		case a.Metric > b.Metric:
			return 1
		}
		return 0
	})
	var addrs []netip.Addr
	for _, a := range sorted {
		addrs = append(addrs, a.Servers...)
	}
	return filterUpstream(addrs)
}

// readUpstreamCache returns the last good resolver list. A missing or damaged
// file is the same as no list.
func readUpstreamCache(path string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var stored []string
	if json.Unmarshal(b, &stored) != nil {
		return nil
	}
	var addrs []netip.Addr
	for _, s := range stored {
		if ap, err := netip.ParseAddrPort(s); err == nil {
			addrs = append(addrs, ap.Addr())
		}
	}
	return filterUpstream(addrs)
}

// rememberUpstream keeps the last non-empty resolver list on disk. An empty
// live list (an adapter changing network, a lease being renewed) gets the saved
// one instead, so the DNS filter never loses its upstream for a moment.
func rememberUpstream(path string, live []string) []string {
	if len(live) == 0 {
		return readUpstreamCache(path)
	}
	if !slices.Equal(readUpstreamCache(path), live) {
		if b, err := json.Marshal(live); err != nil {
			slog.Warn("dns upstream cache", "err", err)
		} else if err := writeFileAtomic(path, b, 0o600); err != nil {
			slog.Warn("dns upstream cache", "err", err)
		}
	}
	return live
}
