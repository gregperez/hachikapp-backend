package domain

import (
	"context"
	"unicode/utf8"
)

// The minimum length is an admin setting (see DefaultMinPasswordRunes and
// ports.PasswordPolicy); the maximums are fixed.
const (
	MaxPasswordRunes = 128
	MaxPasswordBytes = 1024
)

// PasswordBlocklist checks passwords against an offline, locally configured set.
type PasswordBlocklist interface {
	Blocked(ctx context.Context, password string) (bool, error)
}

// ValidatePassword enforces the default length policy without a blocklist.
func ValidatePassword(password string) error {
	return ValidatePasswordContext(context.Background(), password, nil)
}

// ValidatePasswordContext enforces the password policy with the default
// minimum length (DefaultMinPasswordRunes) and optional contextual checks.
func ValidatePasswordContext(
	ctx context.Context,
	password string,
	blocklist PasswordBlocklist,
	contextualTerms ...string,
) error {
	return ValidatePasswordMin(ctx, password, DefaultMinPasswordRunes, blocklist, contextualTerms...)
}

// ValidatePasswordMin enforces the password policy with minRunes as the
// minimum length in runes (the live admin setting). A minRunes below
// MinPasswordRunesFloor is raised to it. The other rules (at most
// MaxPasswordRunes runes and MaxPasswordBytes bytes, valid UTF-8, no
// contextual term, not in the blocklist) do not change.
func ValidatePasswordMin(
	ctx context.Context,
	password string,
	minRunes int,
	blocklist PasswordBlocklist,
	contextualTerms ...string,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if minRunes < MinPasswordRunesFloor {
		minRunes = MinPasswordRunesFloor
	}
	runes := utf8.RuneCountInString(password)
	if !utf8.ValidString(password) ||
		runes < minRunes ||
		runes > MaxPasswordRunes ||
		len(password) > MaxPasswordBytes {
		return ErrWeakPassword
	}
	if containsContextualTerm(password, contextualTerms) {
		return ErrWeakPassword
	}
	if blocklist == nil {
		return nil
	}
	blocked, err := blocklist.Blocked(ctx, password)
	if err != nil {
		return err
	}
	if blocked {
		return ErrWeakPassword
	}
	return nil
}
