package core

import "context"

// InvitationUseCase lets an invited walker set a password and so activate the
// account created by the owner's invitation.
type InvitationUseCase interface {
	// Accept sets password on the account of the invitation token and
	// activates it; the token cannot be used again. An unknown, expired or
	// used token returns domain.ErrInvitationInvalid; a password outside the
	// policy returns domain.ErrWeakPassword and leaves the token usable.
	Accept(ctx context.Context, token, password string) error
}
