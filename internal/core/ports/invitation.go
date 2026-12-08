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
	// accepted one: they are invalidated and one with tokenHash is stored. It
	// reports false, changing nothing, when the walker already accepted an
	// invitation or was never invited.
	RenewPending(ctx context.Context, userID, tokenHash string, expiresAt, now time.Time) (bool, error)
	// FindValid returns the invitation with tokenHash when it is unused and
	// not expired at now, else domain.ErrInvitationInvalid.
	FindValid(ctx context.Context, tokenHash string, now time.Time) (domain.Invitation, error)
	// Accept, in one transaction, marks the invitation used, sets the
	// account's password hash and activates it. It returns
	// domain.ErrInvitationInvalid when the invitation is unknown, expired or
	// already used, so a token works once.
	Accept(ctx context.Context, tokenHash, passwordHash string, now time.Time) (string, error)
}

// PendingInvitationRenewer sends a fresh invitation to a walker account that
// has not accepted its invitation yet.
type PendingInvitationRenewer interface {
	// RenewPendingInvitation issues a new link (old ones stop working) and
	// emails it when the walker has a pending invitation; it reports whether
	// it did.
	RenewPendingInvitation(ctx context.Context, userID, email, ownerName, petName string) (bool, error)
}
