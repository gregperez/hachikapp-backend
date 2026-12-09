package services

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime"
	"strings"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/access"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

// earliestConsultationYear is the oldest year a consultation may carry, the
// same floor as a pet's birth date (and a guard for dates such as year 0 that
// the database cannot hold).
const earliestConsultationYear = 1980

// ConsultationService implements the owner-scoped consultation use cases and
// the consultations vets sign on the pets shared with them. A signed
// consultation is never edited by the owner; the owner may delete it once its
// signer lost the active, verified access to the pet (see signerActive).
type ConsultationService struct {
	store  ports.ConsultationPort
	pets   ports.PetPort
	access ports.AccessPort
	shared ports.SharedPort
	loc    *time.Location
	now    func() time.Time
}

var (
	_ core.ConsultationUseCase    = (*ConsultationService)(nil)
	_ core.VetConsultationUseCase = (*ConsultationService)(nil)
)

// NewConsultationService builds the service. loc is the zone of "today" and
// of the current time; nil defaults to America/Santiago (UTC when unavailable).
func NewConsultationService(store ports.ConsultationPort, pets ports.PetPort, loc *time.Location) *ConsultationService {
	return &ConsultationService{store: store, pets: pets, loc: santiagoOr(loc), now: func() time.Time { return time.Now().UTC() }}
}

// WithVetAccess enables the vet use cases and the check of a signer's access.
// Without it every vet call is domain.ErrNotFound and the owner sees every
// signed consultation as locked.
func (s *ConsultationService) WithVetAccess(accessPort ports.AccessPort, shared ports.SharedPort) *ConsultationService {
	s.access, s.shared = accessPort, shared
	return s
}

// WithClock replaces the time source (tests).
func (s *ConsultationService) WithClock(now func() time.Time) *ConsultationService {
	s.now = now
	return s
}

func (s *ConsultationService) List(ctx context.Context, ownerID, petID string) ([]domain.ConsultationView, error) {
	if err := s.pet(ctx, ownerID, petID); err != nil {
		return nil, err
	}
	consultations, err := s.store.List(ctx, ownerID, petID)
	if err != nil {
		return nil, fmt.Errorf("list consultations: %w", err)
	}
	active := newSignerCheck(s.access, petID)
	views := make([]domain.ConsultationView, 0, len(consultations))
	for _, c := range consultations {
		view, err := ownerConsultationView(ctx, active, c)
		if err != nil {
			return nil, err
		}
		views = append(views, view)
	}
	return views, nil
}

func (s *ConsultationService) Get(ctx context.Context, ownerID, petID, id string) (domain.ConsultationView, error) {
	c, err := s.consultation(ctx, ownerID, petID, id)
	if err != nil {
		return domain.ConsultationView{}, err
	}
	return ownerConsultationView(ctx, newSignerCheck(s.access, petID), c)
}

func (s *ConsultationService) Create(ctx context.Context, ownerID, petID string, in domain.ConsultationInput) (domain.ConsultationView, error) {
	if err := s.pet(ctx, ownerID, petID); err != nil {
		return domain.ConsultationView{}, err
	}
	c, err := s.build(ownerID, petID, in)
	if err != nil {
		return domain.ConsultationView{}, err
	}
	created, err := s.store.Create(ctx, c)
	if err != nil {
		return domain.ConsultationView{}, err
	}
	return domain.ConsultationView{Consultation: created, Deletable: true}, nil
}

func (s *ConsultationService) Update(ctx context.Context, ownerID, petID, id string, in domain.ConsultationInput) (domain.ConsultationView, error) {
	if err := s.pet(ctx, ownerID, petID); err != nil {
		return domain.ConsultationView{}, err
	}
	if !isPetID(id) {
		return domain.ConsultationView{}, domain.ErrNotFound
	}
	if in.Version <= 0 {
		return domain.ConsultationView{}, versionRequired()
	}
	if _, err := s.unsigned(ctx, ownerID, petID, id); err != nil {
		return domain.ConsultationView{}, err
	}
	c, err := s.build(ownerID, petID, in)
	if err != nil {
		return domain.ConsultationView{}, err
	}
	c.ID = id
	updated, err := s.store.Update(ctx, c, in.Version)
	if err != nil {
		return domain.ConsultationView{}, err
	}
	return domain.ConsultationView{Consultation: updated, Deletable: true}, nil
}

// Delete removes an unsigned consultation, or a signed one whose signer no
// longer holds an active, verified access to the pet.
func (s *ConsultationService) Delete(ctx context.Context, ownerID, petID, id string) error {
	c, err := s.consultation(ctx, ownerID, petID, id)
	if err != nil {
		return err
	}
	view, err := ownerConsultationView(ctx, newSignerCheck(s.access, petID), c)
	if err != nil {
		return err
	}
	if !view.Deletable {
		return domain.ErrConsultationLocked
	}
	return s.store.Delete(ctx, ownerID, petID, id)
}

func (s *ConsultationService) PutAttachment(ctx context.Context, ownerID, petID, id string, data []byte, filename, contentType string) (domain.ConsultationAttachment, error) {
	if _, err := s.unsigned(ctx, ownerID, petID, id); err != nil {
		return domain.ConsultationAttachment{}, err
	}
	a, err := consultationAttachment(data, filename, contentType)
	if err != nil {
		return domain.ConsultationAttachment{}, err
	}
	return s.store.PutAttachment(ctx, ownerID, petID, id, a)
}

func (s *ConsultationService) GetAttachment(ctx context.Context, ownerID, petID, id, aid string) (domain.ConsultationAttachment, error) {
	if err := s.pet(ctx, ownerID, petID); err != nil {
		return domain.ConsultationAttachment{}, err
	}
	if !isPetID(id) || !isPetID(aid) {
		return domain.ConsultationAttachment{}, domain.ErrNotFound
	}
	return s.store.GetAttachment(ctx, ownerID, petID, id, aid)
}

func (s *ConsultationService) DeleteAttachment(ctx context.Context, ownerID, petID, id, aid string) error {
	if _, err := s.unsigned(ctx, ownerID, petID, id); err != nil {
		return err
	}
	if !isPetID(aid) {
		return domain.ErrNotFound
	}
	return s.store.DeleteAttachment(ctx, ownerID, petID, id, aid)
}

// build normalizes and validates in and maps it to a consultation of the
// owner's pet ready to persist.
func (s *ConsultationService) build(ownerID, petID string, in domain.ConsultationInput) (domain.Consultation, error) {
	in = domain.NormalizeConsultationInput(in)
	if err := domain.ValidateConsultationInput(in, s.now(), s.loc); err != nil {
		return domain.Consultation{}, err
	}
	on, err := time.Parse("2006-01-02", in.OccurredOn)
	if err != nil {
		return domain.Consultation{}, fmt.Errorf("parse consultation date: %w", err)
	}
	if on.Year() < earliestConsultationYear {
		return domain.Consultation{}, &domain.PetValidationError{Issues: []domain.PetFieldIssue{{Field: "occurredOn", Code: "too_old"}}}
	}
	c := domain.Consultation{
		OwnerID: ownerID, PetID: petID, Kind: in.Kind, OccurredOn: on,
		DoctorName: in.DoctorName, Place: in.Place, WeightKg: in.WeightKg, TemperatureC: in.TemperatureC,
		Observations: in.Observations, Diagnosis: in.Diagnosis, MedicalOrder: in.MedicalOrder,
	}
	if in.OccurredTime != "" {
		at := in.OccurredTime
		c.OccurredTime = &at
	}
	return c, nil
}

func (s *ConsultationService) pet(ctx context.Context, ownerID, petID string) error {
	if s.store == nil || s.pets == nil {
		return errors.New("consultation stores are required")
	}
	if strings.TrimSpace(ownerID) == "" {
		return domain.ErrForbidden
	}
	if !isPetID(petID) {
		return domain.ErrNotFound
	}
	_, err := s.pets.GetForOwner(ctx, ownerID, petID)
	return err
}

// consultation returns the owner's consultation id of the pet.
func (s *ConsultationService) consultation(ctx context.Context, ownerID, petID, id string) (domain.Consultation, error) {
	if err := s.pet(ctx, ownerID, petID); err != nil {
		return domain.Consultation{}, err
	}
	if !isPetID(id) {
		return domain.Consultation{}, domain.ErrNotFound
	}
	return s.store.Get(ctx, ownerID, petID, id)
}

// unsigned returns the owner's consultation, or domain.ErrConsultationLocked
// when a vet signed it. A signature never comes or goes after creation, so
// checking before the write is enough.
func (s *ConsultationService) unsigned(ctx context.Context, ownerID, petID, id string) (domain.Consultation, error) {
	c, err := s.consultation(ctx, ownerID, petID, id)
	if err != nil {
		return domain.Consultation{}, err
	}
	if c.Signed() {
		return domain.Consultation{}, domain.ErrConsultationLocked
	}
	return c, nil
}

// signerCheck reports whether a vet still holds an active vet access to the
// pet while verified, memoized per vet for one request.
type signerCheck func(ctx context.Context, vetID string) (bool, error)

// newSignerCheck builds the check for the pet. Without an access port every
// signer counts as active, so signed consultations stay locked.
func newSignerCheck(accessPort ports.AccessPort, petID string) signerCheck {
	memo := map[string]bool{}
	return func(ctx context.Context, vetID string) (bool, error) {
		if accessPort == nil {
			return true, nil
		}
		if vetID == "" {
			// The vet's account was deleted.
			return false, nil
		}
		if active, ok := memo[vetID]; ok {
			return active, nil
		}
		active, err := signerActive(ctx, accessPort, petID, vetID)
		if err != nil {
			return false, err
		}
		memo[vetID] = active
		return active, nil
	}
}

// signerActive is the vet side's own gate (sharedVetPatient) for editing
// signed consultations: a verified vet allowed to edit them, with an active
// vet access to the pet.
func signerActive(ctx context.Context, accessPort ports.AccessPort, petID, vetID string) (bool, error) {
	profile, err := accessPort.GetProfile(ctx, vetID)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("get signer profile: %w", err)
	}
	if !profile.IsVerifiedVet() || !access.Can(profile.AccountType, access.EditSignedConsultations) {
		return false, nil
	}
	_, err = accessPort.ActiveFor(ctx, vetID, petID, domain.AccountVet)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("check signer access: %w", err)
	}
	return true, nil
}

// ownerConsultationView sets the owner's flags on c: an unsigned
// consultation is deletable; a signed one is locked while its signer is
// active and deletable afterwards.
func ownerConsultationView(ctx context.Context, active signerCheck, c domain.Consultation) (domain.ConsultationView, error) {
	view := domain.ConsultationView{Consultation: c, Deletable: true}
	if !c.Signed() {
		return view, nil
	}
	locked, err := active(ctx, c.RecordedBy)
	if err != nil {
		return domain.ConsultationView{}, err
	}
	view.Locked, view.Deletable = locked, !locked
	return view, nil
}

// consultationAttachment detects the type of an uploaded attachment from its
// bytes and prepares it for storage: PDFs are kept as they are, JPEG/PNG
// images are re-encoded without metadata. A declared type other than empty or
// application/octet-stream must match the detected one.
func consultationAttachment(data []byte, filename, declared string) (domain.ConsultationAttachment, error) {
	detected := sniffAttachment(data)
	if detected == "" {
		return domain.ConsultationAttachment{}, domain.ErrInvalidConsultationAttachment
	}
	if mediaType, _, err := mime.ParseMediaType(declared); declared != "" &&
		(err != nil || (mediaType != "application/octet-stream" && mediaType != detected)) {
		return domain.ConsultationAttachment{}, domain.ErrInvalidConsultationAttachment
	}
	a := domain.ConsultationAttachment{ContentType: detected, Data: data}
	if detected == "application/pdf" {
		if len(data) > domain.MaxConsultationPDFBytes {
			return domain.ConsultationAttachment{}, domain.ErrConsultationAttachmentTooLarge
		}
	} else {
		if len(data) > domain.MaxConsultationImageBytes {
			return domain.ConsultationAttachment{}, domain.ErrConsultationAttachmentTooLarge
		}
		photo, err := domain.SanitizePetPhoto(data)
		switch {
		case errors.Is(err, domain.ErrInvalidPetPhoto):
			return domain.ConsultationAttachment{}, fmt.Errorf("%w: %v", domain.ErrInvalidConsultationAttachment, err)
		case err != nil:
			return domain.ConsultationAttachment{}, err
		case photo.ContentType != detected:
			return domain.ConsultationAttachment{}, domain.ErrInvalidConsultationAttachment
		}
		a.Data = photo.Data
	}
	fallback := map[string]string{"application/pdf": "adjunto.pdf", "image/jpeg": "adjunto.jpg", "image/png": "adjunto.png"}[detected]
	a.Filename = domain.SanitizeFilename(filename, fallback)
	return a, nil
}

// sniffAttachment returns the content type of a PDF, JPEG or PNG from its
// signature, or "" for anything else.
func sniffAttachment(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte("%PDF-")):
		return "application/pdf"
	case bytes.HasPrefix(data, []byte{0xFF, 0xD8, 0xFF}):
		return "image/jpeg"
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	}
	return ""
}

// santiagoOr returns loc, or America/Santiago (UTC when unavailable) when nil.
func santiagoOr(loc *time.Location) *time.Location {
	if loc != nil {
		return loc
	}
	santiago, err := time.LoadLocation("America/Santiago")
	if err != nil {
		return time.UTC
	}
	return santiago
}
