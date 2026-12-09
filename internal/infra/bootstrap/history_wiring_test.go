package bootstrap

import (
	"context"
	"testing"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

// recordingConsultations counts the reads that reach the stores.
type recordingConsultations struct {
	ports.ConsultationPort
	lists, pages int
	owner        string
}

func (r *recordingConsultations) List(_ context.Context, ownerID, _ string) ([]domain.Consultation, error) {
	r.lists++
	r.owner = ownerID
	return nil, nil
}

func (r *recordingConsultations) Page(_ context.Context, ownerID, _ string, _ *domain.HistoryCursor, _ int) ([]domain.HistoryEntry, *domain.HistoryCursor, error) {
	r.pages++
	r.owner = ownerID
	return nil, nil, nil
}

// Both use cases must get the vet access before they are handed out: a vet
// with an active access lists the patient's consultations and reads its
// history from the owner's records.
func TestHistoryUseCases_VetCallsReachTheStores(t *testing.T) {
	store := &recordingConsultations{}
	consultations, history := newHistoryUseCases(store, store, nil, verifiedVet{}, sharedWithVet{}, time.UTC)
	if _, err := consultations.ListAsVet(context.Background(), wiringVetID, wiringPetID); err != nil {
		t.Fatalf("ListAsVet: %v", err)
	}
	if _, _, err := history.PageAsVet(context.Background(), wiringVetID, wiringPetID, "", 0); err != nil {
		t.Fatalf("PageAsVet: %v", err)
	}
	if store.lists != 1 || store.pages != 1 || store.owner != "owner" {
		t.Fatalf("store=%+v", store)
	}
}
