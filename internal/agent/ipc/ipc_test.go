package ipc

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"harbor/internal/proto"
)

type rig struct {
	srv    *Server
	addr   string
	active string
	mu     sync.Mutex
	now    time.Time
}

func newRig(t *testing.T, opts ...func(*Options)) *rig {
	t.Helper()
	r := &rig{active: "kid", now: time.Now()}
	o := Options{
		Active: func() string { r.mu.Lock(); defer r.mu.Unlock(); return r.active },
		Now:    func() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return r.now },
	}
	for _, f := range opts {
		f(&o)
	}
	r.srv = NewServer(o)
	ln, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r.addr = ln.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.srv.Serve(ctx, ln); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return r
}

func (r *rig) advance(d time.Duration) { r.mu.Lock(); r.now = r.now.Add(d); r.mu.Unlock() }

func (r *rig) post(t *testing.T, path, ctype string, body any, hdr map[string]string) *http.Response {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, "http://"+r.addr+path, bytes.NewReader(b))
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func TestReportRules(t *testing.T) {
	r := newRig(t)
	good := Report{Instance: "i1", User: "KID", Foreground: proto.Foreground{App: "chrome", Title: "Homework"}}
	if resp := r.post(t, PathReport, "application/json", good, nil); resp.StatusCode != 200 {
		t.Fatalf("good report: %d", resp.StatusCode)
	}
	st, ok := r.srv.Status("kid")
	if !ok || st.User != "kid" || st.Foreground.App != "chrome" {
		t.Fatalf("status = %+v ok=%v", st, ok)
	}

	cases := []struct {
		name  string
		ctype string
		body  any
		hdr   map[string]string
		want  int
	}{
		{"wrong content type", "text/plain", good, nil, 415},
		{"no content type", "", good, nil, 415},
		{"browser origin", "application/json", good, map[string]string{"Origin": "https://evil.example"}, 403},
		{"cross-site fetch", "application/json", good, map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		{"missing instance", "application/json", Report{User: "kid"}, nil, 400},
		{"missing user", "application/json", Report{Instance: "i1"}, nil, 400},
		{"huge user", "application/json", Report{Instance: "i1", User: strings.Repeat("a", 500)}, nil, 400},
	}
	for _, c := range cases {
		if resp := r.post(t, PathReport, c.ctype, c.body, c.hdr); resp.StatusCode != c.want {
			t.Errorf("%s: %d, want %d", c.name, resp.StatusCode, c.want)
		}
	}

	req, _ := http.NewRequest(http.MethodGet, "http://"+r.addr+PathReport, nil)
	resp, _ := http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != 405 {
		t.Errorf("GET report: %d", resp.StatusCode)
	}

	// DNS rebinding: the Host header must name loopback
	req, _ = http.NewRequest(http.MethodPost, "http://"+r.addr+PathReport, strings.NewReader(`{}`))
	req.Host = "attacker.example:47831"
	req.Header.Set("Content-Type", "application/json")
	resp, _ = http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Errorf("foreign Host header: %d", resp.StatusCode)
	}

	// oversized body
	big := Report{Instance: "i1", User: "kid", Issues: []string{strings.Repeat("x", 2<<20)}}
	if resp := r.post(t, PathReport, "application/json", big, nil); resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized body: %d", resp.StatusCode)
	}
}

func TestOnlyActiveUserIsAccepted(t *testing.T) {
	r := newRig(t)
	resp, err := reportReply(r, Report{Instance: "i1", User: "parent"})
	if err != nil || !resp.Standby {
		t.Fatalf("reply = %+v err=%v", resp, err)
	}
	if _, ok := r.srv.Status("parent"); ok {
		t.Fatal("report for another user stored")
	}
}

func reportReply(r *rig, rep Report) (ReportReply, error) {
	c := NewClient(r.addr)
	return c.Report(context.Background(), rep)
}

func TestStaleHelperIsNotUsedAndCommandsExpire(t *testing.T) {
	r := newRig(t)
	c := NewClient(r.addr)
	if _, err := c.Report(context.Background(), Report{Instance: "i", User: "kid"}); err != nil {
		t.Fatal(err)
	}
	r.advance(FreshFor + time.Second)
	if _, ok := r.srv.Status("kid"); ok {
		t.Fatal("stale report still counted")
	}
	if err := r.srv.Lock(context.Background(), "kid"); err != ErrNoHelper {
		t.Fatalf("lock with a stale helper: %v", err)
	}
}

func TestCommandTimesOutWhenHelperDoesNotPoll(t *testing.T) {
	r := newRig(t)
	c := NewClient(r.addr)
	c.Report(context.Background(), Report{Instance: "i", User: "kid"})
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := r.srv.Notify(ctx, "kid", "t", "x"); err == nil {
		t.Fatal("expected a timeout")
	}
	// the abandoned waiter must not leak
	r.srv.mu.Lock()
	n := len(r.srv.waiters)
	r.srv.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d waiters leaked", n)
	}
}

func TestPollOnlyForOwner(t *testing.T) {
	r := newRig(t)
	c := NewClient(r.addr)
	c.Report(context.Background(), Report{Instance: "owner", User: "kid"})
	start := time.Now()
	cmd, err := c.Poll(context.Background(), "kid", "other")
	if err != nil || cmd != nil {
		t.Fatalf("non-owner poll = %v %v", cmd, err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("non-owner poll should return quickly")
	}
}
