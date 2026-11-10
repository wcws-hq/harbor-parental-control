// Package throttle lets a key through once per interval. The agent uses it to
// keep one event per site per minute, one alert per term per ten minutes, and
// similar.
package throttle

import (
	"sync"
	"time"
)

const prune = 4096

// Gate is safe for concurrent use.
type Gate struct {
	mu sync.Mutex
	m  map[string]time.Time // key -> time until which it stays closed
}

// New returns an empty gate.
func New() *Gate { return &Gate{m: map[string]time.Time{}} }

// Allow reports whether key may pass at now, and closes it for ttl when it does.
func (g *Gate) Allow(key string, ttl time.Duration, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if until, ok := g.m[key]; ok && now.Before(until) {
		return false
	}
	if len(g.m) >= prune {
		for k, until := range g.m {
			if !now.Before(until) {
				delete(g.m, k)
			}
		}
		if len(g.m) >= prune {
			g.m = map[string]time.Time{}
		}
	}
	g.m[key] = now.Add(ttl)
	return true
}
