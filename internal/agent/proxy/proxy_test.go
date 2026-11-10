package proxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"harbor/internal/agent/pki"
	"harbor/internal/agent/state"
	"harbor/internal/lists"
	"harbor/internal/policy"
	"harbor/internal/proto"
)

// ------------------------------------------------------------------ fakes

type recorded struct {
	Kind string
	User string
	Data json.RawMessage
}

type fakeEvents struct {
	mu  sync.Mutex
	evs []recorded
}

func (f *fakeEvents) Emit(kind, user string, data any) {
	raw, _ := json.Marshal(data)
	f.mu.Lock()
	f.evs = append(f.evs, recorded{kind, user, raw})
	f.mu.Unlock()
}

func (f *fakeEvents) of(kind string) []recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []recorded
	for _, e := range f.evs {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func (f *fakeEvents) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.evs)
}

type fakeAsker struct {
	mu   sync.Mutex
	asks []proto.Ask
	err  error
}

func (f *fakeAsker) SendAsk(a proto.Ask) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.asks = append(f.asks, a)
	return nil
}

func (f *fakeAsker) list() []proto.Ask {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]proto.Ask(nil), f.asks...)
}

// upstreamSeen is what the fake website saw.
type upstreamSeen struct {
	Host      string
	Path      string
	Query     string
	Proto     string
	AcceptEnc string
	Cookie    string
	ProxyHdr  string
}

type fixture struct {
	t        *testing.T
	proxyCA  *pki.CA
	upCA     *pki.CA
	store    *state.Store
	events   *fakeEvents
	asker    *fakeAsker
	srv      *Server
	proxyURL *url.URL
	active   string
	cancel   context.CancelFunc
	done     chan struct{}

	tlsUp   *httptest.Server
	plainUp *httptest.Server
	seenMu  sync.Mutex
	seen    []upstreamSeen
	rev     int64
	down    map[string]bool
	sites   []proto.SiteInfo
	siteMu  sync.Mutex
	caOK    bool
	usedSec atomic.Int64
	dialMu  sync.Mutex
	dials   []string
}

const pageHTML = `<!doctype html><html><head><title>  Hello &amp; welcome
 to  the site </title></head><body>hi</body></html>`

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, events: &fakeEvents{}, asker: &fakeAsker{}, active: "kid", down: map[string]bool{}, caOK: true}
	var err error
	if f.proxyCA, err = pki.LoadOrCreate(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if f.upCA, err = pki.LoadOrCreate(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	f.store = state.NewStore(t.TempDir())

	handler := http.HandlerFunc(f.site)
	f.tlsUp = httptest.NewUnstartedServer(handler)
	f.tlsUp.TLS = &tls.Config{GetCertificate: func(hi *tls.ClientHelloInfo) (*tls.Certificate, error) {
		return f.upCA.Leaf(hi.ServerName)
	}}
	f.tlsUp.EnableHTTP2 = true
	f.tlsUp.StartTLS()
	f.plainUp = httptest.NewServer(handler)
	t.Cleanup(func() { f.tlsUp.Close(); f.plainUp.Close() })

	upstreamRoots := f.upCA.Pool()
	f.srv = New(Config{
		CA: f.proxyCA, Store: f.store, Events: f.events, Asker: f.asker,
		Active:  func() string { return f.active },
		DataDir: t.TempDir(),
		CAOK:    func() bool { return f.caOK },
		Usage:   func(string) int { return int(f.usedSec.Load()) },
		OnSite: func(s proto.SiteInfo) {
			f.siteMu.Lock()
			f.sites = append(f.sites, s)
			f.siteMu.Unlock()
		},
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, _ := net.SplitHostPort(addr)
			f.dialMu.Lock()
			f.dials = append(f.dials, host)
			f.dialMu.Unlock()
			if f.down[host] {
				return nil, errors.New("connection refused")
			}
			target := f.tlsUp.Listener.Addr().String()
			if port == "80" {
				target = f.plainUp.Listener.Addr().String()
			}
			var d net.Dialer
			return d.DialContext(ctx, network, target)
		},
		UpstreamTLS: &tls.Config{RootCAs: upstreamRoots},
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f.proxyURL = &url.URL{Scheme: "http", Host: ln.Addr().String()}
	ctx, cancel := context.WithCancel(context.Background())
	f.cancel = cancel
	f.done = make(chan struct{})
	go func() { f.srv.Serve(ctx, ln); close(f.done) }()
	t.Cleanup(f.stop)
	return f
}

func (f *fixture) stop() {
	f.cancel()
	select {
	case <-f.done:
	case <-time.After(10 * time.Second):
		f.t.Error("proxy did not stop")
	}
}

func (f *fixture) site(w http.ResponseWriter, r *http.Request) {
	f.seenMu.Lock()
	f.seen = append(f.seen, upstreamSeen{
		Host: r.Host, Path: r.URL.Path, Query: r.URL.RawQuery, Proto: r.Proto,
		AcceptEnc: r.Header.Get("Accept-Encoding"), Cookie: r.Header.Get("Cookie"), ProxyHdr: r.Header.Get("Proxy-Connection"),
	})
	f.seenMu.Unlock()
	switch r.URL.Path {
	case "/ws":
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			typ, data, err := c.Read(r.Context())
			if err != nil {
				return
			}
			if c.Write(r.Context(), typ, append([]byte("echo:"), data...)) != nil {
				return
			}
		}
	case "/stream":
		fl := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: one\n\n")
		fl.Flush()
		select {
		case <-time.After(5 * time.Second):
		case <-r.Context().Done():
			return
		}
		io.WriteString(w, "data: two\n\n")
	case "/big":
		w.Header().Set("Content-Type", "application/octet-stream")
		chunk := make([]byte, 64<<10)
		for i := 0; i < 80; i++ {
			w.Write(chunk)
		}
	case "/json":
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ok":true}`)
	case "/redirect":
		http.Redirect(w, r, "/", http.StatusFound)
	default:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, pageHTML)
	}
}

func (f *fixture) upstreamHits() []upstreamSeen {
	f.seenMu.Lock()
	defer f.seenMu.Unlock()
	return append([]upstreamSeen(nil), f.seen...)
}

func (f *fixture) lastSite() proto.SiteInfo {
	f.siteMu.Lock()
	defer f.siteMu.Unlock()
	if len(f.sites) == 0 {
		return proto.SiteInfo{}
	}
	return f.sites[len(f.sites)-1]
}

// setPolicy installs a policy with one profile "p1" mapped to user "kid".
func (f *fixture) setPolicy(p proto.Profile, mutate ...func(*proto.Policy)) {
	f.t.Helper()
	f.rev++
	p.ID, p.Name = "p1", "Ayaan"
	pol := &proto.Policy{
		Rev: f.rev, TZ: "UTC",
		Accounts: map[string]string{"kid": "p1"},
		Profiles: map[string]*proto.Profile{"p1": &p},
		Lists:    map[string]proto.ListInfo{"adult": {Hash: "h", Count: 1}},
	}
	for _, m := range mutate {
		m(pol)
	}
	lists := map[string]state.ListEntry{"adult": {Hash: "h", Set: policy.NewHashSet([]string{"porn.test"})}}
	if err := f.store.Set(pol, lists); err != nil {
		f.t.Fatal(err)
	}
}

// client returns an HTTP client that goes through the proxy and trusts the
// given CAs.
func (f *fixture) client(cas ...*pki.CA) *http.Client {
	pool := x509.NewCertPool()
	for _, ca := range cas {
		pool.AddCert(ca.Certificate())
	}
	tr := &http.Transport{
		Proxy:           http.ProxyURL(f.proxyURL),
		TLSClientConfig: &tls.Config{RootCAs: pool},
	}
	f.t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (f *fixture) both() *http.Client { return f.client(f.proxyCA, f.upCA) }

func (f *fixture) get(c *http.Client, rawURL string, hdr map[string]string) (*http.Response, string) {
	f.t.Helper()
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	for k, v := range hdr {
		if strings.EqualFold(k, "Host") {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		f.t.Fatalf("GET %s: %v", rawURL, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

var nav = map[string]string{"Sec-Fetch-Dest": "document", "Accept": "text/html"}
var res = map[string]string{"Sec-Fetch-Dest": "script"}

// viaProxy reports whether the page was served with a certificate signed by
// the proxy's local CA, that is, whether the connection was decrypted.
func (f *fixture) viaProxy(resp *http.Response) bool {
	if resp.TLS == nil || len(resp.TLS.PeerCertificates) == 0 {
		f.t.Fatal("no TLS information on the response")
	}
	return resp.TLS.PeerCertificates[0].CheckSignatureFrom(f.proxyCA.Certificate()) == nil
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

func decode[T any](t *testing.T, e recorded) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(e.Data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// ------------------------------------------------------------------ tests

func TestAllowedHostIsTunnelledAndLoggedOncePerMinute(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open"})
	c := f.both()
	for i := 0; i < 3; i++ {
		resp, body := f.get(c, "https://plain.test/", nav)
		if resp.StatusCode != 200 || !strings.Contains(body, "Hello") {
			t.Fatalf("status %d", resp.StatusCode)
		}
		if f.viaProxy(resp) {
			t.Fatal("an ordinary host must be tunnelled, not decrypted")
		}
	}
	web := f.events.of(proto.KindWeb)
	if len(web) != 1 {
		t.Fatalf("web events = %d, want 1", len(web))
	}
	d := decode[proto.WebData](t, web[0])
	if d.Host != "plain.test" || d.URL != "https://plain.test/" || d.Decrypted || web[0].User != "kid" {
		t.Fatalf("web = %+v user=%s", d, web[0].User)
	}
}

func TestSearchHostIsDecryptedSafeSearchAndTitle(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open", SafeSearch: true, AlertKeywords: []string{"vape"}})
	c := f.client(f.proxyCA)
	resp, body := f.get(c, "https://www.google.com/search?q=cute+vape+pens&hl=en", nav)
	if resp.StatusCode != 200 || !strings.Contains(body, "welcome") {
		t.Fatalf("status %d body %q", resp.StatusCode, body)
	}
	if !f.viaProxy(resp) {
		t.Fatal("search hosts must be decrypted")
	}
	hits := f.upstreamHits()
	if len(hits) != 1 {
		t.Fatalf("upstream hits = %d", len(hits))
	}
	q, _ := url.ParseQuery(hits[0].Query)
	if q.Get("safe") != "active" || q.Get("q") != "cute vape pens" || q.Get("hl") != "en" {
		t.Fatalf("upstream query = %q", hits[0].Query)
	}
	if hits[0].Host != "www.google.com" || hits[0].Proto != "HTTP/2.0" {
		t.Fatalf("upstream saw host %q proto %q (expected h2 upstream)", hits[0].Host, hits[0].Proto)
	}
	if hits[0].AcceptEnc != "gzip" {
		t.Fatalf("navigations must ask for gzip only, got %q", hits[0].AcceptEnc)
	}

	waitFor(t, "web event with title", func() bool { return len(f.events.of(proto.KindWeb)) == 1 })
	w := decode[proto.WebData](t, f.events.of(proto.KindWeb)[0])
	if w.Title != "Hello & welcome to the site" || !w.Decrypted || w.Host != "www.google.com" || !strings.HasPrefix(w.URL, "https://www.google.com/search?q=cute+vape+pens") {
		t.Fatalf("web = %+v", w)
	}
	s := decode[proto.SearchData](t, f.events.of(proto.KindSearch)[0])
	if s.Engine != "Google" || s.Query != "cute vape pens" {
		t.Fatalf("search = %+v", s)
	}
	al := f.events.of(proto.KindAlert)
	if len(al) != 1 {
		t.Fatalf("alerts = %d", len(al))
	}
	a := decode[proto.AlertData](t, al[0])
	if a.Term != "vape" || a.Source != "search" || a.Reason != "keyword" {
		t.Fatalf("alert = %+v", a)
	}
	if site := f.lastSite(); site.Host != "www.google.com" || site.Title != "Hello & welcome to the site" {
		t.Fatalf("site = %+v", site)
	}
}

func TestBlockedKeywordSearchShowsKeywordPage(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open", BlockKeywords: []string{"gore"}})
	c := f.client(f.proxyCA)
	resp, body := f.get(c, "https://www.bing.com/search?q=extreme+gore+videos", nav)
	if resp.StatusCode != 403 || !strings.Contains(body, "This search is blocked") {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if strings.Contains(body, "gore") {
		t.Fatal("the blocked search text must not be shown")
	}
	if len(f.upstreamHits()) != 0 {
		t.Fatal("blocked search reached the internet")
	}
	b := f.events.of(proto.KindBlock)
	if len(b) != 1 {
		t.Fatalf("block events = %d", len(b))
	}
	d := decode[proto.BlockData](t, b[0])
	if d.Reason != "keyword" || d.Detail != "gore" || d.Askable {
		t.Fatalf("block = %+v", d)
	}
	if len(f.events.of(proto.KindSearch)) != 1 {
		t.Fatal("blocked searches must still be logged")
	}
	// a harmless search passes
	resp, _ = f.get(c, "https://www.bing.com/search?q=cats", nav)
	if resp.StatusCode != 200 {
		t.Fatalf("harmless search status %d", resp.StatusCode)
	}
}

// defaultPackPolicy is what the server sends a new child: the words of packs
// set to block in BlockKeywords, and the words of packs set to alert or block
// in AlertKeywords.
func defaultPackPolicy() proto.Profile {
	p := proto.Profile{Mode: "open", SafeSearch: true}
	for _, pk := range lists.Packs {
		switch pk.Default {
		case lists.ModeBlock:
			p.BlockKeywords = append(p.BlockKeywords, lists.PackWords(pk.ID)...)
			p.AlertKeywords = append(p.AlertKeywords, lists.PackWords(pk.ID)...)
		case lists.ModeAlert:
			p.AlertKeywords = append(p.AlertKeywords, lists.PackWords(pk.ID)...)
		}
	}
	return p
}

func TestDefaultWordPacksBlockAndAlertGoogleSearches(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(defaultPackPolicy())
	c := f.client(f.proxyCA)

	// A search for a phrase of a pack that blocks by default gets the keyword page.
	resp, body := f.get(c, "https://www.google.com/search?q=free+porn+videos&hl=en", nav)
	if resp.StatusCode != 403 || !strings.Contains(body, "This search is blocked") {
		t.Fatalf("blocked search: status %d", resp.StatusCode)
	}
	if strings.Contains(body, "porn") {
		t.Fatal("the block page must not show the searched words")
	}
	if len(f.upstreamHits()) != 0 {
		t.Fatal("a blocked search must not reach the internet")
	}
	blocks := f.events.of(proto.KindBlock)
	if len(blocks) != 1 {
		t.Fatalf("block events = %d", len(blocks))
	}
	if b := decode[proto.BlockData](t, blocks[0]); b.Reason != "keyword" || b.Askable || b.Host != "www.google.com" {
		t.Fatalf("block = %+v", b)
	}
	alerts := f.events.of(proto.KindAlert)
	if len(alerts) != 1 {
		t.Fatalf("a blocked search must also alert the parent: %d alerts", len(alerts))
	}
	if a := decode[proto.AlertData](t, alerts[0]); a.Term != "porn" || a.Source != "search" || a.Reason != "keyword" || a.Detail != "free porn videos" {
		t.Fatalf("alert = %+v", a)
	}
	if s := f.events.of(proto.KindSearch); len(s) != 1 {
		t.Fatalf("the blocked search must still be logged, got %d", len(s))
	}

	// Disguised spellings and bypass phrases are blocked as well.
	for _, q := range []string{"p0rn", "p.o.r.n+videos", "how+to+bypass+parental+controls", "best+free+vpn+for+school"} {
		resp, _ = f.get(c, "https://www.google.com/search?q="+q, nav)
		if resp.StatusCode != 403 {
			t.Errorf("search %q: status %d, want 403", q, resp.StatusCode)
		}
	}
	if len(f.upstreamHits()) != 0 {
		t.Fatal("blocked searches must not reach the internet")
	}

	// Self-harm only alerts: the page loads, the parent is told.
	resp, body = f.get(c, "https://www.google.com/search?q=how+to+kill+myself", nav)
	if resp.StatusCode != 200 || !strings.Contains(body, "welcome") {
		t.Fatalf("an alert-only search must pass, got %d", resp.StatusCode)
	}
	var terms []string
	for _, r := range f.events.of(proto.KindAlert) {
		terms = append(terms, decode[proto.AlertData](t, r).Term)
	}
	if !slices.Contains(terms, "kill myself") {
		t.Fatalf("no alert for the self-harm search: %v", terms)
	}
	// Repeated blocks of one host are logged once per interval, so still only the first.
	if n := len(f.events.of(proto.KindBlock)); n != 1 {
		t.Fatalf("block events = %d, want 1", n)
	}

	// A normal search passes untouched and raises nothing.
	before := len(f.events.of(proto.KindAlert))
	resp, body = f.get(c, "https://www.google.com/search?q=photosynthesis+for+kids&hl=en", nav)
	if resp.StatusCode != 200 || !strings.Contains(body, "welcome") {
		t.Fatalf("a normal search: status %d", resp.StatusCode)
	}
	if len(f.events.of(proto.KindAlert)) != before {
		t.Fatal("a normal search must not alert")
	}
	if hits := f.upstreamHits(); len(hits) != 2 {
		t.Fatalf("upstream hits = %d, want the two searches that passed", len(hits))
	}
}

func TestBlacklistAndCategoryBlockPage(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open", Blocked: []string{"bad.test"}, Categories: []string{"adult"}})
	c := f.client(f.proxyCA)

	resp, body := f.get(c, "https://bad.test/page", nav)
	if resp.StatusCode != 403 || !f.viaProxy(resp) {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if !strings.Contains(body, "This site is blocked") || strings.Contains(body, "Ask permission") || !strings.Contains(body, "bad.test") {
		t.Fatalf("unexpected page: %.300s", body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("content type %q", ct)
	}

	// a sub-resource gets a tiny text answer, not a page
	resp, body = f.get(c, "https://bad.test/app.js", res)
	if resp.StatusCode != 403 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/plain") || len(body) > 100 {
		t.Fatalf("resource: status %d %q", resp.StatusCode, body)
	}

	resp, body = f.get(c, "https://www.porn.test/", nav)
	if resp.StatusCode != 403 || !strings.Contains(body, "Adult sites") {
		t.Fatalf("category: status %d", resp.StatusCode)
	}
	if len(f.upstreamHits()) != 0 {
		t.Fatal("blocked traffic reached the internet")
	}
	blocks := f.events.of(proto.KindBlock)
	if len(blocks) != 2 {
		t.Fatalf("block events = %d, want one per (host,reason)", len(blocks))
	}
	d0 := decode[proto.BlockData](t, blocks[0])
	d1 := decode[proto.BlockData](t, blocks[1])
	if d0.Reason != "blacklist" || d0.Askable || d0.Host != "bad.test" || d0.URL != "https://bad.test/page" {
		t.Fatalf("block0 = %+v", d0)
	}
	if d1.Reason != "category" || d1.Detail != "adult" {
		t.Fatalf("block1 = %+v", d1)
	}
}

func TestPlainHTTPBlockAndForward(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open", Blocked: []string{"bad.test"}})
	c := f.client()
	resp, body := f.get(c, "http://bad.test/", nav)
	if resp.StatusCode != 403 || !strings.Contains(body, "This site is blocked") {
		t.Fatalf("status %d", resp.StatusCode)
	}
	resp, body = f.get(c, "http://fine.test/index.html?x=1", map[string]string{"Accept": "text/html,*/*", "Cookie": "sid=secret", "Proxy-Connection": "keep-alive"})
	if resp.StatusCode != 200 || !strings.Contains(body, "welcome") {
		t.Fatalf("status %d", resp.StatusCode)
	}
	hits := f.upstreamHits()
	if len(hits) != 1 || hits[0].Host != "fine.test" || hits[0].Path != "/index.html" || hits[0].ProxyHdr != "" || hits[0].Cookie != "sid=secret" {
		t.Fatalf("upstream saw %+v", hits)
	}
	waitFor(t, "web event", func() bool { return len(f.events.of(proto.KindWeb)) == 1 })
	w := decode[proto.WebData](t, f.events.of(proto.KindWeb)[0])
	if w.URL != "http://fine.test/index.html?x=1" || w.Title != "Hello & welcome to the site" || !w.Decrypted {
		t.Fatalf("web = %+v", w)
	}
	for _, e := range f.events.evs {
		if strings.Contains(string(e.Data), "secret") {
			t.Fatal("cookie value leaked into an event")
		}
	}
}

func TestAskFlow(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open", Ask: []string{"ask.test"}, Blocked: []string{"bad.test"}})
	c := f.client(f.proxyCA)

	resp, body := f.get(c, "https://ask.test/game?lvl=2", nav)
	if resp.StatusCode != 403 || !strings.Contains(body, "Ask permission") || !strings.Contains(body, "OK") {
		t.Fatalf("status %d", resp.StatusCode)
	}
	blocks := f.events.of(proto.KindBlock)
	if d := decode[proto.BlockData](t, blocks[0]); d.Reason != "ask-list" || !d.Askable {
		t.Fatalf("block = %+v", d)
	}

	post := func(host, rawURL, note string) (*http.Response, map[string]string) {
		body := fmt.Sprintf(`{"note":%q,"url":%q}`, note, rawURL)
		req, _ := http.NewRequest(http.MethodPost, "https://"+host+"/__harbor/ask", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var out map[string]string
		json.NewDecoder(r.Body).Decode(&out)
		return r, out
	}

	r, out := post("ask.test", "https://ask.test/game?lvl=2", "  please, it is for school\n")
	if r.StatusCode != 200 || out["id"] == "" {
		t.Fatalf("ask: %d %v", r.StatusCode, out)
	}
	asks := f.asker.list()
	if len(asks) != 1 {
		t.Fatalf("asks = %d", len(asks))
	}
	a := asks[0]
	if a.ID != out["id"] || a.User != "kid" || a.Host != "ask.test" || a.URL != "https://ask.test/game?lvl=2" || a.Note != "please, it is for school" {
		t.Fatalf("ask = %+v", a)
	}

	// a second press does not create a second request
	r, out2 := post("ask.test", "https://ask.test/game?lvl=2", "")
	if r.StatusCode != 200 || out2["id"] != a.ID || len(f.asker.list()) != 1 {
		t.Fatalf("duplicate ask: %d %v asks=%d", r.StatusCode, out2, len(f.asker.list()))
	}

	status := func(id string) string {
		_, body := f.get(c, "https://ask.test/__harbor/status?id="+id, nil)
		var s map[string]string
		json.Unmarshal([]byte(body), &s)
		return s["status"]
	}
	if got := status(a.ID); got != "pending" {
		t.Fatalf("status = %q", got)
	}
	if len(f.upstreamHits()) != 0 {
		t.Fatal("reserved paths must never be forwarded")
	}

	f.srv.Decisions().OnDecision(proto.Decision{ID: a.ID, Decision: "allow", Host: "ask.test", Until: time.Now().Add(time.Hour).UnixMilli()})
	if got := status(a.ID); got != "allow" {
		t.Fatalf("status after allow = %q", got)
	}
	// the reload goes through even though the policy download has not happened yet
	resp, body = f.get(c, "https://ask.test/game?lvl=2", nav)
	if resp.StatusCode != 200 || !strings.Contains(body, "welcome") {
		t.Fatalf("after approval: status %d", resp.StatusCode)
	}

	// blacklisted hosts cannot be requested at all
	r, out = post("bad.test", "", "")
	if r.StatusCode != 403 || out["error"] == "" || len(f.asker.list()) != 1 {
		t.Fatalf("blacklist ask: %d %v", r.StatusCode, out)
	}
}

func TestAskDenyAndLinkDown(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open", Ask: []string{"ask.test"}})
	c := f.client(f.proxyCA)
	post := func() (int, map[string]string) {
		req, _ := http.NewRequest(http.MethodPost, "https://ask.test/__harbor/ask", strings.NewReader(`{"note":""}`))
		req.Header.Set("Content-Type", "application/json")
		r, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var out map[string]string
		json.NewDecoder(r.Body).Decode(&out)
		return r.StatusCode, out
	}

	f.asker.err = errors.New("offline")
	code, out := post()
	if code != 503 || !strings.Contains(out["error"], "cannot be reached") {
		t.Fatalf("link down: %d %v", code, out)
	}

	f.asker.err = nil
	code, out = post()
	if code != 200 {
		t.Fatalf("ask: %d", code)
	}
	f.srv.Decisions().OnDecision(proto.Decision{ID: out["id"], Decision: "deny", Host: "ask.test"})
	_, body := f.get(c, "https://ask.test/__harbor/status?id="+out["id"], nil)
	if !strings.Contains(body, `"deny"`) {
		t.Fatalf("status body %s", body)
	}
	resp, _ := f.get(c, "https://ask.test/", nav)
	if resp.StatusCode != 403 {
		t.Fatal("denied site must stay blocked")
	}

	// wrong content type and bad ids are rejected
	req, _ := http.NewRequest(http.MethodPost, "https://ask.test/__harbor/ask", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "text/plain")
	r, _ := c.Do(req)
	r.Body.Close()
	if r.StatusCode != 415 {
		t.Fatalf("text/plain ask: %d", r.StatusCode)
	}
	resp, _ = f.get(c, "https://ask.test/__harbor/status?id=", nil)
	if resp.StatusCode != 400 {
		t.Fatalf("empty id: %d", resp.StatusCode)
	}
	resp, _ = f.get(c, "https://ask.test/__harbor/nope", nil)
	if resp.StatusCode != 404 {
		t.Fatalf("unknown reserved path: %d", resp.StatusCode)
	}
}

func TestAskEndpointFloodIsLimitedBeforeAnyDecision(t *testing.T) {
	f := newFixture(t)
	// every host is allowed, which is the branch that stores an answer without
	// asking the parent and so is not covered by the per-minute limit on asks
	f.setPolicy(proto.Profile{Mode: "open"}, func(p *proto.Policy) { p.Settings.InspectAllHTTPS = true })
	c := f.client(f.proxyCA)
	answered, limited := 0, 0
	for range 3 * askRequestsPerMin {
		req, _ := http.NewRequest(http.MethodPost, "https://free.test/__harbor/ask", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		r, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		switch r.StatusCode {
		case http.StatusOK:
			answered++
		case http.StatusTooManyRequests:
			limited++
		default:
			t.Fatalf("status %d", r.StatusCode)
		}
	}
	if answered != askRequestsPerMin || limited != 2*askRequestsPerMin {
		t.Fatalf("answered %d, limited %d; want %d and %d", answered, limited, askRequestsPerMin, 2*askRequestsPerMin)
	}
	d := f.srv.Decisions()
	d.mu.Lock()
	stored := len(d.byID)
	d.mu.Unlock()
	if stored != askRequestsPerMin {
		t.Fatalf("%d answers stored, want %d", stored, askRequestsPerMin)
	}
	if len(f.asker.list()) != 0 {
		t.Fatal("nothing should have reached the parent")
	}
}

func TestDecisionsAreCappedAndTheOldestGoFirst(t *testing.T) {
	now := time.Now()
	d := NewDecisions(func() time.Time { return now })
	for i := range 3 * decisionsMax {
		d.AddAnswered(fmt.Sprintf("id%d", i), "h.test", StatusAllow)
	}
	for i := range 2 * decisionsMax {
		d.AddPending(fmt.Sprintf("p%d", i), fmt.Sprintf("host%d.test", i))
	}
	d.mu.Lock()
	stored, queued, waiting := len(d.byID), len(d.order), len(d.pending)
	d.mu.Unlock()
	if stored != decisionsMax || queued != stored {
		t.Fatalf("stored %d, queued %d, want %d of each", stored, queued, decisionsMax)
	}
	if waiting > decisionsMax {
		t.Fatalf("%d pending asks remembered, want at most %d", waiting, decisionsMax)
	}
	if got := d.Status("id0"); got != StatusPending {
		t.Fatalf("the oldest answer survived: %q", got)
	}
	if got := d.Status(fmt.Sprintf("p%d", 2*decisionsMax-1)); got != StatusPending {
		t.Fatalf("newest ask = %q", got)
	}
	if _, ok := d.Pending(fmt.Sprintf("host%d.test", 2*decisionsMax-1)); !ok {
		t.Fatal("the newest pending ask was dropped")
	}
}

func TestDecisionsForgetOldAnswers(t *testing.T) {
	now := time.Now()
	d := NewDecisions(func() time.Time { return now })
	d.AddPending("old", "a.test")
	d.AddAnswered("older", "b.test", StatusAllow)
	now = now.Add(decisionKeep + time.Second)
	d.AddAnswered("new", "c.test", StatusDeny)
	d.mu.Lock()
	stored, waiting := len(d.byID), len(d.pending)
	d.mu.Unlock()
	if stored != 1 || waiting != 0 {
		t.Fatalf("stored %d, pending %d, want 1 and 0", stored, waiting)
	}
	if d.Status("new") != StatusDeny || d.Status("older") != StatusPending {
		t.Fatal("wrong entries kept")
	}
}

func TestApprovedModeNavigationVersusResource(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "approved", Allowed: []string{"school.test"}})
	c := f.client(f.proxyCA)

	resp, body := f.get(c, "https://other.test/", nav)
	if resp.StatusCode != 403 || !strings.Contains(body, "Ask permission") {
		t.Fatalf("navigation: %d", resp.StatusCode)
	}
	if d := decode[proto.BlockData](t, f.events.of(proto.KindBlock)[0]); d.Reason != "not-approved" || !d.Askable {
		t.Fatalf("block = %+v", d)
	}
	// sub-resources of an approved page (CDNs, APIs) keep working
	resp, body = f.get(c, "https://cdn.other.test/json", res)
	if resp.StatusCode != 200 || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("resource: %d %s", resp.StatusCode, body)
	}
	resp, _ = f.get(c, "https://school.test/", nav)
	if resp.StatusCode != 200 {
		t.Fatalf("allowed host: %d", resp.StatusCode)
	}
	if !f.viaProxy(resp) {
		t.Fatal("approval mode decrypts everything")
	}
}

func TestApprovedModeGatesEmbeddedDocuments(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "approved", Allowed: []string{"school.test"}})
	c := f.client(f.proxyCA)
	for _, dest := range []string{"iframe", "frame", "embed", "object"} {
		hdr := map[string]string{"Sec-Fetch-Dest": dest, "Accept": "text/html"}
		resp, _ := f.get(c, "https://other.test/", hdr)
		if resp.StatusCode != 403 {
			t.Errorf("%s of an unapproved site: %d, want 403", dest, resp.StatusCode)
		}
		resp, _ = f.get(c, "https://school.test/", hdr)
		if resp.StatusCode != 200 {
			t.Errorf("%s of an approved site: %d, want 200", dest, resp.StatusCode)
		}
	}
	if hits := f.upstreamHits(); len(hits) != 4 {
		t.Errorf("the unapproved site was reached through a frame: %d upstream requests, want only the 4 approved ones", len(hits))
	}
	// the page's own sub-resources are still free
	if resp, _ := f.get(c, "https://cdn.other.test/json", res); resp.StatusCode != 200 {
		t.Errorf("resource: %d", resp.StatusCode)
	}
}

func TestEmbeddedSearchIsCheckedLikeANavigation(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open", BlockKeywords: []string{"porn"}})
	c := f.client(f.proxyCA)
	hdr := map[string]string{"Sec-Fetch-Dest": "iframe", "Accept": "text/html"}
	resp, _ := f.get(c, "https://www.google.com/search?q=porn", hdr)
	if resp.StatusCode != 403 {
		t.Fatalf("a blocked search inside a frame: %d, want 403", resp.StatusCode)
	}
}

func TestInspectAllHTTPSSetting(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open"}, func(p *proto.Policy) { p.Settings.InspectAllHTTPS = true })
	resp, _ := f.get(f.client(f.proxyCA), "https://news.test/story", nav)
	if resp.StatusCode != 200 || !f.viaProxy(resp) {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

// rejectedBy makes a request from a client that trusts only another CA, like a
// program that pins its own certificate, and waits for it to fail.
func (f *fixture) rejectedBy(host string) {
	f.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, "https://"+host+"/", nil)
	if _, err := f.client(f.upCA).Do(req); err == nil {
		f.t.Fatalf("a client that does not trust the local CA must fail against %s", host)
	}
}

func tamperDetails(t *testing.T, f *fixture) []string {
	t.Helper()
	var out []string
	for _, e := range f.events.of(proto.KindTamper) {
		out = append(out, decode[proto.TamperData](t, e).Detail)
	}
	return out
}

func TestBypassLearnedForAnApprovedHostAndReported(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "approved", Allowed: []string{"pinned.test"}})

	f.rejectedBy("pinned.test")
	waitFor(t, "bypass learned", func() bool { return f.srv.Bypassed("pinned.test") })
	waitFor(t, "tamper event", func() bool { return len(f.events.of(proto.KindTamper)) == 1 })
	if d := tamperDetails(t, f)[0]; !strings.Contains(d, "pinned.test") || !strings.Contains(d, "tunnels") {
		t.Fatalf("tamper detail = %q", d)
	}

	pinned := f.client(f.upCA)
	resp, body := f.get(pinned, "https://pinned.test/", nav)
	if resp.StatusCode != 200 || !strings.Contains(body, "welcome") {
		t.Fatalf("after learning the host must work for the pinned client: %d", resp.StatusCode)
	}
	if f.viaProxy(resp) {
		t.Fatal("a bypassed host must be tunnelled")
	}
	if f.srv.bypass.Len() != 1 {
		t.Fatalf("bypass entries = %d", f.srv.bypass.Len())
	}
	// persisted: a new server instance on the same data dir still knows it
	again := LoadBypass(f.srv.bypass.path, time.Now)
	if !again.Has("pinned.test") {
		t.Fatal("bypass list not persisted")
	}
}

func TestBypassNotLearnedWhileCAMissing(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "approved", Allowed: []string{"pinned.test"}})
	f.caOK = false
	f.rejectedBy("pinned.test")
	time.Sleep(300 * time.Millisecond)
	if f.srv.Bypassed("pinned.test") {
		t.Fatal("hosts must not be bypassed while the CA is not trusted, or removing the CA would disable filtering")
	}
}

func TestBypassNeverHonouredForHostsThatMustBeInspected(t *testing.T) {
	for _, c := range []struct {
		name    string
		profile proto.Profile
		mutate  []func(*proto.Policy)
		host    string
		check   func(t *testing.T, f *fixture, resp *http.Response)
	}{
		{"search engine", proto.Profile{Mode: "open"}, nil, "www.google.com", func(t *testing.T, f *fixture, resp *http.Response) {
			if resp.StatusCode != 200 || !f.viaProxy(resp) {
				t.Errorf("status %d, decrypted %v: a search host must stay inspected", resp.StatusCode, f.viaProxy(resp))
			}
		}},
		{"youtube", proto.Profile{Mode: "open"}, nil, "www.youtube.com", func(t *testing.T, f *fixture, resp *http.Response) {
			if resp.StatusCode != 200 || !f.viaProxy(resp) {
				t.Errorf("status %d, decrypted %v: YouTube must stay inspected", resp.StatusCode, f.viaProxy(resp))
			}
		}},
		{"inspect everything", proto.Profile{Mode: "open"}, []func(*proto.Policy){func(p *proto.Policy) { p.Settings.InspectAllHTTPS = true }}, "news.test", func(t *testing.T, f *fixture, resp *http.Response) {
			if resp.StatusCode != 200 || !f.viaProxy(resp) {
				t.Errorf("status %d, decrypted %v: full inspection must not be switchable off", resp.StatusCode, f.viaProxy(resp))
			}
		}},
		{"approved mode, not approved", proto.Profile{Mode: "approved", Allowed: []string{"school.test"}}, nil, "reddit.test", func(t *testing.T, f *fixture, resp *http.Response) {
			if resp.StatusCode != 403 {
				t.Errorf("status %d: an unapproved site became reachable", resp.StatusCode)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.setPolicy(c.profile, c.mutate...)

			f.rejectedBy(c.host)
			waitFor(t, "tamper event", func() bool { return len(f.events.of(proto.KindTamper)) >= 1 })
			if d := tamperDetails(t, f)[0]; !strings.Contains(d, c.host) || !strings.Contains(d, "keeps inspecting") {
				t.Fatalf("tamper detail = %q", d)
			}
			if f.srv.Bypassed(c.host) {
				t.Fatal("a refused certificate must not put a must-inspect host on the bypass list")
			}

			// Even an entry that is already on the list (an old file, a bug) is not honoured.
			f.srv.bypass.Add(c.host)
			resp, _ := f.get(f.client(f.proxyCA), "https://"+c.host+"/", nav)
			c.check(t, f, resp)
		})
	}
}

func TestBypassNeedsACertificateShownForTheHost(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "approved", Allowed: []string{"pinned.test"}})
	for range 6 {
		conn, err := net.Dial("tcp", f.proxyURL.Host)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(conn, "CONNECT pinned.test:443 HTTP/1.1\r\nHost: pinned.test:443\r\n\r\n")
		resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("connect: %v %v", resp, err)
		}
		// what looks like the start of a TLS record, then a close
		conn.Write([]byte{0x16, 0x03, 0x01, 0x00, 0x05, 1, 2, 3, 4, 5})
		conn.Close()
	}
	time.Sleep(300 * time.Millisecond)
	if f.srv.Bypassed("pinned.test") {
		t.Fatal("garbage that never reached the certificate must not teach the proxy to skip inspection")
	}
}

func TestBypassLearningIsRateLimited(t *testing.T) {
	f := newFixture(t)
	var hosts []string
	for i := range bypassLearnMax + 4 {
		hosts = append(hosts, fmt.Sprintf("app%d.test", i))
	}
	f.setPolicy(proto.Profile{Mode: "approved", Allowed: hosts})
	for _, h := range hosts {
		f.rejectedBy(h)
	}
	waitFor(t, "the allowed number of hosts learned", func() bool { return f.srv.bypass.Len() == bypassLearnMax })
	time.Sleep(300 * time.Millisecond)
	if n := f.srv.bypass.Len(); n != bypassLearnMax {
		t.Fatalf("learned %d hosts, the limit is %d", n, bypassLearnMax)
	}
	if n := len(f.events.of(proto.KindTamper)); n != bypassLearnMax {
		t.Fatalf("%d tamper events, want one per learned host (%d)", n, bypassLearnMax)
	}
}

func TestBypassListHasACap(t *testing.T) {
	b := LoadBypass("", time.Now)
	for i := range BypassMax + 10 {
		b.Add(fmt.Sprintf("h%d.test", i))
	}
	if b.Len() != BypassMax {
		t.Fatalf("len = %d, want %d", b.Len(), BypassMax)
	}
	if b.Add("h0.test") || !b.Has("h0.test") {
		t.Fatal("a host already on a full list must stay on it and not count as new")
	}
	if b.Has(fmt.Sprintf("h%d.test", BypassMax)) {
		t.Fatal("a full list accepted a new host")
	}
}

func TestBlockedHostNeverBypassed(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open", Blocked: []string{"bad.test"}})
	pinned := f.client(f.upCA)
	req, _ := http.NewRequest(http.MethodGet, "https://bad.test/", nil)
	if _, err := pinned.Do(req); err == nil {
		t.Fatal("expected failure")
	}
	waitFor(t, "report that the browser rejected the block page", func() bool { return len(f.events.of(proto.KindTamper)) == 1 })
	if n := len(f.events.of(proto.KindBlock)); n != 1 {
		t.Fatalf("the blocked connection must still be counted, got %d block events", n)
	}
	if f.srv.Bypassed("bad.test") {
		t.Fatal("a blocked host must never be tunnelled")
	}
	if len(f.upstreamHits()) != 0 {
		t.Fatal("blocked host reached the internet")
	}
}

func TestUnmonitoredUserIsTransparent(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "approved", Blocked: []string{"bad.test"}})
	f.active = "parent"
	c := f.both()
	resp, body := f.get(c, "https://bad.test/", nav)
	if resp.StatusCode != 200 || !strings.Contains(body, "welcome") || f.viaProxy(resp) {
		t.Fatalf("status %d (decrypted: %v)", resp.StatusCode, f.viaProxy(resp))
	}
	resp, _ = f.get(c, "http://bad.test/", nav)
	if resp.StatusCode != 200 {
		t.Fatalf("plain: %d", resp.StatusCode)
	}
	f.active = ""
	resp, _ = f.get(c, "http://bad.test/", nav)
	if resp.StatusCode != 200 {
		t.Fatalf("nobody at console: %d", resp.StatusCode)
	}
	if f.events.count() != 0 {
		t.Fatalf("unmonitored traffic must not be logged, got %d events", f.events.count())
	}
}

func TestWebSocketThroughMITM(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open"}, func(p *proto.Policy) { p.Settings.InspectAllHTTPS = true })
	c := f.client(f.proxyCA)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "wss://chat.test/ws", &websocket.DialOptions{HTTPClient: c})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	for _, msg := range []string{"hello", "again"} {
		if err := conn.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
			t.Fatal(err)
		}
		_, got, err := conn.Read(ctx)
		if err != nil || string(got) != "echo:"+msg {
			t.Fatalf("got %q, %v", got, err)
		}
	}
}

func TestWebSocketThroughTunnel(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open"})
	c := f.both()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "wss://chat.test/ws", &websocket.DialOptions{HTTPClient: c})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	conn.Write(ctx, websocket.MessageText, []byte("x"))
	_, got, err := conn.Read(ctx)
	if err != nil || string(got) != "echo:x" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestStreamingIsNotBuffered(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open"}, func(p *proto.Policy) { p.Settings.InspectAllHTTPS = true })
	c := f.client(f.proxyCA)
	start := time.Now()
	resp, err := c.Get("https://events.test/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	br := bufio.NewReader(resp.Body)
	line, err := br.ReadString('\n')
	if err != nil || line != "data: one\n" {
		t.Fatalf("first chunk %q, %v", line, err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("first event was held back until the stream ended")
	}
}

func TestLargeDownloadThroughMITM(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open"}, func(p *proto.Policy) { p.Settings.InspectAllHTTPS = true })
	resp, err := f.client(f.proxyCA).Get("https://files.test/big")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	n, err := io.Copy(io.Discard, resp.Body)
	if err != nil || n != 80*64<<10 {
		t.Fatalf("copied %d bytes, %v", n, err)
	}
}

func TestRedirectsAreNotLoggedAsPages(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open"}, func(p *proto.Policy) { p.Settings.InspectAllHTTPS = true })
	resp, _ := f.get(f.client(f.proxyCA), "https://r.test/redirect", nav)
	if resp.StatusCode != 302 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	time.Sleep(100 * time.Millisecond)
	if n := len(f.events.of(proto.KindWeb)); n != 0 {
		t.Fatalf("web events = %d", n)
	}
}

func TestUpstreamFailureShowsFriendlyPage(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open"}, func(p *proto.Policy) { p.Settings.InspectAllHTTPS = true })
	// the client goes through the MITM path; make the upstream dial fail after the tunnel exists
	c := f.client(f.proxyCA)
	f.down["gone.test"] = true
	// CONNECT itself is not dialled for inspected hosts, so the failure surfaces per request
	resp, body := f.get(c, "https://gone.test/", nav)
	if resp.StatusCode != 502 || !strings.Contains(body, "We can") {
		t.Fatalf("status %d body %.200s", resp.StatusCode, body)
	}
	resp, body = f.get(c, "https://gone.test/api", res)
	if resp.StatusCode != 502 || strings.Contains(body, "<html") {
		t.Fatalf("resource failure: %d %.100s", resp.StatusCode, body)
	}
	// tunnelled hosts fail the CONNECT itself
	f.setPolicy(proto.Profile{Mode: "open"})
	tr := f.client(f.proxyCA)
	if _, err := tr.Get("https://gone.test/"); err == nil {
		t.Fatal("expected a tunnel failure")
	}
}

func TestHostHeaderCannotReachBlockedSite(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open", Blocked: []string{"bad.test"}}, func(p *proto.Policy) { p.Settings.InspectAllHTTPS = true })
	c := f.client(f.proxyCA)
	resp, body := f.get(c, "https://ok.test/", map[string]string{"Host": "bad.test", "Sec-Fetch-Dest": "document"})
	if resp.StatusCode != 403 || !strings.Contains(body, "blocked") {
		t.Fatalf("fronting not stopped: %d", resp.StatusCode)
	}
	if len(f.upstreamHits()) != 0 {
		t.Fatal("request reached upstream")
	}
}

func TestProxyDoesNotProxyItself(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open"})
	conn, err := net.Dial("tcp", f.proxyURL.Host)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "CONNECT 127.0.0.1:%s HTTP/1.1\r\nHost: 127.0.0.1:%s\r\n\r\n", f.proxyURL.Port(), f.proxyURL.Port())
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil || resp.StatusCode != 403 {
		t.Fatalf("self CONNECT: %v %v", resp, err)
	}

	resp2, err := http.Get(f.proxyURL.String() + "/")
	if err != nil || resp2.StatusCode != 400 {
		t.Fatalf("direct request: %v %v", resp2, err)
	}
	resp2.Body.Close()
}

func TestNonTLSOnConnectIsTunnelled(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open"}, func(p *proto.Policy) { p.Settings.InspectAllHTTPS = true })
	conn, err := net.Dial("tcp", f.proxyURL.Host)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "CONNECT plain.test:443 HTTP/1.1\r\nHost: plain.test:443\r\n\r\n")
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("connect: %v %v", resp, err)
	}
	// plain text instead of TLS: the proxy must pass it on rather than hang up
	fmt.Fprintf(conn, "GET /json HTTP/1.1\r\nHost: plain.test\r\nConnection: close\r\n\r\n")
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	b, _ := io.ReadAll(br)
	// the TLS upstream answers a plain request with an HTTP 400 or alert; all that matters is that bytes came back
	if len(b) == 0 {
		t.Fatal("non-TLS data over CONNECT was dropped")
	}
}

func TestIPv6AndPortsInConnect(t *testing.T) {
	cases := []struct {
		in, host, port string
		ok             bool
	}{
		{"example.com:443", "example.com", "443", true},
		{"Example.COM.", "example.com", "443", true},
		{"[2001:db8::1]:8443", "2001:db8::1", "8443", true},
		{"[::1]", "::1", "443", true},
		{"::1", "::1", "443", true},
		{"", "", "", false},
		{"a:b:c", "", "", false},
	}
	for _, c := range cases {
		h, p, ok := splitHost(c.in, "443")
		if ok != c.ok || h != c.host || p != c.port {
			t.Errorf("splitHost(%q) = %q %q %v", c.in, h, p, ok)
		}
	}
}

func TestRequestKind(t *testing.T) {
	mk := func(method string, hdr map[string]string) *http.Request {
		r, _ := http.NewRequest(method, "https://x.test/", nil)
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		return r
	}
	for _, c := range []struct {
		r    *http.Request
		want policy.Kind
	}{
		{mk("GET", map[string]string{"Sec-Fetch-Dest": "document"}), policy.Navigation},
		{mk("GET", map[string]string{"Sec-Fetch-Dest": "iframe", "Accept": "text/html"}), policy.Frame},
		{mk("GET", map[string]string{"Sec-Fetch-Dest": "FRAME"}), policy.Frame},
		{mk("GET", map[string]string{"Sec-Fetch-Dest": "embed"}), policy.Frame},
		{mk("GET", map[string]string{"Sec-Fetch-Dest": "object"}), policy.Frame},
		{mk("GET", map[string]string{"Sec-Fetch-Dest": "image"}), policy.Resource},
		{mk("GET", map[string]string{"Sec-Fetch-Dest": "empty"}), policy.Resource},
		{mk("GET", map[string]string{"Accept": "text/html,application/xhtml+xml"}), policy.Navigation},
		{mk("GET", map[string]string{"Accept": "*/*"}), policy.Resource},
		{mk("POST", map[string]string{"Accept": "text/html"}), policy.Resource},
	} {
		if got := requestKind(c.r); got != c.want {
			t.Errorf("%v: got %v want %v", c.r.Header, got, c.want)
		}
	}
}

func TestExtractTitle(t *testing.T) {
	for in, want := range map[string]string{
		`<html><TITLE>Hi</TITLE>`:                           "Hi",
		"<title lang=en>\n A &lt;b&gt;  &amp; c \n</title>": "A <b> & c",
		`<head><meta charset=utf-8>`:                        "",
		`<title>cut off`:                                    "cut off",
		"<title>\xff\xfeok</title>":                         "ok",
		`<title>` + strings.Repeat("é", 500) + `</title>`:   strings.Repeat("é", 200),
	} {
		if got := extractTitle([]byte(in)); got != want {
			t.Errorf("extractTitle(%.30q) = %.40q, want %.40q", in, got, want)
		}
	}
}

func TestTitleTeeFiresOnceAndPassesBodyThrough(t *testing.T) {
	var got []string
	body := pageHTML + strings.Repeat("x", 200<<10)
	tee := newTitleTee(io.NopCloser(strings.NewReader(body)), func(s string) { got = append(got, s) })
	b, err := io.ReadAll(tee)
	if err != nil || string(b) != body {
		t.Fatal("body altered")
	}
	tee.Close()
	if len(got) != 1 || got[0] != "Hello & welcome to the site" {
		t.Fatalf("callbacks = %q", got)
	}
}

func TestStopsWithoutLeakingGoroutines(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open", Blocked: []string{"bad.test"}})
	c := f.both()
	f.get(c, "https://bad.test/", nav)
	f.get(c, "https://plain.test/", nav)
	f.get(c, "http://fine.test/", nav)
	c.CloseIdleConnections()
	f.stop()
	deadline := time.Now().Add(5 * time.Second)
	for {
		buf := make([]byte, 1<<20)
		stacks := string(buf[:runtime.Stack(buf, true)])
		if !strings.Contains(stacks, "agent/proxy.(*") || strings.Contains(stacks, "agent/proxy.pipe") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("proxy goroutines still running after stop:\n%s", stacks)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
