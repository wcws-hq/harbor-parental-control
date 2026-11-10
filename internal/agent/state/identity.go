package state

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"harbor/internal/proto"
)

// SessionSource is the part of platform.SystemSide the identity cache needs.
type SessionSource interface {
	ActiveUser() (string, error)
	Sessions() ([]proto.Session, error)
}

// RefreshInterval is how often the console user is re-read.
const RefreshInterval = 2 * time.Second

// Identity caches who sits at the console and the list of sessions, so the
// proxy can look it up on every connection without touching the OS.
type Identity struct {
	src SessionSource

	mu       sync.RWMutex
	active   string
	sessions []proto.Session
	failing  bool
}

// NewIdentity reads the OS state once and returns the cache.
func NewIdentity(src SessionSource) *Identity {
	i := &Identity{src: src}
	i.Refresh()
	return i
}

// Refresh re-reads the active user and sessions from the OS.
func (i *Identity) Refresh() {
	active, err1 := i.src.ActiveUser()
	sessions, err2 := i.src.Sessions()
	i.mu.Lock()
	defer i.mu.Unlock()
	if err1 != nil || err2 != nil {
		if !i.failing {
			slog.Warn("cannot read sessions", "activeUserErr", err1, "sessionsErr", err2)
		}
		i.failing = true
		// keep the last known values: a transient failure must not unmonitor a child
		return
	}
	i.failing = false
	i.active = active
	i.sessions = sessions
}

// Run refreshes every RefreshInterval until ctx ends.
func (i *Identity) Run(ctx context.Context) {
	t := time.NewTicker(RefreshInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			i.Refresh()
		}
	}
}

// Active is the user at the physical console, "" when nobody.
func (i *Identity) Active() string {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.active
}

// Sessions returns a copy of the known sessions.
func (i *Identity) Sessions() []proto.Session {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return append([]proto.Session(nil), i.sessions...)
}
