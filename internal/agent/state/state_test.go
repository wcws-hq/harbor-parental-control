package state

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"harbor/internal/policy"
	"harbor/internal/proto"
)

func pol(rev int64) *proto.Policy {
	return &proto.Policy{
		Rev: rev, TZ: "America/Toronto",
		Accounts: map[string]string{"kid": "p1", "ghost": ""},
		Profiles: map[string]*proto.Profile{"p1": {ID: "p1", Name: "Kid", Categories: []string{"adult"}}},
		Lists:    map[string]proto.ListInfo{"adult": {Hash: "abc", Count: 1}},
	}
}

func lists() map[string]ListEntry {
	return map[string]ListEntry{"adult": {Hash: "abc", Set: policy.NewHashSet([]string{"bad.example"})}}
}

func TestEmptyStoreMonitorsNobody(t *testing.T) {
	s := NewStore(t.TempDir())
	snap := s.Snapshot()
	if s.Rev() != 0 || snap.ProfileFor("kid") != nil || snap.Loc == nil {
		t.Fatal("empty store must be a safe default")
	}
}

func TestSetPersistsAndReloads(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	sub := s.Subscribe()
	if err := s.Set(pol(4), lists()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sub:
	default:
		t.Fatal("subscriber not woken")
	}
	snap := s.Snapshot()
	if snap.ProfileFor("kid") == nil || snap.ProfileFor("ghost") != nil || snap.ProfileFor("") != nil || snap.ProfileFor("other") != nil {
		t.Fatal("account mapping wrong")
	}
	if snap.Loc.String() != "America/Toronto" {
		t.Fatalf("loc = %v", snap.Loc)
	}

	again := NewStore(dir)
	if again.Rev() != 4 {
		t.Fatalf("rev after reload = %d", again.Rev())
	}
	snap = again.Snapshot()
	d := snap.Engine.Decide(snap.ProfileFor("kid"), "bad.example", policy.Navigation, time.Now())
	if d.Action != policy.Block {
		t.Fatalf("reloaded list not applied: %+v", d)
	}
	if snap.Lists["adult"].Hash != "abc" {
		t.Fatal("list hash lost")
	}
}

func TestListsNoLongerUsedAreRemoved(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	s.Set(pol(1), lists())
	p := pol(2)
	p.Lists = nil
	if err := s.Set(p, lists()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "lists", "adult.bin")); !os.IsNotExist(err) {
		t.Fatalf("unused list kept on disk: %v", err)
	}
}

func TestRejectsPathLikeCategoryNames(t *testing.T) {
	s := NewStore(t.TempDir())
	p := pol(1)
	p.Lists = map[string]proto.ListInfo{"../../evil": {Hash: "x"}}
	if err := s.Set(p, nil); err == nil {
		t.Fatal("path traversal category accepted")
	}
	if s.Rev() != 0 {
		t.Fatal("rejected policy was installed")
	}
}

func TestCorruptCacheIsIgnored(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "policy.json"), []byte("{broken"), 0o600)
	s := NewStore(dir)
	if s.Rev() != 0 {
		t.Fatal("corrupt cache was used")
	}
}

func TestBadTimeZoneFallsBackToLocal(t *testing.T) {
	s := NewStore(t.TempDir())
	p := pol(1)
	p.TZ = "Mars/Olympus"
	if err := s.Set(p, lists()); err != nil {
		t.Fatal(err)
	}
	if s.Snapshot().Loc != time.Local {
		t.Fatal("unknown zone must fall back to local time")
	}
}

type fakeSessions struct {
	user string
	err  error
	ss   []proto.Session
}

func (f *fakeSessions) ActiveUser() (string, error)        { return f.user, f.err }
func (f *fakeSessions) Sessions() ([]proto.Session, error) { return f.ss, f.err }

func TestIdentityKeepsLastKnownOnError(t *testing.T) {
	f := &fakeSessions{user: "kid", ss: []proto.Session{{User: "kid", State: "active"}}}
	id := NewIdentity(f)
	if id.Active() != "kid" || len(id.Sessions()) != 1 {
		t.Fatal("initial read")
	}
	f.user, f.ss = "parent", nil
	id.Refresh()
	if id.Active() != "parent" || len(id.Sessions()) != 0 {
		t.Fatal("change not picked up")
	}
	f.user, f.err = "", os.ErrInvalid
	id.Refresh()
	if id.Active() != "parent" {
		t.Fatal("a failed read must not erase who is at the console")
	}
}
