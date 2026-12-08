package ports

import (
	"context"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

// VaccinePort persists vaccine doses, their files and their reminders. Every
// method is scoped to the owning account and pet: a pet or dose that belongs
// to someone else (or to another pet) behaves as domain.ErrNotFound.
//
// Write methods receive an already validated and normalized dose (SeriesKey,
// NextDueOn and NextDueManual computed by the service). In the same
// transaction they lock the pet and recompute the reminders of the affected
// series: only the latest dose (applied_on DESC, created_at DESC, id DESC)
// keeps pending reminders, at domain.ReminderTimes(next_due_on, loc);
// reminders whose time is not after now are stored cancelled and sent ones are
// never touched.
type VaccinePort interface {
	// List returns the pet's doses, newest application first, or
	// domain.ErrNotFound when the pet is unknown or foreign.
	List(ctx context.Context, ownerID, petID string) ([]domain.Vaccine, error)
	Get(ctx context.Context, ownerID, petID, id string) (domain.Vaccine, error)
	// Create stores v (ID, Version and timestamps are assigned), with its
	// signature (RecordedBy, RecordedByLabel) when a vet signs it, and returns
	// domain.ErrVaccineLimitReached when the pet already has
	// domain.MaxVaccinesPerPet doses.
	Create(ctx context.Context, v domain.Vaccine, loc *time.Location, now time.Time) (domain.Vaccine, error)
	// Update replaces the editable fields of v.ID (the service passes the
	// stored signature label of a signed dose unchanged), and
	// returns domain.ErrStaleVersion when expectedVersion is outdated. The
	// signer never changes: with an empty v.RecordedBy a signed dose is
	// domain.ErrVaccineLocked, and with a vet in v.RecordedBy a dose that vet
	// did not sign is domain.ErrNotFound.
	Update(ctx context.Context, v domain.Vaccine, expectedVersion int64, loc *time.Location, now time.Time) (domain.Vaccine, error)
	// Delete removes the dose with its files and reminders.
	Delete(ctx context.Context, ownerID, petID, id string, loc *time.Location, now time.Time) error
	// PutFile stores or replaces the file of its kind and sets the dose's
	// has_photo/has_certificate flag. It does not change the dose version.
	PutFile(ctx context.Context, ownerID, petID, id string, f domain.VaccineFile) error
	// GetFile returns domain.ErrNotFound when the dose has no file of that kind.
	GetFile(ctx context.Context, ownerID, petID, id string, kind domain.VaccineFileKind) (domain.VaccineFile, error)
	// DeleteFile returns domain.ErrNotFound when the dose has no file of that kind.
	DeleteFile(ctx context.Context, ownerID, petID, id string, kind domain.VaccineFileKind) error
}

// VaccineReminderPort turns due vaccine reminders into owner notifications.
type VaccineReminderPort interface {
	// FireDue claims up to limit pending reminders whose fire time is not after
	// now, in one transaction. A reminder more than staleAfter late, or whose
	// dose is no longer the latest of its series (or whose due date no longer
	// matches), is cancelled without notice; every other one creates exactly
	// one notification (with email when emailEnabled) and is marked sent. Any
	// error rolls the whole batch back.
	FireDue(ctx context.Context, now time.Time, limit int, emailEnabled bool, staleAfter time.Duration) (fired, cancelled int, err error)
}
