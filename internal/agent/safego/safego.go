// Package safego runs goroutines with panic recovery so one bug in one loop
// never takes the whole agent down.
package safego

import (
	"context"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"
)

// Group tracks goroutines so shutdown can wait for them.
type Group struct {
	wg sync.WaitGroup
}

// Go runs fn once. A panic is logged and swallowed.
func (g *Group) Go(name string, fn func()) {
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		run(name, fn)
	}()
}

// Loop runs fn until ctx is done. If fn panics it is restarted after a second.
// If fn returns normally the loop ends.
func (g *Group) Loop(ctx context.Context, name string, fn func(ctx context.Context)) {
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		for ctx.Err() == nil {
			if run(name, func() { fn(ctx) }) {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}()
}

// Wait blocks until every goroutine started through the group has returned.
func (g *Group) Wait() { g.wg.Wait() }

// run reports whether fn returned without panicking.
func run(name string, fn func()) (clean bool) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("goroutine panic", "name", name, "panic", r, "stack", string(debug.Stack()))
		}
	}()
	fn()
	return true
}

// Run calls fn and recovers from a panic. For code that is already inside a
// goroutine owned by someone else, such as an HTTP handler.
func Run(name string, fn func()) { run(name, fn) }
