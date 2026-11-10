package platform

import "slices"

// Windows sends every name lookup to the resolvers in the Name Resolution
// Policy Table (NRPT) rule that matches the name. One rule for "." matches
// every name and names Harbor's filter as the resolver, so adapter settings,
// including the DHCP-provided servers the filter forwards to, stay untouched.
//
// Rule layout (MS-GPNRPT, registry transport), one key per rule:
//
//	Name              REG_MULTI_SZ  "."  (matches every name)
//	GenericDNSServers REG_SZ        "127.0.0.1;::1"
//	ConfigOptions     REG_DWORD     0x8  (only the generic DNS server option is present)
//	Version           REG_DWORD     1    (the only version the specification defines)
//
// The rule is written under the Group Policy key, which the DNS Client reads
// first and which it never cleans up on its own, and under the local key that
// Add-DnsClientNrptRule uses. Harbor's rule has a fixed key name, so undoing it
// removes exactly that key and nothing else: rules of other products stay.
const (
	nrptPolicyBase = `SOFTWARE\Policies\Microsoft\Windows NT\DNSClient\DnsPolicyConfig`
	nrptLocalBase  = `SYSTEM\CurrentControlSet\Services\Dnscache\Parameters\DnsPolicyConfig`
	nrptRuleID     = `{E6C1F0D2-8B47-4A39-9D5E-3A7B21C4F8A6}`

	nrptConfigGenericDNS = 0x8
	nrptRuleVersion      = 1
)

type nrptRule struct {
	Names         []string
	Servers       string // semicolon separated
	ConfigOptions uint32
	Version       uint32
}

func harborNRPTRule() nrptRule {
	return nrptRule{
		Names:         []string{"."},
		Servers:       "127.0.0.1;::1",
		ConfigOptions: nrptConfigGenericDNS,
		Version:       nrptRuleVersion,
	}
}

func (r nrptRule) equal(o nrptRule) bool {
	return slices.Equal(r.Names, o.Names) && r.Servers == o.Servers &&
		r.ConfigOptions == o.ConfigOptions && r.Version == o.Version
}

// nrptRuleKeys are the registry keys (under HKEY_LOCAL_MACHINE) that hold
// Harbor's rule.
func nrptRuleKeys() []string {
	return []string{nrptPolicyBase + `\` + nrptRuleID, nrptLocalBase + `\` + nrptRuleID}
}

// nrptStore reads and writes rule keys. A value that is missing or has the
// wrong type reads as its zero value, so a damaged rule never equals Harbor's.
type nrptStore interface {
	Get(key string) (rule nrptRule, found bool, err error)
	Set(key string, rule nrptRule) error
	DeleteKey(key string) (existed bool, err error)
	DeleteKeyIfEmpty(key string) error
}

// applyNRPT writes Harbor's rule to every key where it is missing or differs
// and reports whether anything was written. With the rule in place it only reads.
func applyNRPT(s nrptStore) (changed bool, err error) {
	want := harborNRPTRule()
	for _, key := range nrptRuleKeys() {
		got, found, err := s.Get(key)
		if err != nil {
			return changed, err
		}
		if found && got.equal(want) {
			continue
		}
		if err := s.Set(key, want); err != nil {
			return changed, err
		}
		changed = true
	}
	return changed, nil
}

// nrptApplied reports whether Harbor's rule is present and correct everywhere.
func nrptApplied(s nrptStore) bool {
	want := harborNRPTRule()
	for _, key := range nrptRuleKeys() {
		got, found, err := s.Get(key)
		if err != nil || !found || !got.equal(want) {
			return false
		}
	}
	return true
}

// removeNRPT deletes Harbor's rule keys and reports whether any existed. The
// Group Policy parent key is removed when that leaves it empty: an empty
// DnsPolicyConfig key there makes Windows ignore all local rules.
func removeNRPT(s nrptStore) (removed bool, err error) {
	var firstErr error
	for _, key := range nrptRuleKeys() {
		existed, err := s.DeleteKey(key)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		removed = removed || existed
	}
	if removed {
		if err := s.DeleteKeyIfEmpty(nrptPolicyBase); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return removed, firstErr
}
