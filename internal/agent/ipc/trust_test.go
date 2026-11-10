package ipc

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	"harbor/internal/agent/platform"
	"harbor/internal/proto"
)

func withPeer(f func(remote, local netip.AddrPort) (string, error), nonce string) func(*Options) {
	return func(o *Options) { o.Peer, o.Nonce = f, nonce }
}

func peerIs(user string) func(remote, local netip.AddrPort) (string, error) {
	return func(netip.AddrPort, netip.AddrPort) (string, error) { return user, nil }
}

func peerFails(err error) func(remote, local netip.AddrPort) (string, error) {
	return func(netip.AddrPort, netip.AddrPort) (string, error) { return "", err }
}

func TestVerifiedPeerMustMatchTheReportedUser(t *testing.T) {
	r := newRig(t, withPeer(peerIs("Kid"), ""))
	if resp := r.post(t, PathReport, "application/json", Report{Instance: "i1", User: "kid"}, nil); resp.StatusCode != 200 {
		t.Fatalf("report from the verified user: %d", resp.StatusCode)
	}
	if _, ok := r.srv.Status("kid"); !ok {
		t.Fatal("the verified helper's report was not stored")
	}
	// the same connection owner claiming to be somebody else is dropped
	r.mu.Lock()
	r.active = "parent"
	r.mu.Unlock()
	if resp := r.post(t, PathReport, "application/json", Report{Instance: "i2", User: "parent"}, nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("report claiming another identity: %d, want 403", resp.StatusCode)
	}
	if _, ok := r.srv.Status("parent"); ok {
		t.Fatal("a report that contradicts the operating system was stored")
	}
}

func TestProcessesThatAreNotTheHelperAreCutOff(t *testing.T) {
	r := newRig(t, withPeer(peerFails(platform.ErrNotHelper), "secret"))
	body, _ := json.Marshal(Report{Instance: "i1", User: "kid", Nonce: "secret"})
	resp, err := http.Post("http://"+r.addr+PathReport, "application/json", bytes.NewReader(body))
	if err == nil {
		resp.Body.Close()
		t.Fatalf("a connection from another program was served: %d (even the right nonce must not help)", resp.StatusCode)
	}
	if _, ok := r.srv.Status("kid"); ok {
		t.Fatal("a report from another program was stored")
	}
}

func TestUnknownPeerMustPresentTheNonce(t *testing.T) {
	r := newRig(t, withPeer(peerFails(platform.ErrPeerUnknown), "n-123"))
	for name, nonce := range map[string]string{"none": "", "wrong": "n-124"} {
		if resp := r.post(t, PathReport, "application/json", Report{Instance: "i1", User: "kid", Nonce: nonce}, nil); resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s nonce: %d, want 403", name, resp.StatusCode)
		}
	}
	if _, ok := r.srv.Status("kid"); ok {
		t.Fatal("an unauthenticated report was stored")
	}
	if resp := r.post(t, PathReport, "application/json", Report{Instance: "i1", User: "kid", Nonce: "n-123"}, nil); resp.StatusCode != 200 {
		t.Fatalf("right nonce: %d", resp.StatusCode)
	}
	st, ok := r.srv.Status("kid")
	if !ok || st.Nonce != "" {
		t.Fatalf("status = %+v ok=%v; the nonce must not be kept", st, ok)
	}
}

func TestNoNonceConfiguredMeansUnknownPeersAreRefused(t *testing.T) {
	r := newRig(t, withPeer(peerFails(platform.ErrPeerUnknown), ""))
	if resp := r.post(t, PathReport, "application/json", Report{Instance: "i1", User: "kid"}, nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("report with an empty nonce on a server without one: %d, want 403", resp.StatusCode)
	}
}

func TestPeerIsLookedUpOncePerConnection(t *testing.T) {
	var calls atomic.Int32
	r := newRig(t, withPeer(func(netip.AddrPort, netip.AddrPort) (string, error) {
		calls.Add(1)
		return "kid", nil
	}, ""))
	c := NewClient(r.addr)
	for range 6 {
		if _, err := c.Report(context.Background(), Report{Instance: "i", User: "kid"}); err != nil {
			t.Fatal(err)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("peer looked up %d times for six requests on one connection", n)
	}
}

func TestPollNeedsTheVerifiedUser(t *testing.T) {
	r := newRig(t, withPeer(peerIs("kid"), ""))
	c := NewClient(r.addr)
	if _, err := c.Report(context.Background(), Report{Instance: "i", User: "kid"}); err != nil {
		t.Fatal(err)
	}
	nctx, stop := context.WithCancel(context.Background())
	defer stop()
	go r.srv.Notify(nctx, "kid", "t", "x")
	cmd, err := c.Poll(context.Background(), "kid", "i")
	if err != nil || cmd == nil || cmd.Cmd != CmdNotify {
		t.Fatalf("poll by the verified owner = %v %v", cmd, err)
	}
	// someone polling for another user's queue over this connection gets nothing
	other, err := c.Poll(context.Background(), "parent", "i")
	if err != nil || other != nil {
		t.Fatalf("poll for another user = %v %v", other, err)
	}
}

func TestHelperTextIsCleanedAndBounded(t *testing.T) {
	r := newRig(t)
	rep := Report{
		Instance:    "i",
		User:        "kid",
		Foreground:  proto.Foreground{App: strings.Repeat("a", 5000), Title: "line1\nline2\x00\x1b[31m" + strings.Repeat("é", 5000) + "\xff"},
		ScreenIssue: strings.Repeat("s", 5000),
	}
	for i := range 40 {
		rep.Issues = append(rep.Issues, strings.Repeat("i", 1000)+string(rune('a'+i%26)))
	}
	rep.Issues = append(rep.Issues[:3], append([]string{"  \t "}, rep.Issues[3:]...)...)
	if resp := r.post(t, PathReport, "application/json", rep, nil); resp.StatusCode != 200 {
		t.Fatalf("report: %d", resp.StatusCode)
	}
	st, _ := r.srv.Status("kid")
	if n := len([]rune(st.Foreground.App)); n != maxApp {
		t.Errorf("app has %d characters, want %d", n, maxApp)
	}
	if n := len([]rune(st.Foreground.Title)); n > maxTitle || n == 0 {
		t.Errorf("title has %d characters", n)
	}
	for _, s := range append([]string{st.Foreground.App, st.Foreground.Title, st.ScreenIssue}, st.Issues...) {
		for _, c := range s {
			if unicode.IsControl(c) || c == unicode.ReplacementChar {
				t.Fatalf("control or invalid character %q survived in %.40q", c, s)
			}
		}
	}
	if len(st.Issues) > maxIssues {
		t.Errorf("%d issues kept", len(st.Issues))
	}
	for _, i := range st.Issues {
		if i == "" || len([]rune(i)) > maxIssue {
			t.Errorf("issue %.20q has %d characters", i, len([]rune(i)))
		}
	}
	if n := len([]rune(st.ScreenIssue)); n != maxIssue {
		t.Errorf("screen issue has %d characters, want %d", n, maxIssue)
	}
}

// answerScreenshot asks the service for a screenshot and answers the helper's
// poll with res, returning what the service made of it.
func answerScreenshot(t *testing.T, r *rig, res Result) (Shot, error, error) {
	t.Helper()
	c := NewClient(r.addr)
	if _, err := c.Report(context.Background(), Report{Instance: "i", User: "kid"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	type out struct {
		shot Shot
		err  error
	}
	done := make(chan out, 1)
	go func() {
		s, err := r.srv.Screenshot(ctx, "kid", 960, 55)
		done <- out{s, err}
	}()
	cmd, err := c.Poll(context.Background(), "kid", "i")
	if err != nil || cmd == nil {
		t.Fatalf("poll = %v %v", cmd, err)
	}
	res.ID = cmd.ID
	sendErr := c.SendResult(context.Background(), res)
	o := <-done
	return o.shot, o.err, sendErr
}

func TestScreenshotResultsAreChecked(t *testing.T) {
	good := append(append([]byte{0xFF, 0xD8}, bytes.Repeat([]byte{1}, 100)...), 0xFF, 0xD9)
	big := append(append([]byte{0xFF, 0xD8}, bytes.Repeat([]byte{1}, maxJPEG)...), 0xFF, 0xD9)
	for _, c := range []struct {
		name    string
		res     Result
		wantErr string
	}{
		{"valid", Result{JPEG: good, W: 960, H: 540}, ""},
		{"not a jpeg", Result{JPEG: []byte("<html>not an image</html>"), W: 960, H: 540}, "invalid screenshot"},
		{"truncated jpeg", Result{JPEG: good[:50], W: 960, H: 540}, "invalid screenshot"},
		{"absurd size", Result{JPEG: good, W: 100000, H: 540}, "invalid screenshot"},
		{"no size", Result{JPEG: good}, "invalid screenshot"},
		{"too many bytes", Result{JPEG: big, W: 960, H: 540}, "invalid screenshot"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			shot, err, sendErr := answerScreenshot(t, r, c.res)
			if sendErr != nil {
				t.Fatalf("send: %v", sendErr)
			}
			switch {
			case c.wantErr == "" && (err != nil || len(shot.JPEG) != len(good) || shot.W != 960):
				t.Fatalf("shot = %d bytes, err = %v", len(shot.JPEG), err)
			case c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr) || len(shot.JPEG) != 0):
				t.Fatalf("err = %v with %d bytes", err, len(shot.JPEG))
			}
		})
	}
}

func TestOversizedResultBodyIsRefused(t *testing.T) {
	r := newRig(t)
	body := `{"id":"x","error":"` + strings.Repeat("e", maxBody+10) + `"}`
	req, _ := http.NewRequest(http.MethodPost, "http://"+r.addr+PathResult, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d, want 413", resp.StatusCode)
	}
}

func TestResultErrorTextIsBounded(t *testing.T) {
	r := newRig(t)
	_, err, _ := answerScreenshot(t, r, Result{Error: strings.Repeat("x", 5000)})
	if err == nil || len([]rune(err.Error())) != maxResultError {
		t.Fatalf("err = %v", err)
	}
}

func TestConnectionsAreCapped(t *testing.T) {
	r := newRig(t, func(o *Options) { o.MaxConns = 2 })
	var held []net.Conn
	for range 2 {
		c, err := net.Dial("tcp", r.addr)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
	}
	// let the server accept both
	time.Sleep(100 * time.Millisecond)

	done := make(chan error, 1)
	go func() {
		_, err := NewClient(r.addr).Report(context.Background(), Report{Instance: "i", User: "kid"})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("a third connection was served while two were open: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	held[0].Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the waiting connection failed once a slot was free: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the waiting connection was never served")
	}
	held[1].Close()
}

func TestServerStopsWhileTheConnectionCapIsReached(t *testing.T) {
	srv := NewServer(Options{Active: func() string { return "kid" }, MaxConns: 1})
	ln, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, ln) }()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	time.Sleep(100 * time.Millisecond) // the only slot is taken and Accept is waiting for one
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve = %v", err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("Serve did not stop while waiting for a free connection slot")
	}
}
