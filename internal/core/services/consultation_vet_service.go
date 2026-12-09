package services

import (
	"context"

	"github.com/gregperez/hachikapp-backend/internal/core/access"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

// The vet side of the consultation service, mirroring the dose one: a vet
// reaches a pet only through an active vet access while verified (the shared
// views' viewer check and SharedPort query); anything else is
// domain.ErrNotFound. Its consultations stay the owner's (OwnerID is the
// pet's owner) and count against the same limit.

func (s *ConsultationService) ListAsVet(ctx context.Context, vetID, petID string) ([]domain.ConsultationView, error) {
	pet, _, err := s.vetPatient(ctx, vetID, petID, access.ViewHistory)
	if err != nil {
		return nil, err
	}
	consultations, err := s.store.List(ctx, pet.OwnerID, petID)
	if err != nil {
		return nil, err
	}
	views := make([]domain.ConsultationView, 0, len(consultations))
	for _, c := range consultations {
		views = append(views, vetConsultationView(c, vetID))
	}
	return views, nil
}

// GetAsVet returns any consultation of the pet: vets read them all.
func (s *ConsultationService) GetAsVet(ctx context.Context, vetID, petID, id string) (domain.ConsultationView, error) {
	pet, _, err := s.vetPatient(ctx, vetID, petID, access.ViewHistory)
	if err != nil {
		return domain.ConsultationView{}, err
	}
	if !isPetID(id) {
		return domain.ConsultationView{}, domain.ErrNotFound
	}
	c, err := s.store.Get(ctx, pet.OwnerID, petID, id)
	if err != nil {
		return domain.ConsultationView{}, err
	}
	return vetConsultationView(c, vetID), nil
}

// CreateAsVet stores a consultation signed by the vet. The doctor, place and
// signature come from the vet's profile, never from in.
func (s *ConsultationService) CreateAsVet(ctx context.Context, vetID, petID string, in domain.ConsultationInput) (domain.ConsultationView, error) {
	pet, profile, err := s.vetPatient(ctx, vetID, petID, access.RegisterSignedConsultation)
	if err != nil {
		return domain.ConsultationView{}, err
	}
	doctor, place, label := domain.VaccineSignature(profile)
	in.DoctorName, in.Place = doctor, place
	c, err := s.build(pet.OwnerID, petID, in)
	if err != nil {
		return domain.ConsultationView{}, err
	}
	c.RecordedBy, c.RecordedByLabel = vetID, label
	created, err := s.store.Create(ctx, c)
	if err != nil {
		return domain.ConsultationView{}, err
	}
	return vetConsultationView(created, vetID), nil
}

// UpdateAsVet changes a consultation the vet signed. The doctor, place and
// signature stay the copy taken when it was signed.
func (s *ConsultationService) UpdateAsVet(ctx context.Context, vetID, petID, id string, in domain.ConsultationInput) (domain.ConsultationView, error) {
	pet, stored, err := s.ownSigned(ctx, vetID, petID, id)
	if err != nil {
		return domain.ConsultationView{}, err
	}
	if in.Version <= 0 {
		return domain.ConsultationView{}, versionRequired()
	}
	in.DoctorName, in.Place = stored.DoctorName, stored.Place
	c, err := s.build(pet.OwnerID, petID, in)
	if err != nil {
		return domain.ConsultationView{}, err
	}
	c.ID, c.RecordedBy, c.RecordedByLabel = id, vetID, stored.RecordedByLabel
	updated, err := s.store.Update(ctx, c, in.Version)
	if err != nil {
		return domain.ConsultationView{}, err
	}
	return vetConsultationView(updated, vetID), nil
}

func (s *ConsultationService) DeleteAsVet(ctx context.Context, vetID, petID, id string) error {
	pet, _, err := s.ownSigned(ctx, vetID, petID, id)
	if err != nil {
		return err
	}
	return s.store.Delete(ctx, pet.OwnerID, petID, id)
}

func (s *ConsultationService) PutAttachmentAsVet(ctx context.Context, vetID, petID, id string, data []byte, filename, contentType string) (domain.ConsultationAttachment, error) {
	pet, _, err := s.ownSigned(ctx, vetID, petID, id)
	if err != nil {
		return domain.ConsultationAttachment{}, err
	}
	a, err := consultationAttachment(data, filename, contentType)
	if err != nil {
		return domain.ConsultationAttachment{}, err
	}
	return s.store.PutAttachment(ctx, pet.OwnerID, petID, id, a)
}

// GetAttachmentAsVet serves an attachment of any consultation of the pet.
func (s *ConsultationService) GetAttachmentAsVet(ctx context.Context, vetID, petID, id, aid string) (domain.ConsultationAttachment, error) {
	pet, _, err := s.vetPatient(ctx, vetID, petID, access.ViewHistory)
	if err != nil {
		return domain.ConsultationAttachment{}, err
	}
	if !isPetID(id) || !isPetID(aid) {
		return domain.ConsultationAttachment{}, domain.ErrNotFound
	}
	return s.store.GetAttachment(ctx, pet.OwnerID, petID, id, aid)
}

func (s *ConsultationService) DeleteAttachmentAsVet(ctx context.Context, vetID, petID, id, aid string) error {
	pet, _, err := s.ownSigned(ctx, vetID, petID, id)
	if err != nil {
		return err
	}
	if !isPetID(aid) {
		return domain.ErrNotFound
	}
	return s.store.DeleteAttachment(ctx, pet.OwnerID, petID, id, aid)
}

func (s *ConsultationService) vetPatient(ctx context.Context, vetID, petID string, capability access.Capability) (domain.Pet, domain.Profile, error) {
	if s.store == nil {
		return domain.Pet{}, domain.Profile{}, domain.ErrNotFound
	}
	return sharedVetPatient(ctx, s.access, s.shared, vetID, petID, capability)
}

// ownSigned is vetPatient for editing signed consultations, plus id naming a
// consultation of the pet signed by this vet, which it returns. Any other
// consultation is domain.ErrNotFound, never forbidden.
func (s *ConsultationService) ownSigned(ctx context.Context, vetID, petID, id string) (domain.Pet, domain.Consultation, error) {
	pet, _, err := s.vetPatient(ctx, vetID, petID, access.EditSignedConsultations)
	if err != nil {
		return domain.Pet{}, domain.Consultation{}, err
	}
	if !isPetID(id) {
		return domain.Pet{}, domain.Consultation{}, domain.ErrNotFound
	}
	c, err := s.store.Get(ctx, pet.OwnerID, petID, id)
	if err != nil {
		return domain.Pet{}, domain.Consultation{}, err
	}
	if c.RecordedBy != vetID {
		return domain.Pet{}, domain.Consultation{}, domain.ErrNotFound
	}
	return pet, c, nil
}

func vetConsultationView(c domain.Consultation, vetID string) domain.ConsultationView {
	return domain.ConsultationView{Consultation: c, SignedByViewer: c.RecordedBy == vetID}
}

// sharedVetPatient returns the pet and the caller's profile when the caller
// is a served viewer whose account type holds capability and has an active
// access of its kind to the pet. It is the vet gate of the dose,
// consultation and history services. Walkers,
// owners, unverified vets, pets without an active access and services
// without vet access are domain.ErrNotFound.
func sharedVetPatient(ctx context.Context, accessPort ports.AccessPort, shared ports.SharedPort, vetID, petID string, capability access.Capability) (domain.Pet, domain.Profile, error) {
	if accessPort == nil || shared == nil {
		return domain.Pet{}, domain.Profile{}, domain.ErrNotFound
	}
	profile, served, err := sharedViewer(ctx, accessPort, vetID)
	if err != nil {
		return domain.Pet{}, domain.Profile{}, err
	}
	if !served || !access.Can(profile.AccountType, capability) || !isPetID(petID) {
		return domain.Pet{}, domain.Profile{}, domain.ErrNotFound
	}
	pet, err := shared.SharedPet(ctx, vetID, petID, profile.AccountType)
	if err != nil {
		return domain.Pet{}, domain.Profile{}, err
	}
	return pet, profile, nil
}
