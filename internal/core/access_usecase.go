package core

import (
	"context"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

// AccessUseCase manages who may see a pet besides its owner: vet requests,
// walker invitations and the owner's review of both.
type AccessUseCase interface {
	// RequestByTag asks the owner of the pet behind a tag code for access.
	RequestByTag(ctx context.Context, vetID, tagCode string) error
	// RequestByChip asks every owner of a pet with that chip number for access.
	// The answer never depends on the matches; cooled-down pets are skipped.
	RequestByChip(ctx context.Context, vetID, chip string) error
	// InviteWalker gives a walker access to one of the owner's pets, inviting
	// the email when it has no account yet.
	InviteWalker(ctx context.Context, ownerID, petID, email string) error
	// ListForPet returns the pending and active accesses of the owner's pet.
	ListForPet(ctx context.Context, ownerID, petID string) ([]domain.AccessEntry, error)
	// Decide approves or rejects a pending vet request on one of the owner's
	// pets. Approving a suspended vet's request fails with domain.ErrVetSuspended.
	Decide(ctx context.Context, ownerID, accessID string, approve bool) error
	// Revoke ends an active access on one of the owner's pets, at once.
	Revoke(ctx context.Context, ownerID, accessID string) error
}
