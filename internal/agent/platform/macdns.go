package platform

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"slices"
	"sort"
	"strings"
)

// macOS keeps DNS servers per network service. Harbor sets its own servers on
// every enabled service and records what each service had before, so the
// filter can forward to it and uninstall can put it back.

const macDNSStateFile = "dns-original.json"

// macDNSState is the record of each service's DNS servers before Harbor. An
// empty list means "Empty" in networksetup: the servers come from DHCP.
type macDNSState struct {
	Services map[string][]string `json:"services"`
}

// loadMacDNSState reads the record. A missing or unreadable file is an empty
// record: everything not yet recorded is read from the live settings.
func loadMacDNSState(path string) macDNSState {
	state := macDNSState{Services: map[string][]string{}}
	b, err := os.ReadFile(path)
	if err != nil {
		return state
	}
	if err := json.Unmarshal(b, &state); err != nil {
		slog.Warn("dns state file is damaged, ignoring it", "path", path, "err", err)
		return macDNSState{Services: map[string][]string{}}
	}
	if state.Services == nil {
		state.Services = map[string][]string{}
	}
	return state
}

func saveMacDNSState(path string, state macDNSState) error {
	b, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, b, 0o600)
}

// macDNSAPI is the per-service DNS access the logic below needs. An empty
// servers list means automatic (DHCP).
type macDNSAPI interface {
	Current(service string) ([]string, error)
	Set(service string, servers []string) error
}

// parseDNSServers reads `networksetup -getdnsservers`: one address per line, or
// a sentence when none are set.
func parseDNSServers(out string) ([]string, error) {
	var servers []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
		case strings.HasPrefix(line, "There aren't any DNS Servers set"):
			return nil, nil
		default:
			addr, err := netip.ParseAddr(line)
			if err != nil {
				return nil, fmt.Errorf("unexpected line in DNS server list: %q", line)
			}
			servers = append(servers, addr.String())
		}
	}
	return servers, nil
}

// isOurDNS is true when servers are exactly Harbor's.
func isOurDNS(servers []string) bool {
	if len(servers) != len(harborDNSServers) {
		return false
	}
	for i, s := range servers {
		a, err := netip.ParseAddr(s)
		if err != nil || a != netip.MustParseAddr(harborDNSServers[i]) {
			return false
		}
	}
	return true
}

// applyMacDNS points every service at Harbor's filter. The first time it sees a
// service that is not Harbor's it records the servers it had, and writes the
// record before changing anything. A recorded original is never overwritten.
// It only reads when everything is already in place.
func applyMacDNS(api macDNSAPI, statePath string, services []string) (changed bool, err error) {
	state := loadMacDNSState(statePath)
	var errs []error
	for _, svc := range services {
		cur, err := api.Current(svc)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		_, recorded := state.Services[svc]
		if !recorded {
			// A service that already points at Harbor with no record means the
			// record was lost; automatic DNS is the safest thing to restore.
			orig := cur
			if isOurDNS(cur) || cur == nil {
				orig = []string{}
			}
			state.Services[svc] = orig
			if err := saveMacDNSState(statePath, state); err != nil {
				delete(state.Services, svc)
				errs = append(errs, fmt.Errorf("recording DNS servers of %s: %w", svc, err))
				continue
			}
		}
		if isOurDNS(cur) {
			continue
		}
		if err := api.Set(svc, harborDNSServers); err != nil {
			errs = append(errs, err)
			continue
		}
		changed = true
	}
	return changed, errors.Join(errs...)
}

// restoreMacDNS puts back the recorded servers of every service in `existing`
// (all services, enabled or not) and forgets recorded services that no longer
// exist. A service still pointing at Harbor without a record goes back to
// automatic DNS, so no state leaves the loopback address behind. Entries that
// could not be restored stay recorded for the next attempt.
func restoreMacDNS(api macDNSAPI, statePath string, existing []string) (changed bool, err error) {
	state := loadMacDNSState(statePath)
	var errs []error
	names := make([]string, 0, len(state.Services))
	for svc := range state.Services {
		names = append(names, svc)
	}
	sort.Strings(names)
	for _, svc := range names {
		if !slices.Contains(existing, svc) {
			delete(state.Services, svc)
			continue
		}
		if err := api.Set(svc, state.Services[svc]); err != nil {
			errs = append(errs, err)
			continue
		}
		delete(state.Services, svc)
		changed = true
	}
	for _, svc := range existing {
		if _, pending := state.Services[svc]; pending {
			continue
		}
		cur, err := api.Current(svc)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !isOurDNS(cur) {
			continue
		}
		if err := api.Set(svc, nil); err != nil {
			errs = append(errs, err)
			continue
		}
		changed = true
	}
	switch {
	case len(state.Services) == 0 && len(errs) == 0:
		if err := os.Remove(statePath); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	default:
		if err := saveMacDNSState(statePath, state); err != nil {
			errs = append(errs, err)
		}
	}
	return changed, errors.Join(errs...)
}

// macDNSOK is true when every service uses Harbor's servers and there is one.
func macDNSOK(api macDNSAPI, services []string) bool {
	if len(services) == 0 {
		return false
	}
	for _, svc := range services {
		cur, err := api.Current(svc)
		if err != nil || !isOurDNS(cur) {
			return false
		}
	}
	return true
}

// parseAllNetworkServices returns every network service name from
// `networksetup -listallnetworkservices`, disabled ones (marked with an
// asterisk) included.
func parseAllNetworkServices(out string) []string {
	var services []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "An asterisk") {
			continue
		}
		services = append(services, strings.TrimPrefix(line, "*"))
	}
	return services
}

// parseHardwarePorts maps a hardware port name to its device
// (Wi-Fi -> en0) from `networksetup -listallhardwareports`. Service names
// normally equal the port name.
func parseHardwarePorts(out string) map[string]string {
	ports := map[string]string{}
	port := ""
	for _, line := range strings.Split(out, "\n") {
		key, val, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		switch strings.TrimSpace(key) {
		case "Hardware Port":
			port = val
		case "Device":
			if port != "" && val != "" {
				ports[port] = val
			}
			port = ""
		}
	}
	return ports
}

// parseDHCPDNS reads `ipconfig getoption <device> domain_name_server`: the
// addresses the DHCP server handed out, separated by whitespace or commas.
func parseDHCPDNS(out string) []netip.Addr {
	var addrs []netip.Addr
	for _, f := range strings.FieldsFunc(out, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r' }) {
		if a, err := netip.ParseAddr(f); err == nil {
			addrs = append(addrs, a)
		}
	}
	return addrs
}

// parseScutilNameservers reads the default resolvers of `scutil --dns`: the
// nameservers of resolver blocks that do not belong to one domain (VPN or
// multicast DNS blocks do), up to the scoped-query section.
func parseScutilNameservers(out string) []netip.Addr {
	var addrs, block []netip.Addr
	hasDomain := false
	flush := func() {
		if !hasDomain {
			addrs = append(addrs, block...)
		}
		block, hasDomain = nil, false
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "DNS configuration (for scoped") {
			break
		}
		if strings.HasPrefix(line, "resolver #") {
			flush()
			continue
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		switch {
		case key == "domain":
			hasDomain = true
		case strings.HasPrefix(key, "nameserver["):
			if a, err := netip.ParseAddr(strings.TrimSpace(val)); err == nil {
				block = append(block, a)
			}
		}
	}
	flush()
	return addrs
}
