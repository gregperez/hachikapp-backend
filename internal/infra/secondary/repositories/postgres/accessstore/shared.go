package accessstore

import (
	"context"
	"fmt"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/database"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/notifystore"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/petstore"
)

const commentColumns = `id::text, pet_id::text, walker_id::text, walker_name, body, created_at`

var _ ports.SharedPort = (*Store)(nil)

func (s *Store) SharedPet(ctx context.Context, userID, petID string, kind domain.AccountType) (domain.Pet, error) {
	pet, err := petstore.ScanRow(s.db.QueryRow(ctx, `SELECT `+petstore.Columns+`
FROM public.pets
WHERE id = $2::uuid AND EXISTS (
    SELECT 1 FROM public.pet_access a
    WHERE a.pet_id = pets.id AND a.user_id = $1::uuid AND a.kind = $3 AND a.status = 'active')`,
		userID, petID, string(kind)))
	if err != nil {
		return domain.Pet{}, mapErr("get shared pet", err)
	}
	return pet, nil
}

// AddWalkerComment locks the walker's active access row, so concurrent
// comments of the same (walker, pet) are counted one after another and the
// daily limit holds.
func (s *Store) AddWalkerComment(ctx context.Context, c domain.WalkerComment, dayStart time.Time, perDay int, notify ports.CommentNotice) (domain.WalkerComment, error) {
	if c.WalkerID == nil {
		return domain.WalkerComment{}, domain.ErrNotFound
	}
	var stored domain.WalkerComment
	err := s.inTx(ctx, "add walker comment", func(tx database.Transaction) error {
		var ownerID, petName string
		if err := tx.QueryRow(ctx, `SELECT p.owner_id::text, p.name
FROM public.pet_access a JOIN public.pets p ON p.id = a.pet_id
WHERE a.user_id = $1::uuid AND a.pet_id = $2::uuid AND a.kind = 'walker' AND a.status = 'active'
FOR UPDATE OF a`, *c.WalkerID, c.PetID).Scan(&ownerID, &petName); err != nil {
			return mapErr("lock walker access", err)
		}
		var today int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM public.pet_walker_comments
WHERE walker_id = $1::uuid AND pet_id = $2::uuid AND created_at >= $3`, *c.WalkerID, c.PetID, dayStart).Scan(&today); err != nil {
			return fmt.Errorf("count walker comments: %w", err)
		}
		if today >= perDay {
			return domain.ErrCommentLimit
		}
		var err error
		stored, err = scanComment(tx.QueryRow(ctx, `INSERT INTO public.pet_walker_comments (pet_id, walker_id, walker_name, body, created_at)
VALUES ($1::uuid, $2::uuid, $3, $4, $5)
RETURNING `+commentColumns, c.PetID, *c.WalkerID, c.WalkerName, c.Body, c.CreatedAt))
		if err != nil {
			return mapErr("insert walker comment", err)
		}
		if notify == nil {
			return nil
		}
		draft := notify(stored, ownerID, petName)
		if draft == nil {
			return nil
		}
		if err := notifystore.InsertEvent(ctx, tx, *draft, "", "", c.CreatedAt); err != nil {
			return fmt.Errorf("notify walker comment: %w", err)
		}
		return nil
	})
	if err != nil {
		return domain.WalkerComment{}, err
	}
	return stored, nil
}

func (s *Store) ListWalkerComments(ctx context.Context, petID string, since time.Time, limit int) ([]domain.WalkerComment, error) {
	rows, err := s.db.Query(ctx, `SELECT `+commentColumns+`
FROM public.pet_walker_comments
WHERE pet_id = $1::uuid AND created_at >= $2
ORDER BY created_at DESC, id DESC
LIMIT $3`, petID, since, limit)
	if err != nil {
		return nil, mapErr("list walker comments", err)
	}
	defer rows.Close()
	list := make([]domain.WalkerComment, 0)
	for rows.Next() {
		c, err := scanComment(rows)
		if err != nil {
			return nil, fmt.Errorf("scan walker comment: %w", err)
		}
		list = append(list, c)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr("list walker comments", err)
	}
	return list, nil
}

func scanComment(row interface{ Scan(dest ...any) error }) (domain.WalkerComment, error) {
	var c domain.WalkerComment
	if err := row.Scan(&c.ID, &c.PetID, &c.WalkerID, &c.WalkerName, &c.Body, &c.CreatedAt); err != nil {
		return domain.WalkerComment{}, err
	}
	c.CreatedAt = c.CreatedAt.UTC()
	return c, nil
}
