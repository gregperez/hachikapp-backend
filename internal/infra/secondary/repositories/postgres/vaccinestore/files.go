package vaccinestore

import (
	"context"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/database"
)

func (s *Store) PutFile(ctx context.Context, ownerID, petID string, doseKind domain.DoseKind, id string, f domain.VaccineFile) error {
	updatedAt := f.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	return s.inTx(ctx, "put vaccine file", func(tx database.Transaction) error {
		if err := lockVaccine(ctx, tx, ownerID, petID, doseKind, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO public.pet_vaccine_files (vaccine_id, kind, content_type, filename, data, updated_at)
VALUES ($1::uuid, $2, $3, $4, $5, $6)
ON CONFLICT (vaccine_id, kind) DO UPDATE
SET content_type = EXCLUDED.content_type,
    filename = EXCLUDED.filename,
    data = EXCLUDED.data,
    updated_at = EXCLUDED.updated_at`, id, string(f.Kind), f.ContentType, f.Filename, f.Data, updatedAt); err != nil {
			return err
		}
		return setFileFlag(ctx, tx, id, f.Kind, true)
	})
}

func (s *Store) GetFile(ctx context.Context, ownerID, petID string, doseKind domain.DoseKind, id string, kind domain.VaccineFileKind) (domain.VaccineFile, error) {
	file := domain.VaccineFile{Kind: kind}
	err := s.db.QueryRow(ctx, `SELECT f.content_type, f.filename, f.data, f.updated_at
FROM public.pet_vaccine_files f
JOIN public.pet_vaccines v ON v.id = f.vaccine_id
JOIN public.pets p ON p.id = v.pet_id
WHERE f.vaccine_id = $1::uuid AND f.kind = $2 AND v.pet_id = $3::uuid AND p.owner_id = $4::uuid AND v.kind = $5`,
		id, string(kind), petID, ownerID, string(doseKind.OrDefault())).Scan(&file.ContentType, &file.Filename, &file.Data, &file.UpdatedAt)
	if err != nil {
		return domain.VaccineFile{}, mapErr("get vaccine file", err)
	}
	file.UpdatedAt = file.UpdatedAt.UTC()
	return file, nil
}

func (s *Store) DeleteFile(ctx context.Context, ownerID, petID string, doseKind domain.DoseKind, id string, kind domain.VaccineFileKind) error {
	return s.inTx(ctx, "delete vaccine file", func(tx database.Transaction) error {
		if err := lockVaccine(ctx, tx, ownerID, petID, doseKind, id); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM public.pet_vaccine_files WHERE vaccine_id = $1::uuid AND kind = $2`, id, string(kind))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrNotFound
		}
		return setFileFlag(ctx, tx, id, kind, false)
	})
}

// lockVaccine checks the dose is of that kind and belongs to the owner's pet,
// and locks its row so the file and its flag change together.
func lockVaccine(ctx context.Context, tx database.DBTX, ownerID, petID string, doseKind domain.DoseKind, id string) error {
	var one int
	return tx.QueryRow(ctx, `SELECT 1 FROM public.pet_vaccines v
JOIN public.pets p ON p.id = v.pet_id
WHERE v.id = $1::uuid AND v.pet_id = $2::uuid AND p.owner_id = $3::uuid AND v.kind = $4
FOR UPDATE OF v`, id, petID, ownerID, string(doseKind.OrDefault())).Scan(&one)
}

// setFileFlag updates has_photo or has_certificate without changing the dose version.
func setFileFlag(ctx context.Context, tx database.DBTX, id string, kind domain.VaccineFileKind, present bool) error {
	_, err := tx.Exec(ctx, `UPDATE public.pet_vaccines SET
    has_photo = CASE WHEN $2 = 'photo' THEN $3 ELSE has_photo END,
    has_certificate = CASE WHEN $2 = 'certificate' THEN $3 ELSE has_certificate END
WHERE id = $1::uuid`, id, string(kind), present)
	return err
}
