package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"

	"harbor/internal/lists"
	"harbor/internal/proto"
)

// ---------------------------------------------------------------- compiled lists

type compiledList struct {
	hash  string
	count int
	gz    []byte // gzip of the wire form (sorted little-endian FNV-1a hashes)
}

// listCache keeps the compiled form of each category (built-in domains plus
// the imported ones). It is rebuilt lazily after invalidate.
type listCache struct {
	store   *Store
	builtin map[string][]string

	mu sync.Mutex
	m  map[string]*compiledList
}

func newListCache(st *Store) *listCache {
	return &listCache{store: st, builtin: lists.Builtin(), m: map[string]*compiledList{}}
}

// categoryDomains is the union of built-in and imported domains, sorted and unique.
func (c *listCache) categoryDomains(ctx context.Context, name string) ([]string, error) {
	imp, _, err := c.store.ImportedCategory(ctx, name)
	if err != nil {
		return nil, err
	}
	all := make([]string, 0, len(c.builtin[name])+len(imp.Domains))
	all = append(all, c.builtin[name]...)
	all = append(all, imp.Domains...)
	slices.Sort(all)
	return slices.Compact(all), nil
}

func (c *listCache) get(ctx context.Context, name string) (*compiledList, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if l, ok := c.m[name]; ok {
		return l, nil
	}
	domains, err := c.categoryDomains(ctx, name)
	if err != nil {
		return nil, err
	}
	b, hash, count := lists.Compile(domains)
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(b); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	l := &compiledList{hash: hash, count: count, gz: buf.Bytes()}
	c.m[name] = l
	return l, nil
}

func (c *listCache) invalidate(name string) {
	c.mu.Lock()
	delete(c.m, name)
	c.mu.Unlock()
}

// ---------------------------------------------------------------- policy

// compilePolicy builds the policy for one device: the accounts mapped to a
// profile, those profiles with their active grants, and only the lists those
// profiles use. The revision is read first so a concurrent change can only
// make the result newer than its revision, never older.
func (s *Server) compilePolicy(ctx context.Context, deviceID string) (*proto.Policy, error) {
	rev, err := s.store.Rev(ctx)
	if err != nil {
		return nil, err
	}
	g, err := s.store.General(ctx)
	if err != nil {
		return nil, err
	}
	accounts, err := s.store.AccountProfiles(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	all, err := s.store.Profiles(ctx, s.now())
	if err != nil {
		return nil, err
	}
	ps, err := s.packs.get(ctx)
	if err != nil {
		return nil, err
	}
	pol := &proto.Policy{
		Rev:      rev,
		TZ:       g.Timezone,
		Accounts: accounts,
		Profiles: map[string]*proto.Profile{},
		Lists:    map[string]proto.ListInfo{},
		Settings: proto.DeviceSettings{InspectAllHTTPS: g.InspectAllHTTPS},
	}
	referenced := map[string]bool{}
	for _, pid := range accounts {
		referenced[pid] = true
	}
	var cats []string
	for _, p := range all {
		if !referenced[p.ID] {
			continue
		}
		pp := p.Profile
		pp.BlockKeywords, pp.AlertKeywords = ps.merged(p)
		pp.KeywordPacks = nil // agents get the merged words only
		pol.Profiles[p.ID] = &pp
		for _, c := range slices.Concat(p.Categories, p.AskCategories) {
			if !slices.Contains(cats, c) {
				cats = append(cats, c)
			}
		}
	}
	for _, c := range cats {
		l, err := s.lists.get(ctx, c)
		if err != nil {
			return nil, err
		}
		pol.Lists[c] = proto.ListInfo{Hash: l.hash, Count: l.count}
	}
	return pol, nil
}

// policyScope says which agents a policy change concerns.
type policyScope struct {
	All      bool     // every connected agent (settings, block lists)
	Profiles []string // agents with an account mapped to any of these children
	Devices  []string // these devices directly
}

// policyChanged bumps the global revision and tells the affected connected
// agents to refetch. It also tells phones that the profiles changed.
func (s *Server) policyChanged(ctx context.Context, sc policyScope) error {
	rev, err := s.store.BumpRev(ctx)
	if err != nil {
		return err
	}
	targets := map[string]struct{}{}
	if sc.All {
		for _, id := range s.hub.ids() {
			targets[id] = struct{}{}
		}
	} else {
		for _, id := range sc.Devices {
			targets[id] = struct{}{}
		}
		mapped, err := s.store.DevicesForProfiles(ctx, sc.Profiles)
		if err != nil {
			return err
		}
		for _, id := range mapped {
			targets[id] = struct{}{}
		}
	}
	for id := range targets {
		s.hub.send(id, proto.MsgPolicy, proto.PolicyNotice{Rev: rev})
	}
	for _, p := range sc.Profiles {
		s.sse.publish("profile", map[string]string{"id": p})
	}
	return nil
}

func etagMatches(header, etag string) bool {
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimPrefix(strings.TrimSpace(part), "W/")
		if part == etag || part == "*" {
			return true
		}
	}
	return false
}

func (s *Server) handleAgentPolicy(w http.ResponseWriter, r *http.Request, d *Device) error {
	rev, err := s.store.Rev(r.Context())
	if err != nil {
		return err
	}
	etag := `"` + strconv.FormatInt(rev, 10) + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-cache")
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	pol, err := s.compilePolicy(r.Context(), d.ID)
	if err != nil {
		return err
	}
	w.Header().Set("ETag", `"`+strconv.FormatInt(pol.Rev, 10)+`"`)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(pol)
	return nil
}

func (s *Server) handleAgentList(w http.ResponseWriter, r *http.Request, _ *Device) error {
	name := r.PathValue("category")
	if !isCategory(name) {
		return errNotFound
	}
	l, err := s.lists.get(r.Context(), name)
	if err != nil {
		return err
	}
	etag := `"` + l.hash + `"`
	h := w.Header()
	h.Set("ETag", etag)
	h.Set("Cache-Control", "no-cache")
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Encoding", "gzip")
	h.Set("Content-Length", strconv.Itoa(len(l.gz)))
	_, _ = w.Write(l.gz)
	return nil
}
