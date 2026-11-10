package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/miekg/dns"

	"harbor/internal/agent/config"
	"harbor/internal/agent/helper"
	"harbor/internal/agent/platform"
	"harbor/internal/proto"
)

// ------------------------------------------------------------------ fakes

// dnsState is the fake operating system's DNS setting.
type dnsState struct {
	mu       sync.Mutex
	on       bool
	sets     int
	restores int
}

func (d *dnsState) snapshot() (on bool, sets, restores int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.on, d.sets, d.restores
}

type fakeSys struct {
	dir string
	// upstream is the resolver the fake system "used before Harbor".
	upstream string
	dns      *dnsState
	// user is the person at the fake console, whose lock state the system reports.
	user *fakeUser
}

func (f fakeSys) DataDir() string             { return f.dir }
func (f fakeSys) HardenDataDir() error        { return nil }
func (f fakeSys) ActiveUser() (string, error) { return "kid", nil }
func (f fakeSys) Sessions() ([]proto.Session, error) {
	return []proto.Session{
		{User: "kid", State: "active"},
		{User: "dad", State: "disconnected", Since: 5, Admin: true},
		{User: "guest", State: "disconnected"},
	}, nil
}
func (f fakeSys) SetSystemProxy(int) error       { return nil }
func (f fakeSys) SystemProxyOK(int) bool         { return true }
func (f fakeSys) InstallCA(string) error         { return nil }
func (f fakeSys) CAInstalled(string) bool        { return true }
func (f fakeSys) BlockQUIC(bool) error           { return nil }
func (f fakeSys) QUICBlocked() bool              { return true }
func (f fakeSys) ApplyBrowserPolicies(int) error { return nil }
func (f fakeSys) Teardown(string) error          { return nil }
func (f fakeSys) EnsureHelpers() error           { return nil }
func (f fakeSys) RestartHelper(string) error     { return nil }
func (f fakeSys) HelperNonce() string            { return "" }
func (f fakeSys) HelperPeer(netip.AddrPort, netip.AddrPort) (string, error) {
	return "kid", nil
}

// SessionState is the fake operating system's view of the screen the fake
// user locks.
func (f fakeSys) SessionState(string) (platform.SessionState, error) {
	if f.user == nil {
		return platform.SessionState{}, nil
	}
	f.user.mu.Lock()
	defer f.user.mu.Unlock()
	return platform.SessionState{Locked: f.user.locked}, nil
}
func (f fakeSys) ForceLock(string, platform.ForceLevel) error {
	if f.user != nil {
		f.user.mu.Lock()
		f.user.locked = true
		f.user.mu.Unlock()
	}
	return nil
}
func (f fakeSys) AdminCheckIssue() string        { return "" }
func (f fakeSys) UpstreamDNS() ([]string, error) { return []string{f.upstream}, nil }
func (f fakeSys) SetSystemDNS() error {
	f.dns.mu.Lock()
	defer f.dns.mu.Unlock()
	f.dns.on = true
	f.dns.sets++
	return nil
}
func (f fakeSys) SystemDNSOK() bool { on, _, _ := f.dns.snapshot(); return on }
func (f fakeSys) RestoreSystemDNS() error {
	f.dns.mu.Lock()
	defer f.dns.mu.Unlock()
	f.dns.on = false
	f.dns.restores++
	return nil
}

var _ platform.SystemSide = fakeSys{}

type fakeUser struct {
	mu     sync.Mutex
	locks  int
	locked bool
	notes  []string
}

func (u *fakeUser) CurrentUser() string { return "kid" }
func (u *fakeUser) IsLocked() (bool, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.locked, nil
}
func (u *fakeUser) Foreground() (proto.Foreground, error) {
	return proto.Foreground{App: "chrome", Title: "Homework"}, nil
}
func (u *fakeUser) LockScreen() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.locks++
	u.locked = true
	return nil
}
func (u *fakeUser) Screenshot(w, q int) ([]byte, int, int, error) {
	return []byte{0xff, 0xd8, 0xff, 0xd9}, w, 540, nil
}
func (u *fakeUser) Notify(_, text string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.notes = append(u.notes, text)
	return nil
}
func (u *fakeUser) noteList() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.notes...)
}
func (u *fakeUser) lockCount() int { u.mu.Lock(); defer u.mu.Unlock(); return u.locks }

// server is a minimal Harbor server.
type server struct {
	srv *httptest.Server

	mu     sync.Mutex
	policy proto.Policy
	conn   *websocket.Conn
	states []proto.DeviceState
	events []proto.Event
	asks   []proto.Ask
	frames int
}

func newServer(t *testing.T) *server {
	s := &server{}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/policy", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		w.Header().Set("ETag", `"`+strconv.FormatInt(s.policy.Rev, 10)+`"`)
		json.NewEncoder(w).Encode(s.policy)
	})
	mux.HandleFunc("/api/agent/ws", s.ws)
	s.srv = httptest.NewServer(mux)
	t.Cleanup(s.srv.Close)
	return s
}

func (s *server) send(t string, v any) {
	s.mu.Lock()
	c := s.conn
	s.mu.Unlock()
	if c == nil {
		return
	}
	b, _ := proto.Pack(t, v)
	c.Write(context.Background(), websocket.MessageText, b)
}

func (s *server) ws(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	s.mu.Lock()
	s.conn = c
	rev := s.policy.Rev
	s.mu.Unlock()
	s.send(proto.MsgWelcome, proto.Welcome{PolicyRev: rev})
	for {
		_, data, err := c.Read(r.Context())
		if err != nil {
			return
		}
		var env proto.Envelope
		json.Unmarshal(data, &env)
		s.mu.Lock()
		switch env.T {
		case proto.MsgState:
			var st proto.DeviceState
			json.Unmarshal(env.Data, &st)
			s.states = append(s.states, st)
		case proto.MsgEvents:
			var b proto.EventsBatch
			json.Unmarshal(env.Data, &b)
			s.events = append(s.events, b.Events...)
			s.mu.Unlock()
			s.send(proto.MsgAck, proto.Ack{Seq: b.Seq})
			continue
		case proto.MsgAsk:
			var a proto.Ask
			json.Unmarshal(env.Data, &a)
			s.asks = append(s.asks, a)
		case proto.MsgScreen:
			s.frames++
		}
		s.mu.Unlock()
	}
}

func (s *server) eventsOf(kind string) []proto.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []proto.Event
	for _, e := range s.events {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func policyRev(rev int64, mutate func(*proto.Profile)) proto.Policy {
	p := &proto.Profile{ID: "p1", Name: "Ayaan", Mode: "open", Blocked: []string{"bad.test"}, Ask: []string{"ask.test"}, SafeSearch: true}
	if mutate != nil {
		mutate(p)
	}
	return proto.Policy{Rev: rev, TZ: "UTC", Accounts: map[string]string{"kid": "p1"}, Profiles: map[string]*proto.Profile{"p1": p}}
}

// startDNSUpstream runs a DNS server on loopback that answers every A query
// with 203.0.113.10, and returns its address.
func startDNSUpstream(t *testing.T) string {
	t.Helper()
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	udp, err := net.ListenPacket("udp", tcp.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	h := dns.HandlerFunc(func(w dns.ResponseWriter, r *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(r)
		if q := r.Question[0]; q.Qtype == dns.TypeA {
			m.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60}, A: net.IPv4(203, 0, 113, 10)}}
		}
		w.WriteMsg(m)
	})
	started := make(chan struct{}, 2)
	servers := []*dns.Server{
		{PacketConn: udp, Handler: h, NotifyStartedFunc: func() { started <- struct{}{} }},
		{Listener: tcp, Handler: h, NotifyStartedFunc: func() { started <- struct{}{} }},
	}
	for _, s := range servers {
		go s.ActivateAndServe()
	}
	<-started
	<-started
	t.Cleanup(func() {
		for _, s := range servers {
			s.Shutdown()
		}
	})
	return tcp.Addr().String()
}

// freeDNSAddr returns a loopback address whose UDP and TCP ports are free.
func freeDNSAddr(t *testing.T) string {
	t.Helper()
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	udp, err := net.ListenPacket("udp", tcp.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	return tcp.Addr().String()
}

// ------------------------------------------------------------------ test

func TestServiceHelperServerEndToEnd(t *testing.T) {
	srv := newServer(t)
	srv.policy = policyRev(1, nil)
	dir := t.TempDir()
	if err := config.Save(dir, &config.Config{Server: srv.srv.URL, DeviceID: "d1", Token: "t"}); err != nil {
		t.Fatal(err)
	}

	dnsUp := startDNSUpstream(t)
	dnsAddr := freeDNSAddr(t)
	dnsOS := &dnsState{}
	user := &fakeUser{}

	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan [2]string, 1)
	svcDone := make(chan error, 1)
	go func() {
		svcDone <- Run(ctx, Options{
			Sys: fakeSys{dir: dir, upstream: dnsUp, dns: dnsOS, user: user}, Version: "test", DataDir: dir, Dev: true,
			ProxyAddr: "127.0.0.1:0", IPCAddr: "127.0.0.1:0", DNSAddr: dnsAddr,
			Ready: func(p, i string) { ready <- [2]string{p, i} },
		})
	}()
	var addrs [2]string
	select {
	case addrs = <-ready:
	case <-time.After(10 * time.Second):
		t.Fatal("service did not start")
	}

	helperDone := make(chan struct{})
	go func() {
		helper.Run(ctx, helper.Options{Side: user, Addr: addrs[1], ReportEvery: 200 * time.Millisecond})
		close(helperDone)
	}()

	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: addrs[0]})},
		Timeout:   10 * time.Second,
	}
	get := func(rawURL string) (int, string) {
		req, _ := http.NewRequest(http.MethodGet, rawURL, nil)
		req.Header.Set("Accept", "text/html")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	// policy arrives, the child's blocked site shows the block page
	waitFor(t, "block page", func() bool {
		code, body := get("http://bad.test/")
		return code == 403 && strings.Contains(body, "This site is blocked")
	})
	waitFor(t, "block event at the server", func() bool { return len(srv.eventsOf(proto.KindBlock)) == 1 })
	b := srv.eventsOf(proto.KindBlock)[0]
	var bd proto.BlockData
	json.Unmarshal(b.Data, &bd)
	if b.User != "kid" || bd.Host != "bad.test" || bd.Reason != "blacklist" {
		t.Fatalf("block event = %+v %+v", b, bd)
	}

	// device state reaches the server with the helper reported healthy and the
	// administrator flag of every account passed through
	waitFor(t, "healthy state", func() bool {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		for _, st := range srv.states {
			if st.ActiveUser == "kid" && st.Health.HelperOK && st.Health.ProxyOK && st.Foreground != nil && st.Foreground.App == "chrome" {
				want := []proto.Session{
					{User: "kid", State: "active"},
					{User: "dad", State: "disconnected", Since: 5, Admin: true},
					{User: "guest", State: "disconnected"},
				}
				return reflect.DeepEqual(st.Sessions, want)
			}
		}
		return false
	})

	// the DNS layer applies the same rules at name lookup. The service only
	// pointed the system at the filter after it answered a real lookup.
	waitFor(t, "system DNS pointed at the filter", func() bool { on, sets, _ := dnsOS.snapshot(); return on && sets == 1 })
	waitFor(t, "DNS health in the device state", func() bool {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		for _, st := range srv.states {
			if st.Health.DNSOK && st.Health.ProxyOK {
				return true
			}
		}
		return false
	})
	lookup := func(name string) *dns.Msg {
		q := new(dns.Msg)
		q.SetQuestion(name, dns.TypeA)
		resp, _, err := new(dns.Client).Exchange(q, dnsAddr)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	if a, ok := lookup("bad.test.").Answer[0].(*dns.A); !ok || !a.A.Equal(net.IPv4zero) {
		t.Fatalf("a blocked name must resolve to 0.0.0.0, got %v", a)
	}
	if a, ok := lookup("fine.test.").Answer[0].(*dns.A); !ok || a.A.String() != "203.0.113.10" {
		t.Fatalf("an allowed name must resolve through the upstream, got %v", a)
	}
	waitFor(t, "DNS block event at the server", func() bool {
		for _, e := range srv.eventsOf(proto.KindBlock) {
			var d proto.BlockData
			json.Unmarshal(e.Data, &d)
			if d.Source == "dns" && d.Host == "bad.test" && d.Reason == "blacklist" && e.User == "kid" {
				return true
			}
		}
		return false
	})

	// the ask flow: child asks, parent allows, the page is released
	body, _ := json.Marshal(map[string]string{"note": "for school", "url": "http://ask.test/play"})
	resp, err := client.Post("http://ask.test/__harbor/ask", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var ask map[string]string
	json.NewDecoder(resp.Body).Decode(&ask)
	resp.Body.Close()
	if resp.StatusCode != 200 || ask["id"] == "" {
		t.Fatalf("ask: %d %v", resp.StatusCode, ask)
	}
	waitFor(t, "ask at the server", func() bool { srv.mu.Lock(); defer srv.mu.Unlock(); return len(srv.asks) == 1 })
	srv.mu.Lock()
	got := srv.asks[0]
	srv.mu.Unlock()
	if got.ID != ask["id"] || got.User != "kid" || got.Host != "ask.test" || got.Note != "for school" {
		t.Fatalf("ask at server = %+v", got)
	}
	if code, body := get("http://ask.test/__harbor/status?id=" + ask["id"]); code != 200 || !strings.Contains(body, "pending") {
		t.Fatalf("status: %d %s", code, body)
	}
	srv.send(proto.MsgDecision, proto.Decision{ID: ask["id"], Decision: "allow", Host: "ask.test", Until: time.Now().Add(time.Hour).UnixMilli()})
	waitFor(t, "allow decision", func() bool {
		_, body := get("http://ask.test/__harbor/status?id=" + ask["id"])
		return strings.Contains(body, "allow")
	})

	// the time flow: the child opens harbor.help and asks, the parent approves
	if code, body := get("http://harbor.help/"); code != 200 || !strings.Contains(body, "Ask for 15 more minutes") || !strings.Contains(body, "Hi Ayaan") {
		t.Fatalf("time page: %d", code)
	}
	body, _ = json.Marshal(map[string]any{"kind": "time", "minutes": 30, "note": "project"})
	resp, err = client.Post("http://harbor.help/__harbor/ask", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var tAsk map[string]string
	json.NewDecoder(resp.Body).Decode(&tAsk)
	resp.Body.Close()
	if resp.StatusCode != 200 || tAsk["id"] == "" {
		t.Fatalf("time ask: %d %v", resp.StatusCode, tAsk)
	}
	waitFor(t, "time ask at the server", func() bool { srv.mu.Lock(); defer srv.mu.Unlock(); return len(srv.asks) == 2 })
	srv.mu.Lock()
	tgot := srv.asks[1]
	srv.mu.Unlock()
	if tgot.ID != tAsk["id"] || tgot.User != "kid" || tgot.Kind != "time" || tgot.Minutes != 30 || tgot.Host != "" || tgot.Note != "project" {
		t.Fatalf("time ask at server = %+v", tgot)
	}
	srv.send(proto.MsgDecision, proto.Decision{ID: tAsk["id"], Decision: "allow", Kind: "time", Minutes: 30})
	waitFor(t, "time approval", func() bool {
		_, body := get("http://harbor.help/__harbor/status?id=" + tAsk["id"])
		return strings.Contains(body, `"allow"`) && strings.Contains(body, `"minutes":30`)
	})
	waitFor(t, "approval notice", func() bool {
		for _, n := range user.noteList() {
			if n == "Approved: 30 more minutes" {
				return true
			}
		}
		return false
	})

	// live screen: the phone asks, frames flow
	srv.send(proto.MsgCmd, proto.Cmd{Cmd: proto.CmdScreenOn, TTLSec: 20})
	waitFor(t, "screen frames", func() bool { srv.mu.Lock(); defer srv.mu.Unlock(); return srv.frames >= 2 })
	srv.send(proto.MsgCmd, proto.Cmd{Cmd: proto.CmdScreenOff})

	// the parent locks the child: the helper locks the screen
	srv.mu.Lock()
	srv.policy = policyRev(2, func(p *proto.Profile) { p.Locked = true })
	srv.mu.Unlock()
	srv.send(proto.MsgPolicy, proto.PolicyNotice{Rev: 2})
	waitFor(t, "screen locked", func() bool { return user.lockCount() >= 1 })
	waitFor(t, "forced-lock event", func() bool {
		for _, e := range srv.eventsOf(proto.KindSession) {
			var d proto.SessionData
			json.Unmarshal(e.Data, &d)
			if d.State == "forced-lock" && d.Why == "parent" {
				return true
			}
		}
		return false
	})

	cancel()
	select {
	case err := <-svcDone:
		if err != nil {
			t.Fatalf("service returned %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("service did not stop")
	}
	<-helperDone
	// shutting down gives the system its own DNS settings back
	if on, _, restores := dnsOS.snapshot(); on || restores < 1 {
		t.Fatalf("after shutdown: system DNS on=%v restores=%d", on, restores)
	}
}

func TestServiceSurvivesDNSPortInUse(t *testing.T) {
	srv := newServer(t)
	srv.policy = policyRev(1, nil)
	dir := t.TempDir()
	config.Save(dir, &config.Config{Server: srv.srv.URL, DeviceID: "d1", Token: "t"})
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	dnsOS := &dnsState{}

	ctx, cancel := context.WithCancel(context.Background())
	svcDone := make(chan error, 1)
	go func() {
		svcDone <- Run(ctx, Options{
			Sys: fakeSys{dir: dir, upstream: "192.0.2.1", dns: dnsOS}, Version: "test", DataDir: dir, Dev: true,
			ProxyAddr: "127.0.0.1:0", IPCAddr: "127.0.0.1:0", DNSAddr: taken.Addr().String(),
		})
	}()

	// the agent keeps running and tells the parent, once and in plain words
	waitFor(t, "DNS issue in the device state", func() bool {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		for _, st := range srv.states {
			for _, is := range st.Health.Issues {
				if strings.HasPrefix(is, "DNS filter could not start: ") && !st.Health.DNSOK && st.Health.ProxyOK {
					return true
				}
			}
		}
		return false
	})
	if _, sets, _ := dnsOS.snapshot(); sets != 0 {
		t.Fatalf("the system DNS was changed %d times without a filter", sets)
	}
	cancel()
	select {
	case err := <-svcDone:
		if err != nil {
			t.Fatalf("service returned %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("service did not stop")
	}
	if _, _, restores := dnsOS.snapshot(); restores != 0 {
		t.Fatalf("restores = %d, nothing was ever changed", restores)
	}
}

func TestServiceRefusesToStartWhenPortTaken(t *testing.T) {
	srv := newServer(t)
	dir := t.TempDir()
	config.Save(dir, &config.Config{Server: srv.srv.URL, Token: "t"})
	ln := httptest.NewServer(http.NotFoundHandler())
	defer ln.Close()
	taken := strings.TrimPrefix(ln.URL, "http://")
	err := Run(context.Background(), Options{Sys: fakeSys{dir: dir}, DataDir: dir, Dev: true, ProxyAddr: taken, IPCAddr: "127.0.0.1:0"})
	if err == nil || !strings.Contains(err.Error(), "proxy port") {
		t.Fatalf("err = %v", err)
	}
}
