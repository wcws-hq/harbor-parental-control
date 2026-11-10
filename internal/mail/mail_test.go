package mail

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/sesv2"
)

func TestBuildInput(t *testing.T) {
	in, err := buildInput("Harbor <reports@example.org>", Message{
		To:      []string{"mum@example.org", " Dad <dad@example.org> ", "MUM@example.org"},
		Subject: "Harbor weekly report, Nov 3 to Nov 9",
		HTML:    "<p>Hello \u00e9</p>",
		Text:    "Hello \u00e9",
	})
	if err != nil {
		t.Fatal(err)
	}
	if *in.FromEmailAddress != "Harbor <reports@example.org>" {
		t.Errorf("from %q", *in.FromEmailAddress)
	}
	if got := in.Destination.ToAddresses; len(got) != 2 || got[0] != "mum@example.org" || got[1] != "Dad <dad@example.org>" {
		t.Errorf("to %q", got)
	}
	msg := in.Content.Simple
	if *msg.Subject.Data != "Harbor weekly report, Nov 3 to Nov 9" || *msg.Subject.Charset != "UTF-8" {
		t.Errorf("subject %+v", msg.Subject)
	}
	if *msg.Body.Html.Data != "<p>Hello \u00e9</p>" || *msg.Body.Html.Charset != "UTF-8" {
		t.Errorf("html %+v", msg.Body.Html)
	}
	if *msg.Body.Text.Data != "Hello \u00e9" || *msg.Body.Text.Charset != "UTF-8" {
		t.Errorf("text %+v", msg.Body.Text)
	}
	if in.Content.Raw != nil || in.Content.Template != nil {
		t.Error("only simple content is expected")
	}
}

func TestBuildInputSingleBody(t *testing.T) {
	in, err := buildInput("a@example.org", Message{To: []string{"b@example.org"}, Subject: "x", Text: "only text"})
	if err != nil {
		t.Fatal(err)
	}
	if in.Content.Simple.Body.Html != nil || in.Content.Simple.Body.Text == nil {
		t.Errorf("body %+v", in.Content.Simple.Body)
	}
}

func TestBuildInputRejects(t *testing.T) {
	many := make([]string, 51)
	for i := range many {
		many[i] = strings.Repeat("a", i+1) + "@example.org"
	}
	tests := []struct {
		name string
		m    Message
		want string
	}{
		{"no recipients", Message{Subject: "s", Text: "t"}, "no recipients"},
		{"bad recipient", Message{To: []string{"not an address"}, Subject: "s", Text: "t"}, "not a valid email address"},
		{"too many recipients", Message{To: many, Subject: "s", Text: "t"}, "at most 50"},
		{"no subject", Message{To: []string{"a@example.org"}, Text: "t"}, "no subject"},
		{"blank subject", Message{To: []string{"a@example.org"}, Subject: "  ", Text: "t"}, "no subject"},
		{"subject injection", Message{To: []string{"a@example.org"}, Subject: "hi\r\nBcc: evil@example.org", Text: "t"}, "single line"},
		{"no body", Message{To: []string{"a@example.org"}, Subject: "s"}, "no body"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := buildInput("from@example.org", tc.m)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

type fakeSES struct {
	got *sesv2.SendEmailInput
	err error
}

func (f *fakeSES) SendEmail(_ context.Context, in *sesv2.SendEmailInput, _ ...func(*sesv2.Options)) (*sesv2.SendEmailOutput, error) {
	f.got = in
	return &sesv2.SendEmailOutput{}, f.err
}

func TestSESSend(t *testing.T) {
	f := &fakeSES{}
	s := &ses{client: f, from: "reports@example.org"}
	if err := s.Send(context.Background(), Message{To: []string{"mum@example.org"}, Subject: "s", Text: "t"}); err != nil {
		t.Fatal(err)
	}
	if f.got == nil || *f.got.FromEmailAddress != "reports@example.org" {
		t.Fatalf("request %+v", f.got)
	}

	f.got = nil
	if err := s.Send(context.Background(), Message{Subject: "s", Text: "t"}); err == nil || f.got != nil {
		t.Fatal("an invalid message must not reach SES")
	}

	f.err = errors.New("MessageRejected: identity is not verified")
	err := s.Send(context.Background(), Message{To: []string{"mum@example.org"}, Subject: "s", Text: "t"})
	if err == nil || !strings.Contains(err.Error(), "SES could not send the email") || !errors.Is(err, f.err) {
		t.Fatalf("got %v", err)
	}
}

func TestNewSESValidatesSender(t *testing.T) {
	if _, err := NewSES(context.Background(), "not an address"); err == nil || !strings.Contains(err.Error(), "not a valid email address") {
		t.Fatalf("got %v", err)
	}
}

func TestNewSESNeedsRegion(t *testing.T) {
	t.Setenv("AWS_REGION", "")
	t.Setenv("AWS_DEFAULT_REGION", "")
	t.Setenv("AWS_CONFIG_FILE", t.TempDir()+"/none")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", t.TempDir()+"/none")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	if _, err := NewSES(context.Background(), "reports@example.org"); err == nil || !strings.Contains(err.Error(), "AWS_REGION") {
		t.Fatalf("got %v", err)
	}
	t.Setenv("AWS_REGION", "eu-west-2")
	if _, err := NewSES(context.Background(), "reports@example.org"); err != nil {
		t.Fatal(err)
	}
}

func TestLogSender(t *testing.T) {
	var buf bytes.Buffer
	s := NewLog(slog.New(slog.NewTextHandler(&buf, nil)))
	m := Message{To: []string{"mum@example.org"}, Subject: "Weekly", HTML: "<p>x</p>", Text: "plain body"}
	if err := s.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{"mum@example.org", "Weekly", "plain body", "htmlBytes=8"} {
		if !strings.Contains(out, want) {
			t.Errorf("log is missing %q: %s", want, out)
		}
	}
	if err := s.Send(context.Background(), Message{Subject: "x"}); err == nil {
		t.Error("log sender should still reject a message without recipients")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Send(ctx, m); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
}
