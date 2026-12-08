package core

import (
	"context"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

// SharedUseCase serves pets to the vets and walkers their owners shared them
// with, and the walkers' comments. Owners have no shared views, a vet whose
// verification was withdrawn sees nothing, and a pet without an active access
// of the caller behaves as domain.ErrNotFound.
type SharedUseCase interface {
	// ListMine returns a vet's patients or a walker's walks. A suspended vet
	// gets an empty list.
	ListMine(ctx context.Context, userID string) ([]domain.SharedPetView, error)
	// GetPet returns one pet the caller has an active access to.
	GetPet(ctx context.Context, userID, petID string) (domain.SharedPetView, error)
	// GetPhoto returns the photo of a pet the caller has an active access to.
	GetPhoto(ctx context.Context, userID, petID string) (domain.PetPhoto, error)
	// AddComment stores a walker's comment on a pet and gives its owner a bell
	// notice. The body is trimmed and holds 1 to 500 characters; at most 20
	// comments per pet per day (domain.ErrCommentLimit).
	AddComment(ctx context.Context, walkerID, petID, body string) error
	// ListComments returns the walker comments of the owner's pet from the
	// last 30 days, newest first, at most 50.
	ListComments(ctx context.Context, ownerID, petID string) ([]domain.WalkerComment, error)
}
