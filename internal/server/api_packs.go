package server

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sync"
	"unicode/utf8"

	"harbor/internal/lists"
	"harbor/internal/proto"
)

// ---------------------------------------------------------------- effective packs

// packSet is the effective content of every word pack: the built-in words
// without the ones the parent removed, plus the ones the parent added.
type packSet struct {
	edits  map[string]packEdit // normalized edit of every edited pack
	words  map[string][]string // pack id -> sorted effective words
	owners map[string][]string // word -> ids of the packs that hold it, in catalog order
}

// normalizeEdit keeps only what still changes the built-in words: added words
// the pack does not already have and removed words it does have, sorted and
// without duplicates. A new Harbor version can make an old edit moot, for
// example when it starts shipping a word the parent had added.
func normalizeEdit(base []string, e packEdit) packEdit {
	var out packEdit
	for _, w := range e.Added {
		if _, ok := slices.BinarySearch(base, w); !ok {
			out.Added = append(out.Added, w)
		}
	}
	for _, w := range e.Removed {
		if _, ok := slices.BinarySearch(base, w); ok {
			out.Removed = append(out.Removed, w)
		}
	}
	slices.Sort(out.Added)
	slices.Sort(out.Removed)
	out.Added = slices.Compact(out.Added)
	out.Removed = slices.Compact(out.Removed)
	return out
}

func applyEdit(base []string, e packEdit) []string {
	out := make([]string, 0, len(base)+len(e.Added))
	for _, w := range base {
		if _, gone := slices.BinarySearch(e.Removed, w); !gone {
			out = append(out, w)
		}
	}
	out = append(out, e.Added...)
	slices.Sort(out)
	return out
}

func newPackSet(raw map[string]packEdit) *packSet {
	ps := &packSet{edits: map[string]packEdit{}, words: map[string][]string{}, owners: map[string][]string{}}
	for _, pk := range lists.Packs {
		base := lists.PackWords(pk.ID)
		e := normalizeEdit(base, raw[pk.ID])
		if !e.empty() {
			ps.edits[pk.ID] = e
		}
		ps.words[pk.ID] = applyEdit(base, e)
		for _, w := range ps.words[pk.ID] {
			ps.owners[w] = append(ps.owners[w], pk.ID)
		}
	}
	return ps
}

// merged returns the lists an agent enforces for a child: the child's own
// words plus the words of packs set to block (BlockKeywords) and of packs set
// to alert or block (AlertKeywords, so a blocked search also alerts the
// parent). Both are sorted and have no duplicates.
func (ps *packSet) merged(p *ProfileView) (block, alert []string) {
	block = slices.Clone(p.BlockKeywords)
	alert = slices.Clone(p.AlertKeywords)
	for _, pk := range lists.Packs {
		switch p.KeywordPacks[pk.ID] {
		case lists.ModeBlock:
			block = append(block, ps.words[pk.ID]...)
			alert = append(alert, ps.words[pk.ID]...)
		case lists.ModeAlert:
			alert = append(alert, ps.words[pk.ID]...)
		}
	}
	slices.Sort(block)
	slices.Sort(alert)
	return slices.Compact(block), slices.Compact(alert)
}

// packCache keeps the effective packs until an edit changes them.
type packCache struct {
	store *Store

	mu  sync.Mutex
	gen uint64 // counts invalidations, so a load that raced one is not cached
	cur *packSet
}

func newPackCache(st *Store) *packCache { return &packCache{store: st} }

func (c *packCache) get(ctx context.Context) (*packSet, error) {
	c.mu.Lock()
	if c.cur != nil {
		cur := c.cur
		c.mu.Unlock()
		return cur, nil
	}
	gen := c.gen
	c.mu.Unlock()
	edits, err := c.store.PackEdits(ctx)
	if err != nil {
		return nil, err
	}
	ps := newPackSet(edits)
	c.mu.Lock()
	if c.gen == gen {
		c.cur = ps
	}
	c.mu.Unlock()
	return ps, nil
}

func (c *packCache) invalidate() {
	c.mu.Lock()
	c.gen++
	c.cur = nil
	c.mu.Unlock()
}

// initKeywordPacks records the built-in word lists this version ships. When
// they differ from what the database last saw, the change time moves and the
// policy revision is bumped so agents fetch the new words.
func (s *Server) initKeywordPacks(ctx context.Context) error {
	cur := packRelease{Version: lists.PacksVersion, Digest: lists.PacksDigest()}
	prev, ok, err := s.store.PackRelease(ctx)
	if err != nil {
		return err
	}
	if ok && prev.Version == cur.Version && prev.Digest == cur.Digest {
		return nil
	}
	cur.UpdatedAt = ms(s.now())
	if err := s.store.SetPackRelease(ctx, cur); err != nil {
		return err
	}
	_, err = s.store.BumpRev(ctx)
	return err
}

// packLabelFor names the pack that makes term count for a child: the first
// pack that holds the word and is not off for that child. It is empty for the
// child's own words.
func (s *Server) packLabelFor(ctx context.Context, profileID, term string) string {
	ps, err := s.packs.get(ctx)
	if err != nil {
		return ""
	}
	owners := ps.owners[term]
	if len(owners) == 0 {
		return ""
	}
	modes := map[string]string{}
	if prof, err := s.store.Profile(ctx, profileID, s.now()); err == nil {
		modes = prof.KeywordPacks
	}
	for _, id := range owners {
		if mode, known := modes[id]; known && mode == lists.ModeOff {
			continue
		}
		if pk, ok := lists.PackByID(id); ok {
			return pk.Label
		}
	}
	return ""
}

// annotateKeyword adds the pack to a keyword alert and replaces the matched
// word of a keyword block with the pack label, so the parent sees the subject
// and not the raw words. The agent reports only the word. Other events and
// the parent's own words are returned unchanged.
func (s *Server) annotateKeyword(ctx context.Context, kind, profileID string, data []byte) []byte {
	if profileID == "" {
		return data
	}
	switch kind {
	case proto.KindAlert:
		var d proto.AlertData
		if json.Unmarshal(data, &d) != nil {
			return data
		}
		d.Pack = s.packLabelFor(ctx, profileID, d.Term)
		if out, err := json.Marshal(d); err == nil {
			return out
		}
	case proto.KindBlock:
		var d proto.BlockData
		if json.Unmarshal(data, &d) != nil || d.Reason != "keyword" {
			return data
		}
		if label := s.packLabelFor(ctx, profileID, d.Detail); label != "" {
			d.Detail = label
			if out, err := json.Marshal(d); err == nil {
				return out
			}
		}
	}
	return data
}

// ---------------------------------------------------------------- REST

type keywordPackRow struct {
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	Description string   `json:"description"`
	DefaultMode string   `json:"defaultMode"`
	AlertOnly   bool     `json:"alertOnly"` // never blocks: only off or alert can be chosen
	Count       int      `json:"count"`     // words in effect: built-in without the removed ones, plus the added ones
	Added       []string `json:"added"`     // words the parent added to this pack
	Removed     []string `json:"removed"`   // built-in words the parent removed
	Words       []string `json:"words,omitempty"`
}

func (ps *packSet) row(pk lists.Pack, withWords bool) keywordPackRow {
	e := ps.edits[pk.ID]
	row := keywordPackRow{
		ID: pk.ID, Label: pk.Label, Description: pk.Description, DefaultMode: pk.Default, AlertOnly: pk.AlertOnly,
		Count: len(ps.words[pk.ID]), Added: e.Added, Removed: e.Removed,
	}
	if row.Added == nil {
		row.Added = []string{}
	}
	if row.Removed == nil {
		row.Removed = []string{}
	}
	if withWords {
		row.Words = ps.words[pk.ID]
	}
	return row
}

func (s *Server) handleKeywordPacks(w http.ResponseWriter, r *http.Request, _ User) error {
	ps, err := s.packs.get(r.Context())
	if err != nil {
		return err
	}
	withWords := r.URL.Query().Get("words") == "1"
	rows := make([]keywordPackRow, 0, len(lists.Packs))
	for _, pk := range lists.Packs {
		rows = append(rows, ps.row(pk, withWords))
	}
	writeJSON(w, http.StatusOK, rows)
	return nil
}

const minPackWordLen = 2

// cleanPackEdit validates an edit sent by the parent against the built-in
// words of the pack and returns it normalized.
func cleanPackEdit(base []string, in packEdit) (packEdit, error) {
	added, err := cleanKeywords(in.Added, "added words")
	if err != nil {
		return packEdit{}, err
	}
	removed, err := cleanKeywords(in.Removed, "removed words")
	if err != nil {
		return packEdit{}, err
	}
	for _, w := range added {
		if utf8.RuneCountInString(w) < minPackWordLen {
			return packEdit{}, errf(http.StatusBadRequest, "A word needs at least %d letters.", minPackWordLen)
		}
		if slices.Contains(removed, w) {
			return packEdit{}, errf(http.StatusBadRequest, "%q cannot be both added and removed.", truncate(w, 60))
		}
	}
	for _, w := range removed {
		if _, ok := slices.BinarySearch(base, w); !ok {
			return packEdit{}, errf(http.StatusBadRequest, "%q is not a word of this list, so it cannot be removed.", truncate(w, 60))
		}
	}
	return normalizeEdit(base, packEdit{Added: added, Removed: removed}), nil
}

func (s *Server) handleUpdateKeywordPack(w http.ResponseWriter, r *http.Request, _ User) error {
	pk, ok := lists.PackByID(r.PathValue("id"))
	if !ok {
		return errNotFound
	}
	var in struct {
		Added   []string `json:"added"`
		Removed []string `json:"removed"`
	}
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	next, err := cleanPackEdit(lists.PackWords(pk.ID), packEdit{Added: in.Added, Removed: in.Removed})
	if err != nil {
		return err
	}
	return s.savePackEdit(w, r, pk, next)
}

func (s *Server) handleResetKeywordPack(w http.ResponseWriter, r *http.Request, _ User) error {
	pk, ok := lists.PackByID(r.PathValue("id"))
	if !ok {
		return errNotFound
	}
	return s.savePackEdit(w, r, pk, packEdit{})
}

// savePackEdit stores the edit of a pack, tells the agents when the effective
// words changed and answers with the pack including its words.
func (s *Server) savePackEdit(w http.ResponseWriter, r *http.Request, pk lists.Pack, next packEdit) error {
	ctx := r.Context()
	before, err := s.packs.get(ctx)
	if err != nil {
		return err
	}
	cur := before.edits[pk.ID]
	if err := s.store.SetPackEdit(ctx, pk.ID, next, ms(s.now())); err != nil {
		return err
	}
	s.packs.invalidate()
	if !slices.Equal(cur.Added, next.Added) || !slices.Equal(cur.Removed, next.Removed) {
		if err := s.policyChanged(ctx, policyScope{All: true}); err != nil {
			return err
		}
	}
	ps, err := s.packs.get(ctx)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, ps.row(pk, true))
	return nil
}
