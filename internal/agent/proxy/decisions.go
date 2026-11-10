package proxy

import (
	"strings"
	"sync"
	"time"

	"harbor/internal/policy"
	"harbor/internal/proto"
)

const (
	// overlayMax caps how long a parent's answer is remembered locally. The
	// policy carries the real grant; this only covers the moment between the
	// answer and the next policy download.
	overlayMax   = 10 * time.Minute
	decisionKeep = 15 * time.Minute
	pendingKeep  = 10 * time.Minute
	// decisionsMax caps the remembered asks and answers. The oldest go first.
	decisionsMax = 1024
	// overlaySweep is how often expired local grants are looked for.
	overlaySweep = time.Minute
)

const (
	StatusPending = "pending"
	StatusAllow   = "allow"
	StatusDeny    = "deny"
)

type decisionEntry struct {
	host    string
	status  string
	at      time.Time
	minutes int // time requests: minutes granted
}

// Decisions remembers the parent's answers to asks so block pages can poll
// them, and keeps a short-lived local grant so an approved page loads at once.
type Decisions struct {
	now func() time.Time

	mu      sync.Mutex
	byID    map[string]*decisionEntry
	order   []string             // ids of byID, oldest first
	overlay map[string]time.Time // host -> grant expiry
	pending map[string]string    // host -> ask id
	sweepAt time.Time            // next look at the overlay for expired grants
}

// NewDecisions returns an empty store.
func NewDecisions(now func() time.Time) *Decisions {
	return &Decisions{now: now, byID: map[string]*decisionEntry{}, overlay: map[string]time.Time{}, pending: map[string]string{}}
}

// put stores an entry under id, remembering the order ids arrived in. Caller
// holds d.mu.
func (d *Decisions) put(id string, e *decisionEntry) {
	if _, ok := d.byID[id]; !ok {
		d.order = append(d.order, id)
	}
	d.byID[id] = e
}

// OnDecision records an answer from the server.
func (d *Decisions) OnDecision(dec proto.Decision) {
	if dec.ID == "" {
		return
	}
	now := d.now()
	host := policy.Normalize(dec.Host)
	timeAsk := dec.Kind == kindTime
	if timeAsk {
		host = helpHost
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.gc(now)
	e := d.byID[dec.ID]
	if e == nil {
		e = &decisionEntry{host: host}
		d.put(dec.ID, e)
	}
	e.at = now
	if e.host == "" {
		e.host = host
	}
	if id := d.pending[e.host]; id == dec.ID {
		delete(d.pending, e.host)
	}
	switch dec.Decision {
	case "allow":
		e.status = StatusAllow
		if timeAsk {
			// the policy carries the bonus; there is no site to release
			e.minutes = dec.Minutes
			break
		}
		until := now.Add(overlayMax)
		if dec.Until > 0 {
			if t := time.UnixMilli(dec.Until); t.Before(until) {
				until = t
			}
		}
		if e.host != "" {
			d.overlay[e.host] = until
		}
	case "deny":
		e.status = StatusDeny
	}
}

// Granted reports whether host (or a parent domain) holds a local grant.
func (d *Decisions) Granted(host string, now time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	found := false
	policy.Parents(host, func(p string) bool {
		if until, ok := d.overlay[p]; ok && now.Before(until) {
			found = true
			return true
		}
		return false
	})
	return found
}

// Minutes is the number of minutes a parent granted for a time request, 0 for
// anything else.
func (d *Decisions) Minutes(id string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if e := d.byID[id]; e != nil && e.status == StatusAllow {
		return e.minutes
	}
	return 0
}

// Status is the stored answer for an ask id.
func (d *Decisions) Status(id string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if e := d.byID[id]; e != nil && e.status != "" {
		return e.status
	}
	return StatusPending
}

// Pending returns the id of an unanswered ask for host made recently.
func (d *Decisions) Pending(host string) (string, bool) {
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	id, ok := d.pending[host]
	if !ok {
		return "", false
	}
	e := d.byID[id]
	if e == nil || e.status != "" || now.Sub(e.at) > pendingKeep {
		delete(d.pending, host)
		return "", false
	}
	return id, true
}

// AddPending registers a new unanswered ask.
func (d *Decisions) AddPending(id, host string) {
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.gc(now)
	d.put(id, &decisionEntry{host: host, at: now})
	d.pending[host] = id
}

// AddAnswered registers an ask that needs no parent, for example because the
// site was approved a moment ago.
func (d *Decisions) AddAnswered(id, host, status string) {
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.gc(now)
	d.put(id, &decisionEntry{host: host, status: status, at: now})
}

// gc forgets answers that are too old and, when the store is full, the oldest
// ones. Every id leaves the queue once, so a call costs O(1) amortised however
// many entries there are: a flood of asks cannot make later calls slower.
// Caller holds d.mu.
func (d *Decisions) gc(now time.Time) {
	for len(d.order) > 0 {
		id := d.order[0]
		e := d.byID[id]
		if e != nil && len(d.byID) < decisionsMax && now.Sub(e.at) <= decisionKeep {
			break
		}
		d.order = d.order[1:]
		if e == nil {
			continue
		}
		delete(d.byID, id)
		if d.pending[e.host] == id {
			delete(d.pending, e.host)
		}
	}
	if len(d.order) == 0 {
		d.order = nil // let the backing array go
	}
	if now.Before(d.sweepAt) {
		return
	}
	d.sweepAt = now.Add(overlaySweep)
	for h, until := range d.overlay {
		if !now.Before(until) {
			delete(d.overlay, h)
		}
	}
}

func validID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	return !strings.ContainsAny(id, " \t\r\n/\\")
}
