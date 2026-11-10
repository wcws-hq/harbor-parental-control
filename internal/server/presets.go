package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"harbor/internal/lists"
)

const (
	presetInterval    = 7 * 24 * time.Hour // how often each public list is refreshed
	presetRetryMin    = time.Minute        // first wait after a failed pass
	presetRetryMax    = time.Hour          // the wait doubles up to this
	presetListTimeout = 5 * time.Minute    // one download, a large list on a slow line
	presetMaxDomains  = 2_000_000          // a category above this is refused to bound memory
)

// importingSet is the set of categories the automatic import is working on or
// has queued. The zero value is ready to use.
type importingSet struct {
	mu sync.Mutex
	m  map[string]bool
}

func (i *importingSet) set(name string, on bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if on {
		if i.m == nil {
			i.m = map[string]bool{}
		}
		i.m[name] = true
		return
	}
	delete(i.m, name)
}

func (i *importingSet) has(name string) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.m[name]
}

// presetLoop imports the public block lists right away and then keeps them
// fresh. A failed pass is retried with a growing wait, a good one sleeps until
// the next list is due. It never blocks startup: it runs in the background.
func (s *Server) presetLoop() {
	backoff := presetRetryMin
	for {
		wait, failed := s.presetPass(s.ctx)
		if failed {
			wait = backoff
			backoff = min(backoff*2, presetRetryMax)
		} else {
			backoff = presetRetryMin
		}
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// presetsByCategory groups lists.Presets by category, keeping their order.
func presetsByCategory() map[string][]lists.Preset {
	out := map[string][]lists.Preset{}
	for _, p := range lists.Presets {
		out[p.Category] = append(out[p.Category], p)
	}
	return out
}

func presetSource(ps []lists.Preset) string {
	urls := make([]string, len(ps))
	for i, p := range ps {
		urls[i] = p.URL
	}
	return strings.Join(urls, " ")
}

// presetSkipReason says why the automatic import leaves a category alone, or
// returns "" when it may write: the parent reset it on purpose, or imported a
// list of their own that must not be overwritten.
func (s *Server) presetSkipReason(ctx context.Context, name string, st presetState) (string, error) {
	if st.OptedOut {
		return "reset by the parent", nil
	}
	src, ok, err := s.store.ImportedSource(ctx, name)
	if err != nil {
		return "", err
	}
	if ok && src != st.Source {
		return "imported by the parent", nil
	}
	return "", nil
}

// presetPass refreshes every category whose public lists are due, one list at
// a time. It returns how long to wait before the next pass and whether any
// category failed.
func (s *Server) presetPass(ctx context.Context) (wait time.Duration, failed bool) {
	states, err := s.store.PresetStates(ctx)
	if err != nil {
		s.log.Warn("block lists: read state", "err", err)
		return presetRetryMin, true
	}
	byCat := presetsByCategory()
	now := s.now()
	next := presetInterval
	var due []lists.Category
	for _, c := range lists.Categories {
		if len(byCat[c.Name]) == 0 {
			continue
		}
		st := states[c.Name]
		reason, err := s.presetSkipReason(ctx, c.Name, st)
		if err != nil {
			s.log.Warn("block lists: read category", "category", c.Name, "err", err)
			failed = true
			continue
		}
		if reason != "" {
			s.log.Debug("block list skipped", "category", c.Name, "reason", reason)
			continue
		}
		age := now.Sub(time.UnixMilli(st.LastOKAt))
		if st.LastOKAt == 0 || st.LastError != "" || age >= presetInterval {
			due = append(due, c)
			s.importing.set(c.Name, true)
			continue
		}
		next = min(next, presetInterval-age)
	}
	for _, c := range due {
		if ctx.Err() != nil {
			s.importing.set(c.Name, false)
			continue
		}
		err := s.syncPresetCategory(ctx, c.Name, byCat[c.Name], states[c.Name])
		s.importing.set(c.Name, false)
		switch {
		case err == nil, errors.Is(err, errSuperseded):
		case ctx.Err() != nil:
		default:
			failed = true
			s.log.Warn("block list failed", "category", c.Name, "err", err)
			if rerr := s.store.RecordPresetFailure(ctx, c.Name, truncate(err.Error(), 300)); rerr != nil {
				s.log.Warn("block lists: record failure", "category", c.Name, "err", rerr)
			}
		}
	}
	if len(due) > 0 {
		debug.FreeOSMemory() // hand the download buffers back, the largest list is tens of MiB
		next = min(next, presetInterval)
	}
	return max(next, presetRetryMin), failed
}

// syncPresetCategory downloads the category's lists one after another, merges
// them and stores the result as the imported part of the category. Nothing is
// written, and the policy revision does not move, when the content equals what
// the last automatic import stored.
func (s *Server) syncPresetCategory(ctx context.Context, name string, ps []lists.Preset, st presetState) error {
	var all []string
	for _, p := range ps {
		start := time.Now()
		lctx, cancel := context.WithTimeout(ctx, presetListTimeout)
		domains, err := s.fetch(lctx, p.URL)
		cancel()
		if err != nil {
			return fmt.Errorf("%s: %s", p.Label, fetchMessage(err))
		}
		if len(domains) == 0 {
			return fmt.Errorf("%s: the list has no domains in it", p.Label)
		}
		s.log.Info("block list downloaded", "category", name, "list", p.URL, "domains", len(domains), "ms", time.Since(start).Milliseconds())
		if all == nil {
			all = domains
		} else {
			all = slices.Concat(all, domains)
			slices.Sort(all)
			all = slices.Compact(all)
		}
		if len(all) > presetMaxDomains {
			return fmt.Errorf("the %s lists together have more than %d domains", name, presetMaxDomains)
		}
	}
	hash := domainsHash(all)
	source := presetSource(ps)
	now := ms(s.now())

	if _, ok, err := s.store.ImportedSource(ctx, name); err != nil {
		return err
	} else if ok && st.ContentHash == hash && st.Source == source {
		s.log.Debug("block list unchanged", "category", name)
		return s.store.MarkPresetCurrent(ctx, name, now)
	}
	if err := s.store.SaveAutoImport(ctx, name, all, source, hash, now); err != nil {
		return err
	}
	s.lists.invalidate(name)
	s.log.Debug("block list stored", "category", name, "domains", len(all))
	return s.policyChanged(ctx, policyScope{All: true})
}

// domainsHash identifies a sorted domain set.
func domainsHash(domains []string) string {
	h := sha256.New()
	for _, d := range domains {
		io.WriteString(h, d)
		io.WriteString(h, "\n")
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}
