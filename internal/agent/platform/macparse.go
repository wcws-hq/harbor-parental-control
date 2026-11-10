package platform

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Parsers for the text output of macOS command line tools. They are kept free
// of any OS call so they are tested on every platform.

// parseNetworkServices returns the enabled network service names from
// `networksetup -listallnetworkservices`. Disabled services are prefixed with
// an asterisk, and the first line is an explanation.
func parseNetworkServices(out string) []string {
	var services []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "An asterisk") || strings.HasPrefix(line, "*") {
			continue
		}
		services = append(services, line)
	}
	return services
}

type proxyInfo struct {
	enabled bool
	server  string
	port    int
}

// parseProxyInfo reads `networksetup -getwebproxy` or `-getsecurewebproxy`.
func parseProxyInfo(out string) proxyInfo {
	var p proxyInfo
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "Enabled":
			p.enabled = strings.EqualFold(v, "yes")
		case "Server":
			p.server = v
		case "Port":
			p.port, _ = strconv.Atoi(v)
		}
	}
	return p
}

var pfTokenRe = regexp.MustCompile(`Token\s*:\s*(\d+)`)

// parsePfToken extracts the enable reference token printed by `pfctl -E`.
func parsePfToken(out string) string {
	m := pfTokenRe.FindStringSubmatch(out)
	if m == nil {
		return ""
	}
	return m[1]
}

var securityHashRe = regexp.MustCompile(`SHA-1 hash:\s*([0-9A-Fa-f]{40})`)

// parseSecurityHashes returns the upper-case SHA-1 hashes printed by
// `security find-certificate -a -Z`.
func parseSecurityHashes(out string) map[string]bool {
	hashes := map[string]bool{}
	for _, m := range securityHashRe.FindAllStringSubmatch(out, -1) {
		hashes[strings.ToUpper(m[1])] = true
	}
	return hashes
}

// parseLoginWindowUIDs returns the user ids that own a loginwindow process in
// `ps -Axo uid=,comm=` output. Every logged in graphical session, including
// ones switched away from with Fast User Switching, has one.
func parseLoginWindowUIDs(out string) []int {
	seen := map[int]bool{}
	var uids []int
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		comm := strings.Join(f[1:], " ")
		if comm != "loginwindow" && !strings.HasSuffix(comm, "/loginwindow") {
			continue
		}
		uid, err := strconv.Atoi(f[0])
		if err != nil || uid < 500 || seen[uid] {
			continue
		}
		seen[uid] = true
		uids = append(uids, uid)
	}
	return uids
}

var dsclColumnsRe = regexp.MustCompile(`^(.*\S)\s+(\S+)$`)

// parseDsclList returns name -> value from `dscl . -list /Users <attribute>`,
// which prints one "name   value" line per record.
func parseDsclList(out string) map[string]string {
	values := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if m := dsclColumnsRe.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			values[m[1]] = m[2]
		}
	}
	return values
}

// parseGroupMembers returns the lowercase member names in
// `dscl . -read /Groups/<group> GroupMembership` output. A long member list may
// continue on the next line.
func parseGroupMembers(out string) map[string]bool {
	members := map[string]bool{}
	_, list, found := strings.Cut(out, "GroupMembership:")
	if !found {
		return members
	}
	for _, name := range strings.Fields(list) {
		members[strings.ToLower(name)] = true
	}
	return members
}

// macLoginShellOff are the shells given to accounts that cannot sign in.
var macLoginShellOff = map[string]bool{"/usr/bin/false": true, "/sbin/nologin": true, "/usr/sbin/nologin": true}

// macLocalAccounts picks the accounts a person can sign in with: user ids from
// 500 up, no underscore names and no disabled login shell.
func macLocalAccounts(uids, shells map[string]string, admins map[string]bool) []localAccount {
	var out []localAccount
	for name, uid := range uids {
		n, err := strconv.Atoi(uid)
		lower := strings.ToLower(name)
		if err != nil || n < 500 || lower == "" || lower[0] == '_' || macLoginShellOff[shells[name]] {
			continue
		}
		out = append(out, localAccount{Name: lower, Admin: admins[lower]})
	}
	slices.SortFunc(out, func(a, b localAccount) int { return strings.Compare(a.Name, b.Name) })
	return out
}
