package consultationstore

import (
	"context"
	"fmt"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/database"
	"github.com/jackc/pgx/v5"
)

func (s *Store) PutAttachment(ctx context.Context, ownerID, petID, id string, a domain.ConsultationAttachment) (domain.ConsultationAttachment, error) {
	stored := a
	err := s.inTx(ctx, "put consultation attachment", func(tx database.Transaction) error {
		count, err := lockConsultation(ctx, tx, ownerID, petID, id)
		if err != nil {
			return err
		}
		if count >= domain.MaxAttachmentsPerConsultation {
			return domain.ErrAttachmentLimitReached
		}
		if err := tx.QueryRow(ctx, `INSERT INTO public.pet_consultation_files (consultation_id, content_type, filename, data)
VALUES ($1::uuid, $2, $3, $4)
RETURNING id::text, consultation_id::text, created_at`, id, a.ContentType, a.Filename, a.Data).
			Scan(&stored.ID, &stored.ConsultationID, &stored.CreatedAt); err != nil {
			return err
		}
		return addAttachmentCount(ctx, tx, id, 1)
	})
	if err != nil {
		return domain.ConsultationAttachment{}, err
	}
	stored.CreatedAt = stored.CreatedAt.UTC()
	return stored, nil
}

func (s *Store) GetAttachment(ctx context.Context, ownerID, petID, id, aid string) (domain.ConsultationAttachment, error) {
	var a domain.ConsultationAttachment
	err := s.db.QueryRow(ctx, `SELECT f.id::text, f.consultation_id::text, f.content_type, f.filename, f.data, f.created_at
FROM public.pet_consultation_files f
JOIN public.pet_consultations c ON c.id = f.consultation_id
JOIN public.pets p ON p.id = c.pet_id
WHERE f.id = $1::uuid AND f.consultation_id = $2::uuid AND c.pet_id = $3::uuid AND p.owner_id = $4::uuid`,
		aid, id, petID, ownerID).Scan(&a.ID, &a.ConsultationID, &a.ContentType, &a.Filename, &a.Data, &a.CreatedAt)
	if err != nil {
		return domain.ConsultationAttachment{}, mapErr("get consultation attachment", err)
	}
	a.CreatedAt = a.CreatedAt.UTC()
	return a, nil
}

func (s *Store) DeleteAttachment(ctx context.Context, ownerID, petID, id, aid string) error {
	return s.inTx(ctx, "delete consultation attachment", func(tx database.Transaction) error {
		if _, err := lockConsultation(ctx, tx, ownerID, petID, id); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM public.pet_consultation_files WHERE id = $1::uuid AND consultation_id = $2::uuid`, aid, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrNotFound
		}
		return addAttachmentCount(ctx, tx, id, -1)
	})
}

// lockConsultation locks the pet (like every consultation write) and the
// consultation row, checking it belongs to the owner's pet, and returns its
// attachment count so the limit check and the file change are atomic.
func lockConsultation(ctx context.Context, tx database.DBTX, ownerID, petID, id string) (int, error) {
	if err := lockPet(ctx, tx, ownerID, petID); err != nil {
		return 0, err
	}
	var count int
	err := tx.QueryRow(ctx, `SELECT attachment_count FROM public.pet_consultations
WHERE id = $1::uuid AND pet_id = $2::uuid
FOR UPDATE`, id, petID).Scan(&count)
	return count, err
}

// addAttachmentCount moves attachment_count by delta without changing the
// consultation version.
func addAttachmentCount(ctx context.Context, tx database.DBTX, id string, delta int) error {
	_, err := tx.Exec(ctx, `UPDATE public.pet_consultations SET attachment_count = attachment_count + $2 WHERE id = $1::uuid`, id, delta)
	return err
}

// loadAttachments fills the Attachments of consultations (sharing their
// backing arrays, so the callers' elements change) with the metadata of
// their files in upload order, in one query.
func loadAttachments(ctx context.Context, tx database.DBTX, consultations []domain.Consultation) error {
	if len(consultations) == 0 {
		return nil
	}
	index := make(map[string]int, len(consultations))
	ids := make([]string, 0, len(consultations))
	for i := range consultations {
		consultations[i].Attachments = []domain.ConsultationAttachment{}
		index[consultations[i].ID] = i
		ids = append(ids, consultations[i].ID)
	}
	rows, err := tx.Query(ctx, `SELECT f.id::text, f.consultation_id::text, f.content_type, f.filename, f.created_at
FROM public.pet_consultation_files f
WHERE f.consultation_id = ANY($1::uuid[])
ORDER BY f.created_at, f.id`, ids)
	if err != nil {
		return err
	}
	return collect(rows, func(row pgx.Rows) error {
		var a domain.ConsultationAttachment
		if err := row.Scan(&a.ID, &a.ConsultationID, &a.ContentType, &a.Filename, &a.CreatedAt); err != nil {
			return fmt.Errorf("scan consultation attachment: %w", err)
		}
		a.CreatedAt = a.CreatedAt.UTC()
		c := &consultations[index[a.ConsultationID]]
		c.Attachments = append(c.Attachments, a)
		return nil
	})
}
