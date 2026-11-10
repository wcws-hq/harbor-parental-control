// Package helper is the per-user process of the agent. It runs inside a
// signed-in user's desktop session, reports status to the service and carries
// out the things that need an interactive session: lock, screenshot and
// on-screen messages.
package helper

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"harbor/internal/agent/ipc"
	"harbor/internal/agent/platform"
	"harbor/internal/agent/safego"
)

const (
	reportEvery = 2 * time.Second
	retryEvery  = 5 * time.Second
)

// Options configures Run.
type Options struct {
	Side platform.UserSide
	// Addr is the service's IPC address, host:port.
	Addr string
	// ReportEvery overrides the report interval (tests).
	ReportEvery time.Duration
	// Nonce is the launch nonce the service passed on the command line, "" when
	// the helper was not started by the service.
	Nonce string
}

// Run reports to the service and executes its commands until ctx ends. It
// reconnects forever, so it is safe to start before the service is up.
func Run(ctx context.Context, o Options) error {
	if o.ReportEvery == 0 {
		o.ReportEvery = reportEvery
	}
	h := &helper{
		side:     o.Side,
		client:   ipc.NewClient(o.Addr),
		instance: uuid.NewString(),
		user:     strings.ToLower(o.Side.CurrentUser()),
		nonce:    o.Nonce,
	}
	if h.user == "" {
		return errors.New("helper: cannot determine the current user")
	}

	var g safego.Group
	g.Loop(ctx, "helper-poll", h.pollLoop)
	h.reportLoop(ctx, o.ReportEvery)
	g.Wait()
	return nil
}

type helper struct {
	side     platform.UserSide
	client   *ipc.Client
	instance string
	user     string
	nonce    string

	mu         sync.Mutex
	standby    bool
	screenSick string
}

func (h *helper) setStandby(v bool) {
	h.mu.Lock()
	h.standby = v
	h.mu.Unlock()
}

func (h *helper) isStandby() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.standby
}

func (h *helper) reportLoop(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	failing := false
	for {
		safego.Run("helper-report", func() {
			rep := h.collect()
			rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			reply, err := h.client.Report(rctx, rep)
			if err != nil {
				if !failing && ctx.Err() == nil {
					slog.Warn("service not reachable", "err", err)
				}
				failing = true
				h.setStandby(true)
				return
			}
			failing = false
			h.setStandby(reply.Standby)
		})
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (h *helper) collect() ipc.Report {
	rep := ipc.Report{Instance: h.instance, User: h.user, Nonce: h.nonce}
	var issues []string
	note := func(what string, err error) {
		if err != nil && !errors.Is(err, platform.ErrUnsupported) {
			issues = append(issues, what)
		}
	}
	// The lock state stays here: it only keeps the window of the lock screen
	// out of the report. The service takes the real lock state from the
	// operating system.
	locked, err := h.side.IsLocked()
	note("Cannot tell whether the screen is locked", err)
	if !locked {
		fg, err := h.side.Foreground()
		note("Cannot read the active window", err)
		rep.Foreground = fg
	}
	h.mu.Lock()
	rep.ScreenIssue = h.screenSick
	h.mu.Unlock()
	rep.Issues = issues
	return rep
}

func (h *helper) pollLoop(ctx context.Context) {
	for ctx.Err() == nil {
		if h.isStandby() {
			sleep(ctx, time.Second)
			continue
		}
		cmd, err := h.client.Poll(ctx, h.user, h.instance)
		if err != nil {
			sleep(ctx, retryEvery)
			continue
		}
		if cmd == nil {
			continue
		}
		res := h.execute(*cmd)
		sctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		if err := h.client.SendResult(sctx, res); err != nil {
			slog.Warn("cannot send command result", "cmd", cmd.Cmd, "err", err)
		}
		cancel()
	}
}

func (h *helper) execute(c ipc.Command) (res ipc.Result) {
	res.ID = c.ID
	defer func() {
		if r := recover(); r != nil {
			res.Error = fmt.Sprint("helper failed: ", r)
			slog.Error("command panic", "cmd", c.Cmd, "panic", r)
		}
	}()
	var err error
	switch c.Cmd {
	case ipc.CmdLock:
		err = h.side.LockScreen()
	case ipc.CmdNotify:
		err = h.side.Notify(c.Title, c.Text)
	case ipc.CmdScreenshot:
		var jpeg []byte
		jpeg, res.W, res.H, err = h.side.Screenshot(clamp(c.MaxWidth, 160, 3840, 960), clamp(c.Quality, 10, 95, 55))
		res.JPEG = jpeg
		h.mu.Lock()
		if err != nil {
			h.screenSick = err.Error()
		} else {
			h.screenSick = ""
		}
		h.mu.Unlock()
	default:
		err = fmt.Errorf("unknown command %q", c.Cmd)
	}
	if err != nil {
		res.Error = err.Error()
		var perm platform.ErrPermission
		res.Permission = errors.As(err, &perm)
	}
	return res
}

func clamp(v, lo, hi, def int) int {
	if v == 0 {
		return def
	}
	return min(max(v, lo), hi)
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
