// Package invitationstore implements ports.InvitationPort on PostgreSQL:
// walker accounts created by invitation and their single-use tokens.
package invitationstore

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

const uniqueViolation = "23505"

// UnusablePassword is stored as the password of an invited account until the
// invitation is accepted. It is not a password hash, so no password matches it.
const UnusablePassword = "!invited"

// Store persists invited walker accounts and invitation tokens.
type Store struct {
	db *database.PostgresPgx
}

func New(db *database.PostgresPgx) *Store {
	return &Store{db: db}
}

var _ ports.InvitationPort = (*Store)(nil)

func (s *Store) CreateWalker(ctx context.Context, name, email, tokenHash string, expiresAt time.Time) (string, error) {
	var id string
	err := s.inTx(ctx, "create invited walker", func(tx database.Transaction) error {
		err := tx.QueryRow(ctx, `INSERT INTO public.users (name, email, password, is_admin, active)
VALUES ($1, $2, $3, false, false) RETURNING id::text`, name, email, UnusablePassword).Scan(&id)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
			return domain.ErrConflict
		}
		if err != nil {
			return fmt.Errorf("insert invited user: %w", err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO public.user_profiles (user_id, account_type)
VALUES ($1::uuid, 'walker')`, id); err != nil {
			return fmt.Errorf("insert walker profile: %w", err)
		}
		return insertInvitation(ctx, tx, id, tokenHash, expiresAt)
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

func (s *Store) RenewPending(ctx context.Context, userID, tokenHash string, expiresAt, now time.Time) (bool, error) {
	renewed := false
	err := s.inTx(ctx, "renew invitation", func(tx database.Transaction) error {
		// The user row lock orders this against Accept (which takes it first too).
		if err := lockUser(ctx, tx, userID); err != nil {
			return err
		}
		var invited, accepted bool
		if err := tx.QueryRow(ctx, `SELECT count(*) > 0, count(used_at) > 0
FROM public.account_invitations WHERE user_id = $1::uuid`, userID).Scan(&invited, &accepted); err != nil {
			return fmt.Errorf("check invitations: %w", err)
		}
		if !invited || accepted {
			return nil
		}
		if err := expireOpen(ctx, tx, userID, now); err != nil {
			return err
		}
		if err := insertInvitation(ctx, tx, userID, tokenHash, expiresAt); err != nil {
			return err
		}
		renewed = true
		return nil
	})
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	return renewed, err
}

func (s *Store) FindValid(ctx context.Context, tokenHash string, now time.Time) (domain.Invitation, error) {
	var inv domain.Invitation
	err := s.db.QueryRow(ctx, `SELECT u.id::text, u.name, u.email
FROM public.account_invitations i
JOIN public.users u ON u.id = i.user_id
WHERE i.token_hash = $1 AND i.used_at IS NULL AND i.expires_at > $2`, tokenHash, now).
		Scan(&inv.UserID, &inv.Name, &inv.Email)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Invitation{}, domain.ErrInvitationInvalid
	}
	if err != nil {
		return domain.Invitation{}, fmt.Errorf("find invitation: %w", err)
	}
	return inv, nil
}

func (s *Store) Accept(ctx context.Context, tokenHash, passwordHash string, now time.Time) (string, error) {
	var userID string
	err := s.inTx(ctx, "accept invitation", func(tx database.Transaction) error {
		err := tx.QueryRow(ctx, `SELECT user_id::text FROM public.account_invitations WHERE token_hash = $1`, tokenHash).Scan(&userID)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrInvitationInvalid
		}
		if err != nil {
			return fmt.Errorf("find invitation: %w", err)
		}
		if err := lockUser(ctx, tx, userID); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return domain.ErrInvitationInvalid
			}
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE public.account_invitations SET used_at = $2
WHERE token_hash = $1 AND used_at IS NULL AND expires_at > $2`, tokenHash, now)
		if err != nil {
			return fmt.Errorf("use invitation: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return domain.ErrInvitationInvalid
		}
		// Any other link sent to this walker stops working with the first use.
		if err := expireOpen(ctx, tx, userID, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE public.users SET password = $2, active = true WHERE id = $1::uuid`,
			userID, passwordHash); err != nil {
			return fmt.Errorf("set invited password: %w", err)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return userID, nil
}

func insertInvitation(ctx context.Context, tx database.Transaction, userID, tokenHash string, expiresAt time.Time) error {
	if _, err := tx.Exec(ctx, `INSERT INTO public.account_invitations (user_id, token_hash, expires_at)
VALUES ($1::uuid, $2, $3)`, userID, tokenHash, expiresAt); err != nil {
		return fmt.Errorf("insert invitation: %w", err)
	}
	return nil
}

// expireOpen makes the unused invitations of userID expire at now. used_at
// stays NULL so it keeps meaning "accepted".
func expireOpen(ctx context.Context, tx database.Transaction, userID string, now time.Time) error {
	if _, err := tx.Exec(ctx, `UPDATE public.account_invitations SET expires_at = $2
WHERE user_id = $1::uuid AND used_at IS NULL AND expires_at > $2`, userID, now); err != nil {
		return fmt.Errorf("expire invitations: %w", err)
	}
	return nil
}

func lockUser(ctx context.Context, tx database.Transaction, userID string) error {
	var id string
	err := tx.QueryRow(ctx, `SELECT id::text FROM public.users WHERE id = $1::uuid FOR UPDATE`, userID).Scan(&id)
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows), errors.As(err, &pgErr) && pgErr.Code == "22P02":
		return domain.ErrNotFound
	case err != nil:
		return fmt.Errorf("lock user: %w", err)
	}
	return nil
}

func (s *Store) inTx(ctx context.Context, what string, fn func(tx database.Transaction) error) error {
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return fmt.Errorf("begin %s: %w", what, err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(context.WithoutCancel(ctx))
		}
	}()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit %s: %w", what, err)
	}
	committed = true
	return nil
}
