package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

// VaccineService implements the owner-scoped dose use cases and the doses
// vets sign on the pets shared with them, for one dose kind: vaccines by
// default, dewormings through ForKind. A signed dose is locked for the owner
// (domain.ErrVaccineLocked); only the vet that signed it may change it, while
// it keeps an active access and its verification. A dose of the other kind is
// domain.ErrNotFound, and dewormings have no certificate.
type VaccineService struct {
	kind   domain.DoseKind
	store  ports.VaccinePort
	pets   ports.PetPort
	access ports.AccessPort
	shared ports.SharedPort
	loc    *time.Location
	now    func() time.Time
}

var (
	_ core.VaccineUseCase    = (*VaccineService)(nil)
	_ core.VetVaccineUseCase = (*VaccineService)(nil)
)

// NewVaccineService builds the service. loc is the zone used for "today" and
// reminder times; nil defaults to America/Santiago (UTC when unavailable).
func NewVaccineService(store ports.VaccinePort, pets ports.PetPort, loc *time.Location) *VaccineService {
	if loc == nil {
		var err error
		if loc, err = time.LoadLocation("America/Santiago"); err != nil {
			loc = time.UTC
		}
	}
	return &VaccineService{kind: domain.DoseVaccine, store: store, pets: pets, loc: loc, now: func() time.Time { return time.Now().UTC() }}
}

// ForKind returns a shallow copy of the service for the dose kind (the zero
// value is a vaccine). It shares the stores and clock; options applied to the
// copy afterwards do not change s.
func (s *VaccineService) ForKind(kind domain.DoseKind) *VaccineService {
	c := *s
	c.kind = kind.OrDefault()
	return &c
}

// WithVetAccess enables the vet use cases. Without it every vet call is
// domain.ErrNotFound.
func (s *VaccineService) WithVetAccess(accessPort ports.AccessPort, shared ports.SharedPort) *VaccineService {
	s.access, s.shared = accessPort, shared
	return s
}

// WithClock replaces the time source (tests).
func (s *VaccineService) WithClock(now func() time.Time) *VaccineService {
	s.now = now
	return s
}

func (s *VaccineService) List(ctx context.Context, ownerID, petID string) ([]domain.VaccineView, error) {
	if _, err := s.pet(ctx, ownerID, petID); err != nil {
		return nil, err
	}
	return s.list(ctx, ownerID, petID, "")
}

// list returns the pet's doses with their status. viewerID, when set, marks
// the doses that account signed.
func (s *VaccineService) list(ctx context.Context, ownerID, petID, viewerID string) ([]domain.VaccineView, error) {
	doses, err := s.store.List(ctx, ownerID, petID, s.kind)
	if err != nil {
		return nil, fmt.Errorf("list vaccines: %w", err)
	}
	today := domain.TodayIn(s.loc, s.now())
	seen := make(map[string]bool, len(doses))
	views := make([]domain.VaccineView, 0, len(doses))
	for _, v := range doses {
		latest := !seen[v.SeriesKey]
		seen[v.SeriesKey] = true
		view := domain.NewVaccineView(v, domain.VaccineStatusOf(v, latest, today))
		view.SignedByViewer = viewerID != "" && v.RecordedBy == viewerID
		views = append(views, view)
	}
	return views, nil
}

func (s *VaccineService) Create(ctx context.Context, ownerID, petID string, in domain.VaccineInput) (domain.VaccineView, error) {
	if _, err := s.pet(ctx, ownerID, petID); err != nil {
		return domain.VaccineView{}, err
	}
	v, err := s.build(ownerID, petID, in)
	if err != nil {
		return domain.VaccineView{}, err
	}
	created, err := s.store.Create(ctx, v, s.loc, s.now())
	if err != nil {
		return domain.VaccineView{}, err
	}
	return s.view(ctx, created)
}

func (s *VaccineService) Update(ctx context.Context, ownerID, petID, id string, in domain.VaccineInput) (domain.VaccineView, error) {
	if _, err := s.pet(ctx, ownerID, petID); err != nil {
		return domain.VaccineView{}, err
	}
	if !isPetID(id) {
		return domain.VaccineView{}, domain.ErrNotFound
	}
	if in.Version <= 0 {
		return domain.VaccineView{}, versionRequired()
	}
	if err := s.unlocked(ctx, ownerID, petID, id); err != nil {
		return domain.VaccineView{}, err
	}
	v, err := s.build(ownerID, petID, in)
	if err != nil {
		return domain.VaccineView{}, err
	}
	v.ID = id
	updated, err := s.store.Update(ctx, v, in.Version, s.loc, s.now())
	if err != nil {
		return domain.VaccineView{}, err
	}
	return s.view(ctx, updated)
}

func (s *VaccineService) Delete(ctx context.Context, ownerID, petID, id string) error {
	if err := s.dose(ctx, ownerID, petID, id); err != nil {
		return err
	}
	if err := s.unlocked(ctx, ownerID, petID, id); err != nil {
		return err
	}
	return s.store.Delete(ctx, ownerID, petID, s.kind, id, s.loc, s.now())
}

func (s *VaccineService) PutPhoto(ctx context.Context, ownerID, petID, id string, data []byte, filename string) error {
	if err := s.dose(ctx, ownerID, petID, id); err != nil {
		return err
	}
	if err := s.unlocked(ctx, ownerID, petID, id); err != nil {
		return err
	}
	f, err := photoFile(data, filename)
	if err != nil {
		return err
	}
	return s.putFile(ctx, ownerID, petID, id, f)
}

// PutCertificate is domain.ErrNotFound for dewormings, which have no certificate.
func (s *VaccineService) PutCertificate(ctx context.Context, ownerID, petID, id string, data []byte, filename string) error {
	if !s.validFileKind(domain.VaccineFileCertificate) {
		return domain.ErrNotFound
	}
	if err := s.dose(ctx, ownerID, petID, id); err != nil {
		return err
	}
	if err := s.unlocked(ctx, ownerID, petID, id); err != nil {
		return err
	}
	f, err := certificateFile(data, filename)
	if err != nil {
		return err
	}
	return s.putFile(ctx, ownerID, petID, id, f)
}

// photoFile re-encodes an uploaded dose photo without metadata.
func photoFile(data []byte, filename string) (domain.VaccineFile, error) {
	photo, err := domain.SanitizePetPhoto(data)
	if err != nil {
		if errors.Is(err, domain.ErrInvalidPetPhoto) {
			return domain.VaccineFile{}, fmt.Errorf("%w: %v", domain.ErrInvalidVaccineFile, err)
		}
		return domain.VaccineFile{}, err
	}
	fallback := "foto.jpg"
	if photo.ContentType == "image/png" {
		fallback = "foto.png"
	}
	return domain.VaccineFile{
		Kind: domain.VaccineFilePhoto, ContentType: photo.ContentType,
		Filename: domain.SanitizeFilename(filename, fallback), Data: photo.Data,
	}, nil
}

// certificateFile detects and sanitizes an uploaded dose certificate.
func certificateFile(data []byte, filename string) (domain.VaccineFile, error) {
	contentType, data, err := domain.SanitizeCertificate(data)
	if err != nil {
		return domain.VaccineFile{}, err
	}
	fallback := "certificado.pdf"
	switch contentType {
	case "image/jpeg":
		fallback = "certificado.jpg"
	case "image/png":
		fallback = "certificado.png"
	}
	return domain.VaccineFile{
		Kind: domain.VaccineFileCertificate, ContentType: contentType,
		Filename: domain.SanitizeFilename(filename, fallback), Data: data,
	}, nil
}

func (s *VaccineService) GetFile(ctx context.Context, ownerID, petID, id string, kind domain.VaccineFileKind) (domain.VaccineFile, error) {
	if err := s.dose(ctx, ownerID, petID, id); err != nil {
		return domain.VaccineFile{}, err
	}
	if !s.validFileKind(kind) {
		return domain.VaccineFile{}, domain.ErrNotFound
	}
	return s.store.GetFile(ctx, ownerID, petID, s.kind, id, kind)
}

func (s *VaccineService) DeleteFile(ctx context.Context, ownerID, petID, id string, kind domain.VaccineFileKind) error {
	if err := s.dose(ctx, ownerID, petID, id); err != nil {
		return err
	}
	if !s.validFileKind(kind) {
		return domain.ErrNotFound
	}
	if err := s.unlocked(ctx, ownerID, petID, id); err != nil {
		return err
	}
	return s.store.DeleteFile(ctx, ownerID, petID, s.kind, id, kind)
}

func (s *VaccineService) Calendar(ctx context.Context, ownerID, petID, id string) ([]byte, error) {
	pet, err := s.pet(ctx, ownerID, petID)
	if err != nil {
		return nil, err
	}
	if !isPetID(id) {
		return nil, domain.ErrNotFound
	}
	v, err := s.store.Get(ctx, ownerID, petID, s.kind, id)
	if err != nil {
		return nil, err
	}
	return domain.VaccineICS(v, pet.Name, s.now())
}

// build normalizes and validates in and maps it to a dose of the service's
// kind ready to persist.
func (s *VaccineService) build(ownerID, petID string, in domain.VaccineInput) (domain.Vaccine, error) {
	in = domain.NormalizeVaccineInput(in)
	if err := domain.ValidateDoseInput(s.kind, in, domain.TodayIn(s.loc, s.now())); err != nil {
		return domain.Vaccine{}, err
	}
	applied, err := time.Parse("2006-01-02", in.AppliedOn)
	if err != nil {
		return domain.Vaccine{}, fmt.Errorf("parse applied date: %w", err)
	}
	v := domain.Vaccine{
		Kind: s.kind, OwnerID: ownerID, PetID: petID, Name: in.Name, SeriesKey: domain.SeriesKey(in.Name),
		AppliedOn: applied, PeriodKind: in.PeriodKind, PeriodValue: in.PeriodValue,
		VetName: in.VetName, Place: in.Place,
	}
	if in.NextDueOn != "" {
		due, err := time.Parse("2006-01-02", in.NextDueOn)
		if err != nil {
			return domain.Vaccine{}, fmt.Errorf("parse next due date: %w", err)
		}
		v.NextDueOn, v.NextDueManual = &due, true
	} else {
		v.NextDueOn = domain.ComputeNextDue(applied, in.PeriodKind, in.PeriodValue)
	}
	return v, nil
}

// view computes the status of a freshly written dose against its series.
func (s *VaccineService) view(ctx context.Context, v domain.Vaccine) (domain.VaccineView, error) {
	doses, err := s.store.List(ctx, v.OwnerID, v.PetID, s.kind)
	if err != nil {
		return domain.VaccineView{}, fmt.Errorf("list vaccines: %w", err)
	}
	latest := true
	for _, d := range doses {
		if d.SeriesKey == v.SeriesKey {
			latest = d.ID == v.ID
			break
		}
	}
	return domain.NewVaccineView(v, domain.VaccineStatusOf(v, latest, domain.TodayIn(s.loc, s.now()))), nil
}

func (s *VaccineService) putFile(ctx context.Context, ownerID, petID, id string, f domain.VaccineFile) error {
	f.UpdatedAt = s.now().UTC().Truncate(time.Microsecond)
	if err := s.store.PutFile(ctx, ownerID, petID, s.kind, id, f); err != nil {
		return err
	}
	return nil
}

func (s *VaccineService) pet(ctx context.Context, ownerID, petID string) (domain.Pet, error) {
	if s.store == nil || s.pets == nil {
		return domain.Pet{}, errors.New("vaccine stores are required")
	}
	if strings.TrimSpace(ownerID) == "" {
		return domain.Pet{}, domain.ErrForbidden
	}
	if !isPetID(petID) {
		return domain.Pet{}, domain.ErrNotFound
	}
	return s.pets.GetForOwner(ctx, ownerID, petID)
}

// dose checks the pet belongs to the owner and id is a well-formed dose id.
func (s *VaccineService) dose(ctx context.Context, ownerID, petID, id string) error {
	if _, err := s.pet(ctx, ownerID, petID); err != nil {
		return err
	}
	if !isPetID(id) {
		return domain.ErrNotFound
	}
	return nil
}

// unlocked returns domain.ErrVaccineLocked when the owner's dose is signed by
// a vet. A signature never comes or goes after creation, so checking before
// the write is enough.
func (s *VaccineService) unlocked(ctx context.Context, ownerID, petID, id string) error {
	v, err := s.store.Get(ctx, ownerID, petID, s.kind, id)
	if err != nil {
		return err
	}
	if v.Signed() {
		return domain.ErrVaccineLocked
	}
	return nil
}

func versionRequired() error {
	return &domain.PetValidationError{Issues: []domain.PetFieldIssue{{Field: "version", Code: "required"}}}
}

// validFileKind reports whether doses of the service's kind have files of
// kind k: vaccines a photo and a certificate, dewormings only a photo.
func (s *VaccineService) validFileKind(k domain.VaccineFileKind) bool {
	if s.kind == domain.DoseDeworming {
		return k == domain.VaccineFilePhoto
	}
	return k == domain.VaccineFilePhoto || k == domain.VaccineFileCertificate
}
