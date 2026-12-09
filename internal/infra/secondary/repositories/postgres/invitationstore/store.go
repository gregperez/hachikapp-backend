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
		// The user row lock orders this against Accept and RevokeOpen.
		active, password, err := lockUser(ctx, tx, userID)
		if err != nil {
			return err
		}
		var invited, accepted, revoked, pendingEmail bool
		if err := tx.QueryRow(ctx, `SELECT count(*) > 0, count(used_at) > 0, count(revoked_at) > 0,
  EXISTS (SELECT 1 FROM public.user_profiles WHERE user_id = $1::uuid AND signup_state = $2)
FROM public.account_invitations WHERE user_id = $1::uuid`, userID, string(domain.SignupPendingEmail)).
			Scan(&invited, &accepted, &revoked, &pendingEmail); err != nil {
			return fmt.Errorf("check invitations: %w", err)
		}
		switch {
		case active:
			return nil
		case pendingEmail:
			// Self-registered, email not verified yet: the walker gets the
			// access and sees it once verified; no invitation link.
			return nil
		case password != UnusablePassword || accepted || revoked:
			// Inactive for another reason than a pending invitation.
			return domain.ErrInvitedAccountDisabled
		case !invited:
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

// RevokeOpen revokes every unaccepted invitation of userID, expired or not.
func (s *Store) RevokeOpen(ctx context.Context, userID string, now time.Time) error {
	err := s.inTx(ctx, "revoke invitations", func(tx database.Transaction) error {
		if _, _, err := lockUser(ctx, tx, userID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE public.account_invitations SET revoked_at = $2
WHERE user_id = $1::uuid AND used_at IS NULL AND revoked_at IS NULL`, userID, now); err != nil {
			return fmt.Errorf("revoke invitations: %w", err)
		}
		return nil
	})
	if errors.Is(err, domain.ErrNotFound) {
		// No such account: nothing to revoke.
		return nil
	}
	return err
}

func (s *Store) FindValid(ctx context.Context, tokenHash string, now time.Time) (domain.Invitation, error) {
	var inv domain.Invitation
	err := s.db.QueryRow(ctx, `SELECT u.id::text, u.name, u.email
FROM public.account_invitations i
JOIN public.users u ON u.id = i.user_id
WHERE i.token_hash = $1 AND i.used_at IS NULL AND i.revoked_at IS NULL AND i.expires_at > $2
  AND NOT u.active AND u.password = $3`, tokenHash, now, UnusablePassword).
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
		if _, _, err := lockUser(ctx, tx, userID); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return domain.ErrInvitationInvalid
			}
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE public.account_invitations SET used_at = $2
WHERE token_hash = $1 AND used_at IS NULL AND revoked_at IS NULL AND expires_at > $2`, tokenHash, now)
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
		// Only a pending invited account (inactive, unusable password) is
		// activated: a real password is never overwritten and an account an
		// administrator deactivated stays deactivated. Otherwise the whole
		// transaction, token use included, rolls back.
		set, err := tx.Exec(ctx, `UPDATE public.users SET password = $2, active = true
WHERE id = $1::uuid AND NOT active AND password = $3`, userID, passwordHash, UnusablePassword)
		if err != nil {
			return fmt.Errorf("set invited password: %w", err)
		}
		if set.RowsAffected() != 1 {
			return domain.ErrInvitationInvalid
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

// lockUser locks the user row and returns its active flag and stored
// password (hash or UnusablePassword).
func lockUser(ctx context.Context, tx database.Transaction, userID string) (active bool, password string, err error) {
	err = tx.QueryRow(ctx, `SELECT coalesce(active, true), password FROM public.users WHERE id = $1::uuid FOR UPDATE`, userID).
		Scan(&active, &password)
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows), errors.As(err, &pgErr) && pgErr.Code == "22P02":
		return false, "", domain.ErrNotFound
	case err != nil:
		return false, "", fmt.Errorf("lock user: %w", err)
	}
	return active, password, nil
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
