package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"

	"harbor/internal/mail"
	"harbor/internal/proto"
	"harbor/internal/push"
)

// ---------------------------------------------------------------- fakes

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

func (c *fakeClock) Advance(d time.Duration) { c.Set(c.Now().Add(d)) }

type pushed struct {
	endpoint string
	payload  push.Payload
}

type fakePusher struct {
	mu   sync.Mutex
	gone map[string]bool
	sent chan pushed
}

func newFakePusher() *fakePusher {
	return &fakePusher{gone: map[string]bool{}, sent: make(chan pushed, 64)}
}

func (p *fakePusher) Send(_ context.Context, sub push.Subscription, pl push.Payload) error {
	p.mu.Lock()
	gone := p.gone[sub.Endpoint]
	p.mu.Unlock()
	if gone {
		return push.ErrGone
	}
	p.sent <- pushed{sub.Endpoint, pl}
	return nil
}

func (p *fakePusher) markGone(endpoint string) {
	p.mu.Lock()
	p.gone[endpoint] = true
	p.mu.Unlock()
}

func (p *fakePusher) next(t *testing.T) pushed {
	t.Helper()
	select {
	case m := <-p.sent:
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("no push was sent")
		return pushed{}
	}
}

func (p *fakePusher) none(t *testing.T) {
	t.Helper()
	select {
	case m := <-p.sent:
		t.Fatalf("unexpected push: %+v", m.payload)
	case <-time.After(150 * time.Millisecond):
	}
}

type fakeMail struct {
	mu       sync.Mutex
	sent     []mail.Message
	failures int // the next this-many sends fail
}

func (m *fakeMail) Send(_ context.Context, msg mail.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failures > 0 {
		m.failures--
		return errors.New("ses is down")
	}
	m.sent = append(m.sent, msg)
	return nil
}

func (m *fakeMail) failNext(n int) {
	m.mu.Lock()
	m.failures = n
	m.mu.Unlock()
}

func (m *fakeMail) messages() []mail.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]mail.Message(nil), m.sent...)
}

// ---------------------------------------------------------------- environment

type env struct {
	t     *testing.T
	srv   *Server
	ts    *httptest.Server
	http  *http.Client
	push  *fakePusher
	mail  *fakeMail
	clock *fakeClock
	dir   string
}

// monday10 is a Monday, 10:00 UTC.
var monday10 = time.Date(2026, 11, 9, 10, 0, 0, 0, time.UTC)

type envOpts struct {
	mailConfigured bool
	fetch          func(ctx context.Context, url string) ([]string, error)
	downloads      string
}

func newEnv(t *testing.T, mods ...func(*envOpts)) *env {
	t.Helper()
	var eo envOpts
	for _, m := range mods {
		m(&eo)
	}
	e := &env{t: t, push: newFakePusher(), mail: &fakeMail{}, clock: &fakeClock{t: monday10}, dir: t.TempDir()}
	cfg := Config{DBPath: filepath.Join(e.dir, "harbor.db"), TZ: "UTC", DownloadsDir: eo.downloads, PushHosts: []string{"push.example"}}
	web := fstest.MapFS{
		"index.html":      {Data: []byte("<!doctype html><title>Harbor</title>")},
		"sw.js":           {Data: []byte("// sw")},
		"assets/app-1.js": {Data: []byte("console.log(1)")},
	}
	srv, err := New(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{
		Mail: e.mail, MailConfigured: eo.mailConfigured, Pusher: e.push, Fetch: eo.fetch, Now: e.clock.Now, Web: web,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.srv = srv
	e.ts = httptest.NewServer(srv.Handler())
	jar, _ := cookiejar.New(nil)
	e.http = &http.Client{Jar: jar, Timeout: 10 * time.Second}
	t.Cleanup(func() {
		e.ts.CloseClientConnections()
		e.ts.Close()
		srv.Close()
	})
	return e
}

// call performs a JSON request and decodes the response into out (if non-nil).
func (e *env) call(method, path string, body, out any) int {
	e.t.Helper()
	return e.callWith(e.http, method, path, body, out, nil)
}

func (e *env) callWith(c *http.Client, method, path string, body, out any, hdr map[string]string) int {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.ts.URL+path, rd)
	if err != nil {
		e.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			e.t.Fatalf("%s %s: decode %q: %v", method, path, raw, err)
		}
	}
	return resp.StatusCode
}

func (e *env) mustCall(method, path string, body, out any) {
	e.t.Helper()
	if st := e.call(method, path, body, out); st != http.StatusOK {
		e.t.Fatalf("%s %s: status %d", method, path, st)
	}
}

const testPassword = "correct horse battery"

// setup creates the first parent and signs in.
func (e *env) setup() User {
	e.t.Helper()
	var resp struct{ User User }
	e.mustCall("POST", "/api/setup", map[string]string{"name": "Alex", "email": "alex@example.com", "password": testPassword}, &resp)
	return resp.User
}

func (e *env) createProfile(name string) *ProfileView {
	e.t.Helper()
	var p ProfileView
	e.mustCall("POST", "/api/profiles", map[string]string{"name": name}, &p)
	return &p
}

// pair registers a device through the real pairing flow.
func (e *env) pair(hostname string) (deviceID, token string) {
	e.t.Helper()
	var pc struct{ Code string }
	e.mustCall("POST", "/api/pairing", nil, &pc)
	var resp proto.PairResponse
	st := e.callWith(&http.Client{Timeout: 10 * time.Second}, "POST", "/api/agent/pair",
		proto.PairRequest{Code: pc.Code, Hostname: hostname, OS: "windows", Arch: "amd64", Version: "1.0.0"}, &resp, nil)
	if st != http.StatusOK {
		e.t.Fatalf("pair: status %d", st)
	}
	return resp.DeviceID, resp.Token
}

func (e *env) mapAccount(deviceID, user, profileID string) {
	e.t.Helper()
	e.mustCall("PUT", "/api/devices/"+deviceID+"/accounts/"+user, map[string]any{"profileId": profileID}, nil)
}

func (e *env) overview() overviewResponse {
	e.t.Helper()
	var ov overviewResponse
	e.mustCall("GET", "/api/overview", nil, &ov)
	return ov
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// ---------------------------------------------------------------- agent client

type agentWS struct {
	t    *testing.T
	conn *websocket.Conn
	ctx  context.Context
}

func (e *env) dialAgent(token string) *agentWS {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	e.t.Cleanup(cancel)
	url := "ws" + strings.TrimPrefix(e.ts.URL, "http") + "/api/agent/ws"
	conn, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + token}}})
	if err != nil {
		e.t.Fatalf("dial agent: %v", err)
	}
	conn.SetReadLimit(1 << 20)
	e.t.Cleanup(func() { conn.CloseNow() })
	return &agentWS{t: e.t, conn: conn, ctx: ctx}
}

func (a *agentWS) send(typ string, v any) {
	a.t.Helper()
	b, err := proto.Pack(typ, v)
	if err != nil {
		a.t.Fatal(err)
	}
	if err := a.conn.Write(a.ctx, websocket.MessageText, b); err != nil {
		a.t.Fatalf("agent write: %v", err)
	}
}

// expect reads frames until one of the wanted type arrives and decodes it.
func (a *agentWS) expect(typ string, out any) {
	a.t.Helper()
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
	defer cancel()
	for {
		_, data, err := a.conn.Read(ctx)
		if err != nil {
			a.t.Fatalf("waiting for %q frame: %v", typ, err)
		}
		var env proto.Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			a.t.Fatal(err)
		}
		if env.T != typ {
			continue
		}
		if out != nil {
			if err := json.Unmarshal(env.Data, out); err != nil {
				a.t.Fatal(err)
			}
		}
		return
	}
}

// readClosed waits until the server ends the socket and returns the close frame.
func (a *agentWS) readClosed() websocket.CloseError {
	a.t.Helper()
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
	defer cancel()
	for {
		_, _, err := a.conn.Read(ctx)
		if err == nil {
			continue
		}
		var ce websocket.CloseError
		if !errors.As(err, &ce) {
			a.t.Fatalf("expected a close frame, got %v", err)
		}
		return ce
	}
}

// ---------------------------------------------------------------- SSE client

type sseEvent struct {
	Name string
	Data json.RawMessage
}

type sseReader struct {
	ch chan sseEvent
}

func (e *env) openSSE() *sseReader {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	e.t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", e.ts.URL+"/api/stream", nil)
	client := &http.Client{Jar: e.http.Jar}
	resp, err := client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("stream status %d", resp.StatusCode)
	}
	r := &sseReader{ch: make(chan sseEvent, 256)}
	go func() {
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
		var name string
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				select {
				case r.ch <- sseEvent{Name: name, Data: json.RawMessage(strings.TrimPrefix(line, "data: "))}:
				default:
				}
			}
		}
	}()
	return r
}

// next returns the next event with the given name, skipping others.
func (r *sseReader) next(t *testing.T, name string) json.RawMessage {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev := <-r.ch:
			if ev.Name == name {
				return ev.Data
			}
		case <-timeout:
			t.Fatalf("no %q event on the stream", name)
		}
	}
}
