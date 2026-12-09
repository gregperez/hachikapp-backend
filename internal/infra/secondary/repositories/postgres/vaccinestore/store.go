// Package vaccinestore implements the dose port on PostgreSQL: vaccine and
// deworming doses (pet_vaccines.kind), their photo/certificate files and the
// reminders of each series. The tables keep their historical vaccine names.
package vaccinestore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/database"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	invalidTextRepresentation = "22P02"

	vaccineColumns = `v.id::text, v.pet_id::text, v.owner_id::text, v.name, v.series_key, v.applied_on,
v.period_kind, v.period_value, v.next_due_on, v.next_due_manual, v.vet_name, v.place,
v.has_photo, v.has_certificate, coalesce(v.recorded_by::text, ''), v.recorded_by_label,
v.version, v.created_at, v.updated_at, v.kind`
)

// Store persists vaccine doses, files and reminders.
type Store struct {
	db *database.PostgresPgx
}

func New(db *database.PostgresPgx) *Store {
	return &Store{db: db}
}

var _ ports.VaccinePort = (*Store)(nil)

func (s *Store) List(ctx context.Context, ownerID, petID string, kind domain.DoseKind) ([]domain.Vaccine, error) {
	rows, err := s.db.Query(ctx, `SELECT `+vaccineColumns+`
FROM public.pet_vaccines v
JOIN public.pets p ON p.id = v.pet_id
WHERE v.pet_id = $1::uuid AND p.owner_id = $2::uuid AND v.kind = $3
ORDER BY v.applied_on DESC, v.created_at DESC, v.id DESC
LIMIT $4`, petID, ownerID, string(kind.OrDefault()), domain.MaxDosesPerPetKind)
	if err != nil {
		return nil, mapErr("list vaccines", err)
	}
	defer rows.Close()
	vaccines := make([]domain.Vaccine, 0)
	for rows.Next() {
		v, err := scanVaccine(rows)
		if err != nil {
			return nil, fmt.Errorf("scan vaccine: %w", err)
		}
		vaccines = append(vaccines, v)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr("list vaccines", err)
	}
	if len(vaccines) == 0 {
		// Tell an empty list apart from an unknown or foreign pet.
		var owned bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.pets WHERE id = $1::uuid AND owner_id = $2::uuid)`,
			petID, ownerID).Scan(&owned); err != nil {
			return nil, mapErr("list vaccines", err)
		}
		if !owned {
			return nil, domain.ErrNotFound
		}
	}
	return vaccines, nil
}

func (s *Store) Get(ctx context.Context, ownerID, petID string, kind domain.DoseKind, id string) (domain.Vaccine, error) {
	v, err := scanVaccine(s.db.QueryRow(ctx, `SELECT `+vaccineColumns+`
FROM public.pet_vaccines v
JOIN public.pets p ON p.id = v.pet_id
WHERE v.id = $1::uuid AND v.pet_id = $2::uuid AND p.owner_id = $3::uuid AND v.kind = $4`, id, petID, ownerID, string(kind.OrDefault())))
	if err != nil {
		return domain.Vaccine{}, mapErr("get vaccine", err)
	}
	return v, nil
}

func (s *Store) Create(ctx context.Context, v domain.Vaccine, loc *time.Location, now time.Time) (domain.Vaccine, error) {
	var created domain.Vaccine
	kind := v.Kind.OrDefault()
	err := s.inTx(ctx, "create vaccine", func(tx database.Transaction) error {
		if err := lockPet(ctx, tx, v.OwnerID, v.PetID); err != nil {
			return err
		}
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM public.pet_vaccines WHERE pet_id = $1::uuid AND kind = $2`,
			v.PetID, string(kind)).Scan(&count); err != nil {
			return err
		}
		if count >= domain.MaxDosesPerPetKind {
			return limitErr(kind)
		}
		var err error
		created, err = scanVaccine(tx.QueryRow(ctx, `INSERT INTO public.pet_vaccines AS v (
    pet_id, owner_id, name, series_key, applied_on, period_kind, period_value,
    next_due_on, next_due_manual, vet_name, place, recorded_by, recorded_by_label, kind
) VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, NULLIF($12, '')::uuid, $13, $14)
RETURNING `+vaccineColumns,
			v.PetID, v.OwnerID, v.Name, v.SeriesKey, v.AppliedOn, string(v.PeriodKind), v.PeriodValue,
			v.NextDueOn, v.NextDueManual, v.VetName, v.Place, v.RecordedBy, v.RecordedByLabel, string(kind)))
		if err != nil {
			return err
		}
		return recomputeSeries(ctx, tx, v.PetID, kind, created.SeriesKey, loc, now)
	})
	if err != nil {
		return domain.Vaccine{}, err
	}
	return created, nil
}

func (s *Store) Update(ctx context.Context, v domain.Vaccine, expectedVersion int64, loc *time.Location, now time.Time) (domain.Vaccine, error) {
	var updated domain.Vaccine
	kind := v.Kind.OrDefault()
	err := s.inTx(ctx, "update vaccine", func(tx database.Transaction) error {
		if err := lockPet(ctx, tx, v.OwnerID, v.PetID); err != nil {
			return err
		}
		var (
			previousKey string
			version     int64
			stored      domain.Vaccine
		)
		if err := tx.QueryRow(ctx, `SELECT series_key, version, coalesce(recorded_by::text, ''), recorded_by_label
FROM public.pet_vaccines
WHERE id = $1::uuid AND pet_id = $2::uuid AND kind = $3
FOR UPDATE`, v.ID, v.PetID, string(kind)).Scan(&previousKey, &version, &stored.RecordedBy, &stored.RecordedByLabel); err != nil {
			return err
		}
		switch {
		case v.RecordedBy == "" && stored.Signed():
			return domain.ErrVaccineLocked
		case v.RecordedBy != "" && stored.RecordedBy != v.RecordedBy:
			return domain.ErrNotFound
		}
		if version != expectedVersion {
			return domain.ErrStaleVersion
		}
		var err error
		updated, err = scanVaccine(tx.QueryRow(ctx, `UPDATE public.pet_vaccines AS v SET
    name = $2, series_key = $3, applied_on = $4, period_kind = $5, period_value = $6,
    next_due_on = $7, next_due_manual = $8, vet_name = $9, place = $10, recorded_by_label = $11,
    version = v.version + 1
WHERE v.id = $1::uuid
RETURNING `+vaccineColumns,
			v.ID, v.Name, v.SeriesKey, v.AppliedOn, string(v.PeriodKind), v.PeriodValue,
			v.NextDueOn, v.NextDueManual, v.VetName, v.Place, v.RecordedByLabel))
		if err != nil {
			return err
		}
		if err := recomputeSeries(ctx, tx, v.PetID, kind, updated.SeriesKey, loc, now); err != nil {
			return err
		}
		if previousKey != updated.SeriesKey {
			return recomputeSeries(ctx, tx, v.PetID, kind, previousKey, loc, now)
		}
		return nil
	})
	if err != nil {
		return domain.Vaccine{}, err
	}
	return updated, nil
}

func (s *Store) Delete(ctx context.Context, ownerID, petID string, kind domain.DoseKind, id string, loc *time.Location, now time.Time) error {
	kind = kind.OrDefault()
	return s.inTx(ctx, "delete vaccine", func(tx database.Transaction) error {
		if err := lockPet(ctx, tx, ownerID, petID); err != nil {
			return err
		}
		var seriesKey string
		if err := tx.QueryRow(ctx, `DELETE FROM public.pet_vaccines WHERE id = $1::uuid AND pet_id = $2::uuid AND kind = $3
RETURNING series_key`, id, petID, string(kind)).Scan(&seriesKey); err != nil {
			return err
		}
		return recomputeSeries(ctx, tx, petID, kind, seriesKey, loc, now)
	})
}

// limitErr is the limit error of the dose kind.
func limitErr(kind domain.DoseKind) error {
	if kind == domain.DoseDeworming {
		return domain.ErrDewormingLimitReached
	}
	return domain.ErrVaccineLimitReached
}

// lockPet serializes every dose write of one pet and checks ownership.
// FOR NO KEY UPDATE conflicts with itself but not with the KEY SHARE locks
// taken by foreign-key inserts into other tables (tags, scans, ...).
func lockPet(ctx context.Context, tx database.DBTX, ownerID, petID string) error {
	var one int
	return tx.QueryRow(ctx, `SELECT 1 FROM public.pets WHERE id = $1::uuid AND owner_id = $2::uuid FOR NO KEY UPDATE`,
		petID, ownerID).Scan(&one)
}

// inTx runs fn in a transaction and maps its error (see mapErr).
func (s *Store) inTx(ctx context.Context, op string, fn func(tx database.Transaction) error) error {
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return fmt.Errorf("begin %s: %w", op, err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(context.WithoutCancel(ctx))
		}
	}()
	if err := fn(tx); err != nil {
		return mapErr(op, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit %s: %w", op, err)
	}
	committed = true
	return nil
}

// mapErr keeps domain errors, turns missing rows and malformed ids into
// domain.ErrNotFound and wraps anything else with the operation name.
func mapErr(op string, err error) error {
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, domain.ErrNotFound), errors.Is(err, domain.ErrStaleVersion), errors.Is(err, domain.ErrVaccineLimitReached),
		errors.Is(err, domain.ErrDewormingLimitReached), errors.Is(err, domain.ErrVaccineLocked):
		return err
	case errors.Is(err, pgx.ErrNoRows):
		return domain.ErrNotFound
	case errors.As(err, &pgErr) && pgErr.Code == invalidTextRepresentation:
		return domain.ErrNotFound
	}
	return fmt.Errorf("%s: %w", op, err)
}

func scanVaccine(row pgx.Row) (domain.Vaccine, error) {
	var (
		v                    domain.Vaccine
		periodKind, doseKind string
	)
	if err := row.Scan(&v.ID, &v.PetID, &v.OwnerID, &v.Name, &v.SeriesKey, &v.AppliedOn,
		&periodKind, &v.PeriodValue, &v.NextDueOn, &v.NextDueManual, &v.VetName, &v.Place,
		&v.HasPhoto, &v.HasCertificate, &v.RecordedBy, &v.RecordedByLabel, &v.Version, &v.CreatedAt, &v.UpdatedAt,
		&doseKind); err != nil {
		return domain.Vaccine{}, err
	}
	v.PeriodKind = domain.VaccinePeriodKind(periodKind)
	v.Kind = domain.DoseKind(doseKind)
	v.AppliedOn = v.AppliedOn.UTC()
	if v.NextDueOn != nil {
		due := v.NextDueOn.UTC()
		v.NextDueOn = &due
	}
	v.CreatedAt = v.CreatedAt.UTC()
	v.UpdatedAt = v.UpdatedAt.UTC()
	return v, nil
}
