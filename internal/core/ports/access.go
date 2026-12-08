package ports

import (
	"context"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

// AccessPort persists account profiles and the per-pet access of vets and
// walkers. A pet or access that does not exist, or that is not under the given
// owner, behaves as domain.ErrNotFound.
type AccessPort interface {
	// GetProfile returns the owner profile when the user has no profile row.
	GetProfile(ctx context.Context, userID string) (domain.Profile, error)
	UpsertProfile(ctx context.Context, p domain.Profile) (domain.Profile, error)

	// CreateRequest opens a pending vet request for the pet. When the vet
	// already has a pending or active access, that access is returned instead
	// (no duplicate). The cooldown after a rejection is the caller's job
	// (see LastRejection). domain.ErrNotFound when the pet does not exist.
	CreateRequest(ctx context.Context, petID, vetID string, now time.Time) (domain.PetAccess, error)
	// FindPetsByChip returns every pet, of any owner, whose chip equals chip.
	// chip must already be normalized (digits only, as pets store it).
	FindPetsByChip(ctx context.Context, chip string) ([]domain.Pet, error)
	// Grant gives kind access to userID on the pet, active at once (owner
	// invitation). An already open access of the same kind becomes active, not
	// duplicated; an open access of another kind is returned unchanged.
	Grant(ctx context.Context, petID, userID string, kind domain.AccountType, now time.Time) (domain.PetAccess, error)
	// Decide approves or rejects a pending access of a pet owned by ownerID.
	// Approving the request of a vet that is not verified returns
	// domain.ErrVetSuspended and changes nothing; rejecting it is allowed.
	Decide(ctx context.Context, ownerID, accessID string, approve bool, now time.Time) (domain.PetAccess, error)
	// Revoke ends an active access of a pet owned by ownerID.
	Revoke(ctx context.Context, ownerID, accessID string, now time.Time) (domain.PetAccess, error)
	// ListForPet returns the pending and active accesses of a pet owned by ownerID.
	ListForPet(ctx context.Context, ownerID, petID string) ([]domain.PetAccess, error)
	// ActiveFor returns the active access of userID on the pet for kind, or
	// domain.ErrNotFound. Pending, rejected and revoked rows never match.
	ActiveFor(ctx context.Context, userID, petID string, kind domain.AccountType) (domain.PetAccess, error)
	// ListPatients returns the pets userID has an active access to, by name.
	ListPatients(ctx context.Context, userID string) ([]domain.Pet, error)
	// LastRejection returns when the vet's latest request for the pet was rejected.
	LastRejection(ctx context.Context, vetID, petID string) (time.Time, bool, error)
}

// WalkerInviter makes sure a walker account exists for an email that has no
// account yet, and sends it the invitation to set its password.
type WalkerInviter interface {
	// EnsureWalker returns the walker account id for email, creating it (and
	// sending the invitation, which names ownerName and petName) when created
	// is true. It returns domain.ErrEmailOtherAccountType when the email
	// already belongs to an account that is not a walker.
	EnsureWalker(ctx context.Context, email, ownerName, petName string) (userID string, created bool, err error)
}
