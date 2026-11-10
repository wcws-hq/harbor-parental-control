package ipc

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"

	"harbor/internal/agent/platform"
	"harbor/internal/agent/safego"
	"harbor/internal/proto"
)

const (
	// FreshFor is how long a helper report stays valid.
	FreshFor = 6 * time.Second
	// pollWait is how long a poll is held open.
	pollWait = 20 * time.Second
	cmdStale = 10 * time.Second

	// maxBody caps every request body. A screenshot result is the largest
	// message; its JPEG is capped below this, with room for base64 and JSON.
	maxBody = 1 << 20
	maxJPEG = 700 << 10
	// maxPixels bounds the size a result may claim for its frame.
	maxPixels = 8192

	maxConns = 32

	maxApp, maxTitle, maxIssue, maxIssues = 128, 300, 200, 10
	maxResultError                        = 300
)

// ErrNoHelper means no helper reported recently for the user.
var ErrNoHelper = errors.New("no helper is running for this user")

// Status is the last report of a helper together with when it arrived.
type Status struct {
	Report
	At time.Time
}

// Options configures a Server.
type Options struct {
	// Active returns the console user as the service believes it. Reports from
	// any other user are ignored.
	Active func() string
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// Peer names the user whose installed helper owns a loopback connection
	// (remote is the client's address, local the service's). It returns
	// platform.ErrNotHelper for any other process and platform.ErrPeerUnknown
	// when the lookup itself failed. Nil turns the check off, for tests and
	// developer mode.
	Peer func(remote, local netip.AddrPort) (string, error)
	// Nonce is what a helper started by the service presents when Peer cannot
	// tell who it is. Empty means such helpers are refused.
	Nonce string
	// MaxConns caps simultaneous connections; 32 when zero.
	MaxConns int
}

type queued struct {
	Command
	at time.Time
}

type owner struct {
	instance string
	status   Status
}

// Server is the service side of the helper channel.
type Server struct {
	o Options

	mu      sync.Mutex
	owners  map[string]*owner
	queues  map[string]chan queued
	waiters map[string]chan Result

	done chan struct{}
	once sync.Once
}

// NewServer returns a server that is ready to Serve.
func NewServer(o Options) *Server {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.MaxConns <= 0 {
		o.MaxConns = maxConns
	}
	return &Server{
		o:       o,
		owners:  map[string]*owner{},
		queues:  map[string]chan queued{},
		waiters: map[string]chan Result{},
		done:    make(chan struct{}),
	}
}

// Listen opens the loopback listener. On Windows no other program can bind the
// same port afterwards.
func Listen(addr string) (net.Listener, error) {
	lc := platform.ListenConfig()
	return lc.Listen(context.Background(), "tcp", addr)
}

// Serve handles requests on ln until ctx is cancelled.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	mux := http.NewServeMux()
	mux.HandleFunc(PathReport, s.guard(http.MethodPost, s.report))
	mux.HandleFunc(PathPoll, s.guard(http.MethodGet, s.poll))
	mux.HandleFunc(PathResult, s.guard(http.MethodPost, s.result))
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      pollWait + 25*time.Second,
		IdleTimeout:       time.Minute,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          slog.NewLogLogger(slog.Default().Handler(), slog.LevelDebug),
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, connKey{}, c)
		},
	}
	var g safego.Group
	g.Go("ipc-shutdown", func() {
		select {
		case <-ctx.Done():
		case <-s.done:
		}
		s.once.Do(func() { close(s.done) })
		sc, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if srv.Shutdown(sc) != nil {
			srv.Close()
		}
	})
	err := srv.Serve(newLimitListener(ln, s.o.MaxConns, s.o.Peer))
	s.once.Do(func() { close(s.done) })
	g.Wait()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// ------------------------------------------------------------------ connections

type connKey struct{}

// limitListener hands out at most max connections at a time and wraps each in
// a peerConn. Accept waits for a free slot, so a flood of connections queues in
// the kernel backlog instead of using memory and goroutines.
type limitListener struct {
	net.Listener
	sem       chan struct{}
	peer      func(remote, local netip.AddrPort) (string, error)
	closed    chan struct{}
	closeOnce sync.Once
}

func newLimitListener(ln net.Listener, max int, peer func(remote, local netip.AddrPort) (string, error)) *limitListener {
	return &limitListener{Listener: ln, sem: make(chan struct{}, max), peer: peer, closed: make(chan struct{})}
}

func (l *limitListener) Accept() (net.Conn, error) {
	select {
	case l.sem <- struct{}{}:
	case <-l.closed:
		return nil, net.ErrClosed
	}
	c, err := l.Listener.Accept()
	if err != nil {
		<-l.sem
		return nil, err
	}
	return &peerConn{Conn: c, peer: l.peer, release: func() { <-l.sem }}, nil
}

func (l *limitListener) Close() error {
	l.closeOnce.Do(func() { close(l.closed) })
	return l.Listener.Close()
}

// peerConn resolves who is on the other end the first time anything is read,
// on the connection's own goroutine, so a slow lookup never holds up Accept.
// A connection whose peer is some other program is closed unread.
type peerConn struct {
	net.Conn
	peer    func(remote, local netip.AddrPort) (string, error)
	release func()

	once      sync.Once
	user      string // set when the peer was verified
	err       error  // set when the peer must be refused
	closeOnce sync.Once
}

func addrPort(a net.Addr) (netip.AddrPort, error) {
	ap, err := netip.ParseAddrPort(a.String())
	if err != nil {
		return netip.AddrPort{}, err
	}
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()), nil
}

// resolve runs the peer check once. verified is true when the operating system
// named the helper; false with a nil error means the lookup failed and the
// request must prove itself with the nonce.
func (c *peerConn) resolve() (user string, verified bool, err error) {
	c.once.Do(func() {
		if c.peer == nil {
			return
		}
		remote, e1 := addrPort(c.Conn.RemoteAddr())
		local, e2 := addrPort(c.Conn.LocalAddr())
		if e1 != nil || e2 != nil {
			c.err = errors.New("unusable connection address")
			return
		}
		u, e := c.peer(remote, local)
		switch {
		case e == nil:
			c.user = strings.ToLower(u)
		case errors.Is(e, platform.ErrPeerUnknown):
			slog.Debug("helper connection owner is unknown", "err", e)
		default:
			slog.Warn("refused a connection to the helper port", "err", e)
			c.err = e
		}
	})
	return c.user, c.user != "", c.err
}

func (c *peerConn) Read(p []byte) (int, error) {
	if _, _, err := c.resolve(); err != nil {
		c.Close()
		return 0, err
	}
	return c.Conn.Read(p)
}

func (c *peerConn) Close() error {
	err := c.Conn.Close()
	c.closeOnce.Do(c.release)
	return err
}

// ------------------------------------------------------------------ handlers

// guard applies the checks every endpoint shares: loopback peer, expected
// method, a Host that names loopback (blocks DNS rebinding), no cross-site
// browser traffic, and JSON bodies only.
func (s *Server) guard(method string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		safego.Run("ipc-handler", func() {
			if ip, _, err := net.SplitHostPort(r.RemoteAddr); err != nil || !net.ParseIP(ip).IsLoopback() {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			if h, _, err := net.SplitHostPort(r.Host); err != nil || (h != "127.0.0.1" && h != "localhost" && h != "::1") {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			if r.Method != method {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			if method == http.MethodPost {
				if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
					http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
					return
				}
			}
			h(w, r)
		})
	}
}

// peerOf is who the operating system says owns the request's connection.
func peerOf(r *http.Request) (user string, verified bool) {
	if pc, ok := r.Context().Value(connKey{}).(*peerConn); ok {
		user, verified, _ = pc.resolve()
	}
	return user, verified
}

// authorize decides whether a request that claims to come from user is
// accepted. With a verified peer the claim must match the operating system's
// answer. When the lookup failed the request needs the service's nonce. With
// no peer check configured every loopback request passes.
func (s *Server) authorize(r *http.Request, user, nonce string) bool {
	if s.o.Peer == nil {
		return true
	}
	if peer, verified := peerOf(r); verified {
		return peer == user
	}
	return s.o.Nonce != "" && subtle.ConstantTimeCompare([]byte(nonce), []byte(s.o.Nonce)) == 1
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil {
		status := http.StatusBadRequest
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			status = http.StatusRequestEntityTooLarge
		}
		http.Error(w, http.StatusText(status), status)
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		http.Error(w, "bad request", http.StatusBadRequest)
		return false
	}
	return true
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func validUser(u string) bool { return u != "" && len(u) <= 128 }

func validInstance(i string) bool { return i != "" && len(i) <= 64 }

// clean makes helper-supplied text safe to store and show: valid UTF-8, no
// control characters, at most n characters.
func clean(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	if r := []rune(s); len(r) > n {
		s = string(r[:n])
	}
	return strings.TrimSpace(s)
}

// sanitize bounds every field of a report the helper controls.
func sanitize(rep *Report) {
	rep.Foreground = proto.Foreground{App: clean(rep.Foreground.App, maxApp), Title: clean(rep.Foreground.Title, maxTitle)}
	rep.ScreenIssue = clean(rep.ScreenIssue, maxIssue)
	if len(rep.Issues) > maxIssues {
		rep.Issues = rep.Issues[:maxIssues]
	}
	issues := rep.Issues[:0]
	for _, i := range rep.Issues {
		if i = clean(i, maxIssue); i != "" {
			issues = append(issues, i)
		}
	}
	rep.Issues = issues
}

func (s *Server) report(w http.ResponseWriter, r *http.Request) {
	var rep Report
	if !decode(w, r, &rep) {
		return
	}
	rep.User = strings.ToLower(rep.User)
	if !validUser(rep.User) || !validInstance(rep.Instance) {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if !s.authorize(r, rep.User, rep.Nonce) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	rep.Nonce = "" // never kept, never shown
	sanitize(&rep)
	now := s.o.Now()

	s.mu.Lock()
	defer s.mu.Unlock()
	for u, o := range s.owners {
		if now.Sub(o.status.At) > time.Minute {
			delete(s.owners, u)
		}
	}
	if rep.User != s.o.Active() {
		reply(w, ReportReply{Standby: true})
		return
	}
	if o := s.owners[rep.User]; o != nil && o.instance != rep.Instance && now.Sub(o.status.At) < FreshFor {
		reply(w, ReportReply{Standby: true})
		return
	}
	s.owners[rep.User] = &owner{instance: rep.Instance, status: Status{Report: rep, At: now}}
	reply(w, ReportReply{})
}

// isOwner reports whether instance currently owns user. Caller holds s.mu.
func (s *Server) isOwner(user, instance string) bool {
	o := s.owners[user]
	return o != nil && o.instance == instance && user == s.o.Active()
}

func (s *Server) queue(user string) chan queued {
	q := s.queues[user]
	if q == nil {
		q = make(chan queued, 16)
		s.queues[user] = q
	}
	return q
}

func (s *Server) poll(w http.ResponseWriter, r *http.Request) {
	user := strings.ToLower(r.URL.Query().Get("user"))
	instance := r.URL.Query().Get("instance")
	if !validUser(user) || !validInstance(instance) {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	ok := s.isOwner(user, instance)
	q := s.queue(user)
	s.mu.Unlock()
	// Ownership was granted to an authorized report. On a verified connection
	// the peer must also be that user; on an unverified one the random
	// instance id the report established is the credential.
	if peer, verified := peerOf(r); s.o.Peer != nil && verified && peer != user {
		ok = false
	}
	if !ok {
		select {
		case <-time.After(time.Second):
		case <-r.Context().Done():
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	timer := time.NewTimer(pollWait)
	defer timer.Stop()
	for {
		select {
		case c := <-q:
			if s.o.Now().Sub(c.at) > cmdStale {
				continue
			}
			reply(w, c.Command)
			return
		case <-timer.C:
			w.WriteHeader(http.StatusNoContent)
			return
		case <-r.Context().Done():
			return
		case <-s.done:
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
}

// checkResult bounds what a helper may send back. A screenshot must look like a
// JPEG of a plausible size; anything else is dropped and reported as an error.
func checkResult(res *Result) {
	res.Error = clean(res.Error, maxResultError)
	if len(res.JPEG) == 0 && res.W == 0 && res.H == 0 {
		return
	}
	jpeg := res.JPEG
	valid := len(jpeg) >= 4 && len(jpeg) <= maxJPEG &&
		jpeg[0] == 0xFF && jpeg[1] == 0xD8 && jpeg[len(jpeg)-2] == 0xFF && jpeg[len(jpeg)-1] == 0xD9 &&
		res.W > 0 && res.W <= maxPixels && res.H > 0 && res.H <= maxPixels
	if !valid {
		*res = Result{ID: res.ID, Error: "the helper sent an invalid screenshot"}
	}
}

func (s *Server) result(w http.ResponseWriter, r *http.Request) {
	var res Result
	if !decode(w, r, &res) {
		return
	}
	// With a verified peer, only the console user's helper may answer.
	if peer, verified := peerOf(r); s.o.Peer != nil && verified && peer != s.o.Active() {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	checkResult(&res)
	s.mu.Lock()
	ch := s.waiters[res.ID]
	delete(s.waiters, res.ID)
	s.mu.Unlock()
	if ch != nil {
		ch <- res // buffered, never blocks
	}
	reply(w, struct{}{})
}

// Status returns the most recent report of user's helper when it is fresh.
func (s *Server) Status(user string) (Status, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.owners[user]
	if o == nil || s.o.Now().Sub(o.status.At) > FreshFor {
		return Status{}, false
	}
	return o.status, true
}

func (s *Server) do(ctx context.Context, user string, c Command, timeout time.Duration) (Result, error) {
	c.ID = uuid.NewString()
	s.mu.Lock()
	o := s.owners[user]
	if o == nil || s.o.Now().Sub(o.status.At) > FreshFor {
		s.mu.Unlock()
		return Result{}, ErrNoHelper
	}
	q := s.queue(user)
	ch := make(chan Result, 1)
	s.waiters[c.ID] = ch
	select {
	case q <- queued{Command: c, at: s.o.Now()}:
	default:
		delete(s.waiters, c.ID)
		s.mu.Unlock()
		return Result{}, errors.New("helper is busy")
	}
	s.mu.Unlock()

	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case res := <-ch:
		if res.Error != "" {
			return res, errors.New(res.Error)
		}
		return res, nil
	case <-t.C:
		err := fmt.Errorf("helper did not answer %s in time", c.Cmd)
		s.forget(c.ID)
		return Result{}, err
	case <-ctx.Done():
		s.forget(c.ID)
		return Result{}, ctx.Err()
	}
}

func (s *Server) forget(id string) {
	s.mu.Lock()
	delete(s.waiters, id)
	s.mu.Unlock()
}

// Lock asks the helper of user to lock the session.
func (s *Server) Lock(ctx context.Context, user string) error {
	_, err := s.do(ctx, user, Command{Cmd: CmdLock}, 8*time.Second)
	return err
}

// Notify shows a message to user.
func (s *Server) Notify(ctx context.Context, user, title, text string) error {
	_, err := s.do(ctx, user, Command{Cmd: CmdNotify, Title: title, Text: text}, 8*time.Second)
	return err
}

// Shot is one captured frame.
type Shot struct {
	JPEG []byte
	W, H int
}

// Screenshot captures the primary display of user.
func (s *Server) Screenshot(ctx context.Context, user string, maxWidth, quality int) (Shot, error) {
	res, err := s.do(ctx, user, Command{Cmd: CmdScreenshot, MaxWidth: maxWidth, Quality: quality}, 15*time.Second)
	if err != nil {
		return Shot{}, err
	}
	return Shot{JPEG: res.JPEG, W: res.W, H: res.H}, nil
}
