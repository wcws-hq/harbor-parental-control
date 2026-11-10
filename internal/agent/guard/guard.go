// Package guard keeps the machine configured for filtering. It sets the system
// proxy, trusts the local CA and blocks QUIC when the agent starts, and then
// checks every 15 seconds that nobody undid them, repairing what it finds and
// telling the parent once in a while that something was changed. The DNS
// filter switches the system DNS on and off by itself (it must never be on
// while the filter is down); the guard only puts the setting back when someone
// changes it while the filter is running.
package guard

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"harbor/internal/agent/platform"
	"harbor/internal/agent/safego"
	"harbor/internal/agent/state"
	"harbor/internal/agent/throttle"
	"harbor/internal/proto"
)

const (
	// CheckEvery is how often the configuration is verified.
	CheckEvery = 15 * time.Second
	// PoliciesEvery is how often browser policies are reapplied.
	PoliciesEvery = 10 * time.Minute
	tamperTTL     = 10 * time.Minute
)

// DNS is the DNS filter as the guard sees it.
type DNS interface {
	// Active reports whether the system should be sending its lookups to a
	// filter that is known to be answering.
	Active() bool
	// Reapply points the system at the filter again, after checking that it
	// answers. The setting is never put in front of a filter that does not.
	Reapply() error
	// Issue is the problem to show the parent, or "".
	Issue() string
}

// Options configures a Guard.
type Options struct {
	Sys       platform.SystemSide
	Events    state.Emitter
	CAPath    string
	ProxyPort int
	// DNS is the DNS filter; nil when there is none.
	DNS DNS
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

// Health is what the guard knows about the machine setup.
type Health struct {
	ProxyOK     bool
	CAOK        bool
	QUICBlocked bool
	DNSOK       bool // the system sends lookups to a working DNS filter
	Issues      []string
}

// Guard repairs the system configuration.
type Guard struct {
	o    Options
	gate *throttle.Gate

	// pass serialises Check and Refresh, which both call into the system.
	pass sync.Mutex

	mu           sync.Mutex
	health       Health
	lastPolicies time.Time
	policiesErr  string
}

// New returns a Guard. Call Init once, then Run.
func New(o Options) *Guard {
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Guard{o: o, gate: throttle.New()}
}

// Init applies the full configuration at startup. Nothing is reported as
// tampering: this is the agent setting things up.
func (g *Guard) Init() {
	now := g.o.Now()
	if err := g.o.Sys.SetSystemProxy(g.o.ProxyPort); err != nil {
		slog.Warn("cannot set the system proxy", "err", err)
	}
	if err := g.o.Sys.InstallCA(g.o.CAPath); err != nil {
		slog.Warn("cannot trust the local certificate", "err", err)
	}
	if err := g.o.Sys.BlockQUIC(true); err != nil {
		slog.Warn("cannot block QUIC", "err", err)
	}
	g.applyPolicies(now)
	if err := g.o.Sys.EnsureHelpers(); err != nil {
		slog.Debug("cannot start helpers", "err", err)
	}
	g.refresh()
}

// Run checks and repairs every CheckEvery until ctx ends.
func (g *Guard) Run(ctx context.Context) {
	t := time.NewTicker(CheckEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			safego.Run("guard-check", func() { g.Check(g.o.Now()) })
		}
	}
}

// Check verifies the configuration once, repairing and reporting changes.
func (g *Guard) Check(now time.Time) {
	g.pass.Lock()
	defer g.pass.Unlock()
	port := g.o.ProxyPort
	if !g.o.Sys.SystemProxyOK(port) {
		err := g.o.Sys.SetSystemProxy(port)
		g.tamper("proxy", now, err == nil && g.o.Sys.SystemProxyOK(port),
			"System proxy was changed and restored", "System proxy was changed and could not be restored")
		if err != nil {
			slog.Warn("cannot restore the system proxy", "err", err)
		}
	}
	if !g.o.Sys.CAInstalled(g.o.CAPath) {
		err := g.o.Sys.InstallCA(g.o.CAPath)
		g.tamper("ca", now, err == nil && g.o.Sys.CAInstalled(g.o.CAPath),
			"The local security certificate was removed and restored", "The local security certificate was removed and could not be restored")
		if err != nil {
			slog.Warn("cannot restore the local certificate", "err", err)
		}
	}
	if !g.o.Sys.QUICBlocked() {
		err := g.o.Sys.BlockQUIC(true)
		g.tamper("quic", now, err == nil && g.o.Sys.QUICBlocked(),
			"The rule that keeps browsers on the filtered path was changed and restored", "The rule that keeps browsers on the filtered path was changed and could not be restored")
		if err != nil {
			slog.Warn("cannot restore the QUIC rule", "err", err)
		}
	}
	if g.o.DNS != nil && g.o.DNS.Active() && !g.o.Sys.SystemDNSOK() {
		err := g.o.DNS.Reapply()
		g.tamper("dns", now, err == nil && g.o.Sys.SystemDNSOK(),
			"The DNS setting was changed and restored", "The DNS setting was changed and could not be restored")
		if err != nil {
			slog.Warn("cannot restore the DNS setting", "err", err)
		}
	}
	g.mu.Lock()
	due := now.Sub(g.lastPolicies) >= PoliciesEvery
	g.mu.Unlock()
	if due {
		g.applyPolicies(now)
	}
	if err := g.o.Sys.EnsureHelpers(); err != nil {
		slog.Debug("cannot start helpers", "err", err)
	}
	g.refresh()
}

func (g *Guard) applyPolicies(now time.Time) {
	err := g.o.Sys.ApplyBrowserPolicies(g.o.ProxyPort)
	g.mu.Lock()
	g.lastPolicies = now
	g.policiesErr = ""
	if err != nil {
		g.policiesErr = "Browser settings could not be applied"
		slog.Warn("cannot apply browser policies", "err", err)
	}
	g.mu.Unlock()
}

// tamper reports a repaired (or unrepairable) change at most once per kind
// every ten minutes.
func (g *Guard) tamper(kind string, now time.Time, restored bool, fixed, notFixed string) {
	if !g.gate.Allow("tamper|"+kind, tamperTTL, now) {
		return
	}
	detail := notFixed
	if restored {
		detail = fixed
	}
	g.o.Events.Emit(proto.KindTamper, "", proto.TamperData{Detail: detail})
}

// Refresh re-reads the configuration state without repairing anything. The
// DNS filter calls it when it is switched on or off so the device state is
// right at once instead of after the next pass.
func (g *Guard) Refresh() {
	g.pass.Lock()
	defer g.pass.Unlock()
	g.refresh()
}

func (g *Guard) refresh() {
	h := Health{
		ProxyOK:     g.o.Sys.SystemProxyOK(g.o.ProxyPort),
		CAOK:        g.o.Sys.CAInstalled(g.o.CAPath),
		QUICBlocked: g.o.Sys.QUICBlocked(),
	}
	// The DNS issue goes first: the phone app shows it as its own banner.
	if g.o.DNS != nil {
		active := g.o.DNS.Active()
		h.DNSOK = active && g.o.Sys.SystemDNSOK()
		if msg := g.o.DNS.Issue(); msg != "" {
			h.Issues = append(h.Issues, msg)
		} else if active && !h.DNSOK {
			h.Issues = append(h.Issues, "The DNS setting is not applied")
		}
	}
	if !h.ProxyOK {
		h.Issues = append(h.Issues, "The system proxy is not set")
	}
	if !h.CAOK {
		h.Issues = append(h.Issues, "The local security certificate is not trusted")
	}
	if !h.QUICBlocked {
		h.Issues = append(h.Issues, "QUIC is not blocked")
	}
	if msg := g.o.Sys.AdminCheckIssue(); msg != "" {
		h.Issues = append(h.Issues, msg)
	}
	g.mu.Lock()
	if g.policiesErr != "" {
		h.Issues = append(h.Issues, g.policiesErr)
	}
	g.health = h
	g.mu.Unlock()
}

// Health returns the result of the last pass.
func (g *Guard) Health() Health {
	g.mu.Lock()
	defer g.mu.Unlock()
	h := g.health
	h.Issues = append([]string(nil), h.Issues...)
	return h
}

// CAOK reports whether the OS trusted the CA at the last pass.
func (g *Guard) CAOK() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.health.CAOK
}
