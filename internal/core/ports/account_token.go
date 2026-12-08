package ports

import (
	"context"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

// AccountState is what public signup and password recovery need to know
// about the account of an email. The zero value means no account.
type AccountState struct {
	UserID string
	Exists bool
	Active bool
	// PendingEmail marks a self-registered account whose email is not
	// verified yet.
	PendingEmail bool
	Type         domain.AccountType
}

// AccountTokenPort persists self-registered accounts and their single-use
// email verification and password reset tokens. Only token hashes are stored.
type AccountTokenPort interface {
	// CreateSelfRegistered creates, in one transaction, an inactive user with
	// passwordHash, its profile (accountType, professional data, signup state
	// pending_email, never verified as a vet) and a verify_email token with
	// tokenHash that expires at expiresAt. It returns the new user id, or
	// domain.ErrConflict when the email (compared case-insensitively) already
	// has an account.
	CreateSelfRegistered(ctx context.Context, name, email, passwordHash string, accountType domain.AccountType,
		professionalName, clinic, tokenHash string, expiresAt time.Time) (string, error)
	// IssueToken revokes the open tokens of userID for purpose and stores a
	// new one with tokenHash. domain.ErrNotFound when the user does not exist.
	IssueToken(ctx context.Context, userID string, purpose domain.AccountTokenPurpose, tokenHash string, expiresAt, now time.Time) error
	// Consume marks the token with tokenHash used, atomically, and returns it.
	// It returns domain.ErrAccountTokenInvalid when the token is unknown,
	// used, revoked, expired at now or issued for another purpose.
	Consume(ctx context.Context, purpose domain.AccountTokenPurpose, tokenHash string, now time.Time) (domain.AccountToken, error)
	// ActivateVerified activates userID and marks its email verified at now,
	// only when its signup state is pending_email. It reports false, changing
	// nothing, for any other account (an administrator-deactivated one stays
	// deactivated).
	ActivateVerified(ctx context.Context, userID string, now time.Time) (bool, error)
	// SetPassword stores passwordHash for userID; domain.ErrNotFound when the
	// user does not exist.
	SetPassword(ctx context.Context, userID, passwordHash string) error
	// StateOf returns the state of the account of email (compared
	// case-insensitively); the zero AccountState when there is none.
	StateOf(ctx context.Context, email string) (AccountState, error)
}
