// Package push sends Web Push notifications (RFC 8030, RFC 8291) signed with VAPID (RFC 8292).
package push

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
)

const (
	ttlSeconds     = 3600
	dialTimeout    = 10 * time.Second
	requestTimeout = 10 * time.Second

	// kindRequest is the payload kind of a permission request. Those are sent
	// with high urgency so that they reach a phone that is in battery saving mode.
	kindRequest = "request"
)

// ErrGone means the push service no longer knows the subscription (HTTP 404 or
// 410). The caller should delete it.
var ErrGone = errors.New("the push subscription no longer exists")

// Keys is a VAPID key pair in the URL-safe base64 form the browser expects.
type Keys struct{ Public, Private string }

// GenerateKeys creates a new VAPID key pair.
func GenerateKeys() (Keys, error) {
	priv, pub, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		return Keys{}, fmt.Errorf("could not generate the push keys: %w", err)
	}
	return Keys{Public: pub, Private: priv}, nil
}

// Subscription is what the browser returns from PushManager.subscribe().
type Subscription struct{ Endpoint, P256dh, Auth string }

// Payload is the JSON the service worker receives.
type Payload struct {
	Kind    string `json:"kind"` // request | alert | tamper | limit | security | test
	ID      string `json:"id,omitempty"`
	Req     string `json:"req,omitempty"`     // for kind request: "site" or "time"
	Minutes int    `json:"minutes,omitempty"` // for a time request: minutes asked
	Title   string `json:"title"`
	Body    string `json:"body"`
	URL     string `json:"url"`
	Tag     string `json:"tag"`
}

// Sender signs and sends notifications.
type Sender struct {
	keys    Keys
	subject string
	client  *http.Client
}

// Option configures a Sender.
type Option func(*Sender)

// WithDialControl runs control for every outgoing connection after the host
// name was resolved (net.Dialer.Control), so a push endpoint that resolves to
// an internal address can be refused. It also stops the sender from using a
// proxy from the environment, which would hide the real target from control.
func WithDialControl(control func(network, address string, c syscall.RawConn) error) Option {
	return func(s *Sender) {
		dialer := &net.Dialer{Timeout: dialTimeout, Control: control}
		s.client.Transport = &http.Transport{
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   dialTimeout,
			ResponseHeaderTimeout: requestTimeout,
			DisableKeepAlives:     true,
			ForceAttemptHTTP2:     true,
		}
	}
}

// NewSender returns a Sender. subject is the contact for the push service, an
// email address or an https address.
func NewSender(k Keys, subject string, opts ...Option) *Sender {
	s := &Sender{
		keys:    k,
		subject: strings.TrimPrefix(strings.TrimSpace(subject), "mailto:"),
		client: &http.Client{
			Timeout: requestTimeout,
			// A push service answers directly. A redirect is never followed.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	for _, o := range opts {
		o(s)
	}
	return s
}

// Send delivers p to one subscription. It returns ErrGone when the push
// service answers 404 or 410.
func (s *Sender) Send(ctx context.Context, sub Subscription, p Payload) error {
	u, err := url.Parse(sub.Endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return errors.New("the push subscription has an invalid endpoint, it must be an https address")
	}
	body, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("could not encode the notification: %w", err)
	}

	urgency := webpush.UrgencyNormal
	if p.Kind == kindRequest {
		urgency = webpush.UrgencyHigh
	}
	resp, err := webpush.SendNotificationWithContext(ctx, body, &webpush.Subscription{
		Endpoint: sub.Endpoint,
		Keys:     webpush.Keys{P256dh: sub.P256dh, Auth: sub.Auth},
	}, &webpush.Options{
		HTTPClient:      s.client,
		Subscriber:      s.subject,
		TTL:             ttlSeconds,
		Urgency:         urgency,
		VAPIDPublicKey:  s.keys.Public,
		VAPIDPrivateKey: s.keys.Private,
	})
	if err != nil {
		if errors.Is(err, webpush.ErrMaxPadExceeded) {
			return errors.New("the notification is too large to send")
		}
		return fmt.Errorf("could not send the notification to %s: %w", u.Hostname(), err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return ErrGone
	}
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
	msg := fmt.Sprintf("the push service %s answered %s", u.Hostname(), resp.Status)
	if text := strings.Join(strings.Fields(string(snippet)), " "); text != "" {
		msg += ": " + text
	}
	return errors.New(msg)
}
