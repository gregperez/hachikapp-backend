package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/access"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

// SharedService implements the vet and walker views of shared pets and the
// walker comments. Owners have no shared views; a pet without an active
// access of the caller, or any pet for a suspended vet, is domain.ErrNotFound.
type SharedService struct {
	access ports.AccessPort
	shared ports.SharedPort
	pets   ports.PetPort
	photos ports.PetPhotoPort
	users  ports.UserPort
	loc    *time.Location
	now    func() time.Time
}

var _ core.SharedUseCase = (*SharedService)(nil)

// NewSharedService builds the service. loc is the zone of the comment day;
// nil defaults to America/Santiago (UTC when unavailable), like reminders.
func NewSharedService(accessPort ports.AccessPort, shared ports.SharedPort, pets ports.PetPort, photos ports.PetPhotoPort, users ports.UserPort, loc *time.Location) *SharedService {
	if loc == nil {
		var err error
		if loc, err = time.LoadLocation("America/Santiago"); err != nil {
			loc = time.UTC
		}
	}
	return &SharedService{
		access: accessPort, shared: shared, pets: pets, photos: photos, users: users, loc: loc,
		now: func() time.Time { return time.Now().UTC() },
	}
}

// WithClock replaces the time source (tests).
func (s *SharedService) WithClock(now func() time.Time) *SharedService {
	s.now = now
	return s
}

func (s *SharedService) ListMine(ctx context.Context, userID string) ([]domain.SharedPetView, error) {
	kind, served, err := s.viewer(ctx, userID)
	if err != nil {
		return nil, err
	}
	views := make([]domain.SharedPetView, 0)
	if !served {
		return views, nil
	}
	pets, err := s.access.ListPatients(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list shared pets: %w", err)
	}
	for _, pet := range pets {
		views = append(views, domain.SharedPetView{Pet: pet, Kind: kind})
	}
	return views, nil
}

func (s *SharedService) GetPet(ctx context.Context, userID, petID string) (domain.SharedPetView, error) {
	kind, served, err := s.viewer(ctx, userID)
	if err != nil {
		return domain.SharedPetView{}, err
	}
	if !served || !isPetID(petID) {
		return domain.SharedPetView{}, domain.ErrNotFound
	}
	pet, err := s.shared.SharedPet(ctx, userID, petID, kind)
	if err != nil {
		return domain.SharedPetView{}, err
	}
	return domain.SharedPetView{Pet: pet, Kind: kind}, nil
}

func (s *SharedService) GetPhoto(ctx context.Context, userID, petID string) (domain.PetPhoto, error) {
	view, err := s.GetPet(ctx, userID, petID)
	if err != nil {
		return domain.PetPhoto{}, err
	}
	if !view.Pet.HasPhoto || !access.Fields(view.Kind).Photo {
		return domain.PetPhoto{}, domain.ErrNotFound
	}
	return s.photos.Get(ctx, view.Pet.ID)
}

func (s *SharedService) AddComment(ctx context.Context, walkerID, petID, body string) error {
	kind, served, err := s.viewer(ctx, walkerID)
	if err != nil {
		return err
	}
	if !served || !access.Can(kind, access.PostComment) || !isPetID(petID) {
		return domain.ErrNotFound
	}
	text, err := domain.NormalizeWalkerComment(body)
	if err != nil {
		return err
	}
	walker, err := s.users.FindById(ctx, walkerID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("get walker: %w", err)
	}
	now := s.now()
	id := walkerID
	comment := domain.WalkerComment{
		PetID: petID, WalkerID: &id, WalkerName: truncateRunes(strings.TrimSpace(walker.GetName()), domain.MaxWalkerNameLength),
		Body: text, CreatedAt: now,
	}
	notify := func(stored domain.WalkerComment, ownerID, petName string) *domain.NotificationDraft {
		return &domain.NotificationDraft{
			UserID: ownerID, PetID: stored.PetID, Kind: domain.NotificationWalkerComment,
			Payload: domain.NotificationPayload{PetName: petName, WalkerName: stored.WalkerName, Comment: stored.Body},
		}
	}
	_, err = s.shared.AddWalkerComment(ctx, comment, s.dayStart(now), domain.MaxWalkerCommentsPerDay, notify)
	return err
}

func (s *SharedService) ListComments(ctx context.Context, ownerID, petID string) ([]domain.WalkerComment, error) {
	if strings.TrimSpace(ownerID) == "" {
		return nil, domain.ErrForbidden
	}
	if !isPetID(petID) {
		return nil, domain.ErrNotFound
	}
	if _, err := s.pets.GetForOwner(ctx, ownerID, petID); err != nil {
		return nil, err
	}
	comments, err := s.shared.ListWalkerComments(ctx, petID, s.now().Add(-domain.WalkerCommentWindow), domain.MaxWalkerCommentsListed)
	if err != nil {
		return nil, fmt.Errorf("list walker comments: %w", err)
	}
	return comments, nil
}

// viewer returns the caller's account type when it has shared views. Owners
// (and unknown types) get domain.ErrNotFound. served is false for a vet whose
// verification was withdrawn: none of its accesses has effect (spec 12.5).
func (s *SharedService) viewer(ctx context.Context, userID string) (kind domain.AccountType, served bool, err error) {
	profile, served, err := sharedViewer(ctx, s.access, userID)
	if err != nil {
		return "", false, err
	}
	return profile.AccountType, served, nil
}

// sharedViewer is the one check of who may use the shared views, used by the
// shared and vaccine services: the caller's profile for vets and walkers,
// domain.ErrNotFound for owners and unknown types. served is false for a vet
// that is not verified.
func sharedViewer(ctx context.Context, accessPort ports.AccessPort, userID string) (profile domain.Profile, served bool, err error) {
	if strings.TrimSpace(userID) == "" {
		return domain.Profile{}, false, domain.ErrForbidden
	}
	profile, err = accessPort.GetProfile(ctx, userID)
	if err != nil {
		return domain.Profile{}, false, fmt.Errorf("get viewer profile: %w", err)
	}
	switch profile.AccountType {
	case domain.AccountVet:
		return profile, profile.IsVerifiedVet(), nil
	case domain.AccountWalker:
		return profile, true, nil
	}
	return domain.Profile{}, false, domain.ErrNotFound
}

// dayStart is the start of now's calendar day in the service's zone.
func (s *SharedService) dayStart(now time.Time) time.Time {
	y, m, d := now.In(s.loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, s.loc).UTC()
}

func truncateRunes(value string, limit int) string {
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	return string([]rune(value)[:limit])
}
