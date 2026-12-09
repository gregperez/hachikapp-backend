package core

import "context"

// PasswordRecoveryUseCase is "forgot my password": a single-use link by
// email, then a new password. Forgot answers the same way whatever the state
// of the email's account.
type PasswordRecoveryUseCase interface {
	// Forgot emails a password reset link when email belongs to an active
	// account; any other email gets nothing. It reports only a missing ip
	// and ErrTooManyRequests (per ip); every email answers nil, including
	// one over its own quota.
	Forgot(ctx context.Context, email, ip string) error
	// Reset sets newPassword on the active account of a reset token and
	// closes all its sessions. A password outside the policy
	// (domain.ErrWeakPassword) leaves the token usable; any unusable token,
	// or an account no longer active, answers domain.ErrAccountTokenInvalid.
	Reset(ctx context.Context, token, newPassword string) error
}

// UnverifiedLoginChecker explains a failed login: it reports whether email
// (compared case-insensitively) belongs to a self-registered account still
// pending its email verification and password is that account's password.
// Every call costs the same lookups and one password check, whatever the
// account's state.
type UnverifiedLoginChecker interface {
	EmailNotVerified(ctx context.Context, email, password string) (bool, error)
}
