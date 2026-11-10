// Package mail sends the emails Harbor produces, for example the weekly report.
package mail

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	netmail "net/mail"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	"github.com/aws/aws-sdk-go-v2/service/sesv2/types"
)

// maxRecipients is the SES limit for one message.
const maxRecipients = 50

// Message is one email. HTML and Text are the two bodies of the same message,
// at least one of them must be set.
type Message struct {
	To            []string
	Subject, HTML string
	Text          string
}

// Sender delivers messages.
type Sender interface {
	Send(ctx context.Context, m Message) error
}

// sesAPI is the part of the SESv2 client that Harbor uses.
type sesAPI interface {
	SendEmail(ctx context.Context, in *sesv2.SendEmailInput, opts ...func(*sesv2.Options)) (*sesv2.SendEmailOutput, error)
}

type ses struct {
	client sesAPI
	from   string
}

// NewSES sends through Amazon SES (API v2). Credentials and region come from the
// default AWS chain: AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY and AWS_REGION,
// a shared profile, or an instance role. from must be a verified SES identity.
func NewSES(ctx context.Context, from string) (Sender, error) {
	from = strings.TrimSpace(from)
	if _, err := netmail.ParseAddress(from); err != nil {
		return nil, fmt.Errorf("the sender address %q is not a valid email address", from)
	}
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("could not load the AWS configuration: %w", err)
	}
	if cfg.Region == "" {
		return nil, errors.New("no AWS region is set, set AWS_REGION to the region of your SES identity")
	}
	return &ses{client: sesv2.NewFromConfig(cfg), from: from}, nil
}

func (s *ses) Send(ctx context.Context, m Message) error {
	in, err := buildInput(s.from, m)
	if err != nil {
		return err
	}
	if _, err := s.client.SendEmail(ctx, in); err != nil {
		return fmt.Errorf("SES could not send the email: %w", err)
	}
	return nil
}

// buildInput turns a message into an SES request without touching the network.
func buildInput(from string, m Message) (*sesv2.SendEmailInput, error) {
	to, err := recipients(m.To)
	if err != nil {
		return nil, err
	}
	subject := strings.TrimSpace(m.Subject)
	switch {
	case subject == "":
		return nil, errors.New("the email has no subject")
	case strings.ContainsAny(subject, "\r\n"):
		return nil, errors.New("the email subject must be a single line")
	case m.HTML == "" && m.Text == "":
		return nil, errors.New("the email has no body")
	}

	body := &types.Body{}
	if m.Text != "" {
		body.Text = content(m.Text)
	}
	if m.HTML != "" {
		body.Html = content(m.HTML)
	}
	return &sesv2.SendEmailInput{
		FromEmailAddress: aws.String(from),
		Destination:      &types.Destination{ToAddresses: to},
		Content: &types.EmailContent{Simple: &types.Message{
			Subject: content(subject),
			Body:    body,
		}},
	}, nil
}

func content(s string) *types.Content {
	return &types.Content{Data: aws.String(s), Charset: aws.String("UTF-8")}
}

// recipients validates the addresses and drops repeats.
func recipients(to []string) ([]string, error) {
	out := make([]string, 0, len(to))
	seen := make(map[string]bool, len(to))
	for _, raw := range to {
		raw = strings.TrimSpace(raw)
		addr, err := netmail.ParseAddress(raw)
		if err != nil {
			return nil, fmt.Errorf("%q is not a valid email address", raw)
		}
		if key := strings.ToLower(addr.Address); !seen[key] {
			seen[key] = true
			out = append(out, raw)
		}
	}
	switch {
	case len(out) == 0:
		return nil, errors.New("the email has no recipients")
	case len(out) > maxRecipients:
		return nil, fmt.Errorf("an email can have at most %d recipients", maxRecipients)
	}
	return out, nil
}

type logSender struct{ log *slog.Logger }

// NewLog returns a Sender that writes messages to l instead of sending them.
// It is meant for development without AWS credentials.
func NewLog(l *slog.Logger) Sender { return logSender{log: l} }

func (s logSender) Send(ctx context.Context, m Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := recipients(m.To); err != nil {
		return err
	}
	s.log.InfoContext(ctx, "email not sent, mail logging is on",
		"to", m.To, "subject", m.Subject, "htmlBytes", len(m.HTML), "text", m.Text)
	return nil
}
