//go:build windows

package platform

import (
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const dnscacheService = "Dnscache"

// nrptRegistry is the nrptStore over HKEY_LOCAL_MACHINE.
type nrptRegistry struct{}

// missingValue is true for the errors a damaged or absent value gives. They read
// as the zero value so the rule is rewritten rather than the call failing.
func missingValue(err error) bool {
	return errors.Is(err, registry.ErrNotExist) || errors.Is(err, registry.ErrUnexpectedType)
}

func (nrptRegistry) Get(key string) (nrptRule, bool, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, key, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nrptRule{}, false, nil
	}
	if err != nil {
		return nrptRule{}, false, err
	}
	defer k.Close()
	var r nrptRule
	if r.Names, _, err = k.GetStringsValue("Name"); err != nil && !missingValue(err) {
		return nrptRule{}, false, err
	}
	if r.Servers, _, err = k.GetStringValue("GenericDNSServers"); err != nil && !missingValue(err) {
		return nrptRule{}, false, err
	}
	for name, dst := range map[string]*uint32{"ConfigOptions": &r.ConfigOptions, "Version": &r.Version} {
		v, _, err := k.GetIntegerValue(name)
		if err != nil && !missingValue(err) {
			return nrptRule{}, false, err
		}
		*dst = uint32(v)
	}
	return r, true, nil
}

func (nrptRegistry) Set(key string, r nrptRule) error {
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, key, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return errors.Join(
		k.SetStringsValue("Name", r.Names),
		k.SetStringValue("GenericDNSServers", r.Servers),
		k.SetDWordValue("ConfigOptions", r.ConfigOptions),
		k.SetDWordValue("Version", r.Version),
	)
}

func (nrptRegistry) DeleteKey(key string) (bool, error) {
	err := registry.DeleteKey(registry.LOCAL_MACHINE, key)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (nrptRegistry) DeleteKeyIfEmpty(key string) error {
	return hklmStore{}.DeleteKeyIfEmpty(key)
}

// withDnscache opens the DNS Client service with only the access fn needs. The
// service refuses full access even to SYSTEM.
func withDnscache(access uint32, fn func(h windows.Handle) error) error {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return fmt.Errorf("opening the service manager: %w", err)
	}
	defer windows.CloseServiceHandle(scm)
	name, err := windows.UTF16PtrFromString(dnscacheService)
	if err != nil {
		return err
	}
	h, err := windows.OpenService(scm, name, access)
	if err != nil {
		return fmt.Errorf("opening the %s service: %w", dnscacheService, err)
	}
	defer windows.CloseServiceHandle(h)
	return fn(h)
}

func dnscacheRunning() bool {
	running := false
	err := withDnscache(windows.SERVICE_QUERY_STATUS, func(h windows.Handle) error {
		var st windows.SERVICE_STATUS
		if err := windows.QueryServiceStatus(h, &st); err != nil {
			return err
		}
		running = st.CurrentState == windows.SERVICE_RUNNING
		return nil
	})
	return err == nil && running
}

// refreshDNSClient makes the DNS Client service re-read its policy table, which
// it otherwise keeps from the moment it started (`sc control dnscache
// paramchange`), then drops the answers it cached under the old rules.
func refreshDNSClient() error {
	paramChange := withDnscache(windows.SERVICE_PAUSE_CONTINUE, func(h windows.Handle) error {
		var st windows.SERVICE_STATUS
		return windows.ControlService(h, windows.SERVICE_CONTROL_PARAMCHANGE, &st)
	})
	_, flush := runCmd(system32("ipconfig.exe"), "/flushdns")
	return errors.Join(paramChange, flush)
}

// SetSystemDNS adds the catch-all rule that sends every lookup to the filter.
// With the rule already in place it only reads the registry.
func (winSystem) SetSystemDNS() error {
	changed, err := applyNRPT(nrptRegistry{})
	if changed {
		err = errors.Join(err, refreshDNSClient())
	}
	return err
}

// SystemDNSOK is true when Harbor's rule is intact and the DNS Client service,
// which enforces it, is running.
func (winSystem) SystemDNSOK() bool {
	return nrptApplied(nrptRegistry{}) && dnscacheRunning()
}

// RestoreSystemDNS removes Harbor's rule and nothing else.
func (winSystem) RestoreSystemDNS() error {
	removed, err := removeNRPT(nrptRegistry{})
	if removed {
		err = errors.Join(err, refreshDNSClient())
	}
	return err
}

func (s winSystem) upstreamCachePath() string { return filepath.Join(s.DataDir(), upstreamCacheFile) }

// UpstreamDNS returns the resolvers of the adapters that are up and have a
// gateway. The NRPT rule leaves adapter settings alone, so these are still the
// DHCP-provided or manually set servers. When none can be read the last good
// list is returned.
func (s winSystem) UpstreamDNS() ([]string, error) {
	adapters, err := adapterResolvers()
	up := rememberUpstream(s.upstreamCachePath(), upstreamFromAdapters(adapters))
	if len(up) == 0 && err != nil {
		return nil, err
	}
	return up, nil
}

// adapterResolvers reads the DNS servers of every connected adapter with a
// default gateway through GetAdaptersAddresses.
func adapterResolvers() ([]adapterDNS, error) {
	const flags = windows.GAA_FLAG_INCLUDE_GATEWAYS | windows.GAA_FLAG_SKIP_UNICAST |
		windows.GAA_FLAG_SKIP_ANYCAST | windows.GAA_FLAG_SKIP_MULTICAST
	size := uint32(16 * 1024)
	for range 4 {
		buf := make([]byte, size)
		first := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, first, &size)
		if errors.Is(err, windows.ERROR_BUFFER_OVERFLOW) {
			continue // size now holds the length needed; the list can also grow between calls
		}
		if err != nil {
			return nil, fmt.Errorf("GetAdaptersAddresses: %w", err)
		}
		var out []adapterDNS
		for aa := first; aa != nil; aa = aa.Next {
			if aa.OperStatus != windows.IfOperStatusUp || aa.IfType == windows.IF_TYPE_SOFTWARE_LOOPBACK || aa.FirstGatewayAddress == nil {
				continue
			}
			ad := adapterDNS{Metric: adapterMetric(aa.Ipv4Metric, aa.Ipv6Metric)}
			for d := aa.FirstDnsServerAddress; d != nil; d = d.Next {
				if a, ok := netip.AddrFromSlice(d.Address.IP()); ok {
					ad.Servers = append(ad.Servers, a)
				}
			}
			out = append(out, ad)
		}
		return out, nil
	}
	return nil, errors.New("GetAdaptersAddresses: the adapter list kept changing")
}
