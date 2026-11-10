// Package state holds what the agent services share: the current policy with
// its category lists (cached on disk so enforcement survives offline starts),
// and the cached identity of whoever is at the console.
package state

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"harbor/internal/policy"
	"harbor/internal/proto"
)

// Emitter receives agent events. The spool implements it.
type Emitter interface {
	Emit(kind, user string, data any)
}

const (
	policyFile = "policy.json"
	listsDir   = "lists"
)

var categoryName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

// ListEntry is a loaded category list and the hash it was fetched for.
type ListEntry struct {
	Hash string
	Set  *policy.HashSet
}

// Snapshot is an immutable view of the policy. Never mutate it.
type Snapshot struct {
	Policy *proto.Policy
	Engine *policy.Engine
	Loc    *time.Location
	Lists  map[string]ListEntry
}

// ProfileFor returns the profile monitoring the given OS user, or nil when the
// user is unknown or not monitored.
func (s *Snapshot) ProfileFor(user string) *proto.Profile {
	if user == "" {
		return nil
	}
	id := s.Policy.Accounts[user]
	if id == "" {
		return nil
	}
	return s.Policy.Profiles[id]
}

// In converts t to the policy time zone.
func (s *Snapshot) In(t time.Time) time.Time { return t.In(s.Loc) }

// Store keeps the current Snapshot and persists it.
type Store struct {
	dir string

	mu   sync.RWMutex
	snap *Snapshot

	subMu sync.Mutex
	subs  []chan struct{}
}

// NewStore loads the cached policy from dir if one exists. With no cache the
// snapshot is empty, which means nobody is monitored.
func NewStore(dir string) *Store {
	s := &Store{dir: dir, snap: build(&proto.Policy{Rev: 0, TZ: "UTC"}, nil)}
	b, err := os.ReadFile(filepath.Join(dir, policyFile))
	if err != nil {
		return s
	}
	var p proto.Policy
	if err := json.Unmarshal(b, &p); err != nil {
		slog.Warn("policy cache unreadable, ignoring", "err", err)
		return s
	}
	lists := make(map[string]ListEntry, len(p.Lists))
	for cat, info := range p.Lists {
		if !categoryName.MatchString(cat) {
			continue
		}
		lb, err := os.ReadFile(filepath.Join(dir, listsDir, cat+".bin"))
		if err != nil {
			slog.Warn("cached category list missing", "category", cat)
			continue
		}
		lists[cat] = ListEntry{Hash: info.Hash, Set: policy.HashSetFromBytes(lb)}
	}
	s.snap = build(&p, lists)
	return s
}

func build(p *proto.Policy, lists map[string]ListEntry) *Snapshot {
	if p.Accounts == nil {
		p.Accounts = map[string]string{}
	}
	if p.Profiles == nil {
		p.Profiles = map[string]*proto.Profile{}
	}
	loc, err := time.LoadLocation(p.TZ)
	if err != nil || p.TZ == "" {
		if p.TZ != "" {
			slog.Warn("unknown policy time zone, using local time", "tz", p.TZ)
		}
		loc = time.Local
	}
	sets := make(map[string]*policy.HashSet, len(lists))
	for c, e := range lists {
		sets[c] = e.Set
	}
	return &Snapshot{Policy: p, Engine: &policy.Engine{Lists: sets}, Loc: loc, Lists: lists}
}

// Snapshot returns the current policy view.
func (s *Store) Snapshot() *Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snap
}

// Rev is the revision of the current policy, 0 when none was ever received.
func (s *Store) Rev() int64 { return s.Snapshot().Policy.Rev }

// Set installs a new policy with its lists, writes the cache and wakes
// subscribers. Lists for categories not named by the policy are dropped.
func (s *Store) Set(p *proto.Policy, lists map[string]ListEntry) error {
	used := make(map[string]ListEntry, len(p.Lists))
	for cat := range p.Lists {
		if !categoryName.MatchString(cat) {
			return errors.New("policy names an invalid category: " + cat)
		}
		if e, ok := lists[cat]; ok {
			used[cat] = e
		}
	}
	if err := s.persist(p, used); err != nil {
		return err
	}
	snap := build(p, used)
	s.mu.Lock()
	s.snap = snap
	s.mu.Unlock()

	s.subMu.Lock()
	for _, c := range s.subs {
		select {
		case c <- struct{}{}:
		default:
		}
	}
	s.subMu.Unlock()
	return nil
}

func (s *Store) persist(p *proto.Policy, lists map[string]ListEntry) error {
	if err := os.MkdirAll(filepath.Join(s.dir, listsDir), 0o700); err != nil {
		return err
	}
	for cat, e := range lists {
		if err := writeAtomic(filepath.Join(s.dir, listsDir, cat+".bin"), e.Set.Bytes()); err != nil {
			return err
		}
	}
	if old, err := os.ReadDir(filepath.Join(s.dir, listsDir)); err == nil {
		for _, f := range old {
			cat := f.Name()
			if len(cat) > 4 && cat[len(cat)-4:] == ".bin" {
				if _, ok := lists[cat[:len(cat)-4]]; !ok {
					os.Remove(filepath.Join(s.dir, listsDir, cat))
				}
			}
		}
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(s.dir, policyFile), b)
}

func writeAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Subscribe returns a channel that receives a value after every policy change.
// Signals are coalesced, so a slow reader sees at most one pending value.
func (s *Store) Subscribe() <-chan struct{} {
	c := make(chan struct{}, 1)
	s.subMu.Lock()
	s.subs = append(s.subs, c)
	s.subMu.Unlock()
	return c
}
