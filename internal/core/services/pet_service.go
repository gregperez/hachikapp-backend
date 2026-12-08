package services

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/access"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

// PetService implements the owner-scoped pet record use cases.
type PetService struct {
	pets     ports.PetPort
	photos   ports.PetPhotoPort
	profiles petProfileReader
	now      func() time.Time
}

// petProfileReader tells the account type of a user (ports.AccessPort).
type petProfileReader interface {
	GetProfile(ctx context.Context, userID string) (domain.Profile, error)
}

func NewPetService(pets ports.PetPort, photos ports.PetPhotoPort) *PetService {
	return &PetService{pets: pets, photos: photos, now: time.Now}
}

// WithProfiles enables the account type check: only owner accounts may
// create pets. Without it every account is treated as an owner.
func (s *PetService) WithProfiles(profiles petProfileReader) *PetService {
	s.profiles = profiles
	return s
}

var _ core.PetUseCase = (*PetService)(nil)

func (s *PetService) List(ctx context.Context, ownerID string) ([]domain.Pet, error) {
	if err := s.ready(ownerID); err != nil {
		return nil, err
	}
	pets, err := s.pets.ListByOwner(ctx, ownerID, domain.MaxPetsPerOwner)
	if err != nil {
		return nil, fmt.Errorf("list pets: %w", err)
	}
	return pets, nil
}

func (s *PetService) Get(ctx context.Context, ownerID, petID string) (domain.Pet, error) {
	if err := s.ready(ownerID); err != nil {
		return domain.Pet{}, err
	}
	if !isPetID(petID) {
		return domain.Pet{}, domain.ErrNotFound
	}
	return s.pets.GetForOwner(ctx, ownerID, petID)
}

func (s *PetService) Create(ctx context.Context, ownerID string, details domain.PetDetails) (domain.Pet, error) {
	if err := s.ready(ownerID); err != nil {
		return domain.Pet{}, err
	}
	if err := s.requireOwnerAccount(ctx, ownerID); err != nil {
		return domain.Pet{}, err
	}
	normalized, err := s.validate(details)
	if err != nil {
		return domain.Pet{}, err
	}
	count, err := s.pets.CountByOwner(ctx, ownerID)
	if err != nil {
		return domain.Pet{}, fmt.Errorf("count pets: %w", err)
	}
	if count >= domain.MaxPetsPerOwner {
		return domain.Pet{}, domain.ErrPetLimitReached
	}
	return s.pets.Create(ctx, ownerID, normalized)
}

func (s *PetService) Update(ctx context.Context, ownerID, petID string, version int64, details domain.PetDetails) (domain.Pet, error) {
	if err := s.ready(ownerID); err != nil {
		return domain.Pet{}, err
	}
	if !isPetID(petID) {
		return domain.Pet{}, domain.ErrNotFound
	}
	if version <= 0 {
		return domain.Pet{}, &domain.PetValidationError{Issues: []domain.PetFieldIssue{{Field: "version", Code: "required"}}}
	}
	stored, err := s.pets.GetForOwner(ctx, ownerID, petID)
	if err != nil {
		return domain.Pet{}, err
	}
	// Visibility keys left out of the request keep their stored value, never
	// the defaults: a partial edit must not make hidden data public again.
	details.PublicVisibility = mergeVisibility(stored.PublicVisibility, details.PublicVisibility)
	normalized, err := s.validate(details)
	if err != nil {
		return domain.Pet{}, err
	}
	return s.pets.Update(ctx, ownerID, petID, version, normalized)
}

func (s *PetService) Delete(ctx context.Context, ownerID, petID string) error {
	if err := s.ready(ownerID); err != nil {
		return err
	}
	if !isPetID(petID) {
		return domain.ErrNotFound
	}
	pet, err := s.pets.GetForOwner(ctx, ownerID, petID)
	if err != nil {
		return err
	}
	if pet.HasPhoto {
		if err := s.photos.Delete(ctx, pet.ID); err != nil {
			return fmt.Errorf("delete pet photo: %w", err)
		}
	}
	return s.pets.Delete(ctx, ownerID, petID)
}

func (s *PetService) GetPhoto(ctx context.Context, ownerID, petID string) (domain.PetPhoto, error) {
	pet, err := s.Get(ctx, ownerID, petID)
	if err != nil {
		return domain.PetPhoto{}, err
	}
	if !pet.HasPhoto {
		return domain.PetPhoto{}, domain.ErrNotFound
	}
	return s.photos.Get(ctx, pet.ID)
}

func (s *PetService) PutPhoto(ctx context.Context, ownerID, petID string, data []byte) (domain.Pet, error) {
	pet, err := s.Get(ctx, ownerID, petID)
	if err != nil {
		return domain.Pet{}, err
	}
	photo, err := domain.SanitizePetPhoto(data)
	if err != nil {
		return domain.Pet{}, err
	}
	at := s.now().UTC().Truncate(time.Microsecond)
	photo.UpdatedAt = at
	if err := s.photos.Put(ctx, pet.ID, photo); err != nil {
		return domain.Pet{}, fmt.Errorf("store pet photo: %w", err)
	}
	return s.pets.SetPhotoUpdatedAt(ctx, ownerID, pet.ID, &at)
}

func (s *PetService) DeletePhoto(ctx context.Context, ownerID, petID string) (domain.Pet, error) {
	pet, err := s.Get(ctx, ownerID, petID)
	if err != nil {
		return domain.Pet{}, err
	}
	if !pet.HasPhoto {
		return pet, nil
	}
	if err := s.photos.Delete(ctx, pet.ID); err != nil {
		return domain.Pet{}, fmt.Errorf("delete pet photo: %w", err)
	}
	return s.pets.SetPhotoUpdatedAt(ctx, ownerID, pet.ID, nil)
}

func (s *PetService) validate(details domain.PetDetails) (domain.PetDetails, error) {
	normalized := domain.NormalizePetDetails(details)
	if err := domain.ValidatePetDetails(normalized, s.now().UTC()); err != nil {
		return domain.PetDetails{}, err
	}
	return normalized, nil
}

func (s *PetService) ready(ownerID string) error {
	if s.pets == nil || s.photos == nil {
		return errors.New("pet stores are required")
	}
	if strings.TrimSpace(ownerID) == "" {
		return domain.ErrForbidden
	}
	return nil
}

// requireOwnerAccount answers domain.ErrForbidden for vet and walker
// accounts: they never own pets (spec 10.2, 12.4). Every other owner route
// (tags, invitations, vaccines) needs a pet the account owns, so blocking
// creation keeps them all owner-only.
func (s *PetService) requireOwnerAccount(ctx context.Context, userID string) error {
	if s.profiles == nil {
		return nil
	}
	profile, err := s.profiles.GetProfile(ctx, userID)
	if err != nil {
		return fmt.Errorf("get account profile: %w", err)
	}
	if !access.ManagesOwnPets(profile.AccountType) {
		return domain.ErrForbidden
	}
	return nil
}

func mergeVisibility(stored, sent map[domain.PetPublicField]domain.PetVisibility) map[domain.PetPublicField]domain.PetVisibility {
	merged := make(map[domain.PetPublicField]domain.PetVisibility, len(stored)+len(sent))
	for field, value := range stored {
		merged[field] = value
	}
	for field, value := range sent {
		merged[field] = value
	}
	return merged
}

// isPetID accepts canonical UUIDs so malformed ids never reach SQL casts.
func isPetID(value string) bool {
	if len(value) != 36 || value[8] != '-' || value[13] != '-' || value[18] != '-' || value[23] != '-' {
		return false
	}
	_, err := hex.DecodeString(strings.ReplaceAll(value, "-", ""))
	return err == nil
}
