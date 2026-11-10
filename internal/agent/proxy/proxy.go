// Package proxy is the filtering HTTP proxy at the heart of the agent. It
// listens on loopback, is installed as the system proxy, and for monitored
// users applies the policy: it blocks sites with a block page, reads search
// queries, forces safe search, logs what was visited and lets a child ask a
// parent for permission. Unmonitored users get a transparent tunnel.
//
// HTTPS is decrypted with the local root CA only when needed: blocked hosts
// (to show the page), search engines, approval mode, or when the policy asks
// for full inspection. Everything else is tunnelled and only the host name is
// logged. A host whose clients keep refusing our certificate, such as an app
// that pins its own, is learned into a bypass list, but never one the policy
// must inspect (search engines, YouTube, approved-mode hosts that are not
// approved, or any host when full inspection is on).
package proxy

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"strconv"
	"sync"
	"time"

	"harbor/internal/agent/pki"
	"harbor/internal/agent/safego"
	"harbor/internal/agent/state"
	"harbor/internal/agent/throttle"
	"harbor/internal/policy"
	"harbor/internal/proto"
)

const (
	maxConns      = 4000
	tunnelIdle    = 10 * time.Minute
	dialTimeout   = 15 * time.Second
	handshakeWait = 10 * time.Second

	// A bypass entry is learned at most once per host per bypassHostGap and
	// at most bypassLearnMax times per bypassLearnWindow overall.
	bypassHostGap     = time.Hour
	bypassLearnMax    = 12
	bypassLearnWindow = time.Hour
)

// Asker delivers a child's permission request to the parent.
type Asker interface {
	SendAsk(proto.Ask) error
}

// Config wires the proxy to the rest of the agent.
type Config struct {
	CA     *pki.CA
	Store  *state.Store
	Events state.Emitter
	Asker  Asker
	// Active returns the user at the console.
	Active func() string
	// DataDir is where the learned bypass list is kept. Empty keeps it in memory.
	DataDir string
	// CAOK reports whether the operating system currently trusts our CA. Hosts
	// are only learned into the bypass list while it does, otherwise a removed
	// CA would silently switch filtering off. Nil means always trusted.
	CAOK func() bool
	// Usage returns the active seconds a user has used today, for the time page.
	Usage func(user string) int
	// OnSite is told about each page navigation, for the live device state.
	OnSite func(proto.SiteInfo)
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// Dial opens upstream connections; a plain dialer when nil.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// UpstreamTLS configures TLS towards websites; system roots when nil.
	UpstreamTLS *tls.Config
}

// Server is the proxy.
type Server struct {
	cfg  Config
	now  func() time.Time
	port string

	transport *http.Transport
	rp        *httputil.ReverseProxy
	bypass    *Bypass
	gate      *throttle.Gate
	decisions *Decisions
	asks      *askLimiter // asks that reach the parent
	askGate   *askLimiter // every request to /__harbor/ask, before any decision work
	sem       chan struct{}

	mitmL   *mitmListener
	mitmSrv *http.Server
	plain   *http.Server

	strikeMu sync.Mutex
	strikes  map[string][]time.Time

	learnMu sync.Mutex
	learned []time.Time // when recent bypass entries were learned

	connMu sync.Mutex
	conns  map[net.Conn]struct{}
}

// New builds a proxy; call Serve to run it.
func New(cfg Config) *Server {
	s := &Server{
		cfg:       cfg,
		now:       cfg.Now,
		sem:       make(chan struct{}, maxConns),
		strikes:   map[string][]time.Time{},
		conns:     map[net.Conn]struct{}{},
		mitmL:     newMitmListener(),
		asks:      newAskLimiter(asksPerMin),
		askGate:   newAskLimiter(askRequestsPerMin),
		decisions: nil,
	}
	if s.now == nil {
		s.now = time.Now
	}
	s.gate = throttle.New()
	s.decisions = NewDecisions(s.now)
	bp := ""
	if cfg.DataDir != "" {
		bp = cfg.DataDir + "/bypass.json"
	}
	s.bypass = LoadBypass(bp, s.now)

	dial := cfg.Dial
	if dial == nil {
		d := &net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}
		dial = d.DialContext
	}
	s.transport = &http.Transport{
		Proxy:                 nil, // never loop back into the system proxy
		DialContext:           dial,
		TLSClientConfig:       cfg.UpstreamTLS,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   15 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConns:          256,
		MaxIdleConnsPerHost:   16,
		ExpectContinueTimeout: time.Second,
	}
	s.rp = &httputil.ReverseProxy{
		Rewrite:        s.rewrite,
		Transport:      s.transport,
		FlushInterval:  -1,
		ModifyResponse: s.modifyResponse,
		ErrorHandler:   s.proxyError,
		ErrorLog:       log.New(io.Discard, "", 0),
	}
	quiet := slog.NewLogLogger(slog.Default().Handler(), slog.LevelDebug)
	s.plain = &http.Server{
		Handler:           http.HandlerFunc(s.serveProxy),
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          quiet,
	}
	s.mitmSrv = &http.Server{
		Handler:           http.HandlerFunc(s.serveMITM),
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          quiet,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			if mc, ok := c.(*mitmConn); ok {
				return context.WithValue(ctx, mitmKey{}, mc)
			}
			return ctx
		},
	}
	return s
}

// Decisions exposes the answer store so the server link can feed it.
func (s *Server) Decisions() *Decisions { return s.decisions }

// Bypassed reports whether a host is on the learned bypass list.
func (s *Server) Bypassed(host string) bool { return s.bypass.Has(host) }

// Serve accepts proxy connections on ln until ctx is done.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		return err
	}
	s.port = port

	var g safego.Group
	g.Go("proxy-mitm", func() { s.mitmSrv.Serve(s.mitmL) })
	g.Go("proxy-shutdown", func() {
		<-ctx.Done()
		sc, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		s.plain.Shutdown(sc)
		s.mitmL.Close()
		s.mitmSrv.Shutdown(sc)
		s.mitmSrv.Close()
		s.closeAll()
		s.transport.CloseIdleConnections()
	})
	err = s.plain.Serve(ln)
	g.Wait()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (s *Server) track(c net.Conn) {
	s.connMu.Lock()
	s.conns[c] = struct{}{}
	s.connMu.Unlock()
}

func (s *Server) untrack(c net.Conn) {
	s.connMu.Lock()
	delete(s.conns, c)
	s.connMu.Unlock()
}

func (s *Server) closeAll() {
	s.connMu.Lock()
	open := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		open = append(open, c)
	}
	s.connMu.Unlock()
	for _, c := range open {
		c.Close()
	}
}

// acquire takes one of the connection slots. The returned function releases
// it and is safe to call more than once.
func (s *Server) acquire() (release func(), ok bool) {
	select {
	case s.sem <- struct{}{}:
	default:
		return nil, false
	}
	var once sync.Once
	return func() { once.Do(func() { <-s.sem }) }, true
}

// allow is the throttle: it lets key through once per ttl.
func (s *Server) allow(key string, ttl time.Duration) bool {
	return s.gate.Allow(key, ttl, s.now())
}

// actor is who the traffic is attributed to right now.
type actor struct {
	user string
	prof *proto.Profile
	snap *state.Snapshot
}

func (s *Server) actor() actor {
	snap := s.cfg.Store.Snapshot()
	u := s.cfg.Active()
	return actor{user: u, prof: snap.ProfileFor(u), snap: snap}
}

// decide evaluates a host for the actor, honouring a fresh local grant.
func (s *Server) decide(a actor, host string, kind policy.Kind) policy.Decision {
	now := s.now()
	d := a.snap.Engine.Decide(a.prof, host, kind, now)
	if d.Action == policy.Ask && s.decisions.Granted(host, now) {
		return policy.Decision{Action: policy.Allow, Reason: "granted"}
	}
	return d
}

// isSelf reports whether host:port is this proxy or the helper channel, which
// must never be reachable through the proxy.
func (s *Server) isSelf(host, port string) bool {
	if port != s.port && port != strconv.Itoa(proto.IPCPort) {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}
