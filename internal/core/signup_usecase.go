package core

import (
	"context"
	"errors"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

var (
	// ErrSignupDisabled answers the signup routes while public
	// self-registration is turned off (maps to HTTP 404). The account
	// controller returns it from the settings switch; the use case does not.
	ErrSignupDisabled = errors.New("public signup is disabled")
	// ErrTooManyRequests is returned when a per-IP quota is exceeded (maps to
	// HTTP 429). The returned error is a *RateLimitedError.
	ErrTooManyRequests = errors.New("too many requests")
)

// RateLimitedError carries how long the client should wait. It matches
// ErrTooManyRequests with errors.Is.
type RateLimitedError struct {
	RetryAfter time.Duration
}

func (e *RateLimitedError) Error() string { return ErrTooManyRequests.Error() }

func (e *RateLimitedError) Is(target error) bool { return target == ErrTooManyRequests }

// SignupInput is a self-registration request. IP is the client IP the
// per-IP quota is keyed by.
type SignupInput struct {
	Name, Email, Password    string
	AccountType              domain.AccountType
	ProfessionalName, Clinic string
	IP                       string
}

// SignupUseCase is public self-registration with email verification. The
// methods answer the same way whether or not the email has an account.
type SignupUseCase interface {
	// Signup creates a pending account and emails its verification link. An
	// email that already has an account gets an "account exists" notice (or a
	// new verification link while pending); an inactive account that is not
	// pending gets nothing. Only invalid input (domain.ErrInvalidProfile,
	// domain.ErrWeakPassword) and ErrTooManyRequests (per IP) are reported.
	Signup(ctx context.Context, in SignupInput) error
	// VerifyEmail activates the pending account of a verification token. Any
	// unusable token answers domain.ErrAccountTokenInvalid.
	VerifyEmail(ctx context.Context, token string) error
	// ResendVerification emails a new verification link when email has an
	// account pending its verification. It returns nil for any email.
	ResendVerification(ctx context.Context, email string) error
}
