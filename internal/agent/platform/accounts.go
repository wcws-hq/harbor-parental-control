package platform

import (
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"harbor/internal/proto"
)

// adminIssueText is shown to the parent when the agent cannot tell which
// accounts are administrators. Such accounts are treated as standard accounts,
// so they stay monitored.
const adminIssueText = "Cannot tell which accounts are administrators; those accounts are monitored"

// directoryCache is how long the list of local accounts and administrators is
// reused. Sessions is read every couple of seconds; accounts change rarely.
const directoryCache = 30 * time.Second

// Group attributes in a Windows access token (SE_GROUP_*).
const (
	groupEnabled     = 0x00000004
	groupUseDenyOnly = 0x00000010
)

// groupGrantsAdmin reports whether a token's Administrators entry means the
// person is an administrator. Enabled is an elevated token or one without UAC.
// Deny-only is the limited token of an administrator.
func groupGrantsAdmin(attrs uint32) bool {
	return attrs&(groupEnabled|groupUseDenyOnly) != 0
}

// windowsBuiltinAccounts are accounts Windows creates for itself. They are not
// people, whether or not they are enabled.
var windowsBuiltinAccounts = map[string]bool{
	"defaultaccount":     true,
	"wdagutilityaccount": true,
	"defaultuser0":       true,
}

func isBuiltinAccount(name string) bool { return windowsBuiltinAccounts[strings.ToLower(name)] }

// groupNamed reports whether groups contains name, ignoring case.
func groupNamed(groups []string, name string) bool {
	return slices.ContainsFunc(groups, func(g string) bool { return strings.EqualFold(g, name) })
}

// localAccount is an account that can sign in to the computer.
type localAccount struct {
	Name  string // lowercase, no domain
	Admin bool
}

// mergeAccounts adds the local accounts that have no session yet to the
// signed-in sessions. They are reported as disconnected with an unknown start
// time, so the parent can see them before their first sign-in. The result is
// the signed-in sessions in their given order followed by the others sorted by
// name.
func mergeAccounts(signedIn []proto.Session, local []localAccount) []proto.Session {
	out := append(make([]proto.Session, 0, len(signedIn)+len(local)), signedIn...)
	have := make(map[string]bool, len(signedIn))
	for _, s := range signedIn {
		have[s.User] = true
	}
	var rest []proto.Session
	for _, a := range local {
		if a.Name == "" || have[a.Name] {
			continue
		}
		have[a.Name] = true
		rest = append(rest, proto.Session{User: a.Name, State: "disconnected", Admin: a.Admin})
	}
	slices.SortFunc(rest, func(a, b proto.Session) int { return strings.Compare(a.User, b.User) })
	return append(out, rest...)
}

// ttlCache keeps the result of an expensive OS query for a while. Only
// successful results are kept, so a failing query is retried on the next call.
type ttlCache[T any] struct {
	ttl time.Duration
	now func() time.Time

	mu sync.Mutex
	at time.Time
	v  T
	ok bool
}

func (c *ttlCache[T]) get(load func() (T, error)) (T, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now
	if c.now != nil {
		now = c.now
	}
	if c.ok && now().Sub(c.at) < c.ttl {
		return c.v, nil
	}
	v, err := load()
	if err != nil {
		var zero T
		return zero, err
	}
	c.v, c.at, c.ok = v, now(), true
	return v, nil
}

// issueFlag remembers whether the administrator check failed. The change is
// logged once, and the parent sees one health issue rather than one per account.
type issueFlag struct {
	mu     sync.Mutex
	failed bool
}

func (f *issueFlag) set(failed bool, why error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if failed && !f.failed {
		slog.Warn("cannot tell which accounts are administrators", "err", why)
	}
	if !failed && f.failed {
		slog.Info("administrator check works again")
	}
	f.failed = failed
}

func (f *issueFlag) message() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failed {
		return adminIssueText
	}
	return ""
}
