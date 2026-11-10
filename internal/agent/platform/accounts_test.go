package platform

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"harbor/internal/proto"
)

func TestMergeAccountsAddsOnlyAccountsWithoutSession(t *testing.T) {
	signedIn := []proto.Session{
		{User: "zoe", State: "active", Since: 5, Admin: true},
		{User: "mia", State: "disconnected", Since: 3},
	}
	local := []localAccount{
		{Name: "mia"}, {Name: "zed"}, {Name: "alex", Admin: true}, {Name: "zoe"}, {Name: ""}, {Name: "zed"},
	}
	want := []proto.Session{
		{User: "zoe", State: "active", Since: 5, Admin: true},
		{User: "mia", State: "disconnected", Since: 3},
		{User: "alex", State: "disconnected", Admin: true},
		{User: "zed", State: "disconnected"},
	}
	if got := mergeAccounts(signedIn, local); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	if got := mergeAccounts(nil, nil); got == nil || len(got) != 0 {
		t.Fatalf("empty merge must give an empty slice: %#v", got)
	}
}

func TestGroupGrantsAdmin(t *testing.T) {
	cases := []struct {
		name  string
		attrs uint32
		want  bool
	}{
		{"elevated or no UAC: enabled", 0x7, true},
		{"limited token of an administrator: deny only", 0x10, true},
		{"present but neither enabled nor deny only", 0x1, false},
		{"nothing", 0, false},
	}
	for _, c := range cases {
		if got := groupGrantsAdmin(c.attrs); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}

func TestBuiltinAccountsAndGroupNames(t *testing.T) {
	for name, want := range map[string]bool{"DefaultAccount": true, "wdagutilityaccount": true, "defaultuser0": true, "mia": false} {
		if got := isBuiltinAccount(name); got != want {
			t.Errorf("isBuiltinAccount(%q) = %v", name, got)
		}
	}
	if !groupNamed([]string{"Users", "Administratoren"}, "administratoren") || groupNamed([]string{"Users"}, "Administrators") {
		t.Error("groupNamed must compare case-insensitively and exactly")
	}
}

func TestTTLCacheKeepsSuccessAndRetriesFailure(t *testing.T) {
	now := time.Unix(1000, 0)
	c := ttlCache[int]{ttl: 30 * time.Second, now: func() time.Time { return now }}
	calls := 0
	load := func() (int, error) { calls++; return calls, nil }

	if v, _ := c.get(load); v != 1 {
		t.Fatalf("first = %d", v)
	}
	now = now.Add(29 * time.Second)
	if v, _ := c.get(load); v != 1 || calls != 1 {
		t.Fatalf("fresh value must be reused: v=%d calls=%d", v, calls)
	}
	now = now.Add(2 * time.Second)
	if v, _ := c.get(load); v != 2 {
		t.Fatalf("stale value must be reloaded: %d", v)
	}

	now = now.Add(time.Minute)
	boom := errors.New("boom")
	if _, err := c.get(func() (int, error) { return 0, boom }); !errors.Is(err, boom) {
		t.Fatalf("error = %v", err)
	}
	if v, err := c.get(load); err != nil || v != 3 {
		t.Fatalf("a failure must not be cached: v=%d err=%v", v, err)
	}
}

func TestIssueFlag(t *testing.T) {
	var f issueFlag
	if f.message() != "" {
		t.Fatal("no issue at start")
	}
	f.set(true, errors.New("denied"))
	f.set(true, errors.New("denied again"))
	if f.message() != adminIssueText {
		t.Fatalf("message = %q", f.message())
	}
	f.set(false, nil)
	if f.message() != "" {
		t.Fatal("issue must clear once the check works")
	}
}
