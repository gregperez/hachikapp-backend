package services

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

// accountFlow is what the public account email flows (signup, email
// verification, password recovery) share: their rate limits, their link
// tokens and the log of failures they answer as success so an answer cannot
// tell which state an email's account is in.
type accountFlow struct {
	limiter ports.LoginLimiter
	pepper  []byte
	random  io.Reader
	logger  *slog.Logger
	jobs    ports.BackgroundJobs
}

func newAccountFlow(limiter ports.LoginLimiter, pepper []byte, random io.Reader) accountFlow {
	return accountFlow{limiter: limiter, pepper: pepper, random: random,
		logger: slog.New(slog.DiscardHandler), jobs: ports.InlineJobs{}}
}

// setJobs sets where the work after the account state lookup runs; nil runs
// it inline.
func (f *accountFlow) setJobs(jobs ports.BackgroundJobs) {
	if jobs == nil {
		jobs = ports.InlineJobs{}
	}
	f.jobs = jobs
}

// background hands work to the background jobs. Its failures, and a failure
// to hand it over, are logged like drop and never reach the answer: once the
// account state is known every email gets the same answer in the same time.
func (f *accountFlow) background(ctx context.Context, scope, userID string, work func(context.Context) error) {
	err := f.jobs.Run(ctx, func(ctx context.Context) error {
		return f.drop(ctx, scope, userID, work(ctx))
	})
	if err != nil {
		_ = f.drop(ctx, scope, userID, stepError{"enqueue", err})
	}
}

// setLogger sets where failures answered as success are logged; nil
// discards them.
func (f *accountFlow) setLogger(logger *slog.Logger) {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	f.logger = logger
}

// drop logs a failure that happened once the account state was known and
// answers nil, so an error cannot tell which state the email is in. The log
// carries the scope, the user id and the class of the error, never its text:
// mail server replies echo the recipient.
func (f *accountFlow) drop(ctx context.Context, scope, userID string, err error) error {
	if err == nil {
		return nil
	}
	attrs := []any{"scope", scope, "error_class", domain.ErrorClass(err)}
	var step stepError
	if errors.As(err, &step) {
		attrs = append(attrs, "step", step.step)
	}
	if userID != "" {
		attrs = append(attrs, "user_id", userID)
	}
	f.logger.WarnContext(ctx, "account email step failed; answered as usual", attrs...)
	return nil
}

// stepError names the step of the flow that failed, for the log.
type stepError struct {
	step string
	err  error
}

func (e stepError) Error() string { return e.step + ": " + e.err.Error() }

func (e stepError) Unwrap() error { return e.err }

// allowIP applies a per-IP quota: exceeding it is a *core.RateLimitedError.
// An empty IP is an error: it would put every caller in one shared bucket.
func (f *accountFlow) allowIP(ctx context.Context, scope ports.LoginLimitScope, ip string) error {
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return errMissingClientIP
	}
	res, err := f.limiter.Allow(ctx, scope, domain.KeyedHash(f.pepper, ip))
	if err != nil {
		return fmt.Errorf("account ip limit: %w", err)
	}
	if !res.Allowed {
		return &core.RateLimitedError{RetryAfter: res.RetryAfter}
	}
	return nil
}

// allowEmail applies a per-email quota. Exceeding it is silent: the caller
// answers as usual and sends nothing.
func (f *accountFlow) allowEmail(ctx context.Context, scope ports.LoginLimitScope, email string) (bool, error) {
	res, err := f.limiter.Allow(ctx, scope, f.emailKey(email))
	if err != nil {
		return false, fmt.Errorf("account email limit: %w", err)
	}
	return res.Allowed, nil
}

// errMissingClientIP reports a caller that did not pass the client IP.
var errMissingClientIP = errors.New("account: client IP is required for the rate limit")

// emailKey is the rate-limit key of an email: a keyed hash of its lower-cased
// form, never the address itself.
func (f *accountFlow) emailKey(email string) string {
	return domain.KeyedHash(f.pepper, strings.ToLower(email))
}

// newToken returns a new single-use link token and its stored hash.
func (f *accountFlow) newToken() (token, hash string, err error) {
	token, err = domain.NewAccountToken(f.random)
	if err != nil {
		return "", "", stepError{"new_token", err}
	}
	return token, domain.AccountTokenHash(token), nil
}
