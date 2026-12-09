package ports

import (
	"context"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

// InvitationPort persists walker accounts created by invitation and their
// single-use invitation tokens. Only token hashes are stored.
type InvitationPort interface {
	// CreateWalker creates, in one transaction, an inactive user that cannot
	// log in (no usable password), its walker profile and an invitation with
	// tokenHash that expires at expiresAt. It returns the new user id, or
	// domain.ErrConflict when the email already has an account.
	CreateWalker(ctx context.Context, name, email, tokenHash string, expiresAt time.Time) (string, error)
	// RenewPending replaces the open invitations of a walker that never
	// accepted one (inactive, no usable password, no revoked invitation):
	// they are invalidated and one with tokenHash is stored. It reports false,
	// changing nothing, for an active account, a self-registered account
	// still pending its email verification, or one never invited. An
	// inactive account that is not such a pending one (deactivated by an
	// administrator) returns domain.ErrInvitedAccountDisabled.
	RenewPending(ctx context.Context, userID, tokenHash string, expiresAt, now time.Time) (bool, error)
	// FindValid returns the invitation with tokenHash when it is unused and
	// not expired at now, else domain.ErrInvitationInvalid.
	FindValid(ctx context.Context, tokenHash string, now time.Time) (domain.Invitation, error)
	// Accept, in one transaction, marks the invitation used, sets the
	// account's password hash and activates it. It returns
	// domain.ErrInvitationInvalid when the invitation is unknown, expired,
	// used or revoked, or the account is no longer a pending invited one, so
	// a token works once and never overwrites a real password.
	Accept(ctx context.Context, tokenHash, passwordHash string, now time.Time) (string, error)
	InvitationRevoker
}

// InvitationRevoker revokes the unaccepted invitations of an account, for
// good: they can no longer be accepted nor renewed.
type InvitationRevoker interface {
	RevokeOpen(ctx context.Context, userID string, now time.Time) error
}

// PendingInvitationRenewer sends a fresh invitation to a walker account that
// has not accepted its invitation yet.
type PendingInvitationRenewer interface {
	// RenewPendingInvitation issues a new link (old ones stop working) and
	// emails it when the walker has a pending invitation; it reports whether
	// it did.
	RenewPendingInvitation(ctx context.Context, userID, email, ownerName, petName string) (bool, error)
}
