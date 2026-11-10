package dnsfilter

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"harbor/internal/agent/safego"
	"harbor/internal/agent/state"
	"harbor/internal/proto"
)

const (
	defaultProbeEvery   = 10 * time.Second
	defaultReprobeAfter = 2 * time.Second
	defaultRetryAfter   = time.Minute
	defaultMaxRetry     = 10 * time.Minute
	defaultStableAfter  = 5 * time.Minute

	// failuresToRestore is how many probes in a row must fail before the
	// system is put back.
	failuresToRestore = 2
	// restoreTries is how often shutdown tries to put the system back.
	restoreTries = 3
)

// System is the part of the operating system layer the manager drives. The
// agent's platform.SystemSide implements it.
type System interface {
	SetSystemDNS() error
	SystemDNSOK() bool
	RestoreSystemDNS() error
}

// ManagerOptions configures a Manager.
type ManagerOptions struct {
	// Addrs are the addresses to listen on. The first is required, the others
	// are used when they can be bound.
	Addrs []string
	Sys   System
	// Events receives the tamper event raised when the filter had to be
	// switched off.
	Events state.Emitter
	// Changed is called (in its own goroutine) after the filter was switched
	// on or off, so the device state can be refreshed at once.
	Changed func()

	// Timing; zero values mean the defaults: probe every 10 s, probe again
	// after 2 s following a failure, retry enabling after 1 min and then
	// back off up to 10 min, forget the back-off after 5 min of good service.
	ProbeEvery   time.Duration
	ReprobeAfter time.Duration
	RetryAfter   time.Duration
	MaxRetry     time.Duration
	StableAfter  time.Duration
}

// Manager runs the filter and decides, safely, when the operating system may
// send its lookups to it.
//
// The rule is fail-open. The system is only pointed at the filter after the
// filter has answered a real lookup through its own socket. While it is
// pointed there the lookup is repeated every ten seconds; when two probes in a
// row fail, or a socket dies, the original DNS settings are restored at once
// and enabling is retried later with a growing delay. On shutdown the settings
// are restored before the sockets close.
type Manager struct {
	f *Filter
	o ManagerOptions

	// opMu serialises everything that talks to the sockets or the system.
	opMu sync.Mutex
	// guarded by opMu:
	srv            *Server
	srvDone        chan error
	srvCancel      context.CancelFunc
	touched        bool // the system DNS was ever changed (or found changed) by us
	restorePending bool // a restore failed and must be repeated
	fails          int
	backoff        time.Duration
	enabledAt      time.Time
	lastBindErr    string

	mu      sync.Mutex // guards the fields read by other goroutines
	stop    context.Context
	enabled bool
	issue   string
}

// NewManager returns a Manager for f. Call Run.
func NewManager(f *Filter, o ManagerOptions) *Manager {
	def := func(v *time.Duration, d time.Duration) {
		if *v <= 0 {
			*v = d
		}
	}
	def(&o.ProbeEvery, defaultProbeEvery)
	def(&o.ReprobeAfter, defaultReprobeAfter)
	def(&o.RetryAfter, defaultRetryAfter)
	def(&o.MaxRetry, defaultMaxRetry)
	def(&o.StableAfter, defaultStableAfter)
	return &Manager{f: f, o: o, backoff: o.RetryAfter, stop: context.Background()}
}

// Active reports whether the system sends its lookups to a filter that is
// answering: the filter is bound, was proven to work, and has not failed since.
func (m *Manager) Active() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.enabled
}

// Issue is the problem to show the parent, or "".
func (m *Manager) Issue() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.issue
}

func (m *Manager) set(enabled bool, issue string) {
	m.mu.Lock()
	changed := m.enabled != enabled || m.issue != issue
	m.enabled, m.issue = enabled, issue
	m.mu.Unlock()
	if changed && m.o.Changed != nil {
		go safego.Run("dns-changed", m.o.Changed)
	}
}

// Reapply points the system at the filter again after someone changed the
// setting. It checks first that the filter answers: the setting is never put
// back in front of a filter that is not working.
func (m *Manager) Reapply() error {
	m.mu.Lock()
	ctx := m.stop
	m.mu.Unlock()
	m.opMu.Lock()
	defer m.opMu.Unlock()
	if !m.Active() || m.srv == nil {
		return errors.New("the DNS filter is not active")
	}
	if err := probe(ctx, m.srv.Addr(), m.f.probeKey); err != nil {
		return err
	}
	return m.o.Sys.SetSystemDNS()
}

// Run starts the filter and keeps it verified until ctx ends, then puts the
// system DNS settings back.
func (m *Manager) Run(ctx context.Context) {
	m.mu.Lock()
	m.stop = ctx
	m.mu.Unlock()
	defer m.shutdown()
	for ctx.Err() == nil {
		wait := m.step(ctx)
		m.opMu.Lock()
		done := m.srvDone
		m.opMu.Unlock()
		for waiting := ctx.Err() == nil; waiting; {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
				waiting = false
			case err := <-done:
				wait = m.serverEnded(err)
				done = nil
			}
		}
	}
}

// step does one round of work and returns how long to wait before the next.
func (m *Manager) step(ctx context.Context) time.Duration {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	if m.restorePending {
		if !m.restore() {
			return m.o.ReprobeAfter
		}
		return m.nextBackoff()
	}
	if m.srv == nil && !m.bind() {
		m.failSafe()
		return m.retryDelay()
	}
	if !m.Active() {
		return m.enable(ctx)
	}
	return m.verify(ctx)
}

// bind opens the sockets and starts serving. Caller holds opMu.
func (m *Manager) bind() bool {
	srv, err := Listen(m.o.Addrs, m.f)
	if err != nil {
		msg := fmt.Sprintf("DNS filter could not start: %v", err)
		if msg != m.lastBindErr {
			slog.Error("DNS filter could not start", "err", err)
			m.lastBindErr = msg
		}
		m.set(false, msg)
		return false
	}
	m.lastBindErr = ""
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		var err error
		safego.Run("dns-server", func() { err = srv.Serve(ctx) })
		done <- err
	}()
	m.srv, m.srvDone, m.srvCancel = srv, done, cancel
	slog.Info("DNS filter listening", "addr", srv.Addr())
	return true
}

// enable points the system at the filter if the filter proves it works.
// Caller holds opMu.
func (m *Manager) enable(ctx context.Context) time.Duration {
	if err := probe(ctx, m.srv.Addr(), m.f.probeKey); err != nil {
		if ctx.Err() != nil {
			return 0
		}
		slog.Warn("DNS filter is not ready, system DNS left alone", "err", err)
		m.set(false, "DNS filter is off: it could not get an answer from a DNS server")
		m.failSafe()
		return m.retryDelay()
	}
	m.touched = true
	if err := m.o.Sys.SetSystemDNS(); err != nil {
		slog.Error("cannot send name lookups to the DNS filter", "err", err)
		m.set(false, "DNS filter could not change the system DNS setting")
		m.restore()
		return m.retryDelay()
	}
	m.fails = 0
	m.enabledAt = time.Now()
	m.set(true, "")
	slog.Info("system DNS now goes through the DNS filter")
	return m.o.ProbeEvery
}

// verify repeats the probe while the system is pointed at the filter. Caller
// holds opMu.
func (m *Manager) verify(ctx context.Context) time.Duration {
	err := probe(ctx, m.srv.Addr(), m.f.probeKey)
	if err == nil {
		m.fails = 0
		return m.o.ProbeEvery
	}
	if ctx.Err() != nil {
		return 0 // shutting down; the restore happens there
	}
	m.fails++
	slog.Warn("DNS filter probe failed", "err", err, "failures", m.fails)
	if m.fails < failuresToRestore {
		return m.o.ReprobeAfter
	}
	m.failOpen("the filter stopped answering")
	return m.afterFailure()
}

// serverEnded handles a listener that stopped without being asked to: the
// system must not keep sending lookups to a dead port. It returns how long to
// wait before binding again.
func (m *Manager) serverEnded(err error) time.Duration {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	slog.Error("DNS filter stopped", "err", err)
	m.srvCancel()
	m.srv, m.srvDone, m.srvCancel = nil, nil, nil
	if m.Active() {
		m.failOpen("the filter stopped")
	} else {
		m.set(false, "DNS filter stopped and will be started again")
	}
	return m.afterFailure()
}

// failOpen puts the system DNS back and records why. Caller holds opMu.
func (m *Manager) failOpen(why string) {
	restored := m.restore()
	m.fails = 0
	m.set(false, "DNS filter was switched off because it stopped answering, and will be tried again")
	detail := "The DNS filter stopped answering, so name lookups were switched back to normal (" + why + ")"
	if !restored {
		detail = "The DNS filter stopped answering and the DNS settings could not be switched back yet (" + why + "); trying again"
	}
	// Every fail-open is reported: each one is a window in which lookups are
	// unfiltered, and the parent should know about all of them. They cannot be
	// frequent, because the next attempt waits for the back-off.
	if m.o.Events != nil {
		m.o.Events.Emit(proto.KindTamper, "", proto.TamperData{Detail: detail})
	}
	slog.Warn("DNS filter switched off", "why", why, "restored", restored)
}

// afterFailure picks the delay before the next enabling attempt: the first
// back-off after a filter that had been healthy for a while, a longer one when
// it keeps failing soon after being switched on.
func (m *Manager) afterFailure() time.Duration {
	if !m.enabledAt.IsZero() && time.Since(m.enabledAt) >= m.o.StableAfter {
		m.backoff = m.o.RetryAfter
	}
	return m.retryDelay()
}

// retryDelay is the wait before the next attempt: short while a restore is
// still outstanding, otherwise the next back-off step.
func (m *Manager) retryDelay() time.Duration {
	if m.restorePending {
		return m.o.ReprobeAfter
	}
	return m.nextBackoff()
}

func (m *Manager) nextBackoff() time.Duration {
	d := m.backoff
	m.backoff = min(m.backoff*2, m.o.MaxRetry)
	return d
}

// restore puts the original DNS settings back, remembering to try again if
// that fails. It reports success. Caller holds opMu.
func (m *Manager) restore() bool {
	if err := m.o.Sys.RestoreSystemDNS(); err != nil {
		slog.Error("cannot restore the system DNS settings", "err", err)
		m.restorePending = true
		return false
	}
	m.restorePending = false
	return true
}

// failSafe covers a filter that is not usable while the system may still be
// pointed at it, for example after the agent was killed and restarted. Caller
// holds opMu.
func (m *Manager) failSafe() {
	if m.o.Sys.SystemDNSOK() {
		m.touched = true
		m.restore()
	}
}

// shutdown restores the system DNS before the sockets close.
func (m *Manager) shutdown() {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	if m.touched {
		for i := 0; i < restoreTries && !m.restore(); i++ {
			time.Sleep(200 * time.Millisecond)
		}
	}
	m.set(false, "")
	m.fails = 0
	if m.srv != nil {
		m.srvCancel()
		select {
		case <-m.srvDone:
		case <-time.After(shutdownWait + time.Second):
			slog.Warn("DNS filter did not stop in time")
		}
		m.srv, m.srvDone, m.srvCancel = nil, nil, nil
	}
}
