package mailer

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/resend/resend-go/v4"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/appconfig"
)

const resendBaseURL = "https://api.resend.com/"

// Resend sends email through the Resend HTTP API. It never logs the API key
// or the body, and its errors carry neither.
type Resend struct {
	from   string
	client *resend.Client
}

// NewResend builds the Resend mailer for the production API.
func NewResend(cfg appconfig.ResendConfig) ports.Mailer {
	return newResend(cfg, resendBaseURL, &http.Client{Timeout: sendTimeout})
}

// newResend lets tests point the client at a fake server.
func newResend(cfg appconfig.ResendConfig, baseURL string, httpClient *http.Client) *Resend {
	client := resend.NewCustomClient(httpClient, cfg.APIKey)
	if !strings.HasSuffix(baseURL, "/") {
		baseURL += "/"
	}
	if u, err := url.Parse(baseURL); err == nil {
		client.BaseURL = u
	}
	return &Resend{from: cfg.From, client: client}
}

// String keeps the client (and its key) out of formatted output.
func (r *Resend) String() string { return "Resend{from:" + r.from + "}" }

// GoString redacts the key for %#v.
func (r *Resend) GoString() string { return r.String() }

// Send posts the email to Resend, bounded by sendTimeout and ctx.
func (r *Resend) Send(ctx context.Context, email domain.Email) error {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	_, err := r.client.Emails.SendWithContext(ctx, &resend.SendEmailRequest{
		From:    r.from,
		To:      []string{email.To},
		Subject: email.Subject,
		Html:    email.HTML,
		Text:    email.Text,
	})
	if err == nil {
		return nil
	}
	// Only the status and error name are kept: the upstream message could
	// echo request data, and transport errors are reduced to their kind.
	var apiErr *resend.ResendError
	if errors.As(err, &apiErr) {
		return fmt.Errorf("resend: api error status %d (%s)", apiErr.StatusCode, errorName(apiErr.Name))
	}
	if errors.Is(err, resend.ErrRateLimit) {
		return errors.New("resend: rate limited (status 429)")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("resend: %w", context.DeadlineExceeded)
	}
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("resend: %w", context.Canceled)
	}
	return errors.New("resend: request failed")
}

// errorName keeps the API error name only when it looks like one of
// Resend's identifiers (e.g. "validation_error").
func errorName(name string) string {
	if name == "" || len(name) > 40 {
		return "unknown"
	}
	for _, c := range name {
		if (c < 'a' || c > 'z') && c != '_' {
			return "unknown"
		}
	}
	return name
}
