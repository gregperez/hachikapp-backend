package ports

import (
	"context"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

// ConsultationPort persists the consultations of a pet and their attachments.
// Every method is scoped to the owning account and the pet: a pet,
// consultation or attachment that belongs to someone else (or to another pet
// or consultation) behaves as domain.ErrNotFound, and so does a malformed id.
// Writes lock the pet row (like the dose store) so the limits hold under
// concurrent requests. The store never checks who may write: the services
// decide on signatures and access, except that Update keeps the signer.
// Every consultation it returns lists its attachments in Attachments (upload
// order, metadata without Data; empty after Create).
type ConsultationPort interface {
	// List returns the pet's consultations in timeline order (date DESC, time
	// DESC with untimed ones last, id DESC), or domain.ErrNotFound when the pet
	// is unknown or foreign.
	List(ctx context.Context, ownerID, petID string) ([]domain.Consultation, error)
	Get(ctx context.Context, ownerID, petID, id string) (domain.Consultation, error)
	// Create stores c (ID, Version, AttachmentCount and timestamps are
	// assigned), with its signature (RecordedBy, RecordedByLabel) when a vet
	// signs it. It returns domain.ErrConsultationLimitReached when the pet
	// already has domain.MaxConsultationsPerPet consultations, signed or not.
	Create(ctx context.Context, c domain.Consultation) (domain.Consultation, error)
	// Update replaces the editable fields of c.ID (the service passes the
	// stored doctor and place of a signed consultation unchanged) and returns
	// domain.ErrStaleVersion when expectedVersion is outdated. The signature
	// (RecordedBy, RecordedByLabel) never changes: with an empty c.RecordedBy a signed
	// consultation is domain.ErrConsultationLocked, and with a vet in
	// c.RecordedBy a consultation that vet did not sign is domain.ErrNotFound.
	Update(ctx context.Context, c domain.Consultation, expectedVersion int64) (domain.Consultation, error)
	// Delete removes the consultation with its attachments.
	Delete(ctx context.Context, ownerID, petID, id string) error
	// PutAttachment adds a file to the consultation (ID and CreatedAt are
	// assigned) and increments its attachment count without changing its
	// version. It returns domain.ErrAttachmentLimitReached when the
	// consultation already has domain.MaxAttachmentsPerConsultation files.
	PutAttachment(ctx context.Context, ownerID, petID, id string, a domain.ConsultationAttachment) (domain.ConsultationAttachment, error)
	// GetAttachment returns the file aid of the consultation id, with its data.
	GetAttachment(ctx context.Context, ownerID, petID, id, aid string) (domain.ConsultationAttachment, error)
	// DeleteAttachment removes the file aid of the consultation id and
	// decrements its attachment count without changing its version.
	DeleteAttachment(ctx context.Context, ownerID, petID, id, aid string) error
}

// HistoryPort reads a pet's medical history timeline: its consultations and
// its vaccine and deworming doses (superseded ones included), merged and
// ordered like domain.CompareHistory.
type HistoryPort interface {
	// Page returns up to limit entries that come after cursor (from the start
	// when nil) and the cursor of the next page, nil on the last one. Pages
	// are read with keyset pagination, so entries written between pages are
	// never repeated nor skip others. Doses come with Status
	// domain.StatusSuperseded when a later dose of their series exists and an
	// empty Status otherwise (the caller computes it, as it depends on today);
	// viewer flags are left unset. Consultations list their attachments as
	// ConsultationPort does. An unknown or foreign pet is
	// domain.ErrNotFound.
	Page(ctx context.Context, ownerID, petID string, cursor *domain.HistoryCursor, limit int) ([]domain.HistoryEntry, *domain.HistoryCursor, error)
}
