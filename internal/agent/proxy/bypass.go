package proxy

import (
	"encoding/json"
	"log/slog"
	"os"
	"sync"
	"time"
)

// BypassTTL is how long a host whose clients rejected our certificate is
// tunnelled instead of inspected.
const BypassTTL = 24 * time.Hour

// BypassMax is the most hosts the list holds.
const BypassMax = 256

// Bypass is the learned list of hosts the proxy must not decrypt, such as
// apps that pin their server certificate. Entries expire after BypassTTL.
type Bypass struct {
	path string
	now  func() time.Time

	mu sync.Mutex
	m  map[string]time.Time
}

// LoadBypass reads the list from path (empty path keeps it in memory only).
func LoadBypass(path string, now func() time.Time) *Bypass {
	b := &Bypass{path: path, now: now, m: map[string]time.Time{}}
	if path == "" {
		return b
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return b
	}
	var m map[string]int64
	if json.Unmarshal(raw, &m) != nil {
		return b
	}
	for h, ms := range m {
		if t := time.UnixMilli(ms); t.After(now()) {
			b.m[h] = t
		}
	}
	return b
}

// Has reports whether host is currently bypassed.
func (b *Bypass) Has(host string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	exp, ok := b.m[host]
	if !ok {
		return false
	}
	if !b.now().Before(exp) {
		delete(b.m, host)
		return false
	}
	return true
}

// Add bypasses host for BypassTTL. It reports whether the host was new. The
// list holds at most BypassMax hosts; a full list refuses new ones.
func (b *Bypass) Add(host string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	for h, exp := range b.m {
		if !now.Before(exp) {
			delete(b.m, h)
		}
	}
	_, had := b.m[host]
	if !had && len(b.m) >= BypassMax {
		return false
	}
	b.m[host] = now.Add(BypassTTL)
	b.saveLocked()
	return !had
}

// Len is the number of live entries.
func (b *Bypass) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.m)
}

func (b *Bypass) saveLocked() {
	if b.path == "" {
		return
	}
	out := make(map[string]int64, len(b.m))
	for h, exp := range b.m {
		out[h] = exp.UnixMilli()
	}
	raw, _ := json.Marshal(out)
	tmp := b.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		slog.Warn("cannot save bypass list", "err", err)
		return
	}
	if err := os.Rename(tmp, b.path); err != nil {
		slog.Warn("cannot save bypass list", "err", err)
	}
}
