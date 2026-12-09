package core

import (
	"context"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

// ConsultationUseCase manages the consultations of the authenticated
// account's pets and their attachments. A consultation signed by a vet is
// never edited by the owner, nor are its attachments (domain.ErrConsultationLocked).
// The owner may delete it only once the signing vet no longer holds an active
// vet access to the pet while verified; until then Delete is
// domain.ErrConsultationLocked too. A foreign pet, consultation or attachment
// is domain.ErrNotFound.
//
// PutAttachment takes the uploaded bytes, the client's file name and the
// declared content type (empty or application/octet-stream when unknown).
// The type is detected from the bytes: JPEG/PNG images up to
// domain.MaxConsultationImageBytes, re-encoded without metadata, or PDFs up
// to domain.MaxConsultationPDFBytes. An unsupported file, or one whose bytes
// do not match the declared type, is domain.ErrInvalidConsultationAttachment;
// an oversized one is domain.ErrConsultationAttachmentTooLarge.
type ConsultationUseCase interface {
	List(ctx context.Context, ownerID, petID string) ([]domain.ConsultationView, error)
	Get(ctx context.Context, ownerID, petID, id string) (domain.ConsultationView, error)
	Create(ctx context.Context, ownerID, petID string, in domain.ConsultationInput) (domain.ConsultationView, error)
	Update(ctx context.Context, ownerID, petID, id string, in domain.ConsultationInput) (domain.ConsultationView, error)
	Delete(ctx context.Context, ownerID, petID, id string) error
	PutAttachment(ctx context.Context, ownerID, petID, id string, data []byte, filename, contentType string) (domain.ConsultationAttachment, error)
	GetAttachment(ctx context.Context, ownerID, petID, id, aid string) (domain.ConsultationAttachment, error)
	DeleteAttachment(ctx context.Context, ownerID, petID, id, aid string) error
}

// VetConsultationUseCase manages the consultations a vet signs on the pets
// shared with it. The vet needs an active vet access to the pet and its
// verification; otherwise, and for walkers and owners, every call is
// domain.ErrNotFound. The vet reads every consultation of the pet and its
// attachments, but changes only the ones it signed (any other is
// domain.ErrNotFound). The doctor, place and signature are copied from the
// vet's profile when it signs and kept on later edits; the input's DoctorName
// and Place are always ignored.
type VetConsultationUseCase interface {
	ListAsVet(ctx context.Context, vetID, petID string) ([]domain.ConsultationView, error)
	GetAsVet(ctx context.Context, vetID, petID, id string) (domain.ConsultationView, error)
	CreateAsVet(ctx context.Context, vetID, petID string, in domain.ConsultationInput) (domain.ConsultationView, error)
	UpdateAsVet(ctx context.Context, vetID, petID, id string, in domain.ConsultationInput) (domain.ConsultationView, error)
	DeleteAsVet(ctx context.Context, vetID, petID, id string) error
	PutAttachmentAsVet(ctx context.Context, vetID, petID, id string, data []byte, filename, contentType string) (domain.ConsultationAttachment, error)
	GetAttachmentAsVet(ctx context.Context, vetID, petID, id, aid string) (domain.ConsultationAttachment, error)
	DeleteAttachmentAsVet(ctx context.Context, vetID, petID, id, aid string) error
}

// HistoryUseCase reads a pet's medical history timeline: consultations,
// vaccines and dewormings, newest first (domain.CompareHistory). cursor is
// the opaque value returned as next by the previous page ("" for the first);
// limit is 1 to domain.MaxHistoryPageLimit, 0 meaning
// domain.DefaultHistoryPageLimit. next is "" on the last page. A bad cursor
// is domain.ErrInvalidHistoryCursor and a bad limit a validation error on
// "limit". Page is the owner's (foreign pet: domain.ErrNotFound) and
// PageAsVet a vet's with an active, verified vet access (anyone else:
// domain.ErrNotFound).
type HistoryUseCase interface {
	Page(ctx context.Context, ownerID, petID, cursor string, limit int) (entries []domain.HistoryEntry, next string, err error)
	PageAsVet(ctx context.Context, vetID, petID, cursor string, limit int) (entries []domain.HistoryEntry, next string, err error)
}
