//go:build darwin

package platform

import (
	"errors"
	"net/netip"
	"path/filepath"
	"strings"
)

const (
	scutilTool        = "/usr/sbin/scutil"
	ipconfigTool      = "/usr/sbin/ipconfig"
	dscacheutil       = "/usr/bin/dscacheutil"
	killallTool       = "/usr/bin/killall"
	networksetupEmpty = "Empty" // the value that clears a service's DNS servers
)

func (s darwinSystem) dnsStatePath() string { return filepath.Join(s.DataDir(), macDNSStateFile) }
func (s darwinSystem) upstreamCachePath() string {
	return filepath.Join(s.DataDir(), upstreamCacheFile)
}

// networksetupDNS is macDNSAPI over networksetup.
type networksetupDNS struct{}

func (networksetupDNS) Current(service string) ([]string, error) {
	out, err := runCmd(networksetup, "-getdnsservers", service)
	if err != nil {
		return nil, err
	}
	return parseDNSServers(string(out))
}

func (networksetupDNS) Set(service string, servers []string) error {
	args := []string{"-setdnsservers", service}
	if len(servers) == 0 {
		args = append(args, networksetupEmpty)
	} else {
		args = append(args, servers...)
	}
	_, err := runCmd(networksetup, args...)
	return err
}

// flushDNSCaches makes the resolver forget answers it got from the old servers.
func flushDNSCaches() error {
	_, err1 := runCmd(dscacheutil, "-flushcache")
	_, err2 := runCmd(killallTool, "-HUP", "mDNSResponder")
	return errors.Join(err1, err2)
}

// SetSystemDNS points every enabled network service at 127.0.0.1 and ::1. New
// services (a VPN, a Wi-Fi added later) are picked up on the next call. When
// everything is in place it only reads.
func (s darwinSystem) SetSystemDNS() error {
	services, err := listServices()
	if err != nil {
		return err
	}
	changed, applyErr := applyMacDNS(networksetupDNS{}, s.dnsStatePath(), services)
	if changed {
		applyErr = errors.Join(applyErr, flushDNSCaches())
	}
	return applyErr
}

func (s darwinSystem) SystemDNSOK() bool {
	services, err := listServices()
	return err == nil && macDNSOK(networksetupDNS{}, services)
}

// RestoreSystemDNS puts back the DNS servers each service had before Harbor.
func (s darwinSystem) RestoreSystemDNS() error {
	out, err := runCmd(networksetup, "-listallnetworkservices")
	if err != nil {
		return err
	}
	changed, restoreErr := restoreMacDNS(networksetupDNS{}, s.dnsStatePath(), parseAllNetworkServices(string(out)))
	if changed {
		restoreErr = errors.Join(restoreErr, flushDNSCaches())
	}
	return restoreErr
}

// UpstreamDNS lists the resolvers the Mac used before Harbor: the servers
// recorded as each service's original, the DHCP-provided ones for services
// that were on automatic DNS, then whatever the system currently reports.
// Harbor's own address is never in the list.
func (s darwinSystem) UpstreamDNS() ([]string, error) {
	return rememberUpstream(s.upstreamCachePath(), s.liveUpstream()), nil
}

func (s darwinSystem) liveUpstream() []string {
	var addrs []netip.Addr
	if services, err := listServices(); err == nil {
		state := loadMacDNSState(s.dnsStatePath())
		var ports map[string]string
		for _, svc := range services {
			orig, recorded := state.Services[svc]
			switch {
			case !recorded:
			case len(orig) > 0:
				for _, o := range orig {
					if a, err := netip.ParseAddr(o); err == nil {
						addrs = append(addrs, a)
					}
				}
			default:
				if ports == nil {
					ports = hardwarePorts()
				}
				addrs = append(addrs, dhcpDNS(ports[svc])...)
			}
		}
	}
	if up := filterUpstream(addrs); len(up) > 0 {
		return up
	}
	out, err := runCmd(scutilTool, "--dns")
	if err != nil {
		return nil
	}
	return filterUpstream(parseScutilNameservers(string(out)))
}

// hardwarePorts maps service names to device names; empty when unreadable.
func hardwarePorts() map[string]string {
	out, err := runCmd(networksetup, "-listallhardwareports")
	if err != nil {
		return map[string]string{}
	}
	return parseHardwarePorts(string(out))
}

// dhcpDNS returns the DNS servers the DHCP lease of device carries.
func dhcpDNS(device string) []netip.Addr {
	if device == "" || strings.HasPrefix(device, "-") {
		return nil
	}
	out, err := runCmd(ipconfigTool, "getoption", device, "domain_name_server")
	if err != nil {
		return nil
	}
	return parseDHCPDNS(string(out))
}
