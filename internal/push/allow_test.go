package push

import (
	"context"
	"errors"
	"strings"
	"syscall"
	"testing"
)

func TestEndpointAllowed(t *testing.T) {
	allowed := []string{
		"https://fcm.googleapis.com/fcm/send/abc",
		"https://fcm.googleapis.com:443/fcm/send/abc",
		"https://updates.push.services.mozilla.com/wpush/v2/abc",
		"https://web.push.apple.com/abc",
		"https://api.push.apple.com/3/device/abc",
		"https://wns2-par02p.notify.windows.com/w/?token=abc",
		"https://DB5P.Notify.Windows.com/abc",
	}
	for _, e := range allowed {
		if !EndpointAllowed(e, nil) {
			t.Errorf("%s must be allowed", e)
		}
	}
	refused := []string{
		"", "fcm.googleapis.com", "http://fcm.googleapis.com/x", "ftp://fcm.googleapis.com/x",
		"https://127.0.0.1/x", "https://[::1]/x", "https://localhost/x", "https://169.254.169.254/x", "https://10.0.0.5/x",
		"https://evil.example/x", "https://fcm.googleapis.com.evil.example/x", "https://notfcm.googleapis.com/x",
		"https://evilnotify.windows.com/x", "https://user:pw@fcm.googleapis.com/x", "https://fcm.googleapis.com:8443/x",
		"https://fcm.googleapis.com./x", "https:///x", "https://fcm.googleapis.com@evil.example/x",
	}
	for _, e := range refused {
		if EndpointAllowed(e, nil) {
			t.Errorf("%q must be refused", e)
		}
	}

	extra := []string{"push.example.org"}
	if !EndpointAllowed("https://push.example.org/x", extra) || !EndpointAllowed("https://eu.push.example.org/x", extra) {
		t.Error("an extra host and its subdomains must be allowed")
	}
	if EndpointAllowed("https://push.example.org/x", nil) || EndpointAllowed("https://xpush.example.org/x", extra) {
		t.Error("extra hosts match whole labels only, and only when configured")
	}
}

func TestValidHostSuffix(t *testing.T) {
	for _, ok := range []string{"push.example.org", "a-b.example", "localhost"} {
		if !ValidHostSuffix(ok) {
			t.Errorf("%q must be valid", ok)
		}
	}
	for _, bad := range []string{"", "10.0.0.1", "::1", ".example.org", "example.org.", "exa mple.org", "Example.org", "a..b", "-a.example", "a_b.example", "https://example.org", "example.org/x"} {
		if ValidHostSuffix(bad) {
			t.Errorf("%q must be invalid", bad)
		}
	}
}

// WithDialControl runs for every connection, before any bytes are sent.
func TestSendHonoursDialControl(t *testing.T) {
	ps := newPushService(t, 201)
	keys, err := GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	var dialed string
	refuse := errors.New("refused by the dial guard")
	s := NewSender(keys, "admin@example.org", WithDialControl(func(_, address string, _ syscall.RawConn) error {
		dialed = address
		return refuse
	}))
	err = s.Send(context.Background(), newBrowser(t).subscription(ps.URL+"/send/abc"), Payload{Kind: "test", Title: "t"})
	if !errors.Is(err, refuse) {
		t.Fatalf("got %v, want the control's error", err)
	}
	if !strings.HasPrefix(dialed, "127.0.0.1:") {
		t.Fatalf("control saw %q, want the resolved address", dialed)
	}
	if len(ps.got) != 0 {
		t.Fatal("no request may reach a refused address")
	}
}
