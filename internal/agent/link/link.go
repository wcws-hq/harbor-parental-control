// Package link is the agent's connection to the Harbor server: an outbound
// WebSocket for state, events, asks and commands, plus plain HTTPS for the
// policy and category lists. Everything it receives is cached on disk by the
// state store so enforcement continues while the server is unreachable.
package link

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"harbor/internal/agent/config"
	"harbor/internal/agent/safego"
	"harbor/internal/agent/spool"
	"harbor/internal/agent/state"
	"harbor/internal/policy"
	"harbor/internal/proto"
)

const (
	minBackoff       = time.Second
	maxBackoff       = time.Minute
	slowBackoff      = 5 * time.Minute
	healthySession   = 30 * time.Second
	defaultStateEach = 10 * time.Second
	readIdleLimit    = 75 * time.Second
	writeTimeout     = 15 * time.Second
	ackTimeout       = 30 * time.Second
	policyRecheck    = 5 * time.Minute
	maxListBytes     = 128 << 20
	maxPolicyBytes   = 16 << 20
)

// Options configures a Link.
type Options struct {
	// Dir holds config.json. It is re-read on every connection attempt so a
	// re-pair takes effect without restarting the service.
	Dir     string
	Version string
	Store   *state.Store
	Spool   *spool.Spool
	// State returns the current device state. Called often; keep it cheap.
	State      func() proto.DeviceState
	OnCmd      func(proto.Cmd)
	OnDecision func(proto.Decision)
	// HTTPClient is used for the policy fetches and the WebSocket handshake.
	HTTPClient *http.Client
	// Tuning knobs, zero means the production default.
	MinBackoff, MaxBackoff time.Duration
	StateEvery             time.Duration
}

// Link keeps the server connection alive.
type Link struct {
	o  Options
	hc *http.Client

	connMu  sync.Mutex
	conn    *websocket.Conn
	writeMu sync.Mutex

	fetchCh chan struct{}
	changed chan struct{}
}

// New returns an idle Link; call Run to start it.
func New(o Options) *Link {
	if o.MinBackoff == 0 {
		o.MinBackoff = minBackoff
	}
	if o.MaxBackoff == 0 {
		o.MaxBackoff = maxBackoff
	}
	if o.StateEvery == 0 {
		o.StateEvery = defaultStateEach
	}
	hc := o.HTTPClient
	if hc == nil {
		hc = &http.Client{
			Timeout: 60 * time.Second,
			Transport: &http.Transport{
				Proxy:               nil, // the agent talks to the server directly, never through its own filter
				TLSHandshakeTimeout: 15 * time.Second,
				IdleConnTimeout:     60 * time.Second,
			},
		}
	}
	return &Link{o: o, hc: hc, fetchCh: make(chan struct{}, 1), changed: make(chan struct{}, 1)}
}

// Connected reports whether the WebSocket is currently up.
func (l *Link) Connected() bool {
	l.connMu.Lock()
	defer l.connMu.Unlock()
	return l.conn != nil
}

// Poke asks for the device state to be sent soon.
func (l *Link) Poke() {
	select {
	case l.changed <- struct{}{}:
	default:
	}
}

// ErrOffline is returned when a message cannot be sent because the link is down.
var ErrOffline = errors.New("not connected to the server")

// SendAsk forwards a permission request from a block page.
func (l *Link) SendAsk(a proto.Ask) error { return l.sendNow(proto.MsgAsk, a) }

// SendScreen forwards one screenshot frame.
func (l *Link) SendScreen(s proto.Screen) error { return l.sendNow(proto.MsgScreen, s) }

func (l *Link) sendNow(t string, v any) error {
	l.connMu.Lock()
	c := l.conn
	l.connMu.Unlock()
	if c == nil {
		return ErrOffline
	}
	data, err := proto.Pack(t, v)
	if err != nil {
		return err
	}
	return l.write(context.Background(), c, data)
}

func (l *Link) write(ctx context.Context, c *websocket.Conn, data []byte) error {
	l.writeMu.Lock()
	defer l.writeMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return c.Write(ctx, websocket.MessageText, data)
}

// Run connects, reconnects and fetches policy until ctx is done.
func (l *Link) Run(ctx context.Context) {
	var g safego.Group
	g.Loop(ctx, "link-policy", l.policyLoop)
	defer g.Wait()

	attempt := 0
	for ctx.Err() == nil {
		started := time.Now()
		err := l.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > healthySession {
			attempt = 0
		}
		var d time.Duration
		switch {
		case errors.Is(err, errUnauthorized):
			slog.Warn("server rejected this device's token; it may have been removed. Waiting before retrying")
			d = jitter(slowBackoff)
		default:
			d = jitter(backoff(attempt, l.o.MinBackoff, l.o.MaxBackoff))
			attempt++
		}
		slog.Info("server link down", "err", err, "retry_in", d.Round(time.Millisecond))
		sleep(ctx, d)
	}
}

func backoff(attempt int, lo, hi time.Duration) time.Duration {
	d := lo
	for i := 0; i < attempt && d < hi; i++ {
		d *= 2
	}
	return min(d, hi)
}

// jitter spreads d over [d/2, d].
func jitter(d time.Duration) time.Duration {
	return d/2 + time.Duration(rand.Int64N(int64(d/2)+1))
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

var (
	errUnauthorized = errors.New("unauthorized")
	errNoConfig     = errors.New("device is not paired yet")
)

func (l *Link) loadConfig() (*config.Config, error) {
	c, err := config.Load(l.o.Dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errNoConfig
		}
		return nil, err
	}
	if c.Server == "" || c.Token == "" {
		return nil, errNoConfig
	}
	return c, nil
}

func wsURL(server string) (string, error) {
	u, err := url.Parse(strings.TrimRight(server, "/"))
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	default:
		return "", fmt.Errorf("unsupported server URL scheme %q", u.Scheme)
	}
	u.Path += "/api/agent/ws"
	return u.String(), nil
}

// session runs one connection until it fails.
func (l *Link) session(ctx context.Context) error {
	cfg, err := l.loadConfig()
	if err != nil {
		return err
	}
	target, err := wsURL(cfg.Server)
	if err != nil {
		return err
	}
	dctx, dcancel := context.WithTimeout(ctx, 20*time.Second)
	c, resp, err := websocket.Dial(dctx, target, &websocket.DialOptions{
		HTTPClient: l.hc,
		HTTPHeader: http.Header{"Authorization": {"Bearer " + cfg.Token}},
	})
	dcancel()
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			return errUnauthorized
		}
		return err
	}
	defer c.CloseNow()
	c.SetReadLimit(4 << 20)

	l.connMu.Lock()
	l.conn = c
	l.connMu.Unlock()
	defer func() {
		l.connMu.Lock()
		l.conn = nil
		l.connMu.Unlock()
	}()

	host, _ := os.Hostname()
	hello, _ := proto.Pack(proto.MsgHello, proto.Hello{
		Version: l.o.Version, OS: runtime.GOOS, Arch: runtime.GOARCH, Hostname: host, PolicyRev: l.o.Store.Rev(),
	})
	if err := l.write(ctx, c, hello); err != nil {
		return err
	}
	slog.Info("server link up")

	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	in := make(chan proto.Envelope, 16)
	readErr := make(chan error, 1)
	go safego.Run("link-read", func() { readErr <- readLoop(sctx, c, in) })

	return l.serve(sctx, c, in, readErr)
}

func readLoop(ctx context.Context, c *websocket.Conn, in chan<- proto.Envelope) error {
	for {
		rctx, cancel := context.WithTimeout(ctx, readIdleLimit)
		_, data, err := c.Read(rctx)
		cancel()
		if err != nil {
			return err
		}
		var env proto.Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			slog.Warn("ignoring malformed server message", "err", err)
			continue
		}
		select {
		case in <- env:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (l *Link) serve(ctx context.Context, c *websocket.Conn, in <-chan proto.Envelope, readErr <-chan error) error {
	var (
		inflight  int64
		sentAt    time.Time
		lastKey   string
		lastState time.Time
	)
	check := time.NewTicker(time.Second)
	defer check.Stop()

	sendState := func(force bool) error {
		st := l.o.State()
		key := stateKey(st)
		if !force && key == lastKey {
			return nil
		}
		st.TS = proto.Now()
		data, err := proto.Pack(proto.MsgState, st)
		if err != nil {
			return err
		}
		if err := l.write(ctx, c, data); err != nil {
			return err
		}
		lastKey, lastState = key, time.Now()
		return nil
	}
	pump := func() error {
		if inflight != 0 && time.Since(sentAt) < ackTimeout {
			return nil
		}
		b, err := l.o.Spool.Next(0, spool.MaxBatch)
		if err != nil {
			slog.Error("spool read failed", "err", err)
			return nil
		}
		if len(b.Events) == 0 {
			inflight = 0
			return nil
		}
		data, err := proto.Pack(proto.MsgEvents, b)
		if err != nil {
			return err
		}
		if err := l.write(ctx, c, data); err != nil {
			return err
		}
		inflight, sentAt = b.Seq, time.Now()
		return nil
	}

	if err := sendState(true); err != nil {
		return err
	}
	if err := pump(); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-readErr:
			return err
		case env := <-in:
			switch env.T {
			case proto.MsgWelcome:
				var w proto.Welcome
				if proto.Unpack(env.Data, &w) == nil && w.PolicyRev != l.o.Store.Rev() {
					l.requestFetch()
				}
			case proto.MsgPolicy:
				l.requestFetch()
			case proto.MsgAck:
				var a proto.Ack
				if proto.Unpack(env.Data, &a) != nil {
					continue
				}
				if err := l.o.Spool.Ack(a.Seq); err != nil {
					slog.Error("spool ack failed", "err", err)
				}
				if a.Seq >= inflight {
					inflight = 0
				}
				if err := pump(); err != nil {
					return err
				}
			case proto.MsgCmd:
				var cmd proto.Cmd
				if proto.Unpack(env.Data, &cmd) == nil && l.o.OnCmd != nil {
					l.o.OnCmd(cmd)
				}
			case proto.MsgDecision:
				var d proto.Decision
				if proto.Unpack(env.Data, &d) == nil && l.o.OnDecision != nil {
					l.o.OnDecision(d)
				}
			case proto.MsgPing:
				pong, _ := proto.Pack(proto.MsgPong, nil)
				if err := l.write(ctx, c, pong); err != nil {
					return err
				}
			}
		case <-l.o.Spool.Notify():
			if err := pump(); err != nil {
				return err
			}
		case <-l.changed:
			if err := sendState(false); err != nil {
				return err
			}
		case <-check.C:
			if err := sendState(time.Since(lastState) >= l.o.StateEvery); err != nil {
				return err
			}
			if err := pump(); err != nil {
				return err
			}
		}
	}
}

// stateKey identifies a device state ignoring the fields that change every
// second and would otherwise cause a send on every check.
func stateKey(s proto.DeviceState) string {
	s.TS, s.IdleSec, s.UsedTodaySec = 0, 0, nil
	b, _ := json.Marshal(s)
	return string(b)
}

func (l *Link) requestFetch() {
	select {
	case l.fetchCh <- struct{}{}:
	default:
	}
}

var errPolicyUnauthorized = errors.New("server rejected the device token")

// policyLoop fetches the policy at start, when asked, and every few minutes.
func (l *Link) policyLoop(ctx context.Context) {
	next := time.Duration(0)
	for {
		t := time.NewTimer(next)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-l.fetchCh:
			t.Stop()
		case <-t.C:
		}
		err := l.FetchPolicy(ctx)
		switch {
		case err == nil:
			next = policyRecheck
		case errors.Is(err, errNoConfig):
			next = 5 * time.Second
		case errors.Is(err, errPolicyUnauthorized):
			slog.Warn("policy fetch rejected; device may have been removed")
			next = slowBackoff
		default:
			if ctx.Err() == nil {
				slog.Warn("policy fetch failed", "err", err)
			}
			next = 30 * time.Second
		}
	}
}

// FetchPolicy downloads the policy when it changed and any category list whose
// hash differs from the cached one, then installs them in the store.
func (l *Link) FetchPolicy(ctx context.Context) error {
	cfg, err := l.loadConfig()
	if err != nil {
		return err
	}
	base := strings.TrimRight(cfg.Server, "/")
	snap := l.o.Store.Snapshot()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/agent/policy", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	if snap.Policy.Rev > 0 {
		req.Header.Set("If-None-Match", `"`+strconv.FormatInt(snap.Policy.Rev, 10)+`"`)
	}
	resp, err := l.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotModified:
		return nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return errPolicyUnauthorized
	case http.StatusOK:
	default:
		return fmt.Errorf("policy: server answered %s", resp.Status)
	}
	var p proto.Policy
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxPolicyBytes)).Decode(&p); err != nil {
		return fmt.Errorf("policy: %w", err)
	}

	lists := make(map[string]state.ListEntry, len(p.Lists))
	for cat, info := range p.Lists {
		if have, ok := snap.Lists[cat]; ok && have.Hash == info.Hash {
			lists[cat] = have
			continue
		}
		set, err := l.fetchList(ctx, base, cfg.Token, cat)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.Warn("category list unavailable", "category", cat, "err", err)
			if have, ok := snap.Lists[cat]; ok {
				lists[cat] = have // keep the older list rather than none
			}
			continue
		}
		lists[cat] = state.ListEntry{Hash: info.Hash, Set: set}
	}
	if err := l.o.Store.Set(&p, lists); err != nil {
		return fmt.Errorf("policy: %w", err)
	}
	slog.Info("policy updated", "rev", p.Rev, "profiles", len(p.Profiles), "lists", len(lists))
	l.Poke()
	return nil
}

func (l *Link) fetchList(ctx context.Context, base, token, cat string) (*policy.HashSet, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/agent/lists/"+url.PathEscape(cat), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := l.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("server answered %s", resp.Status)
	}
	var body io.Reader = io.LimitReader(resp.Body, maxListBytes)
	// The transport already inflates gzip it asked for. A server that gzips
	// without being asked, or a custom client, is handled here.
	if strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") {
		zr, err := gzip.NewReader(body)
		if err != nil {
			return nil, err
		}
		defer zr.Close()
		body = io.LimitReader(zr, maxListBytes)
	}
	raw, err := io.ReadAll(body)
	if err != nil {
		return nil, err
	}
	if len(raw)%8 != 0 {
		return nil, errors.New("list has an invalid size")
	}
	return policy.HashSetFromBytes(bytes.Clone(raw)), nil
}
