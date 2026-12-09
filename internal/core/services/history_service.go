package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/access"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

// HistoryService implements the medical history timeline for the owner and
// for vets with an active, verified access (capability access.ViewHistory).
// It completes what the store leaves to it: the status of each dose (it
// depends on today) and the viewer flags of consultations and doses.
type HistoryService struct {
	history ports.HistoryPort
	pets    ports.PetPort
	access  ports.AccessPort
	shared  ports.SharedPort
	loc     *time.Location
	now     func() time.Time
}

var _ core.HistoryUseCase = (*HistoryService)(nil)

// NewHistoryService builds the service. loc is the zone of "today" for dose
// statuses; nil defaults to America/Santiago (UTC when unavailable).
func NewHistoryService(history ports.HistoryPort, pets ports.PetPort, loc *time.Location) *HistoryService {
	return &HistoryService{history: history, pets: pets, loc: santiagoOr(loc), now: func() time.Time { return time.Now().UTC() }}
}

// WithVetAccess enables PageAsVet and the check of a signer's access for the
// owner's flags. Without it PageAsVet is domain.ErrNotFound and the owner
// sees every signed consultation as locked.
func (s *HistoryService) WithVetAccess(accessPort ports.AccessPort, shared ports.SharedPort) *HistoryService {
	s.access, s.shared = accessPort, shared
	return s
}

// WithClock replaces the time source (tests).
func (s *HistoryService) WithClock(now func() time.Time) *HistoryService {
	s.now = now
	return s
}

func (s *HistoryService) Page(ctx context.Context, ownerID, petID, cursor string, limit int) ([]domain.HistoryEntry, string, error) {
	if s.history == nil || s.pets == nil {
		return nil, "", errors.New("history stores are required")
	}
	if strings.TrimSpace(ownerID) == "" {
		return nil, "", domain.ErrForbidden
	}
	if !isPetID(petID) {
		return nil, "", domain.ErrNotFound
	}
	after, limit, err := pageParams(cursor, limit)
	if err != nil {
		return nil, "", err
	}
	if _, err := s.pets.GetForOwner(ctx, ownerID, petID); err != nil {
		return nil, "", err
	}
	entries, next, err := s.history.Page(ctx, ownerID, petID, after, limit)
	if err != nil {
		return nil, "", fmt.Errorf("history page: %w", err)
	}
	active := newSignerCheck(s.access, petID)
	for i := range entries {
		e := &entries[i]
		if e.Consultation != nil {
			view, err := ownerConsultationView(ctx, active, e.Consultation.Consultation)
			if err != nil {
				return nil, "", err
			}
			e.Consultation = &view
		}
		s.completeDose(e, "")
	}
	return entries, encodeNext(next), nil
}

func (s *HistoryService) PageAsVet(ctx context.Context, vetID, petID, cursor string, limit int) ([]domain.HistoryEntry, string, error) {
	if s.history == nil {
		return nil, "", domain.ErrNotFound
	}
	pet, _, err := sharedVetPatient(ctx, s.access, s.shared, vetID, petID, access.ViewHistory)
	if err != nil {
		return nil, "", err
	}
	after, limit, err := pageParams(cursor, limit)
	if err != nil {
		return nil, "", err
	}
	entries, next, err := s.history.Page(ctx, pet.OwnerID, petID, after, limit)
	if err != nil {
		return nil, "", fmt.Errorf("history page: %w", err)
	}
	for i := range entries {
		e := &entries[i]
		if e.Consultation != nil {
			view := vetConsultationView(e.Consultation.Consultation, vetID)
			e.Consultation = &view
		}
		s.completeDose(e, vetID)
	}
	return entries, encodeNext(next), nil
}

// completeDose computes the status of a dose that the store did not mark
// superseded, and marks the doses viewerID signed (none when empty).
func (s *HistoryService) completeDose(e *domain.HistoryEntry, viewerID string) {
	if e.Dose == nil {
		return
	}
	dose := *e.Dose
	if dose.Status == "" {
		dose.Status = domain.VaccineStatusOf(dose.Vaccine, true, domain.TodayIn(s.loc, s.now()))
	}
	dose.SignedByViewer = viewerID != "" && dose.RecordedBy == viewerID
	e.Dose = &dose
}

// pageParams decodes the cursor ("" for the first page) and checks the limit
// (0 for the default).
func pageParams(cursor string, limit int) (*domain.HistoryCursor, int, error) {
	if limit == 0 {
		limit = domain.DefaultHistoryPageLimit
	}
	if limit < 1 || limit > domain.MaxHistoryPageLimit {
		return nil, 0, &domain.PetValidationError{Issues: []domain.PetFieldIssue{{Field: "limit", Code: "range"}}}
	}
	if cursor == "" {
		return nil, limit, nil
	}
	after, err := domain.DecodeHistoryCursor(cursor)
	if err != nil {
		return nil, 0, err
	}
	return &after, limit, nil
}

func encodeNext(next *domain.HistoryCursor) string {
	if next == nil {
		return ""
	}
	return domain.EncodeHistoryCursor(*next)
}
