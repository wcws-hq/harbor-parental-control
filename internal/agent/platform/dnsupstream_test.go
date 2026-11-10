package platform

import (
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func addrs(t *testing.T, ss ...string) []netip.Addr {
	t.Helper()
	var out []netip.Addr
	for _, s := range ss {
		out = append(out, netip.MustParseAddr(s))
	}
	return out
}

func TestFilterUpstream(t *testing.T) {
	in := addrs(t,
		"127.0.0.1", "::1", // Harbor itself
		"0.0.0.0", "::", // unspecified
		"169.254.10.2",         // link-local v4
		"fe80::1",              // link-local v6, unreachable without a zone
		"fec0:0:0:ffff::1",     // Windows placeholder resolvers
		"fec0:0:0:ffff::3",     //
		"224.0.0.251",          // multicast
		"192.168.1.1",          // router
		"192.168.1.1",          // duplicate
		"2606:4700:4700::1111", // public v6
		"::ffff:10.0.0.53",     // v4-mapped
		"8.8.8.8",
	)
	want := []string{"192.168.1.1:53", "[2606:4700:4700::1111]:53", "10.0.0.53:53", "8.8.8.8:53"}
	if got := filterUpstream(in); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if got := filterUpstream(nil); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	if got := filterUpstream(addrs(t, "127.0.0.1", "::1")); len(got) != 0 {
		t.Fatalf("only Harbor's own addresses must give no upstream, got %v", got)
	}
}

func TestFilterUpstreamStripsZone(t *testing.T) {
	a, err := netip.ParseAddr("2001:db8::53%eth0")
	if err != nil {
		t.Fatal(err)
	}
	if got := filterUpstream([]netip.Addr{a}); !reflect.DeepEqual(got, []string{"[2001:db8::53]:53"}) {
		t.Fatalf("got %v", got)
	}
}

func TestUpstreamFromAdaptersOrdersByMetric(t *testing.T) {
	adapters := []adapterDNS{
		{Metric: 50, Servers: addrs(t, "10.8.0.1")},                        // VPN
		{Metric: 25, Servers: addrs(t, "192.168.1.1", "fec0:0:0:ffff::1")}, // Wi-Fi
		{Metric: 25, Servers: addrs(t, "192.168.1.1", "1.1.1.1")},
	}
	want := []string{"192.168.1.1:53", "1.1.1.1:53", "10.8.0.1:53"}
	if got := upstreamFromAdapters(adapters); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if adapters[0].Metric != 50 {
		t.Fatal("the caller's slice was reordered")
	}
}

func TestAdapterMetric(t *testing.T) {
	for _, c := range []struct{ v4, v6, want uint32 }{
		{25, 40, 25}, {40, 25, 25}, {0, 25, 25}, {25, 0, 25}, {0, 0, 0},
	} {
		if got := adapterMetric(c.v4, c.v6); got != c.want {
			t.Errorf("adapterMetric(%d, %d) = %d, want %d", c.v4, c.v6, got, c.want)
		}
	}
}

func TestRememberUpstream(t *testing.T) {
	path := filepath.Join(t.TempDir(), upstreamCacheFile)

	if got := rememberUpstream(path, nil); len(got) != 0 {
		t.Fatalf("nothing saved yet, got %v", got)
	}
	live := []string{"192.168.1.1:53", "[2001:db8::1]:53"}
	if got := rememberUpstream(path, live); !reflect.DeepEqual(got, live) {
		t.Fatalf("got %v", got)
	}
	// A transient empty read gets the last good list.
	if got := rememberUpstream(path, nil); !reflect.DeepEqual(got, live) {
		t.Fatalf("empty read gave %v, want the saved %v", got, live)
	}
	// A new network replaces it.
	next := []string{"10.1.1.1:53"}
	if got := rememberUpstream(path, next); !reflect.DeepEqual(got, next) {
		t.Fatalf("got %v", got)
	}
	if got := rememberUpstream(path, nil); !reflect.DeepEqual(got, next) {
		t.Fatalf("empty read gave %v, want %v", got, next)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("cache file: %v", err)
	}
}

func TestRememberUpstreamIgnoresDamagedAndLoopbackCache(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, upstreamCacheFile)

	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := rememberUpstream(path, nil); len(got) != 0 {
		t.Fatalf("damaged cache gave %v", got)
	}
	if err := os.WriteFile(path, []byte(`["127.0.0.1:53","::1","[::1]:53","192.168.1.1:53","nonsense"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := rememberUpstream(path, nil); !reflect.DeepEqual(got, []string{"192.168.1.1:53"}) {
		t.Fatalf("got %v", got)
	}
	// A cache in a folder that does not exist must not break a live answer.
	live := []string{"192.168.1.1:53"}
	if got := rememberUpstream(filepath.Join(dir, "missing", upstreamCacheFile), live); !reflect.DeepEqual(got, live) {
		t.Fatalf("got %v", got)
	}
}
