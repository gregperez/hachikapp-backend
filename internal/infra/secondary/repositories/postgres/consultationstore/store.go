// Package consultationstore implements the consultation and history ports on
// PostgreSQL: pet_consultations, their files (pet_consultation_files) and the
// medical history timeline that merges them with the doses of pet_vaccines.
package consultationstore

import (
	"context"
	"errors"
	"fmt"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/database"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	invalidTextRepresentation = "22P02"

	consultationColumns = `c.id::text, c.pet_id::text, c.owner_id::text, c.kind, c.occurred_on,
to_char(c.occurred_time, 'HH24:MI'), c.doctor_name, c.place, c.weight_kg::float8, c.temperature_c::float8,
c.observations, c.diagnosis, c.medical_order, c.attachment_count,
coalesce(c.recorded_by::text, ''), c.recorded_by_label, c.version, c.created_at, c.updated_at`

	// timelineOrder is the order of domain.CompareHistory for one pet's consultations.
	timelineOrder = `c.occurred_on DESC, c.occurred_time DESC NULLS LAST, c.id DESC`
)

// Store persists consultations and their attachments and reads the timeline.
type Store struct {
	db *database.PostgresPgx
}

func New(db *database.PostgresPgx) *Store {
	return &Store{db: db}
}

var (
	_ ports.ConsultationPort = (*Store)(nil)
	_ ports.HistoryPort      = (*Store)(nil)
)

func (s *Store) List(ctx context.Context, ownerID, petID string) ([]domain.Consultation, error) {
	var consultations []domain.Consultation
	err := s.read(ctx, "list consultations", func(tx database.Transaction) error {
		rows, err := tx.Query(ctx, `SELECT `+consultationColumns+`
FROM public.pet_consultations c
JOIN public.pets p ON p.id = c.pet_id
WHERE c.pet_id = $1::uuid AND p.owner_id = $2::uuid
ORDER BY `+timelineOrder+`
LIMIT $3`, petID, ownerID, domain.MaxConsultationsPerPet)
		if err != nil {
			return err
		}
		consultations = make([]domain.Consultation, 0)
		err = collect(rows, func(row pgx.Rows) error {
			c, err := scanConsultation(row)
			if err != nil {
				return fmt.Errorf("scan consultation: %w", err)
			}
			consultations = append(consultations, c)
			return nil
		})
		if err != nil {
			return err
		}
		if len(consultations) == 0 {
			// Tell an empty list apart from an unknown or foreign pet.
			return checkOwned(ctx, tx, ownerID, petID)
		}
		return loadAttachments(ctx, tx, consultations)
	})
	if err != nil {
		return nil, err
	}
	return consultations, nil
}

func (s *Store) Get(ctx context.Context, ownerID, petID, id string) (domain.Consultation, error) {
	var c domain.Consultation
	err := s.read(ctx, "get consultation", func(tx database.Transaction) error {
		var err error
		c, err = scanConsultation(tx.QueryRow(ctx, `SELECT `+consultationColumns+`
FROM public.pet_consultations c
JOIN public.pets p ON p.id = c.pet_id
WHERE c.id = $1::uuid AND c.pet_id = $2::uuid AND p.owner_id = $3::uuid`, id, petID, ownerID))
		if err != nil {
			return err
		}
		one := []domain.Consultation{c}
		err = loadAttachments(ctx, tx, one)
		c = one[0]
		return err
	})
	if err != nil {
		return domain.Consultation{}, err
	}
	return c, nil
}

func (s *Store) Create(ctx context.Context, c domain.Consultation) (domain.Consultation, error) {
	var created domain.Consultation
	err := s.inTx(ctx, "create consultation", func(tx database.Transaction) error {
		if err := lockPet(ctx, tx, c.OwnerID, c.PetID); err != nil {
			return err
		}
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM public.pet_consultations WHERE pet_id = $1::uuid`, c.PetID).Scan(&count); err != nil {
			return err
		}
		if count >= domain.MaxConsultationsPerPet {
			return domain.ErrConsultationLimitReached
		}
		var err error
		created, err = scanConsultation(tx.QueryRow(ctx, `INSERT INTO public.pet_consultations AS c (
    pet_id, owner_id, kind, occurred_on, occurred_time, doctor_name, place, weight_kg, temperature_c,
    observations, diagnosis, medical_order, recorded_by, recorded_by_label
) VALUES ($1::uuid, $2::uuid, $3, $4, $5::time, $6, $7, $8, $9, $10, $11, $12, NULLIF($13, '')::uuid, $14)
RETURNING `+consultationColumns,
			c.PetID, c.OwnerID, string(c.Kind), c.OccurredOn, c.OccurredTime, c.DoctorName, c.Place, c.WeightKg, c.TemperatureC,
			c.Observations, c.Diagnosis, c.MedicalOrder, c.RecordedBy, c.RecordedByLabel))
		return err
	})
	if err != nil {
		return domain.Consultation{}, err
	}
	return created, nil
}

func (s *Store) Update(ctx context.Context, c domain.Consultation, expectedVersion int64) (domain.Consultation, error) {
	var updated domain.Consultation
	err := s.inTx(ctx, "update consultation", func(tx database.Transaction) error {
		if err := lockPet(ctx, tx, c.OwnerID, c.PetID); err != nil {
			return err
		}
		var (
			version int64
			stored  domain.Consultation
		)
		if err := tx.QueryRow(ctx, `SELECT version, coalesce(recorded_by::text, ''), recorded_by_label
FROM public.pet_consultations
WHERE id = $1::uuid AND pet_id = $2::uuid
FOR UPDATE`, c.ID, c.PetID).Scan(&version, &stored.RecordedBy, &stored.RecordedByLabel); err != nil {
			return err
		}
		switch {
		case c.RecordedBy == "" && stored.Signed():
			return domain.ErrConsultationLocked
		case c.RecordedBy != "" && stored.RecordedBy != c.RecordedBy:
			return domain.ErrNotFound
		}
		if version != expectedVersion {
			return domain.ErrStaleVersion
		}
		var err error
		updated, err = scanConsultation(tx.QueryRow(ctx, `UPDATE public.pet_consultations AS c SET
    kind = $2, occurred_on = $3, occurred_time = $4::time, doctor_name = $5, place = $6,
    weight_kg = $7, temperature_c = $8, observations = $9, diagnosis = $10, medical_order = $11,
    version = c.version + 1
WHERE c.id = $1::uuid
RETURNING `+consultationColumns,
			c.ID, string(c.Kind), c.OccurredOn, c.OccurredTime, c.DoctorName, c.Place,
			c.WeightKg, c.TemperatureC, c.Observations, c.Diagnosis, c.MedicalOrder))
		if err != nil {
			return err
		}
		// The pet lock keeps the files still until the commit.
		one := []domain.Consultation{updated}
		err = loadAttachments(ctx, tx, one)
		updated = one[0]
		return err
	})
	if err != nil {
		return domain.Consultation{}, err
	}
	return updated, nil
}

func (s *Store) Delete(ctx context.Context, ownerID, petID, id string) error {
	return s.inTx(ctx, "delete consultation", func(tx database.Transaction) error {
		if err := lockPet(ctx, tx, ownerID, petID); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM public.pet_consultations WHERE id = $1::uuid AND pet_id = $2::uuid`, id, petID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrNotFound
		}
		return nil
	})
}

// lockPet serializes every consultation write of one pet and checks
// ownership, like the dose store. FOR NO KEY UPDATE conflicts with itself but
// not with the KEY SHARE locks taken by foreign-key inserts into other tables.
func lockPet(ctx context.Context, tx database.DBTX, ownerID, petID string) error {
	var one int
	return tx.QueryRow(ctx, `SELECT 1 FROM public.pets WHERE id = $1::uuid AND owner_id = $2::uuid FOR NO KEY UPDATE`,
		petID, ownerID).Scan(&one)
}

// checkOwned returns domain.ErrNotFound unless the pet belongs to the owner.
func checkOwned(ctx context.Context, db database.DBTX, ownerID, petID string) error {
	var owned bool
	if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.pets WHERE id = $1::uuid AND owner_id = $2::uuid)`,
		petID, ownerID).Scan(&owned); err != nil {
		return err
	}
	if !owned {
		return domain.ErrNotFound
	}
	return nil
}

// read runs fn in a read-only REPEATABLE READ transaction, so a consultation
// and its attachments come from one snapshot.
func (s *Store) read(ctx context.Context, op string, fn func(tx database.Transaction) error) error {
	return s.inTx(ctx, op, func(tx database.Transaction) error {
		if _, err := tx.Exec(ctx, `SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY`); err != nil {
			return err
		}
		return fn(tx)
	})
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
	case errors.Is(err, domain.ErrNotFound), errors.Is(err, domain.ErrStaleVersion),
		errors.Is(err, domain.ErrConsultationLimitReached), errors.Is(err, domain.ErrAttachmentLimitReached),
		errors.Is(err, domain.ErrConsultationLocked):
		return err
	case errors.Is(err, pgx.ErrNoRows):
		return domain.ErrNotFound
	case errors.As(err, &pgErr) && pgErr.Code == invalidTextRepresentation:
		return domain.ErrNotFound
	}
	return fmt.Errorf("%s: %w", op, err)
}

func scanConsultation(row pgx.Row) (domain.Consultation, error) {
	var (
		c    domain.Consultation
		kind string
	)
	if err := row.Scan(&c.ID, &c.PetID, &c.OwnerID, &kind, &c.OccurredOn, &c.OccurredTime, &c.DoctorName, &c.Place,
		&c.WeightKg, &c.TemperatureC, &c.Observations, &c.Diagnosis, &c.MedicalOrder, &c.AttachmentCount,
		&c.RecordedBy, &c.RecordedByLabel, &c.Version, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return domain.Consultation{}, err
	}
	c.Kind = domain.ConsultationKind(kind)
	c.Attachments = []domain.ConsultationAttachment{}
	c.OccurredOn = c.OccurredOn.UTC()
	c.CreatedAt = c.CreatedAt.UTC()
	c.UpdatedAt = c.UpdatedAt.UTC()
	return c, nil
}
