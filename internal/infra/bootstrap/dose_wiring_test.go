package bootstrap

import (
	"context"
	"testing"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

const (
	wiringVetID = "11111111-0000-4000-8000-000000000001"
	wiringPetID = "22222222-0000-4000-8000-000000000002"
)

// recordingDoses records the dose kind each List call asks for.
type recordingDoses struct {
	ports.VaccinePort
	kinds []domain.DoseKind
}

func (r *recordingDoses) List(_ context.Context, _, _ string, kind domain.DoseKind) ([]domain.Vaccine, error) {
	r.kinds = append(r.kinds, kind)
	return nil, nil
}

// verifiedVet answers every profile as a verified vet.
type verifiedVet struct{ ports.AccessPort }

func (verifiedVet) GetProfile(_ context.Context, userID string) (domain.Profile, error) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return domain.Profile{UserID: userID, AccountType: domain.AccountVet, VerifiedAt: &at}, nil
}

// sharedWithVet shares wiringPetID with wiringVetID.
type sharedWithVet struct{ ports.SharedPort }

func (sharedWithVet) SharedPet(_ context.Context, userID, petID string, _ domain.AccountType) (domain.Pet, error) {
	if userID != wiringVetID || petID != wiringPetID {
		return domain.Pet{}, domain.ErrNotFound
	}
	return domain.Pet{ID: petID, OwnerID: "owner", PetDetails: domain.PetDetails{Name: "Luna"}}, nil
}

// The deworming service is a copy of the vaccine one, so it must be taken
// after the vet access is set: a vet with an active access lists the
// patient's dewormings, and each service asks the store for its own kind.
func TestDoseUseCases_DewormingVetCallsReachTheStore(t *testing.T) {
	store := &recordingDoses{}
	vaccines, dewormings := newDoseUseCases(store, nil, verifiedVet{}, sharedWithVet{}, time.UTC)
	if _, err := dewormings.ListAsVet(context.Background(), wiringVetID, wiringPetID); err != nil {
		t.Fatalf("deworming ListAsVet: %v", err)
	}
	if _, err := vaccines.ListAsVet(context.Background(), wiringVetID, wiringPetID); err != nil {
		t.Fatalf("vaccine ListAsVet: %v", err)
	}
	if len(store.kinds) != 2 || store.kinds[0] != domain.DoseDeworming || store.kinds[1].OrDefault() != domain.DoseVaccine {
		t.Fatalf("kinds=%v", store.kinds)
	}
}
