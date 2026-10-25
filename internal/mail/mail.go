// Package mail sends transactional emails (replaces the old backbone service).
package mail

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/shamir0xe/0xe-space-api/internal/config"
)

type Message struct {
	To      string
	Subject string
	HTML    string
}

type Mailer interface {
	Send(ctx context.Context, msg Message) error
}

// New returns the mailer selected by cfg.Driver.
func New(cfg config.Mail, log *slog.Logger) (Mailer, error) {
	switch cfg.Driver {
	case "smtp":
		return NewSMTP(cfg)
	case "log":
		return &LogMailer{log: log}, nil
	default:
		return nil, fmt.Errorf("unknown mail driver %q", cfg.Driver)
	}
}

// LogMailer only logs messages; it is meant for local development.
type LogMailer struct {
	log *slog.Logger
}

func (m *LogMailer) Send(ctx context.Context, msg Message) error {
	m.log.InfoContext(ctx, "mail not sent (log driver)",
		slog.String("to", msg.To),
		slog.String("subject", msg.Subject),
		slog.Int("html_bytes", len(msg.HTML)),
	)
	return nil
}
