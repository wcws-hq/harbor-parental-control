package proxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"harbor/internal/agent/safego"
	"harbor/internal/policy"
	"harbor/internal/proto"
)

// serveProxy is the handler of the proxy port: CONNECT tunnels and plain HTTP
// requests in absolute form.
func (s *Server) serveProxy(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		s.connect(w, r)
		return
	}
	s.servePlain(w, r)
}

// connect handles CONNECT host:port.
func (s *Server) connect(w http.ResponseWriter, r *http.Request) {
	host, port, ok := splitHost(r.Host, "443")
	if !ok {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if s.isSelf(host, port) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	release, ok := s.acquire()
	if !ok {
		http.Error(w, "too many connections", http.StatusServiceUnavailable)
		return
	}
	released := false
	defer func() {
		if !released {
			release()
		}
	}()

	a := s.actor()
	must := a.prof != nil && host != helpHost && s.mustInspect(a, host)
	inspect, blocked := false, false
	var blockDecision policy.Decision
	if a.prof == nil && host == helpHost {
		http.Error(w, "not available", http.StatusNotFound)
		return
	}
	if a.prof != nil && host == helpHost {
		// the time page: always answered here, on any port, never dialled
		inspect = true
	} else if a.prof != nil {
		d := s.decide(a, host, policy.Tunnel)
		switch d.Action {
		case policy.Block, policy.Ask:
			if port != "443" {
				// cannot tell what protocol this is, so it cannot be shown a page
				s.emitBlock(a.user, host, "https://"+net.JoinHostPort(host, port)+"/", d, false)
				http.Error(w, "blocked", http.StatusForbidden)
				return
			}
			inspect, blocked = true, true
			blockDecision = d
		default:
			inspect = port == "443" && s.shouldInspect(a, host) && (must || !s.bypass.Has(host))
		}
	}

	var upstream net.Conn
	if !inspect {
		ctx, cancel := context.WithTimeout(r.Context(), dialTimeout)
		c, err := s.dial(ctx, net.JoinHostPort(host, port))
		cancel()
		if err != nil {
			slog.Debug("tunnel dial failed", "host", host, "err", err)
			http.Error(w, "cannot reach "+host, http.StatusBadGateway)
			return
		}
		upstream = c
	}

	hj, ok := w.(http.Hijacker)
	if !ok {
		if upstream != nil {
			upstream.Close()
		}
		http.Error(w, "unsupported", http.StatusInternalServerError)
		return
	}
	raw, brw, err := hj.Hijack()
	if err != nil {
		if upstream != nil {
			upstream.Close()
		}
		return
	}
	client := &bufConn{Conn: raw, br: brw.Reader}
	if _, err := raw.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		raw.Close()
		if upstream != nil {
			upstream.Close()
		}
		return
	}

	if !inspect {
		if a.prof != nil && s.allow("web|"+a.user+"|"+host, time.Minute) {
			s.cfg.Events.Emit(proto.KindWeb, a.user, proto.WebData{Host: host, URL: "https://" + host + "/"})
		}
		s.track(client)
		s.track(upstream)
		pipe(client, upstream)
		s.untrack(client)
		s.untrack(upstream)
		return
	}

	released = true
	mc := &mitmConn{srv: s, host: host, port: port, blocked: blocked, decision: blockDecision, user: a.user, release: release, mustInspect: must}
	safego.Run("proxy-mitm-setup", func() { s.startMITM(client, mc) })
}

func (s *Server) dial(ctx context.Context, addr string) (net.Conn, error) {
	if s.cfg.Dial != nil {
		return s.cfg.Dial(ctx, "tcp", addr)
	}
	return s.transport.DialContext(ctx, "tcp", addr)
}

func (s *Server) shouldInspect(a actor, host string) bool {
	return a.snap.Policy.Settings.InspectAllHTTPS || a.prof.Mode == "approved" || isSearchHost(host)
}

// mustInspect reports whether policy needs host decrypted whatever any client
// does: search engines and YouTube (queries, safe search), every host when
// full inspection is on, and in approved mode every host the child has not been
// given. Such a host is never tunnelled because of a learned bypass entry.
func (s *Server) mustInspect(a actor, host string) bool {
	if isSearchHost(host) || a.snap.Policy.Settings.InspectAllHTTPS {
		return true
	}
	return a.prof.Mode == "approved" && s.decide(a, host, policy.Navigation).Action != policy.Allow
}

// startMITM terminates the client's TLS with a leaf certificate for the host
// and hands the connection to the MITM HTTP server. It runs after the 200 was
// sent to the client.
func (s *Server) startMITM(client *bufConn, mc *mitmConn) {
	client.SetReadDeadline(s.now().Add(handshakeWait))
	first, err := client.br.Peek(1)
	if err != nil {
		// The client opened a tunnel and closed it without speaking; browsers
		// do this for speculative connections.
		client.Close()
		mc.finish()
		return
	}
	if first[0] != 0x16 { // not a TLS handshake record
		s.fallbackTunnel(client, mc)
		return
	}

	cfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"http/1.1"},
		GetCertificate: func(hi *tls.ClientHelloInfo) (*tls.Certificate, error) {
			name := hi.ServerName
			if name == "" {
				name = mc.host
			}
			if strings.EqualFold(hi.ServerName, mc.host) {
				mc.certSent.Store(true)
			}
			return s.cfg.CA.Leaf(name)
		},
	}
	tc := tls.Server(client, cfg)
	ctx, cancel := context.WithTimeout(context.Background(), handshakeWait)
	err = tc.HandshakeContext(ctx)
	cancel()
	if err != nil {
		s.aborted(mc, err)
		tc.Close()
		mc.finish()
		return
	}
	client.SetReadDeadline(time.Time{})
	mc.Conn = tc
	s.track(mc)
	if !s.mitmL.push(mc) {
		mc.Close()
	}
}

// fallbackTunnel serves a CONNECT that turned out not to carry TLS: allowed
// hosts are tunnelled as is, blocked ones are dropped.
func (s *Server) fallbackTunnel(client *bufConn, mc *mitmConn) {
	defer mc.finish()
	client.SetReadDeadline(time.Time{})
	if mc.blocked || mc.host == helpHost {
		client.Close()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	up, err := s.dial(ctx, net.JoinHostPort(mc.host, mc.port))
	cancel()
	if err != nil {
		client.Close()
		return
	}
	s.track(client)
	s.track(up)
	pipe(client, up)
	s.untrack(client)
	s.untrack(up)
}

// aborted is called when a client walked away from a MITM connection before
// sending any request. A TLS alert about our certificate means the client
// does not trust the local CA for this host; a plain close counts as a strike.
func (s *Server) aborted(mc *mitmConn, err error) {
	if mc.blocked {
		// The connection was blocked either way, so it counts as a block in the
		// parent's record. The browser walked away from the block page handshake,
		// so no page was shown: report the reason separately for diagnosis.
		s.emitBlock(mc.user, mc.host, "https://"+mc.host+"/", mc.decision, false)
		slog.Warn("browser did not accept the block page TLS handshake", "host", mc.host, "err", err)
		if s.allow("handshake|"+mc.host, handshakeEventTTL) {
			s.cfg.Events.Emit(proto.KindTamper, mc.user, proto.TamperData{Detail: "A browser did not accept the block page for " + mc.host + ": " + err.Error()})
		}
		return
	}
	if !mc.certSent.Load() {
		// The client never got as far as seeing our certificate for this host
		// (garbage, a wrong or missing server name, an early close). That says
		// nothing about pinning, so it must not be able to switch inspection off.
		slog.Debug("tls connection ended before our certificate was shown", "host", mc.host, "err", err)
		return
	}
	certAlert := isCertAlert(err)
	if !certAlert && !s.strike(mc.host) {
		slog.Debug("tls connection ended before a request", "host", mc.host, "err", err)
		return
	}
	if s.cfg.CAOK != nil && !s.cfg.CAOK() {
		return
	}
	s.learnBypass(mc)
}

// learnBypass handles a client that refused our certificate for a host. A host
// policy requires to inspect stays inspected and the parent is told; any other
// host, such as an app that pins its certificate, is tunnelled from now on.
// Learning is rate limited per host and overall, and every learned host is
// reported, so a child cannot quietly build a list of uninspected sites.
func (s *Server) learnBypass(mc *mitmConn) {
	if mc.mustInspect {
		slog.Warn("client rejected the local certificate for a host that must be inspected", "host", mc.host)
		if s.allow("rejected|"+mc.host, handshakeEventTTL) {
			s.cfg.Events.Emit(proto.KindTamper, mc.user, proto.TamperData{Detail: "A program did not accept Harbor's certificate for " + mc.host + ". Harbor keeps inspecting that site"})
		}
		return
	}
	if s.bypass.Has(mc.host) || !s.allow("learn|"+mc.host, bypassHostGap) || !s.takeLearnSlot() {
		return
	}
	if s.bypass.Add(mc.host) {
		slog.Info("client rejected the local certificate, tunnelling this host from now on", "host", mc.host)
		s.cfg.Events.Emit(proto.KindTamper, mc.user, proto.TamperData{Detail: "A program did not accept Harbor's certificate for " + mc.host + ", so Harbor now tunnels that site without inspecting it for 24 hours"})
	}
}

// takeLearnSlot allows at most bypassLearnMax new bypass entries per
// bypassLearnWindow, whatever the hosts.
func (s *Server) takeLearnSlot() bool {
	now := s.now()
	s.learnMu.Lock()
	defer s.learnMu.Unlock()
	kept := s.learned[:0]
	for _, t := range s.learned {
		if now.Sub(t) < bypassLearnWindow {
			kept = append(kept, t)
		}
	}
	s.learned = kept
	if len(s.learned) >= bypassLearnMax {
		return false
	}
	s.learned = append(s.learned, now)
	return true
}

func isCertAlert(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	if !strings.Contains(msg, "remote error: tls:") {
		return false
	}
	for _, m := range []string{"unknown certificate", "bad certificate", "certificate unknown", "unsupported certificate", "unknown ca"} {
		if strings.Contains(msg, m) {
			return true
		}
	}
	return false
}

const (
	strikeWindow = time.Minute
	strikeLimit  = 3
)

// strike records an unexplained early close and reports whether the host has
// now done it often enough to be bypassed.
func (s *Server) strike(host string) bool {
	now := s.now()
	s.strikeMu.Lock()
	defer s.strikeMu.Unlock()
	kept := s.strikes[host][:0]
	for _, t := range s.strikes[host] {
		if now.Sub(t) < strikeWindow {
			kept = append(kept, t)
		}
	}
	kept = append(kept, now)
	if len(kept) >= strikeLimit {
		delete(s.strikes, host)
		return true
	}
	if len(s.strikes) > 2048 {
		s.strikes = map[string][]time.Time{}
	}
	s.strikes[host] = kept
	return false
}

// ------------------------------------------------------------------ MITM conn

type mitmKey struct{}

// bufConn is a hijacked connection that first returns bytes the HTTP server
// had already buffered.
type bufConn struct {
	net.Conn
	br *bufio.Reader
}

func (c *bufConn) Read(p []byte) (int, error) { return c.br.Read(p) }

func (c *bufConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return c.Conn.Close()
}

// mitmConn is a decrypted client connection served by the MITM HTTP server.
type mitmConn struct {
	net.Conn // the TLS connection, set after the handshake
	srv      *Server
	host     string // CONNECT target; upstream requests go here
	port     string
	blocked  bool
	decision policy.Decision // why it is blocked, when blocked
	user     string
	release  func()
	// mustInspect marks a host that policy requires to be decrypted: it is
	// never tunnelled because a client refused our certificate.
	mustInspect bool

	// certSent is set once the handshake reached the point where the client was
	// shown our certificate for this very host name. Only then does a client
	// walking away say anything about our certificate.
	certSent  atomic.Bool
	gotBytes  atomic.Bool
	abortOnce sync.Once
	closeOnce sync.Once
}

func (c *mitmConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.gotBytes.Store(true)
	}
	if err != nil && !c.gotBytes.Load() {
		c.abortOnce.Do(func() { c.srv.aborted(c, err) })
	}
	return n, err
}

// finish releases the connection slot without touching the socket.
func (c *mitmConn) finish() { c.closeOnce.Do(func() { c.release() }) }

func (c *mitmConn) Close() error {
	var err error
	if c.Conn != nil {
		err = c.Conn.Close()
	}
	c.srv.untrack(c)
	c.finish()
	return err
}

// mitmListener feeds finished TLS connections to the MITM HTTP server.
type mitmListener struct {
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

func newMitmListener() *mitmListener {
	return &mitmListener{ch: make(chan net.Conn), done: make(chan struct{})}
}

func (l *mitmListener) push(c net.Conn) bool {
	select {
	case l.ch <- c:
		return true
	case <-l.done:
		return false
	}
}

func (l *mitmListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *mitmListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *mitmListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }

// ------------------------------------------------------------------ tunnel

var bufPool = sync.Pool{New: func() any { b := make([]byte, 32<<10); return &b }}

// pipe copies both ways until both directions end. Each read and write has an
// idle deadline that is pushed forward on every transfer, so long downloads
// and streams are never cut while a dead connection is eventually freed.
func pipe(a, b net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	cp := func(dst, src net.Conn) {
		defer wg.Done()
		bp := bufPool.Get().(*[]byte)
		defer bufPool.Put(bp)
		buf := *bp
		for {
			src.SetReadDeadline(time.Now().Add(tunnelIdle))
			n, err := src.Read(buf)
			if n > 0 {
				dst.SetWriteDeadline(time.Now().Add(tunnelIdle))
				if _, werr := dst.Write(buf[:n]); werr != nil {
					err = werr
				}
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					if cw, ok := dst.(interface{ CloseWrite() error }); ok {
						cw.CloseWrite()
						return
					}
				}
				a.Close()
				b.Close()
				return
			}
		}
	}
	go safego.Run("proxy-pipe", func() { cp(a, b) })
	go safego.Run("proxy-pipe", func() { cp(b, a) })
	wg.Wait()
	a.Close()
	b.Close()
}
