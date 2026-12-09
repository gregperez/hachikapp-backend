// Package mailer holds the ports.Mailer adapters.
package mailer

import (
	"context"
	"log/slog"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/appconfig"
)

// Log is a Mailer that only records that an email would be sent. It never
// logs the body nor the recipient (an account email's log line would tell
// which addresses have an account). Production refuses to start without a
// real mailer (see appconfig validation), so this is for development and
// tests.
type Log struct {
	logger *slog.Logger
}

// NewLog returns the development mailer.
func NewLog(logger *slog.Logger) ports.Mailer {
	return &Log{logger: logger}
}

// Send logs the subject only.
func (l *Log) Send(ctx context.Context, email domain.Email) error {
	l.logger.InfoContext(ctx, "email (log mailer)", "subject", email.Subject)
	return nil
}

// FromConfig returns the Resend mailer when RESEND_API_KEY is set, else the
// SMTP mailer when SMTP_HOST is set, else the log mailer.
func FromConfig(cfg appconfig.Config, logger *slog.Logger) ports.Mailer {
	if cfg.Notifications.Resend.APIKey != "" {
		return NewResend(cfg.Notifications.Resend)
	}
	if cfg.Notifications.SMTP.Host != "" {
		return NewSMTP(cfg.Notifications.SMTP)
	}
	return NewLog(logger)
}
