// Package service assembles the agent service: the filtering proxy, the helper
// channel, enforcement, tamper repair and the connection to the server. It is
// what runs as SYSTEM on Windows and as root on macOS.
package service

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"harbor/internal/agent/config"
	"harbor/internal/agent/dnsfilter"
	"harbor/internal/agent/enforce"
	"harbor/internal/agent/guard"
	"harbor/internal/agent/ipc"
	"harbor/internal/agent/link"
	"harbor/internal/agent/pki"
	"harbor/internal/agent/platform"
	"harbor/internal/agent/proxy"
	"harbor/internal/agent/safego"
	"harbor/internal/agent/spool"
	"harbor/internal/agent/state"
	"harbor/internal/proto"
)

const (
	spoolLimit   = 50 << 20
	shutdownWait = 10 * time.Second
)

// Options configures Run.
type Options struct {
	Sys     platform.SystemSide
	Version string
	// DataDir overrides Sys.DataDir() when set.
	DataDir string
	// Dev skips the tamper repair loop. The system layer in developer mode
	// changes nothing, so there is nothing to repair.
	Dev bool
	// ProxyAddr, IPCAddr and DNSAddr override the loopback listen addresses
	// (tests, developer mode). DNSAddr replaces the whole default list; the
	// default is 127.0.0.1:53 and [::1]:53, or 127.0.0.1:5353 in developer mode.
	ProxyAddr string
	IPCAddr   string
	DNSAddr   string
	// Ready, when set, is called once both listeners are open with the
	// addresses actually bound, which matters when a port was 0.
	Ready func(proxyAddr, ipcAddr string)
}

// Run starts every part of the service and blocks until ctx is cancelled or a
// part fails for good.
func Run(ctx context.Context, o Options) error {
	dir := o.DataDir
	if dir == "" {
		dir = o.Sys.DataDir()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("data dir: %w", err)
	}
	if err := o.Sys.HardenDataDir(); err != nil {
		slog.Error("cannot restrict the data directory", "err", err)
	}
	slog.Info("service starting", "version", o.Version, "dir", dir, "dev", o.Dev)

	ca, err := pki.LoadOrCreate(dir)
	if err != nil {
		return fmt.Errorf("local CA: %w", err)
	}
	if err := o.Sys.HardenDataDir(); err != nil {
		slog.Error("cannot restrict the data directory", "err", err)
	}
	store := state.NewStore(dir)
	sp, err := spool.Open(filepath.Join(dir, "spool"), spoolLimit)
	if err != nil {
		return fmt.Errorf("event spool: %w", err)
	}
	defer sp.Close()
	id := state.NewIdentity(o.Sys)

	proxyAddr := orDefault(o.ProxyAddr, net.JoinHostPort("127.0.0.1", strconv.Itoa(proto.ProxyPort)))
	ipcAddr := orDefault(o.IPCAddr, net.JoinHostPort("127.0.0.1", strconv.Itoa(proto.IPCPort)))
	lc := platform.ListenConfig()
	proxyLn, err := lc.Listen(ctx, "tcp", proxyAddr)
	if err != nil {
		return fmt.Errorf("proxy port: %w", err)
	}
	defer proxyLn.Close()
	ipcLn, err := ipc.Listen(ipcAddr)
	if err != nil {
		return fmt.Errorf("helper port: %w", err)
	}
	defer ipcLn.Close()

	var (
		enf *enforce.Enforcer
		lk  *link.Link
		prx *proxy.Server
	)
	ipcSrv := ipc.NewServer(ipc.Options{Active: id.Active, Peer: o.Sys.HelperPeer, Nonce: o.Sys.HelperNonce()})
	enf, err = enforce.New(enforce.Options{Store: store, Identity: id, Helper: ipcSrv, Sys: o.Sys, Events: sp, Dir: dir,
		Screens: screenFunc(func(f proto.Screen) error { return lk.SendScreen(f) }),
	})
	if err != nil {
		return err
	}

	var gd *guard.Guard
	dnsMgr := dnsfilter.NewManager(dnsfilter.New(dnsfilter.Config{
		Store: store, Active: id.Active, Events: sp,
		Granted:    func(host string, now time.Time) bool { return prx.Decisions().Granted(host, now) },
		ServerHost: serverHost(dir),
		Upstreams:  o.Sys.UpstreamDNS,
		// nothing is pointed at the filter in developer mode, so a local
		// resolver cannot loop back into it
		AllowLoopbackUpstream: o.Dev,
	}), dnsfilter.ManagerOptions{
		Addrs: dnsAddrs(o), Sys: o.Sys, Events: sp,
		Changed: func() { gd.Refresh() },
	})

	gd = guard.New(guard.Options{
		Sys: o.Sys, Events: sp, CAPath: ca.CertPath, ProxyPort: portOf(proxyLn.Addr()), DNS: dnsMgr,
	})

	var site siteTracker
	lk = link.New(link.Options{
		Dir: dir, Version: o.Version, Store: store, Spool: sp,
		State: func() proto.DeviceState { return deviceState(enf, gd, &site) },
		OnCmd: enf.HandleCmd,
		OnDecision: func(d proto.Decision) {
			prx.Decisions().OnDecision(d)
			if d.Kind == "time" && d.Decision == "allow" && d.Minutes > 0 {
				if user := id.Active(); user != "" {
					safego.Run("time-approved-notice", func() { announceMoreTime(ipcSrv, user, d.Minutes) })
				}
			}
		},
	})
	prx = proxy.New(proxy.Config{
		CA: ca, Store: store, Events: sp, Asker: lk, Active: id.Active, DataDir: dir,
		CAOK: gd.CAOK, OnSite: site.set, Usage: enf.UsedToday,
	})

	// The proxy is listening before the system is pointed at it.
	gd.Init()
	if o.Ready != nil {
		o.Ready(proxyLn.Addr().String(), ipcLn.Addr().String())
	}

	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	fatal := make(chan error, 1)
	fail := func(what string, err error) {
		if err != nil && rctx.Err() == nil {
			select {
			case fatal <- fmt.Errorf("%s: %w", what, err):
			default:
			}
		}
	}

	var g safego.Group
	g.Loop(rctx, "proxy", func(c context.Context) { fail("proxy", prx.Serve(c, proxyLn)) })
	g.Loop(rctx, "ipc", func(c context.Context) { fail("helper channel", ipcSrv.Serve(c, ipcLn)) })
	g.Loop(rctx, "identity", id.Run)
	g.Loop(rctx, "enforce", enf.Run)
	g.Loop(rctx, "link", lk.Run)
	if !o.Dev {
		g.Loop(rctx, "guard", gd.Run)
	}
	g.Loop(rctx, "dns", dnsMgr.Run)

	var result error
	select {
	case <-ctx.Done():
	case result = <-fatal:
		slog.Error("service failed", "err", result)
	}
	cancel()
	done := make(chan struct{})
	go func() { g.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(shutdownWait):
		slog.Warn("shutdown timed out")
	}
	slog.Info("service stopped")
	return result
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func portOf(a net.Addr) int {
	_, p, _ := net.SplitHostPort(a.String())
	n, _ := strconv.Atoi(p)
	return n
}

// dnsAddrs is where the DNS filter listens. Port 53 is what the operating
// system's resolver uses; developer mode stays on a high port.
func dnsAddrs(o Options) []string {
	switch {
	case o.DNSAddr != "":
		return []string{o.DNSAddr}
	case o.Dev:
		return []string{"127.0.0.1:5353"}
	}
	return []string{"127.0.0.1:53", "[::1]:53"}
}

// serverHost returns a function that reads the paired server's host name from
// the agent's configuration.
func serverHost(dir string) func() string {
	return func() string {
		c, err := config.Load(dir)
		if err != nil {
			return ""
		}
		u, err := url.Parse(c.Server)
		if err != nil {
			return ""
		}
		return u.Hostname()
	}
}

// screenFunc adapts a function to the enforcer's screenshot sink.
type screenFunc func(proto.Screen) error

func (f screenFunc) SendScreen(s proto.Screen) error { return f(s) }

// siteTracker remembers the latest page the child opened.
type siteTracker struct {
	mu   sync.Mutex
	last *proto.SiteInfo
}

func (s *siteTracker) set(i proto.SiteInfo) {
	s.mu.Lock()
	s.last = &i
	s.mu.Unlock()
}

func (s *siteTracker) get() *proto.SiteInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last == nil {
		return nil
	}
	c := *s.last
	return &c
}

// deviceState merges what the enforcer, the guard and the proxy know.
func deviceState(enf *enforce.Enforcer, gd *guard.Guard, site *siteTracker) proto.DeviceState {
	v := enf.View()
	h := gd.Health()
	issues := append([]string{}, h.Issues...)
	issues = append(issues, v.Issues...)
	sessions := v.Sessions
	if sessions == nil {
		sessions = []proto.Session{}
	}
	return proto.DeviceState{
		TS:           proto.Now(),
		Sessions:     sessions,
		ActiveUser:   v.ActiveUser,
		Locked:       v.Locked,
		LockReason:   v.LockReason,
		IdleSec:      v.IdleSec,
		Foreground:   v.Foreground,
		Site:         site.get(),
		UsedTodaySec: v.UsedTodaySec,
		ScreenOn:     v.ScreenOn,
		Health: proto.Health{
			ProxyOK: h.ProxyOK, CAOK: h.CAOK, QUICBlocked: h.QUICBlocked, DNSOK: h.DNSOK,
			HelperOK: v.HelperOK, ScreenOK: v.ScreenOK,
			Issues: issues,
		},
	}
}

// announceMoreTime tells the child that the parent approved a time request.
func announceMoreTime(h *ipc.Server, user string, minutes int) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := h.Notify(ctx, user, "Harbor", fmt.Sprintf("Approved: %d more minutes", minutes)); err != nil {
		slog.Debug("cannot show message", "user", user, "err", err)
	}
}
