package guard

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"harbor/internal/agent/platform"
	"harbor/internal/proto"
)

type fakeSys struct {
	platform.SystemSide
	mu        sync.Mutex
	proxy     bool
	ca        bool
	quic      bool
	dns       bool
	setErr    error
	calls     map[string]int
	policyErr error
	adminErr  string
}

func newFakeSys() *fakeSys { return &fakeSys{calls: map[string]int{}} }

func (f *fakeSys) hit(n string) { f.calls[n]++ }

func (f *fakeSys) SetSystemProxy(port int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hit("setproxy")
	if f.setErr != nil {
		return f.setErr
	}
	f.proxy = port == 47830
	return nil
}
func (f *fakeSys) SystemProxyOK(int) bool { f.mu.Lock(); defer f.mu.Unlock(); return f.proxy }
func (f *fakeSys) InstallCA(string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hit("installca")
	f.ca = true
	return nil
}
func (f *fakeSys) CAInstalled(string) bool { f.mu.Lock(); defer f.mu.Unlock(); return f.ca }
func (f *fakeSys) BlockQUIC(on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hit("blockquic")
	f.quic = on
	return nil
}
func (f *fakeSys) QUICBlocked() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.quic }
func (f *fakeSys) ApplyBrowserPolicies(int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hit("policies")
	return f.policyErr
}
func (f *fakeSys) AdminCheckIssue() string { f.mu.Lock(); defer f.mu.Unlock(); return f.adminErr }
func (f *fakeSys) EnsureHelpers() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hit("helpers")
	return nil
}

type events struct {
	mu   sync.Mutex
	list []string
}

func (e *events) Emit(kind, user string, data any) {
	raw, _ := json.Marshal(data)
	var d proto.TamperData
	json.Unmarshal(raw, &d)
	e.mu.Lock()
	e.list = append(e.list, kind+": "+d.Detail)
	e.mu.Unlock()
}

func (e *events) all() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.list...)
}

func newGuard(sys *fakeSys, ev *events, now *time.Time) *Guard {
	return New(Options{Sys: sys, Events: ev, CAPath: "/x/ca.pem", ProxyPort: proto.ProxyPort, Now: func() time.Time { return *now }})
}

func TestInitAppliesEverythingWithoutTamperEvents(t *testing.T) {
	sys, ev := newFakeSys(), &events{}
	now := time.Now()
	g := newGuard(sys, ev, &now)
	g.Init()
	if !sys.proxy || !sys.ca || !sys.quic || sys.calls["policies"] != 1 || sys.calls["helpers"] != 1 {
		t.Fatalf("state after init: %+v", sys)
	}
	if len(ev.all()) != 0 {
		t.Fatalf("setup reported as tampering: %v", ev.all())
	}
	h := g.Health()
	if !h.ProxyOK || !h.CAOK || !h.QUICBlocked || len(h.Issues) != 0 || !g.CAOK() {
		t.Fatalf("health = %+v", h)
	}
}

func TestChangesAreRepairedAndReportedOncePer10Minutes(t *testing.T) {
	sys, ev := newFakeSys(), &events{}
	now := time.Now()
	g := newGuard(sys, ev, &now)
	g.Init()

	sys.proxy = false
	now = now.Add(15 * time.Second)
	g.Check(now)
	if !sys.proxy {
		t.Fatal("proxy not restored")
	}
	if got := ev.all(); len(got) != 1 || got[0] != "tamper: System proxy was changed and restored" {
		t.Fatalf("events = %v", got)
	}

	// changed again soon: repaired again, not reported again
	sys.proxy = false
	now = now.Add(15 * time.Second)
	g.Check(now)
	if !sys.proxy || len(ev.all()) != 1 {
		t.Fatalf("proxy=%v events=%v", sys.proxy, ev.all())
	}
	// after ten minutes it is reported again
	sys.proxy = false
	now = now.Add(11 * time.Minute)
	g.Check(now)
	if len(ev.all()) != 2 {
		t.Fatalf("events = %v", ev.all())
	}

	sys.ca = false
	sys.quic = false
	now = now.Add(15 * time.Second)
	g.Check(now)
	if !sys.ca || !sys.quic || len(ev.all()) != 4 {
		t.Fatalf("ca=%v quic=%v events=%v", sys.ca, sys.quic, ev.all())
	}
	if sys.calls["helpers"] != 5 {
		t.Fatalf("helpers ensured %d times", sys.calls["helpers"])
	}
}

func TestUnrepairableProblemShowsInHealthAndEvent(t *testing.T) {
	sys, ev := newFakeSys(), &events{}
	now := time.Now()
	g := newGuard(sys, ev, &now)
	g.Init()
	sys.setErr = errors.New("access denied")
	sys.proxy = false
	g.Check(now.Add(time.Minute))
	h := g.Health()
	if h.ProxyOK || len(h.Issues) != 1 {
		t.Fatalf("health = %+v", h)
	}
	if got := ev.all(); len(got) != 1 || got[0] != "tamper: System proxy was changed and could not be restored" {
		t.Fatalf("events = %v", got)
	}
}

func TestBrowserPoliciesEveryTenMinutes(t *testing.T) {
	sys, ev := newFakeSys(), &events{}
	now := time.Now()
	g := newGuard(sys, ev, &now)
	g.Init()
	for i := 1; i <= 40; i++ {
		now = now.Add(15 * time.Second)
		g.Check(now)
	}
	// 10 minutes of checks after init: init + one reapplication
	if n := sys.calls["policies"]; n != 2 {
		t.Fatalf("policies applied %d times", n)
	}
	sys.policyErr = errors.New("denied")
	now = now.Add(11 * time.Minute)
	g.Check(now)
	if h := g.Health(); len(h.Issues) != 1 {
		t.Fatalf("policy failure not shown: %+v", h)
	}
}

func TestAdminCheckIssueShowsInHealth(t *testing.T) {
	sys, ev := newFakeSys(), &events{}
	now := time.Now()
	g := newGuard(sys, ev, &now)
	g.Init()
	sys.adminErr = "Cannot tell which accounts are administrators"
	now = now.Add(15 * time.Second)
	g.Check(now)
	if h := g.Health(); len(h.Issues) != 1 || h.Issues[0] != sys.adminErr {
		t.Fatalf("admin issue not shown once: %+v", h)
	}
	sys.adminErr = ""
	now = now.Add(15 * time.Second)
	g.Check(now)
	if h := g.Health(); len(h.Issues) != 0 {
		t.Fatalf("admin issue not cleared: %+v", h)
	}
}

func TestRunStopsWithContext(t *testing.T) {
	sys, ev := newFakeSys(), &events{}
	now := time.Now()
	g := newGuard(sys, ev, &now)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { g.Run(ctx); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop")
	}
}

// ------------------------------------------------------------------ DNS filter

func (f *fakeSys) SystemDNSOK() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.dns }
func (f *fakeSys) SetSystemDNS() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hit("setdns")
	f.dns = true
	return nil
}

type fakeDNS struct {
	sys     *fakeSys
	active  bool
	issue   string
	err     error
	applied int
}

func (d *fakeDNS) Active() bool  { return d.active }
func (d *fakeDNS) Issue() string { return d.issue }
func (d *fakeDNS) Reapply() error {
	d.applied++
	if d.err != nil {
		return d.err
	}
	return d.sys.SetSystemDNS()
}

func newDNSGuard(sys *fakeSys, ev *events, dns *fakeDNS, now *time.Time) *Guard {
	return New(Options{Sys: sys, Events: ev, CAPath: "/x/ca.pem", ProxyPort: proto.ProxyPort, DNS: dns, Now: func() time.Time { return *now }})
}

func TestDNSSettingChangeIsRepairedAndReportedOncePer10Minutes(t *testing.T) {
	sys, ev := newFakeSys(), &events{}
	dns := &fakeDNS{sys: sys, active: true}
	now := time.Now()
	g := newDNSGuard(sys, ev, dns, &now)
	g.Init()
	sys.dns = true
	g.Refresh()
	if h := g.Health(); !h.DNSOK || len(h.Issues) != 0 {
		t.Fatalf("health = %+v", h)
	}

	sys.dns = false // someone sets the DNS servers back
	now = now.Add(15 * time.Second)
	g.Check(now)
	if !sys.dns || dns.applied != 1 {
		t.Fatalf("dns=%v applied=%d", sys.dns, dns.applied)
	}
	if got := ev.all(); len(got) != 1 || got[0] != "tamper: The DNS setting was changed and restored" {
		t.Fatalf("events = %v", got)
	}
	if h := g.Health(); !h.DNSOK {
		t.Fatalf("health after repair = %+v", h)
	}

	sys.dns = false
	now = now.Add(15 * time.Second)
	g.Check(now)
	if !sys.dns || dns.applied != 2 || len(ev.all()) != 1 {
		t.Fatalf("dns=%v applied=%d events=%v, want repaired again without a second event", sys.dns, dns.applied, ev.all())
	}
	sys.dns = false
	now = now.Add(11 * time.Minute)
	g.Check(now)
	if len(ev.all()) != 2 {
		t.Fatalf("events = %v", ev.all())
	}
}

func TestDNSSettingIsLeftAloneWhileTheFilterIsNotActive(t *testing.T) {
	sys, ev := newFakeSys(), &events{}
	dns := &fakeDNS{sys: sys, active: false, issue: "DNS filter could not start: address in use"}
	now := time.Now()
	g := newDNSGuard(sys, ev, dns, &now)
	g.Init()
	now = now.Add(15 * time.Second)
	g.Check(now)
	if dns.applied != 0 || sys.dns || len(ev.all()) != 0 {
		t.Fatalf("applied=%d dns=%v events=%v: the setting must not be forced in front of a filter that is not running", dns.applied, sys.dns, ev.all())
	}
	h := g.Health()
	if h.DNSOK || len(h.Issues) != 1 || h.Issues[0] != dns.issue {
		t.Fatalf("health = %+v", h)
	}
}

func TestUnrepairableDNSSettingShowsInHealthAndEvent(t *testing.T) {
	sys, ev := newFakeSys(), &events{}
	dns := &fakeDNS{sys: sys, active: true, err: errors.New("filter is not answering")}
	now := time.Now()
	g := newDNSGuard(sys, ev, dns, &now)
	g.Init()
	now = now.Add(15 * time.Second)
	g.Check(now)
	h := g.Health()
	if h.DNSOK || len(h.Issues) != 1 || h.Issues[0] != "The DNS setting is not applied" {
		t.Fatalf("health = %+v", h)
	}
	if got := ev.all(); len(got) != 1 || got[0] != "tamper: The DNS setting was changed and could not be restored" {
		t.Fatalf("events = %v", got)
	}
}

func TestGuardWithoutDNSIgnoresIt(t *testing.T) {
	sys, ev := newFakeSys(), &events{}
	now := time.Now()
	g := newGuard(sys, ev, &now)
	g.Init()
	g.Check(now.Add(time.Minute))
	if h := g.Health(); h.DNSOK || len(h.Issues) != 0 {
		t.Fatalf("health = %+v", h)
	}
}
