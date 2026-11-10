package platform

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// fakeMacDNS is a set of network services with DNS servers; it records every call.
type fakeMacDNS struct {
	dns     map[string][]string
	sets    []string // "service=servers" in call order
	failSet map[string]bool
}

func newFakeMacDNS(dns map[string][]string) *fakeMacDNS {
	return &fakeMacDNS{dns: dns, failSet: map[string]bool{}}
}

func (f *fakeMacDNS) Current(svc string) ([]string, error) {
	v, ok := f.dns[svc]
	if !ok {
		return nil, errors.New("no such service " + svc)
	}
	return v, nil
}

func (f *fakeMacDNS) Set(svc string, servers []string) error {
	if f.failSet[svc] {
		return errors.New("setting " + svc + " failed")
	}
	f.sets = append(f.sets, svc+"="+join(servers))
	f.dns[svc] = servers
	return nil
}

func join(s []string) string {
	if len(s) == 0 {
		return "Empty"
	}
	out := s[0]
	for _, x := range s[1:] {
		out += "," + x
	}
	return out
}

var ours = []string{"127.0.0.1", "::1"}

func TestParseDNSServers(t *testing.T) {
	for _, c := range []struct {
		out  string
		want []string
		bad  bool
	}{
		{"There aren't any DNS Servers set on Wi-Fi.\n", nil, false},
		{"192.168.1.1\n192.168.1.2\n", []string{"192.168.1.1", "192.168.1.2"}, false},
		{"127.0.0.1\n::1\n", ours, false},
		{"2606:4700:4700:0:0:0:0:1111\n", []string{"2606:4700:4700::1111"}, false},
		{"", nil, false},
		{"** Error: The parameters were not valid.\n", nil, true},
	} {
		got, err := parseDNSServers(c.out)
		if (err != nil) != c.bad || !reflect.DeepEqual(got, c.want) {
			t.Errorf("parseDNSServers(%q) = %v, %v; want %v (error %v)", c.out, got, err, c.want, c.bad)
		}
	}
}

func TestIsOurDNS(t *testing.T) {
	for servers, want := range map[string]bool{
		"127.0.0.1,::1":         true,
		"127.0.0.1":             false,
		"::1,127.0.0.1":         false,
		"127.0.0.1,::1,8.8.8.8": false,
		"192.168.1.1":           false,
		"":                      false,
	} {
		var list []string
		if servers != "" {
			list = splitComma(servers)
		}
		if got := isOurDNS(list); got != want {
			t.Errorf("isOurDNS(%v) = %v, want %v", list, got, want)
		}
	}
}

func splitComma(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if r == ',' {
			out = append(out, cur)
			cur = ""
			continue
		}
		cur += string(r)
	}
	return append(out, cur)
}

func TestApplyMacDNSRecordsOriginalsAndSetsOurs(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), macDNSStateFile)
	api := newFakeMacDNS(map[string][]string{
		"Wi-Fi":    nil, // DHCP
		"Ethernet": {"1.1.1.1", "1.0.0.1"},
	})
	services := []string{"Wi-Fi", "Ethernet"}

	changed, err := applyMacDNS(api, statePath, services)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	for _, svc := range services {
		if !isOurDNS(api.dns[svc]) {
			t.Errorf("%s = %v", svc, api.dns[svc])
		}
	}
	state := loadMacDNSState(statePath)
	want := map[string][]string{"Wi-Fi": {}, "Ethernet": {"1.1.1.1", "1.0.0.1"}}
	if !reflect.DeepEqual(state.Services, want) {
		t.Fatalf("state = %v, want %v", state.Services, want)
	}
	if fi, err := os.Stat(statePath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("state file: %v, %v", fi, err)
	}

	// Second run: nothing to do and nothing written.
	api.sets = nil
	changed, err = applyMacDNS(api, statePath, services)
	if err != nil || changed || len(api.sets) != 0 {
		t.Fatalf("second run: changed=%v err=%v sets=%v", changed, err, api.sets)
	}
}

func TestApplyMacDNSNeverOverwritesOriginals(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), macDNSStateFile)
	api := newFakeMacDNS(map[string][]string{"Wi-Fi": {"9.9.9.9"}})
	if _, err := applyMacDNS(api, statePath, []string{"Wi-Fi"}); err != nil {
		t.Fatal(err)
	}
	// Someone changes the servers by hand; they are replaced again but the
	// recorded original stays the first one.
	api.dns["Wi-Fi"] = []string{"8.8.8.8"}
	changed, err := applyMacDNS(api, statePath, []string{"Wi-Fi"})
	if err != nil || !changed || !isOurDNS(api.dns["Wi-Fi"]) {
		t.Fatalf("changed=%v err=%v dns=%v", changed, err, api.dns["Wi-Fi"])
	}
	if got := loadMacDNSState(statePath).Services["Wi-Fi"]; !reflect.DeepEqual(got, []string{"9.9.9.9"}) {
		t.Fatalf("original overwritten: %v", got)
	}
}

func TestApplyMacDNSPicksUpNewServices(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), macDNSStateFile)
	api := newFakeMacDNS(map[string][]string{"Wi-Fi": nil})
	if _, err := applyMacDNS(api, statePath, []string{"Wi-Fi"}); err != nil {
		t.Fatal(err)
	}
	api.dns["VPN"] = []string{"10.9.0.1"}
	api.sets = nil
	changed, err := applyMacDNS(api, statePath, []string{"Wi-Fi", "VPN"})
	if err != nil || !changed || !reflect.DeepEqual(api.sets, []string{"VPN=127.0.0.1,::1"}) {
		t.Fatalf("changed=%v err=%v sets=%v", changed, err, api.sets)
	}
	if got := loadMacDNSState(statePath).Services["VPN"]; !reflect.DeepEqual(got, []string{"10.9.0.1"}) {
		t.Fatalf("VPN original = %v", got)
	}
}

func TestApplyMacDNSLostRecordFallsBackToAutomatic(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), macDNSStateFile)
	api := newFakeMacDNS(map[string][]string{"Wi-Fi": ours})
	changed, err := applyMacDNS(api, statePath, []string{"Wi-Fi"})
	if err != nil || changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if got, ok := loadMacDNSState(statePath).Services["Wi-Fi"]; !ok || len(got) != 0 {
		t.Fatalf("a service already on Harbor's servers must be recorded as automatic, got %v (%v)", got, ok)
	}
}

func TestApplyMacDNSFailureDoesNotStopOtherServices(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), macDNSStateFile)
	api := newFakeMacDNS(map[string][]string{"A": {"1.1.1.1"}, "B": {"2.2.2.2"}})
	api.failSet["A"] = true
	changed, err := applyMacDNS(api, statePath, []string{"A", "B"})
	if err == nil || !changed || !isOurDNS(api.dns["B"]) {
		t.Fatalf("changed=%v err=%v B=%v", changed, err, api.dns["B"])
	}
	// The original of A is recorded even though changing it failed, so a later
	// restore is still correct.
	if got := loadMacDNSState(statePath).Services["A"]; !reflect.DeepEqual(got, []string{"1.1.1.1"}) {
		t.Fatalf("A original = %v", got)
	}
}

func TestApplyMacDNSStateWriteFailureLeavesServiceAlone(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "missing", macDNSStateFile)
	api := newFakeMacDNS(map[string][]string{"Wi-Fi": {"1.1.1.1"}})
	changed, err := applyMacDNS(api, statePath, []string{"Wi-Fi"})
	if err == nil || changed || len(api.sets) != 0 {
		t.Fatalf("with no record of the original nothing may change: changed=%v err=%v sets=%v", changed, err, api.sets)
	}
}

func TestRestoreMacDNSPutsOriginalsBack(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), macDNSStateFile)
	api := newFakeMacDNS(map[string][]string{"Wi-Fi": nil, "Ethernet": {"1.1.1.1"}})
	if _, err := applyMacDNS(api, statePath, []string{"Wi-Fi", "Ethernet"}); err != nil {
		t.Fatal(err)
	}
	api.sets = nil

	changed, err := restoreMacDNS(api, statePath, []string{"Wi-Fi", "Ethernet"})
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if want := []string{"Ethernet=1.1.1.1", "Wi-Fi=Empty"}; !reflect.DeepEqual(api.sets, want) {
		t.Fatalf("sets = %v, want %v", api.sets, want)
	}
	if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the state file must go once everything is restored: %v", err)
	}

	api.sets = nil
	changed, err = restoreMacDNS(api, statePath, []string{"Wi-Fi", "Ethernet"})
	if err != nil || changed || len(api.sets) != 0 {
		t.Fatalf("second restore: changed=%v err=%v sets=%v", changed, err, api.sets)
	}
}

func TestRestoreMacDNSLeavesNoLoopbackBehind(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), macDNSStateFile)
	// No record at all, one service still on Harbor's servers, one on its own.
	api := newFakeMacDNS(map[string][]string{"Wi-Fi": ours, "Ethernet": {"1.1.1.1"}})
	changed, err := restoreMacDNS(api, statePath, []string{"Wi-Fi", "Ethernet"})
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if want := []string{"Wi-Fi=Empty"}; !reflect.DeepEqual(api.sets, want) {
		t.Fatalf("sets = %v, want %v", api.sets, want)
	}
	if !reflect.DeepEqual(api.dns["Ethernet"], []string{"1.1.1.1"}) {
		t.Fatalf("a service Harbor never touched was changed: %v", api.dns["Ethernet"])
	}
}

func TestRestoreMacDNSKeepsFailedEntries(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), macDNSStateFile)
	api := newFakeMacDNS(map[string][]string{"A": {"1.1.1.1"}, "B": {"2.2.2.2"}, "Gone": {"3.3.3.3"}})
	if _, err := applyMacDNS(api, statePath, []string{"A", "B", "Gone"}); err != nil {
		t.Fatal(err)
	}
	api.failSet["A"] = true

	// "Gone" no longer exists; A cannot be set right now.
	_, err := restoreMacDNS(api, statePath, []string{"A", "B"})
	if err == nil {
		t.Fatal("expected the failure to be reported")
	}
	state := loadMacDNSState(statePath)
	if want := map[string][]string{"A": {"1.1.1.1"}}; !reflect.DeepEqual(state.Services, want) {
		t.Fatalf("state = %v, want only the entry that failed: %v", state.Services, want)
	}
	if !reflect.DeepEqual(api.dns["B"], []string{"2.2.2.2"}) {
		t.Fatalf("B = %v", api.dns["B"])
	}

	// The next attempt finishes the job.
	api.failSet["A"] = false
	if _, err := restoreMacDNS(api, statePath, []string{"A", "B"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(api.dns["A"], []string{"1.1.1.1"}) {
		t.Fatalf("A = %v", api.dns["A"])
	}
	if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("state file left behind: %v", err)
	}
}

func TestMacDNSOK(t *testing.T) {
	api := newFakeMacDNS(map[string][]string{"Wi-Fi": ours, "Ethernet": ours})
	if !macDNSOK(api, []string{"Wi-Fi", "Ethernet"}) {
		t.Fatal("all services on Harbor's servers must be OK")
	}
	api.dns["Ethernet"] = []string{"8.8.8.8"}
	if macDNSOK(api, []string{"Wi-Fi", "Ethernet"}) {
		t.Fatal("one service elsewhere must not be OK")
	}
	if macDNSOK(api, nil) {
		t.Fatal("no services is not OK")
	}
	if macDNSOK(api, []string{"Missing"}) {
		t.Fatal("an unreadable service is not OK")
	}
}

func TestLoadMacDNSState(t *testing.T) {
	dir := t.TempDir()
	if got := loadMacDNSState(filepath.Join(dir, "none.json")); got.Services == nil || len(got.Services) != 0 {
		t.Fatalf("missing file: %+v", got)
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadMacDNSState(bad); got.Services == nil || len(got.Services) != 0 {
		t.Fatalf("damaged file: %+v", got)
	}
	null := filepath.Join(dir, "null.json")
	if err := os.WriteFile(null, []byte(`{"services":null}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadMacDNSState(null); got.Services == nil {
		t.Fatal("null services must load as an empty map so it can be written to")
	}
}

const scutilSample = `DNS configuration

resolver #1
  search domain[0] : lan
  nameserver[0] : 192.168.1.1
  nameserver[1] : 2001:db8::1
  if_index : 14 (en0)
  flags    : Request A records
  reach    : 0x00000002 (Reachable)

resolver #2
  domain   : corp.example.com
  nameserver[0] : 10.9.0.1
  if_index : 21 (utun3)
  flags    : Request A records
  reach    : 0x00000002 (Reachable)

resolver #3
  domain   : local
  options  : mdns
  timeout  : 5
  flags    : Request A records
  reach    : 0x00000000 (Not Reachable)
  order    : 300000

resolver #4
  nameserver[0] : 127.0.0.1
  nameserver[1] : ::1
  flags    : Request A records

DNS configuration (for scoped queries)

resolver #1
  search domain[0] : lan
  nameserver[0] : 172.16.0.1
  if_index : 14 (en0)
  flags    : Scoped, Request A records
`

func TestParseScutilNameservers(t *testing.T) {
	got := filterUpstream(parseScutilNameservers(scutilSample))
	want := []string{"192.168.1.1:53", "[2001:db8::1]:53"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v (domain resolvers, loopback and the scoped section are not upstreams)", got, want)
	}
	if got := parseScutilNameservers("DNS configuration\n\n"); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	if got := parseScutilNameservers(""); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestParseAllNetworkServices(t *testing.T) {
	out := "An asterisk (*) denotes that a network service is disabled.\nThunderbolt Bridge\n*iPhone USB\nWi-Fi\n\n"
	want := []string{"Thunderbolt Bridge", "iPhone USB", "Wi-Fi"}
	if got := parseAllNetworkServices(out); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestParseHardwarePorts(t *testing.T) {
	out := `
Hardware Port: Ethernet Adapter (en4)
Device: en4
Ethernet Address: a2:89:6c:e9:a8:0e

Hardware Port: Wi-Fi
Device: en0
Ethernet Address: f4:d4:88:6f:55:18

VLAN Configurations
===================
`
	want := map[string]string{"Ethernet Adapter (en4)": "en4", "Wi-Fi": "en0"}
	if got := parseHardwarePorts(out); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestParseDHCPDNS(t *testing.T) {
	for out, want := range map[string][]string{
		"209.18.47.62\n":            {"209.18.47.62:53"},
		"192.168.1.1 192.168.1.2\n": {"192.168.1.1:53", "192.168.1.2:53"},
		"10.0.0.1, 10.0.0.2\n":      {"10.0.0.1:53", "10.0.0.2:53"},
		"":                          nil,
		"invalid option\n":          nil,
	} {
		if got := filterUpstream(parseDHCPDNS(out)); !reflect.DeepEqual(got, want) {
			t.Errorf("parseDHCPDNS(%q) = %v, want %v", out, got, want)
		}
	}
}
