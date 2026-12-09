package services

import (
	"context"

	"github.com/gregperez/hachikapp-backend/internal/core/access"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

// The vet side of the vaccine service. A vet reaches a pet only through an
// active vet access while verified, resolved by the same viewer check and
// SharedPort query as the shared views; anything else is domain.ErrNotFound.
// The doses stay the owner's (OwnerID is the pet's owner) and join the same
// series, so reminders keep going to the owner. Each dose kind checks its own
// capabilities.

// vetCapabilities are the policy capabilities a vet needs on each dose kind.
type vetCapabilities struct {
	view, register, editSigned access.Capability
}

var vetCapabilitiesByKind = map[domain.DoseKind]vetCapabilities{
	domain.DoseVaccine:   {view: access.ViewVaccines, register: access.RegisterSignedVaccine, editSigned: access.EditSignedDoses},
	domain.DoseDeworming: {view: access.ViewDewormings, register: access.RegisterSignedDeworming, editSigned: access.EditSignedDewormings},
}

// vetCaps returns the capabilities of the service's dose kind. An unknown
// kind gets none, so vetPatient denies it.
func (s *VaccineService) vetCaps() vetCapabilities {
	return vetCapabilitiesByKind[s.kind.OrDefault()]
}

func (s *VaccineService) ListAsVet(ctx context.Context, vetID, petID string) ([]domain.VaccineView, error) {
	pet, _, err := s.vetPatient(ctx, vetID, petID, s.vetCaps().view)
	if err != nil {
		return nil, err
	}
	return s.list(ctx, pet.OwnerID, petID, vetID)
}

func (s *VaccineService) CreateAsVet(ctx context.Context, vetID, petID string, in domain.VaccineInput) (domain.VaccineView, error) {
	pet, profile, err := s.vetPatient(ctx, vetID, petID, s.vetCaps().register)
	if err != nil {
		return domain.VaccineView{}, err
	}
	v, err := s.buildSigned(pet.OwnerID, petID, vetID, profile, in)
	if err != nil {
		return domain.VaccineView{}, err
	}
	created, err := s.store.Create(ctx, v, s.loc, s.now())
	if err != nil {
		return domain.VaccineView{}, err
	}
	return s.vetView(ctx, created, vetID)
}

// UpdateAsVet changes the editable fields of a dose the vet signed. The vet
// name, place and signature stay the copy taken when the dose was signed
// (spec 5), even if the vet's profile changed since.
func (s *VaccineService) UpdateAsVet(ctx context.Context, vetID, petID, id string, in domain.VaccineInput) (domain.VaccineView, error) {
	pet, stored, err := s.ownSignedDose(ctx, vetID, petID, id)
	if err != nil {
		return domain.VaccineView{}, err
	}
	if in.Version <= 0 {
		return domain.VaccineView{}, versionRequired()
	}
	in.VetName, in.Place = stored.VetName, stored.Place
	v, err := s.build(pet.OwnerID, petID, in)
	if err != nil {
		return domain.VaccineView{}, err
	}
	v.ID, v.RecordedBy, v.RecordedByLabel = id, vetID, stored.RecordedByLabel
	updated, err := s.store.Update(ctx, v, in.Version, s.loc, s.now())
	if err != nil {
		return domain.VaccineView{}, err
	}
	return s.vetView(ctx, updated, vetID)
}

func (s *VaccineService) DeleteAsVet(ctx context.Context, vetID, petID, id string) error {
	pet, _, err := s.ownSignedDose(ctx, vetID, petID, id)
	if err != nil {
		return err
	}
	return s.store.Delete(ctx, pet.OwnerID, petID, s.kind, id, s.loc, s.now())
}

func (s *VaccineService) PutPhotoAsVet(ctx context.Context, vetID, petID, id string, data []byte, filename string) error {
	pet, _, err := s.ownSignedDose(ctx, vetID, petID, id)
	if err != nil {
		return err
	}
	f, err := photoFile(data, filename)
	if err != nil {
		return err
	}
	return s.putFile(ctx, pet.OwnerID, petID, id, f)
}

// PutCertificateAsVet is domain.ErrNotFound for dewormings, which have no certificate.
func (s *VaccineService) PutCertificateAsVet(ctx context.Context, vetID, petID, id string, data []byte, filename string) error {
	if !s.validFileKind(domain.VaccineFileCertificate) {
		return domain.ErrNotFound
	}
	pet, _, err := s.ownSignedDose(ctx, vetID, petID, id)
	if err != nil {
		return err
	}
	f, err := certificateFile(data, filename)
	if err != nil {
		return err
	}
	return s.putFile(ctx, pet.OwnerID, petID, id, f)
}

// GetFileAsVet serves a file of any dose of the pet: vets see every dose.
func (s *VaccineService) GetFileAsVet(ctx context.Context, vetID, petID, id string, kind domain.VaccineFileKind) (domain.VaccineFile, error) {
	pet, _, err := s.vetPatient(ctx, vetID, petID, s.vetCaps().view)
	if err != nil {
		return domain.VaccineFile{}, err
	}
	if !isPetID(id) || !s.validFileKind(kind) {
		return domain.VaccineFile{}, domain.ErrNotFound
	}
	return s.store.GetFile(ctx, pet.OwnerID, petID, s.kind, id, kind)
}

func (s *VaccineService) DeleteFileAsVet(ctx context.Context, vetID, petID, id string, kind domain.VaccineFileKind) error {
	if !s.validFileKind(kind) {
		return domain.ErrNotFound
	}
	pet, _, err := s.ownSignedDose(ctx, vetID, petID, id)
	if err != nil {
		return err
	}
	return s.store.DeleteFile(ctx, pet.OwnerID, petID, s.kind, id, kind)
}

// vetPatient returns the pet and the caller's profile when the caller is a
// served viewer whose account type holds capability and has an active access
// of its kind to the pet. Walkers, owners, suspended vets and pets without an
// active access are domain.ErrNotFound.
func (s *VaccineService) vetPatient(ctx context.Context, vetID, petID string, capability access.Capability) (domain.Pet, domain.Profile, error) {
	if s.store == nil || s.access == nil || s.shared == nil {
		return domain.Pet{}, domain.Profile{}, domain.ErrNotFound
	}
	profile, served, err := sharedViewer(ctx, s.access, vetID)
	if err != nil {
		return domain.Pet{}, domain.Profile{}, err
	}
	if !served || !access.Can(profile.AccountType, capability) || !isPetID(petID) {
		return domain.Pet{}, domain.Profile{}, domain.ErrNotFound
	}
	pet, err := s.shared.SharedPet(ctx, vetID, petID, profile.AccountType)
	if err != nil {
		return domain.Pet{}, domain.Profile{}, err
	}
	return pet, profile, nil
}

// ownSignedDose is vetPatient for editing signed doses, plus the dose id
// naming a dose of the pet signed by this vet, which it returns. Any other
// dose is domain.ErrNotFound, never forbidden.
func (s *VaccineService) ownSignedDose(ctx context.Context, vetID, petID, id string) (domain.Pet, domain.Vaccine, error) {
	pet, _, err := s.vetPatient(ctx, vetID, petID, s.vetCaps().editSigned)
	if err != nil {
		return domain.Pet{}, domain.Vaccine{}, err
	}
	if !isPetID(id) {
		return domain.Pet{}, domain.Vaccine{}, domain.ErrNotFound
	}
	v, err := s.store.Get(ctx, pet.OwnerID, petID, s.kind, id)
	if err != nil {
		return domain.Pet{}, domain.Vaccine{}, err
	}
	if v.RecordedBy != vetID {
		return domain.Pet{}, domain.Vaccine{}, domain.ErrNotFound
	}
	return pet, v, nil
}

// buildSigned builds a new dose of the owner's pet signed by the vet. The vet
// name, place and signature come from the vet's profile, never from in.
func (s *VaccineService) buildSigned(ownerID, petID, vetID string, profile domain.Profile, in domain.VaccineInput) (domain.Vaccine, error) {
	vetName, place, label := domain.VaccineSignature(profile)
	in.VetName, in.Place = vetName, place
	v, err := s.build(ownerID, petID, in)
	if err != nil {
		return domain.Vaccine{}, err
	}
	v.RecordedBy, v.RecordedByLabel = vetID, label
	return v, nil
}

func (s *VaccineService) vetView(ctx context.Context, v domain.Vaccine, vetID string) (domain.VaccineView, error) {
	view, err := s.view(ctx, v)
	if err != nil {
		return domain.VaccineView{}, err
	}
	view.SignedByViewer = v.RecordedBy == vetID
	return view, nil
}
