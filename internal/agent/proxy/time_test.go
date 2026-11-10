package proxy

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"harbor/internal/proto"
)

func weekWithLimit(min int) []proto.DayRule {
	days := make([]proto.DayRule, 7)
	for i := range days {
		days[i] = proto.DayRule{LimitMin: min}
	}
	return days
}

func (f *fixture) postJSON(c *http.Client, rawURL, body string) (int, map[string]any) {
	f.t.Helper()
	req, err := http.NewRequest(http.MethodPost, rawURL, strings.NewReader(body))
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		f.t.Fatalf("POST %s: %v", rawURL, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (f *fixture) timeStatus(c *http.Client, id string) map[string]any {
	f.t.Helper()
	_, body := f.get(c, "https://harbor.help/__harbor/status?id="+id, nil)
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		f.t.Fatalf("status body %q: %v", body, err)
	}
	return out
}

func TestTimePageShowsTimeAndNeverReachesUpstream(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "approved", Schedule: weekWithLimit(60), Blocked: []string{"bad.test"}})
	f.usedSec.Store(25 * 60)
	c := f.client(f.proxyCA)

	resp, body := f.get(c, "https://harbor.help/", nav)
	if resp.StatusCode != 200 || !f.viaProxy(resp) {
		t.Fatalf("https: status %d decrypted %v", resp.StatusCode, f.viaProxy(resp))
	}
	for _, want := range []string{"Hi Ayaan", "25 min", "35 min", "Ask for 15 more minutes", "Ask for 30 more minutes", "Ask for 60 more minutes", `id="note"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page does not contain %q", want)
		}
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("content type %q", ct)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Error("the page must not be cached")
	}

	// plain HTTP and any port are answered the same way, resource requests too
	for _, u := range []string{"http://harbor.help/", "http://harbor.help:8080/", "https://harbor.help:8443/"} {
		resp, body := f.get(c, u, nav)
		if resp.StatusCode != 200 || !strings.Contains(body, "Ask for 15 more minutes") {
			t.Errorf("%s: status %d", u, resp.StatusCode)
		}
	}
	resp, body = f.get(c, "https://harbor.help/", res)
	if resp.StatusCode != 200 || !strings.Contains(body, "Ask for 15 more minutes") {
		t.Errorf("sub-resource style request: %d", resp.StatusCode)
	}

	// other paths and methods are not the page
	resp, _ = f.get(c, "https://harbor.help/favicon.ico", nil)
	if resp.StatusCode != 404 {
		t.Errorf("favicon: %d", resp.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodPost, "https://harbor.help/", strings.NewReader("x"))
	r, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST /: %d", r.StatusCode)
	}

	// the request Host header and the tunnel target are both covered
	resp, body = f.get(c, "https://harbor.help/", map[string]string{"Host": "other.test"})
	if resp.StatusCode != 200 || !strings.Contains(body, "Ask for 15 more minutes") {
		t.Errorf("host header mismatch: %d", resp.StatusCode)
	}
	resp, body = f.get(c, "https://ask.test/", map[string]string{"Host": "harbor.help"})
	if resp.StatusCode != 200 || !strings.Contains(body, "Ask for 15 more minutes") {
		t.Errorf("tunnel to another host asking for harbor.help: %d", resp.StatusCode)
	}

	f.assertPseudoHostUntouched()
	if f.events.count() != 0 {
		t.Fatalf("the time page must not be logged as browsing, got %d events", f.events.count())
	}
}

func TestTimePageWithoutLimitAndWhenOutOfTime(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open"})
	c := f.client(f.proxyCA)
	_, body := f.get(c, "https://harbor.help/", nav)
	if !strings.Contains(body, "No limit") {
		t.Error("an unlimited day should say so")
	}

	f.setPolicy(proto.Profile{Mode: "open", Schedule: weekWithLimit(30)})
	f.usedSec.Store(45 * 60)
	_, body = f.get(c, "https://harbor.help/", nav)
	if !strings.Contains(body, "45 min") || strings.Contains(body, "No limit") || !strings.Contains(body, ">0 min<") {
		t.Errorf("over the limit: %s", body)
	}
}

func TestTimeAskFlow(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "approved", Schedule: weekWithLimit(60)})
	c := f.client(f.proxyCA)

	code, out := f.postJSON(c, "https://harbor.help/__harbor/ask", `{"kind":"time","minutes":30,"note":"  homework \n"}`)
	id, _ := out["id"].(string)
	if code != 200 || id == "" {
		t.Fatalf("ask: %d %v", code, out)
	}
	asks := f.asker.list()
	if len(asks) != 1 {
		t.Fatalf("asks = %d", len(asks))
	}
	want := proto.Ask{ID: id, User: "kid", Kind: "time", Minutes: 30, Note: "homework"}
	if asks[0] != want {
		t.Fatalf("ask = %+v, want %+v", asks[0], want)
	}

	// pressing again while waiting does not ask twice
	code, out = f.postJSON(c, "https://harbor.help/__harbor/ask", `{"kind":"time","minutes":60}`)
	if code != 200 || out["id"] != id || len(f.asker.list()) != 1 {
		t.Fatalf("duplicate: %d %v asks=%d", code, out, len(f.asker.list()))
	}

	if st := f.timeStatus(c, id); st["status"] != "pending" || st["minutes"] != nil {
		t.Fatalf("status = %v", st)
	}

	f.srv.Decisions().OnDecision(proto.Decision{ID: id, Decision: "allow", Kind: "time", Minutes: 45})
	if st := f.timeStatus(c, id); st["status"] != "allow" || st["minutes"] != float64(45) {
		t.Fatalf("status after allow = %v", st)
	}
	if f.srv.Decisions().Granted(helpHost, time.Now()) || f.srv.Decisions().Granted("", time.Now()) {
		t.Fatal("a time grant must not release any site")
	}

	// the next request is a new one
	code, out = f.postJSON(c, "https://harbor.help/__harbor/ask", `{"kind":"time","minutes":15}`)
	id2, _ := out["id"].(string)
	if code != 200 || id2 == "" || id2 == id || len(f.asker.list()) != 2 {
		t.Fatalf("second ask: %d %v", code, out)
	}
	f.srv.Decisions().OnDecision(proto.Decision{ID: id2, Decision: "deny", Kind: "time"})
	if st := f.timeStatus(c, id2); st["status"] != "deny" || st["minutes"] != nil {
		t.Fatalf("status after deny = %v", st)
	}

	// an answer for a request this agent never saw (restart) is still understood
	f.srv.Decisions().OnDecision(proto.Decision{ID: "unknown-1", Decision: "allow", Kind: "time", Minutes: 15})
	if st := f.timeStatus(c, "unknown-1"); st["status"] != "allow" || st["minutes"] != float64(15) {
		t.Fatalf("unknown id = %v", st)
	}

	f.assertPseudoHostUntouched()
}

func TestTimeAskValidation(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open", Ask: []string{"ask.test"}})
	c := f.client(f.proxyCA)

	bad := []struct{ name, host, body string }{
		{"too few", "harbor.help", `{"kind":"time","minutes":4}`},
		{"zero", "harbor.help", `{"kind":"time","minutes":0}`},
		{"missing", "harbor.help", `{"kind":"time"}`},
		{"negative", "harbor.help", `{"kind":"time","minutes":-30}`},
		{"too many", "harbor.help", `{"kind":"time","minutes":181}`},
		{"not a number", "harbor.help", `{"kind":"time","minutes":"30"}`},
		{"unknown kind", "harbor.help", `{"kind":"money","minutes":30}`},
		{"site on the time page", "harbor.help", `{"kind":"site"}`},
		{"default kind on the time page", "harbor.help", `{"note":"x"}`},
		{"time from another site", "ask.test", `{"kind":"time","minutes":30}`},
	}
	for _, tc := range bad {
		code, out := f.postJSON(c, "https://"+tc.host+"/__harbor/ask", tc.body)
		if code != 400 || out["error"] == nil {
			t.Errorf("%s: status %d body %v", tc.name, code, out)
		}
	}
	if n := len(f.asker.list()); n != 0 {
		t.Fatalf("rejected requests reached the parent: %d", n)
	}

	// the limits themselves are fine
	for _, minutes := range []string{"5", "180"} {
		code, out := f.postJSON(c, "https://harbor.help/__harbor/ask", `{"kind":"time","minutes":`+minutes+`}`)
		id, _ := out["id"].(string)
		if code != 200 || id == "" {
			t.Fatalf("minutes %s: %d %v", minutes, code, out)
		}
		f.srv.Decisions().OnDecision(proto.Decision{ID: id, Decision: "deny", Kind: "time"})
	}
	if got := f.asker.list(); len(got) != 2 || got[0].Minutes != 5 || got[1].Minutes != 180 {
		t.Fatalf("asks = %+v", got)
	}

	// site requests keep working and carry no kind or minutes
	code, out := f.postJSON(c, "https://ask.test/__harbor/ask", `{"kind":"site","note":"hi"}`)
	if code != 200 || out["id"] == nil {
		t.Fatalf("site ask: %d %v", code, out)
	}
	last := f.asker.list()[2]
	if last.Host != "ask.test" || last.Kind != "" || last.Minutes != 0 {
		t.Fatalf("site ask = %+v", last)
	}
}

func TestTimeAskLinkDownAndRateLimit(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open"})
	c := f.client(f.proxyCA)

	f.asker.err = io.ErrClosedPipe
	code, out := f.postJSON(c, "https://harbor.help/__harbor/ask", `{"kind":"time","minutes":15}`)
	if code != 503 || !strings.Contains(out["error"].(string), "cannot be reached") {
		t.Fatalf("link down: %d %v", code, out)
	}
	f.asker.err = nil

	// every answered request frees the slot; the limiter still caps a flood
	limited := false
	for range asksPerMin + 2 {
		code, out := f.postJSON(c, "https://harbor.help/__harbor/ask", `{"kind":"time","minutes":15}`)
		if code == http.StatusTooManyRequests {
			limited = true
			break
		}
		f.srv.Decisions().OnDecision(proto.Decision{ID: out["id"].(string), Decision: "deny", Kind: "time"})
	}
	if !limited {
		t.Fatal("a flood of time requests was not limited")
	}
}

func TestTimePageUnavailableToUnmonitoredUsers(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open"})
	f.active = "parent"
	c := f.client(f.proxyCA)

	resp, body := f.get(c, "http://harbor.help/", nav)
	if resp.StatusCode != 404 || strings.Contains(body, "Ask for") {
		t.Fatalf("plain: status %d", resp.StatusCode)
	}
	if _, err := c.Get("https://harbor.help/"); err == nil {
		t.Fatal("a tunnel to the pseudo-host was opened for an unmonitored user")
	}
	f.active = ""
	resp, body = f.get(c, "http://harbor.help/", nav)
	if resp.StatusCode != 404 || strings.Contains(body, "Ask for") {
		t.Fatalf("nobody at the console: status %d", resp.StatusCode)
	}
	f.assertPseudoHostUntouched()
}

// assertPseudoHostUntouched fails when anything reached the upstream or when
// the proxy tried to open a connection to the reserved host.
func (f *fixture) assertPseudoHostUntouched() {
	f.t.Helper()
	if hits := f.upstreamHits(); len(hits) != 0 {
		f.t.Fatalf("the pseudo-host reached the upstream: %+v", hits)
	}
	f.dialMu.Lock()
	defer f.dialMu.Unlock()
	for _, h := range f.dials {
		if h == helpHost {
			f.t.Fatal("the proxy dialled the pseudo-host")
		}
	}
}

func TestPseudoHostIsNeverDialled(t *testing.T) {
	f := newFixture(t)
	f.setPolicy(proto.Profile{Mode: "open"})

	// A CONNECT to the pseudo-host on a port that does not speak TLS must be
	// closed, not tunnelled.
	conn, err := net.DialTimeout("tcp", f.proxyURL.Host, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := conn.Write([]byte("CONNECT harbor.help:8080 HTTP/1.1\r\nHost: harbor.help:8080\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	if err != nil || !strings.Contains(status, "200") {
		t.Fatalf("connect: %q %v", status, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}
	conn.Write([]byte("GET / HTTP/1.1\r\nHost: harbor.help\r\n\r\n"))
	if b, err := io.ReadAll(br); len(b) != 0 {
		t.Fatalf("a non-TLS tunnel to the pseudo-host answered: %q (%v)", b, err)
	}
	f.assertPseudoHostUntouched()
}
