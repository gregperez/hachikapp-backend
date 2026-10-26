package core

import (
	"context"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

// VaccineUseCase manages the vaccine doses of the authenticated account's pets.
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
