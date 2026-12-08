package core

import (
	"context"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

// VaccineUseCase manages the vaccine doses of the authenticated account's pets.
// A dose signed by a vet is locked: Update, Delete, PutPhoto, PutCertificate
// and DeleteFile return domain.ErrVaccineLocked and change nothing.
type VaccineUseCase interface {
	List(ctx context.Context, ownerID, petID string) ([]domain.VaccineView, error)
	Create(ctx context.Context, ownerID, petID string, in domain.VaccineInput) (domain.VaccineView, error)
	Update(ctx context.Context, ownerID, petID, id string, in domain.VaccineInput) (domain.VaccineView, error)
	Delete(ctx context.Context, ownerID, petID, id string) error
	PutPhoto(ctx context.Context, ownerID, petID, id string, data []byte, filename string) error
	PutCertificate(ctx context.Context, ownerID, petID, id string, data []byte, filename string) error
	GetFile(ctx context.Context, ownerID, petID, id string, kind domain.VaccineFileKind) (domain.VaccineFile, error)
	DeleteFile(ctx context.Context, ownerID, petID, id string, kind domain.VaccineFileKind) error
	Calendar(ctx context.Context, ownerID, petID, id string) ([]byte, error)
}

// VetVaccineUseCase manages the doses a vet signs on the pets shared with it.
// The vet needs an active vet access to the pet and its verification;
// otherwise, and for walkers and owners, every call is domain.ErrNotFound. The
// vet sees every dose and its files, but changes only the doses it signed
// (any other dose is domain.ErrNotFound). The vet name, place and signature
// are copied from the vet's profile when the dose is signed and kept as they
// were on later edits; VaccineInput.VetName and Place are always ignored.
type VetVaccineUseCase interface {
	ListAsVet(ctx context.Context, vetID, petID string) ([]domain.VaccineView, error)
	CreateAsVet(ctx context.Context, vetID, petID string, in domain.VaccineInput) (domain.VaccineView, error)
	UpdateAsVet(ctx context.Context, vetID, petID, id string, in domain.VaccineInput) (domain.VaccineView, error)
	DeleteAsVet(ctx context.Context, vetID, petID, id string) error
	PutPhotoAsVet(ctx context.Context, vetID, petID, id string, data []byte, filename string) error
	PutCertificateAsVet(ctx context.Context, vetID, petID, id string, data []byte, filename string) error
	GetFileAsVet(ctx context.Context, vetID, petID, id string, kind domain.VaccineFileKind) (domain.VaccineFile, error)
	DeleteFileAsVet(ctx context.Context, vetID, petID, id string, kind domain.VaccineFileKind) error
}
