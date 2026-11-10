package push

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/hkdf"
)

// browser plays the part of a phone: it owns the subscription keys and can
// decrypt what the sender posts.
type browser struct {
	priv *ecdh.PrivateKey
	auth []byte
}

func newBrowser(t *testing.T) *browser {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	if _, err := rand.Read(auth); err != nil {
		t.Fatal(err)
	}
	return &browser{priv: priv, auth: auth}
}

func (b *browser) subscription(endpoint string) Subscription {
	return Subscription{
		Endpoint: endpoint,
		P256dh:   base64.RawURLEncoding.EncodeToString(b.priv.PublicKey().Bytes()),
		Auth:     base64.RawURLEncoding.EncodeToString(b.auth),
	}
}

// decrypt reverses RFC 8291 (aes128gcm content coding).
func (b *browser) decrypt(t *testing.T, body []byte) []byte {
	t.Helper()
	if len(body) < 16+4+1+65 {
		t.Fatalf("body of %d bytes is too short", len(body))
	}
	salt := body[:16]
	idLen := int(body[20])
	serverPub := body[21 : 21+idLen]
	ciphertext := body[21+idLen:]
	if rs := binary.BigEndian.Uint32(body[16:20]); int(rs) != len(body) {
		t.Fatalf("record size %d does not match body length %d", rs, len(body))
	}

	asPub, err := ecdh.P256().NewPublicKey(serverPub)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := b.priv.ECDH(asPub)
	if err != nil {
		t.Fatal(err)
	}
	info := append([]byte("WebPush: info\x00"), b.priv.PublicKey().Bytes()...)
	info = append(info, serverPub...)
	read := func(r io.Reader, n int) []byte {
		out := make([]byte, n)
		if _, err := io.ReadFull(r, out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	ikm := read(hkdf.New(sha256.New, secret, b.auth, info), 32)
	cek := read(hkdf.New(sha256.New, ikm, salt, []byte("Content-Encoding: aes128gcm\x00")), 16)
	nonce := read(hkdf.New(sha256.New, ikm, salt, []byte("Content-Encoding: nonce\x00")), 12)

	block, err := aes.NewCipher(cek)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		t.Fatalf("payload does not decrypt: %v", err)
	}
	plain = []byte(strings.TrimRight(string(plain), "\x00"))
	if len(plain) == 0 || plain[len(plain)-1] != 0x02 {
		t.Fatal("missing padding delimiter")
	}
	return plain[:len(plain)-1]
}

// pushService is a stand-in for a browser vendor's push endpoint.
type pushService struct {
	*httptest.Server
	got    chan *http.Request
	body   chan []byte
	status int
	reply  string
}

func newPushService(t *testing.T, status int) *pushService {
	t.Helper()
	ps := &pushService{got: make(chan *http.Request, 4), body: make(chan []byte, 4), status: status}
	ps.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		ps.got <- r
		ps.body <- raw
		if ps.status == http.StatusFound {
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
			return
		}
		w.WriteHeader(ps.status)
		io.WriteString(w, ps.reply)
	}))
	t.Cleanup(ps.Close)
	return ps
}

func senderFor(t *testing.T, ps *pushService) *Sender {
	t.Helper()
	keys, err := GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	s := NewSender(keys, "admin@example.org")
	s.client.Transport = ps.Client().Transport
	return s
}

func TestGenerateKeys(t *testing.T) {
	a, err := GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := GenerateKeys()
	pub, err := base64.RawURLEncoding.DecodeString(a.Public)
	if err != nil || len(pub) != 65 || pub[0] != 4 {
		t.Errorf("public key is not an uncompressed P-256 point: %v, %d bytes", err, len(pub))
	}
	priv, err := base64.RawURLEncoding.DecodeString(a.Private)
	if err != nil || len(priv) != 32 {
		t.Errorf("private key is not 32 bytes: %v, %d bytes", err, len(priv))
	}
	if a == b {
		t.Error("two calls returned the same keys")
	}
}

func TestSendDeliversEncryptedPayload(t *testing.T) {
	ps := newPushService(t, http.StatusCreated)
	s := senderFor(t, ps)
	phone := newBrowser(t)

	want := Payload{Kind: "request", ID: "req-1", Req: "time", Minutes: 30, Title: "Maya asks for 30 more minutes", Body: "Tap to answer", URL: "/requests/req-1", Tag: "request-req-1"}
	if err := s.Send(context.Background(), phone.subscription(ps.URL+"/send/abc"), want); err != nil {
		t.Fatal(err)
	}

	r, raw := <-ps.got, <-ps.body
	if r.Method != http.MethodPost || r.URL.Path != "/send/abc" {
		t.Errorf("request %s %s", r.Method, r.URL.Path)
	}
	if got := r.Header.Get("TTL"); got != "3600" {
		t.Errorf("TTL %q, want 3600", got)
	}
	if got := r.Header.Get("Urgency"); got != "high" {
		t.Errorf("urgency %q, want high for a request", got)
	}
	if got := r.Header.Get("Content-Encoding"); got != "aes128gcm" {
		t.Errorf("content encoding %q", got)
	}

	var got Payload
	if err := json.Unmarshal(phone.decrypt(t, raw), &got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("payload %+v, want %+v", got, want)
	}
	if strings.Contains(string(raw), "roblox") {
		t.Error("payload must not be readable on the wire")
	}

	// The VAPID header names the push service as audience and the contact as subject.
	auth := r.Header.Get("Authorization")
	token, key, ok := strings.Cut(strings.TrimPrefix(auth, "vapid t="), ", k=")
	if !strings.HasPrefix(auth, "vapid t=") || !ok {
		t.Fatalf("authorization %q", auth)
	}
	if key != s.keys.Public {
		t.Errorf("VAPID key %q does not match the sender key", key)
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("token %q", token)
	}
	claims, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Aud string `json:"aud"`
		Sub string `json:"sub"`
		Exp int64  `json:"exp"`
	}
	if err := json.Unmarshal(claims, &c); err != nil {
		t.Fatal(err)
	}
	if c.Aud != ps.URL || c.Sub != "mailto:admin@example.org" || c.Exp <= time.Now().Unix() {
		t.Errorf("claims %+v", c)
	}
}

func TestSendUrgencyAndSubject(t *testing.T) {
	ps := newPushService(t, http.StatusCreated)
	keys, _ := GenerateKeys()
	s := NewSender(keys, "mailto:admin@example.org")
	s.client.Transport = ps.Client().Transport
	phone := newBrowser(t)

	if err := s.Send(context.Background(), phone.subscription(ps.URL), Payload{Kind: "alert", Title: "t", Body: "b", URL: "/", Tag: "x"}); err != nil {
		t.Fatal(err)
	}
	r := <-ps.got
	<-ps.body
	if got := r.Header.Get("Urgency"); got != "normal" {
		t.Errorf("urgency %q, want normal", got)
	}
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "vapid t=")
	claims, _ := base64.RawURLEncoding.DecodeString(strings.Split(token, ".")[1])
	if !strings.Contains(string(claims), `"sub":"mailto:admin@example.org"`) {
		t.Errorf("subject was not normalised: %s", claims)
	}
}

func TestSendGone(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusGone} {
		ps := newPushService(t, status)
		err := senderFor(t, ps).Send(context.Background(), newBrowser(t).subscription(ps.URL), Payload{Kind: "request", Title: "t"})
		if !errors.Is(err, ErrGone) {
			t.Errorf("status %d: got %v, want ErrGone", status, err)
		}
	}
}

func TestSendFailures(t *testing.T) {
	ps := newPushService(t, http.StatusTooManyRequests)
	ps.reply = "slow   down\nplease"
	err := senderFor(t, ps).Send(context.Background(), newBrowser(t).subscription(ps.URL), Payload{Kind: "request", Title: "t"})
	if err == nil || errors.Is(err, ErrGone) || !strings.Contains(err.Error(), "429") || !strings.Contains(err.Error(), "slow down please") {
		t.Errorf("got %v", err)
	}

	ps = newPushService(t, http.StatusInternalServerError)
	err = senderFor(t, ps).Send(context.Background(), newBrowser(t).subscription(ps.URL), Payload{Kind: "request", Title: "t"})
	if err == nil || errors.Is(err, ErrGone) || !strings.Contains(err.Error(), "500") {
		t.Errorf("got %v", err)
	}

	ps = newPushService(t, http.StatusFound)
	err = senderFor(t, ps).Send(context.Background(), newBrowser(t).subscription(ps.URL), Payload{Kind: "request", Title: "t"})
	if err == nil || !strings.Contains(err.Error(), "302") {
		t.Errorf("a redirect must be an error, got %v", err)
	}
	if len(ps.got) != 1 {
		t.Errorf("the redirect was followed, %d requests", len(ps.got))
	}
}

func TestSendRejectsBadInput(t *testing.T) {
	keys, _ := GenerateKeys()
	s := NewSender(keys, "admin@example.org")
	phone := newBrowser(t)
	good := phone.subscription("https://push.example.org/abc")

	tests := []struct {
		name string
		sub  Subscription
		p    Payload
		want string
	}{
		{"plain http", Subscription{Endpoint: "http://push.example.org/abc", P256dh: good.P256dh, Auth: good.Auth}, Payload{}, "https"},
		{"no endpoint", Subscription{P256dh: good.P256dh, Auth: good.Auth}, Payload{}, "invalid endpoint"},
		{"no host", Subscription{Endpoint: "https:///abc", P256dh: good.P256dh, Auth: good.Auth}, Payload{}, "invalid endpoint"},
		{"bad key", Subscription{Endpoint: good.Endpoint, P256dh: "AAAA", Auth: good.Auth}, Payload{}, "not a valid point"},
		{"too large", good, Payload{Body: strings.Repeat("x", 5000)}, "too large"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := s.Send(context.Background(), tc.sub, tc.p)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

func TestSendHonoursContext(t *testing.T) {
	ps := newPushService(t, http.StatusCreated)
	s := senderFor(t, ps)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Send(ctx, newBrowser(t).subscription(ps.URL), Payload{Kind: "request", Title: "t"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}
