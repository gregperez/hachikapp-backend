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
	// verified yet: signup state pending_email and not active. An account an
	// administrator activated by hand is not pending.
	PendingEmail bool
	Type         domain.AccountType
}

// SignupReplacement is a new signup for an email whose account is still
// pending its email verification: it takes the place of the earlier one.
type SignupReplacement struct {
	UserID, Name, PasswordHash string
	AccountType                domain.AccountType
	ProfessionalName, Clinic   string
	// TokenHash is a new verify_email token stored when IssueToken is true
	// (the open one is revoked) or the account is recreated; otherwise the
	// open link keeps working, now for the new data.
	TokenHash  string
	IssueToken bool
	ExpiresAt  time.Time
	Now        time.Time
	// StaleBefore: a pending account created before it is deleted and
	// created again (new id, new link), as if the email were free.
	StaleBefore time.Time
}

// ReplacedSignup reports what ReplacePendingSignup did.
type ReplacedSignup struct {
	// UserID is the account's id (a new one when Recreated).
	UserID string
	// Replaced is false, and nothing changed, when the account was no longer
	// pending its email verification.
	Replaced  bool
	Recreated bool
	// TokenIssued tells whether TokenHash was stored (the caller sends it).
	TokenIssued bool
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
	// ReplacePendingSignup, in one transaction, gives the account r.UserID
	// the name, password hash, account type and professional data of r
	// (vet verification cleared) while it is still pending its email
	// verification, and issues r.TokenHash as its verify_email link when
	// r.IssueToken. A pending account created before r.StaleBefore is
	// deleted and created again instead. An account no longer pending is
	// never touched (Replaced false).
	ReplacePendingSignup(ctx context.Context, r SignupReplacement) (ReplacedSignup, error)
	// IssueToken revokes the open tokens of userID for purpose and stores a
	// new one with tokenHash. domain.ErrNotFound when the user does not exist.
	IssueToken(ctx context.Context, userID string, purpose domain.AccountTokenPurpose, tokenHash string, expiresAt, now time.Time) error
	// Consume marks the token with tokenHash used, atomically, and returns it.
	// It returns domain.ErrAccountTokenInvalid when the token is unknown,
	// used, revoked, expired at now or issued for another purpose.
	Consume(ctx context.Context, purpose domain.AccountTokenPurpose, tokenHash string, now time.Time) (domain.AccountToken, error)
	// FindValid returns the token with tokenHash, without using it, when
	// Consume would accept it; domain.ErrAccountTokenInvalid otherwise.
	FindValid(ctx context.Context, purpose domain.AccountTokenPurpose, tokenHash string, now time.Time) (domain.AccountToken, error)
	// ActivateVerified activates userID and marks its email verified at now,
	// only when its signup state is pending_email. It reports false, changing
	// nothing, for any other account (an administrator-deactivated one stays
	// deactivated).
	ActivateVerified(ctx context.Context, userID string, now time.Time) (bool, error)
	// VerifyEmail, in one transaction, consumes the verify_email token with
	// tokenHash and activates its account (signup state verified, email
	// verified at now), revoking the account's other verify links. It
	// returns domain.ErrAccountTokenInvalid, changing nothing, when the token
	// is unknown, used, revoked, expired at now or of another purpose, or
	// the account is not pending its email verification (an administrator
	// deactivated it, see ClearPendingSignup).
	VerifyEmail(ctx context.Context, tokenHash string, now time.Time) (userID string, activated bool, err error)
	// ClearPendingSignup is called when an administrator deactivates an
	// account. In one transaction it drops a pending_email signup state (the
	// account becomes an ordinary inactive one that no verify link
	// activates) and revokes every open token of the account, of both
	// purposes. It is idempotent and returns nil for a user without profile
	// or a missing user.
	ClearPendingSignup(ctx context.Context, userID string) error
	// ResetPassword, in one transaction, uses the reset_password token with
	// tokenHash, stores passwordHash on its account and revokes every refresh
	// session of the account; it returns the account's user id. It returns
	// domain.ErrAccountTokenInvalid, changing nothing (the token stays
	// usable when it was), when the token is unknown, used, revoked, expired
	// at now or of another purpose, or the account is not active.
	ResetPassword(ctx context.Context, tokenHash, passwordHash string, now time.Time) (string, error)
	// PendingPasswordHash looks up the account of email (case-insensitively,
	// the account StateOf picks) and returns its password hash only when the
	// account is pending its email verification (see AccountState); "" and
	// false for any other account or none. One query whatever the state.
	PendingPasswordHash(ctx context.Context, email string) (passwordHash string, pending bool, err error)
	// SetPassword stores passwordHash for userID; domain.ErrNotFound when the
	// user does not exist.
	SetPassword(ctx context.Context, userID, passwordHash string) error
	// StateOf returns the state of the account of email (compared
	// case-insensitively); the zero AccountState when there is none.
	StateOf(ctx context.Context, email string) (AccountState, error)
}

// PendingSignupClearer drops the pending self-registration of an account an
// administrator deactivates (see AccountTokenPort.ClearPendingSignup).
type PendingSignupClearer interface {
	ClearPendingSignup(ctx context.Context, userID string) error
}
