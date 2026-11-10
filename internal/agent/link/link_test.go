package link

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"harbor/internal/agent/config"
	"harbor/internal/agent/spool"
	"harbor/internal/agent/state"
	"harbor/internal/policy"
	"harbor/internal/proto"
)

const testToken = "tok-123"

type fakeServer struct {
	t   *testing.T
	srv *httptest.Server

	mu          sync.Mutex
	policy      proto.Policy
	lists       map[string][]byte
	hellos      []proto.Hello
	states      int
	batches     []proto.EventsBatch
	asks        []proto.Ask
	ackBatches  bool
	conns       []*websocket.Conn
	policyHits  int
	policy304   int
	listHits    map[string]int
	wsRejected  int
	rejectWS401 bool
	welcomeRev  int64
}

func newFakeServer(t *testing.T) *fakeServer {
	f := &fakeServer{t: t, lists: map[string][]byte{}, listHits: map[string]int{}, ackBatches: true}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/ws", f.ws)
	mux.HandleFunc("/api/agent/policy", f.policyH)
	mux.HandleFunc("/api/agent/lists/", f.listH)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeServer) authed(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Authorization") != "Bearer "+testToken {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

func (f *fakeServer) policyH(w http.ResponseWriter, r *http.Request) {
	if !f.authed(w, r) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	etag := `"` + strconv.FormatInt(f.policy.Rev, 10) + `"`
	if r.Header.Get("If-None-Match") == etag {
		f.policy304++
		w.WriteHeader(http.StatusNotModified)
		return
	}
	f.policyHits++
	w.Header().Set("ETag", etag)
	json.NewEncoder(w).Encode(f.policy)
}

func (f *fakeServer) listH(w http.ResponseWriter, r *http.Request) {
	if !f.authed(w, r) {
		return
	}
	cat := strings.TrimPrefix(r.URL.Path, "/api/agent/lists/")
	f.mu.Lock()
	body, ok := f.lists[cat]
	f.listHits[cat]++
	f.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Encoding", "gzip")
	zw := gzip.NewWriter(w)
	zw.Write(body)
	zw.Close()
}

func (f *fakeServer) ws(w http.ResponseWriter, r *http.Request) {
	if !f.authed(w, r) {
		f.mu.Lock()
		f.wsRejected++
		f.mu.Unlock()
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	f.mu.Lock()
	f.conns = append(f.conns, c)
	rev := f.welcomeRev
	f.mu.Unlock()
	ctx := r.Context()
	send := func(t string, v any) {
		b, _ := proto.Pack(t, v)
		c.Write(ctx, websocket.MessageText, b)
	}
	send(proto.MsgWelcome, proto.Welcome{ServerTime: proto.Now(), PolicyRev: rev})
	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		var env proto.Envelope
		json.Unmarshal(data, &env)
		f.mu.Lock()
		switch env.T {
		case proto.MsgHello:
			var h proto.Hello
			json.Unmarshal(env.Data, &h)
			f.hellos = append(f.hellos, h)
		case proto.MsgState:
			f.states++
		case proto.MsgEvents:
			var b proto.EventsBatch
			json.Unmarshal(env.Data, &b)
			f.batches = append(f.batches, b)
			ack := f.ackBatches
			f.mu.Unlock()
			if ack {
				send(proto.MsgAck, proto.Ack{Seq: b.Seq})
			}
			continue
		case proto.MsgAsk:
			var a proto.Ask
			json.Unmarshal(env.Data, &a)
			f.asks = append(f.asks, a)
		}
		f.mu.Unlock()
	}
}

func (f *fakeServer) sendToAll(t string, v any) {
	f.mu.Lock()
	conns := append([]*websocket.Conn(nil), f.conns...)
	f.mu.Unlock()
	b, _ := proto.Pack(t, v)
	for _, c := range conns {
		c.Write(context.Background(), websocket.MessageText, b)
	}
}

func (f *fakeServer) dropConns() {
	f.mu.Lock()
	conns := f.conns
	f.conns = nil
	f.mu.Unlock()
	for _, c := range conns {
		c.CloseNow()
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

type env struct {
	dir   string
	store *state.Store
	sp    *spool.Spool
	link  *Link
	cmds  chan proto.Cmd
	decs  chan proto.Decision
}

func newEnv(t *testing.T, serverURL, dir string) *env {
	t.Helper()
	if err := config.Save(dir, &config.Config{Server: serverURL, DeviceID: "dev1", Token: testToken}); err != nil {
		t.Fatal(err)
	}
	e := &env{dir: dir, store: state.NewStore(dir), cmds: make(chan proto.Cmd, 4), decs: make(chan proto.Decision, 4)}
	sp, err := spool.Open(dir+"/spool", 10<<20)
	if err != nil {
		t.Fatal(err)
	}
	e.sp = sp
	t.Cleanup(func() { sp.Close() })
	e.link = New(Options{
		Dir: dir, Version: "9.9.9", Store: e.store, Spool: sp,
		State: func() proto.DeviceState {
			return proto.DeviceState{ActiveUser: "kid", UsedTodaySec: map[string]int{"kid": 5}}
		},
		OnCmd:      func(c proto.Cmd) { e.cmds <- c },
		OnDecision: func(d proto.Decision) { e.decs <- d },
		MinBackoff: 20 * time.Millisecond, MaxBackoff: 80 * time.Millisecond, StateEvery: 100 * time.Millisecond,
	})
	return e
}

func (e *env) run(t *testing.T) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.link.Run(ctx); close(done) }()
	var once sync.Once
	stop = func() { once.Do(func() { cancel(); <-done }) }
	t.Cleanup(stop)
	return stop
}

func testPolicy(rev int64) proto.Policy {
	return proto.Policy{
		Rev: rev, TZ: "UTC",
		Accounts: map[string]string{"kid": "p1"},
		Profiles: map[string]*proto.Profile{"p1": {ID: "p1", Name: "Kid", Categories: []string{"adult"}}},
		Lists:    map[string]proto.ListInfo{"adult": {Hash: "h1", Count: 2}},
	}
}

func TestHelloStateAndPolicyFetch(t *testing.T) {
	f := newFakeServer(t)
	f.policy = testPolicy(7)
	f.welcomeRev = 7
	f.lists["adult"] = policy.NewHashSet([]string{"bad.example", "worse.example"}).Bytes()
	e := newEnv(t, f.srv.URL, t.TempDir())
	e.run(t)

	waitFor(t, "hello", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.hellos) == 1 })
	f.mu.Lock()
	h := f.hellos[0]
	f.mu.Unlock()
	if h.Version != "9.9.9" || h.OS == "" || h.Hostname == "" {
		t.Fatalf("hello = %+v", h)
	}
	waitFor(t, "policy installed", func() bool { return e.store.Rev() == 7 })
	snap := e.store.Snapshot()
	if snap.ProfileFor("kid") == nil || snap.ProfileFor("someone") != nil {
		t.Fatal("accounts not mapped")
	}
	d := snap.Engine.Decide(snap.ProfileFor("kid"), "www.bad.example", policy.Navigation, time.Now())
	if d.Action != policy.Block || d.Category != "adult" {
		t.Fatalf("list not applied: %+v", d)
	}
	waitFor(t, "state sent", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.states >= 2 })
}

func TestPolicyPushAndETag(t *testing.T) {
	f := newFakeServer(t)
	f.policy = testPolicy(1)
	f.lists["adult"] = policy.NewHashSet([]string{"bad.example"}).Bytes()
	e := newEnv(t, f.srv.URL, t.TempDir())
	e.run(t)
	waitFor(t, "rev 1", func() bool { return e.store.Rev() == 1 })

	f.mu.Lock()
	f.policy = testPolicy(2)
	f.policy.Profiles["p1"].Locked = true
	f.mu.Unlock()
	f.sendToAll(proto.MsgPolicy, proto.PolicyNotice{Rev: 2})
	waitFor(t, "rev 2", func() bool { return e.store.Rev() == 2 })
	if !e.store.Snapshot().ProfileFor("kid").Locked {
		t.Fatal("profile change not applied")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listHits["adult"] != 1 {
		t.Fatalf("list refetched although its hash did not change: %d", f.listHits["adult"])
	}
}

func TestOfflineStartUsesCache(t *testing.T) {
	f := newFakeServer(t)
	f.policy = testPolicy(3)
	f.lists["adult"] = policy.NewHashSet([]string{"bad.example"}).Bytes()
	dir := t.TempDir()
	e := newEnv(t, f.srv.URL, dir)
	stop := e.run(t)
	waitFor(t, "rev 3", func() bool { return e.store.Rev() == 3 })
	stop()
	f.srv.Close()

	// Fresh process, server gone: the cache alone must enforce.
	store := state.NewStore(dir)
	if store.Rev() != 3 {
		t.Fatalf("cached rev = %d", store.Rev())
	}
	snap := store.Snapshot()
	d := snap.Engine.Decide(snap.ProfileFor("kid"), "bad.example", policy.Navigation, time.Now())
	if d.Action != policy.Block {
		t.Fatalf("cached list not enforced: %+v", d)
	}
}

func TestEventsResentUntilAckedThenTrimmed(t *testing.T) {
	f := newFakeServer(t)
	f.ackBatches = false
	e := newEnv(t, f.srv.URL, t.TempDir())
	for i := 0; i < 3; i++ {
		e.sp.Emit(proto.KindWeb, "kid", proto.WebData{Host: "a.example"})
	}
	e.run(t)
	waitFor(t, "first batch", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.batches) == 1 })
	f.mu.Lock()
	first := f.batches[0]
	f.mu.Unlock()
	if first.Seq != 3 || len(first.Events) != 3 {
		t.Fatalf("batch = seq %d, %d events", first.Seq, len(first.Events))
	}
	if e.sp.Acked() != 0 {
		t.Fatal("spool trimmed before the server acked")
	}

	f.mu.Lock()
	f.ackBatches = true
	f.mu.Unlock()
	f.dropConns() // reconnect: the same batch must come again
	waitFor(t, "resend", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.batches) >= 2 })
	f.mu.Lock()
	second := f.batches[1]
	f.mu.Unlock()
	if second.Seq != 3 || second.Events[0].ID != first.Events[0].ID {
		t.Fatalf("resend differs: %+v", second)
	}
	waitFor(t, "ack", func() bool { return e.sp.Acked() == 3 })

	e.sp.Emit(proto.KindWeb, "kid", proto.WebData{Host: "b.example"})
	waitFor(t, "next batch", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.batches) >= 3 })
	f.mu.Lock()
	third := f.batches[len(f.batches)-1]
	f.mu.Unlock()
	if third.Seq != 4 || len(third.Events) != 1 {
		t.Fatalf("third = %+v", third)
	}
}

func TestLargeBacklogIsBatchedBy200(t *testing.T) {
	f := newFakeServer(t)
	e := newEnv(t, f.srv.URL, t.TempDir())
	for i := 0; i < 450; i++ {
		e.sp.Emit(proto.KindUsage, "kid", proto.UsageData{Seconds: i})
	}
	e.run(t)
	waitFor(t, "all acked", func() bool { return e.sp.Acked() == 450 })
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.batches) != 3 || len(f.batches[0].Events) != 200 || len(f.batches[2].Events) != 50 {
		t.Fatalf("batches: %d", len(f.batches))
	}
}

func TestCommandsDecisionsAndAsk(t *testing.T) {
	f := newFakeServer(t)
	e := newEnv(t, f.srv.URL, t.TempDir())
	if err := e.link.SendAsk(proto.Ask{ID: "x"}); err != ErrOffline {
		t.Fatalf("offline ask err = %v", err)
	}
	e.run(t)
	waitFor(t, "connected", e.link.Connected)

	f.sendToAll(proto.MsgCmd, proto.Cmd{Cmd: proto.CmdMessage, Text: "dinner"})
	f.sendToAll(proto.MsgDecision, proto.Decision{ID: "a1", Decision: "allow", Host: "x.example"})
	select {
	case c := <-e.cmds:
		if c.Text != "dinner" {
			t.Fatalf("cmd = %+v", c)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no cmd")
	}
	select {
	case d := <-e.decs:
		if d.ID != "a1" || d.Decision != "allow" {
			t.Fatalf("decision = %+v", d)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no decision")
	}

	if err := e.link.SendAsk(proto.Ask{ID: "q1", User: "kid", Host: "x.example"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "ask", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.asks) == 1 })
}

func TestReconnectsWithBackoffAfterServerDrop(t *testing.T) {
	f := newFakeServer(t)
	e := newEnv(t, f.srv.URL, t.TempDir())
	e.run(t)
	waitFor(t, "first hello", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.hellos) == 1 })
	f.dropConns()
	waitFor(t, "second hello", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.hellos) == 2 })
}

func TestUnauthorizedBacksOffSlowly(t *testing.T) {
	f := newFakeServer(t)
	e := newEnv(t, f.srv.URL, t.TempDir())
	if err := config.Save(e.dir, &config.Config{Server: f.srv.URL, DeviceID: "d", Token: "wrong"}); err != nil {
		t.Fatal(err)
	}
	e.run(t)
	time.Sleep(600 * time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.wsRejected != 1 {
		t.Fatalf("expected one rejected attempt then a long wait, got %d", f.wsRejected)
	}
}

func TestNoConfigWaitsForPairing(t *testing.T) {
	f := newFakeServer(t)
	dir := t.TempDir()
	e := newEnv(t, f.srv.URL, dir)
	if err := removeConfig(dir); err != nil {
		t.Fatal(err)
	}
	e.run(t)
	time.Sleep(200 * time.Millisecond)
	if e.link.Connected() {
		t.Fatal("connected without config")
	}
	if err := config.Save(dir, &config.Config{Server: f.srv.URL, DeviceID: "d", Token: testToken}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "connect after pairing", e.link.Connected)
}

func TestBackoffShape(t *testing.T) {
	if backoff(0, time.Second, time.Minute) != time.Second || backoff(3, time.Second, time.Minute) != 8*time.Second || backoff(20, time.Second, time.Minute) != time.Minute {
		t.Fatal("backoff")
	}
	for i := 0; i < 100; i++ {
		d := jitter(10 * time.Second)
		if d < 5*time.Second || d > 10*time.Second {
			t.Fatalf("jitter %v", d)
		}
	}
}

func TestWSURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://h.example.com":   "wss://h.example.com/api/agent/ws",
		"https://h.example.com/":  "wss://h.example.com/api/agent/ws",
		"http://127.0.0.1:8080":   "ws://127.0.0.1:8080/api/agent/ws",
		"https://h.example/sub/x": "wss://h.example/sub/x/api/agent/ws",
	} {
		got, err := wsURL(in)
		if err != nil || got != want {
			t.Errorf("%s -> %s, %v", in, got, err)
		}
	}
	if _, err := wsURL("ftp://x"); err == nil {
		t.Error("ftp accepted")
	}
}

func removeConfig(dir string) error { return os.Remove(filepath.Join(dir, config.File)) }
