// Package accounttokenstore implements ports.AccountTokenPort on PostgreSQL:
// self-registered accounts and their single-use email verification and
// password reset tokens.
package accounttokenstore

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
	uniqueViolation           = "23505"
	invalidTextRepresentation = "22P02"
)

// SessionRevoker revokes every refresh session of a user inside a
// transaction (refreshstore.Store).
type SessionRevoker interface {
	RevokeUserTx(ctx context.Context, tx database.Transaction, userID string) error
}

// Store persists self-registered accounts and account tokens.
type Store struct {
	db       *database.PostgresPgx
	sessions SessionRevoker
}

// New builds the store. sessions closes the refresh sessions of an account
// whose password is reset; without it ResetPassword fails.
func New(db *database.PostgresPgx, sessions SessionRevoker) *Store {
	return &Store{db: db, sessions: sessions}
}

var _ ports.AccountTokenPort = (*Store)(nil)

func (s *Store) CreateSelfRegistered(ctx context.Context, name, email, passwordHash string, accountType domain.AccountType,
	professionalName, clinic, tokenHash string, expiresAt time.Time) (string, error) {
	var id string
	err := s.inTx(ctx, "create self-registered account", func(tx database.Transaction) error {
		if err := lockSignupEmail(ctx, tx, email); err != nil {
			return err
		}
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.users WHERE lower(email) = lower($1))`, email).Scan(&taken); err != nil {
			return fmt.Errorf("check email: %w", err)
		}
		if taken {
			return domain.ErrConflict
		}
		var err error
		id, err = insertSelfRegistered(ctx, tx, name, email, passwordHash, accountType, professionalName, clinic, tokenHash, expiresAt)
		return err
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

func (s *Store) ReplacePendingSignup(ctx context.Context, r ports.SignupReplacement) (ports.ReplacedSignup, error) {
	out := ports.ReplacedSignup{UserID: r.UserID}
	var email string
	if err := s.db.QueryRow(ctx, `SELECT email FROM public.users WHERE id = $1::uuid`, r.UserID).Scan(&email); err != nil {
		if errors.Is(err, pgx.ErrNoRows) || isInvalidID(err) {
			return out, nil
		}
		return ports.ReplacedSignup{}, fmt.Errorf("find pending account: %w", err)
	}
	err := s.inTx(ctx, "replace pending signup", func(tx database.Transaction) error {
		// Same order as CreateSelfRegistered (email lock, then user), so a
		// concurrent signup of the email waits for this one.
		if err := lockSignupEmail(ctx, tx, email); err != nil {
			return err
		}
		if err := lockUser(ctx, tx, r.UserID); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return nil
			}
			return err
		}
		var pending, stale bool
		err := tx.QueryRow(ctx, `SELECT coalesce(p.signup_state = $2 AND NOT coalesce(u.active, true), false),
  coalesce(u.created_at < $3, false)
FROM public.users u LEFT JOIN public.user_profiles p ON p.user_id = u.id WHERE u.id = $1::uuid`,
			r.UserID, string(domain.SignupPendingEmail), r.StaleBefore).Scan(&pending, &stale)
		if err != nil {
			return fmt.Errorf("check pending account: %w", err)
		}
		if !pending {
			return nil
		}
		out.Replaced = true
		if stale {
			// Waited too long for its verification: the email is free again.
			if _, err := tx.Exec(ctx, `DELETE FROM public.users WHERE id = $1::uuid`, r.UserID); err != nil {
				return fmt.Errorf("delete stale pending account: %w", err)
			}
			id, err := insertSelfRegistered(ctx, tx, r.Name, email, r.PasswordHash, r.AccountType,
				r.ProfessionalName, r.Clinic, r.TokenHash, r.ExpiresAt)
			if err != nil {
				return err
			}
			out.UserID, out.Recreated, out.TokenIssued = id, true, true
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE public.users SET name = $2, password = $3 WHERE id = $1::uuid`,
			r.UserID, r.Name, r.PasswordHash); err != nil {
			return fmt.Errorf("replace pending user: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE public.user_profiles
SET account_type = $2, professional_name = $3, clinic = $4, verified_at = NULL, verified_by = NULL
WHERE user_id = $1::uuid`, r.UserID, string(r.AccountType), r.ProfessionalName, r.Clinic); err != nil {
			return fmt.Errorf("replace pending profile: %w", err)
		}
		if !r.IssueToken {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE public.account_tokens SET revoked_at = $3
WHERE user_id = $1::uuid AND purpose = $2 AND used_at IS NULL AND revoked_at IS NULL`,
			r.UserID, string(domain.TokenVerifyEmail), r.Now); err != nil {
			return fmt.Errorf("revoke verify tokens: %w", err)
		}
		if err := insertToken(ctx, tx, r.UserID, domain.TokenVerifyEmail, r.TokenHash, r.ExpiresAt); err != nil {
			return err
		}
		out.TokenIssued = true
		return nil
	})
	if err != nil {
		return ports.ReplacedSignup{}, err
	}
	return out, nil
}

// lockSignupEmail serializes the signups of one lower-cased email (users.email
// is unique but case-sensitive), so an existence check holds until commit.
func lockSignupEmail(ctx context.Context, tx database.Transaction, email string) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('signup:' || lower($1), 0))`, email); err != nil {
		return fmt.Errorf("lock signup email: %w", err)
	}
	return nil
}

// insertSelfRegistered inserts an inactive user, its pending_email profile
// and its verify_email token, and returns the user id.
func insertSelfRegistered(ctx context.Context, tx database.Transaction, name, email, passwordHash string,
	accountType domain.AccountType, professionalName, clinic, tokenHash string, expiresAt time.Time) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `INSERT INTO public.users (name, email, password, is_admin, active)
VALUES ($1, $2, $3, false, false) RETURNING id::text`, name, email, passwordHash).Scan(&id)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
		return "", domain.ErrConflict
	}
	if err != nil {
		return "", fmt.Errorf("insert self-registered user: %w", err)
	}
	// verified_at stays NULL: a self-registered vet waits for an administrator.
	if _, err := tx.Exec(ctx, `INSERT INTO public.user_profiles (user_id, account_type, professional_name, clinic, signup_state)
VALUES ($1::uuid, $2, $3, $4, $5)`, id, string(accountType), professionalName, clinic, string(domain.SignupPendingEmail)); err != nil {
		return "", fmt.Errorf("insert self-registered profile: %w", err)
	}
	if err := insertToken(ctx, tx, id, domain.TokenVerifyEmail, tokenHash, expiresAt); err != nil {
		return "", err
	}
	return id, nil
}

func (s *Store) IssueToken(ctx context.Context, userID string, purpose domain.AccountTokenPurpose, tokenHash string, expiresAt, now time.Time) error {
	return s.inTx(ctx, "issue account token", func(tx database.Transaction) error {
		// The user row lock orders concurrent issues for the same user, so at
		// most one token per purpose stays open.
		if err := lockUser(ctx, tx, userID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE public.account_tokens SET revoked_at = $3
WHERE user_id = $1::uuid AND purpose = $2 AND used_at IS NULL AND revoked_at IS NULL`, userID, string(purpose), now); err != nil {
			return fmt.Errorf("revoke account tokens: %w", err)
		}
		return insertToken(ctx, tx, userID, purpose, tokenHash, expiresAt)
	})
}

func (s *Store) Consume(ctx context.Context, purpose domain.AccountTokenPurpose, tokenHash string, now time.Time) (domain.AccountToken, error) {
	var tok domain.AccountToken
	var kind string
	// One statement: of concurrent consumers only one sees the row unused.
	err := s.db.QueryRow(ctx, `UPDATE public.account_tokens SET used_at = $3
WHERE token_hash = $1 AND purpose = $2 AND used_at IS NULL AND revoked_at IS NULL AND expires_at > $3
RETURNING id::text, user_id::text, purpose, expires_at`, tokenHash, string(purpose), now).
		Scan(&tok.ID, &tok.UserID, &kind, &tok.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.AccountToken{}, domain.ErrAccountTokenInvalid
	}
	if err != nil {
		return domain.AccountToken{}, fmt.Errorf("consume account token: %w", err)
	}
	tok.Purpose = domain.AccountTokenPurpose(kind)
	tok.ExpiresAt = tok.ExpiresAt.UTC()
	return tok, nil
}

func (s *Store) FindValid(ctx context.Context, purpose domain.AccountTokenPurpose, tokenHash string, now time.Time) (domain.AccountToken, error) {
	var tok domain.AccountToken
	err := s.db.QueryRow(ctx, `SELECT id::text, user_id::text, expires_at FROM public.account_tokens
WHERE token_hash = $1 AND purpose = $2 AND used_at IS NULL AND revoked_at IS NULL AND expires_at > $3`,
		tokenHash, string(purpose), now).Scan(&tok.ID, &tok.UserID, &tok.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.AccountToken{}, domain.ErrAccountTokenInvalid
	}
	if err != nil {
		return domain.AccountToken{}, fmt.Errorf("find account token: %w", err)
	}
	tok.Purpose = purpose
	tok.ExpiresAt = tok.ExpiresAt.UTC()
	return tok, nil
}

func (s *Store) ResetPassword(ctx context.Context, tokenHash, passwordHash string, now time.Time) (string, error) {
	if s.sessions == nil {
		return "", errors.New("reset password: session revoker is nil")
	}
	var userID string
	err := s.inTx(ctx, "reset password", func(tx database.Transaction) error {
		// Lock the user before the token row, in the same order as
		// IssueToken, VerifyEmail and ClearPendingSignup, and before the
		// sessions, like a deactivation.
		err := tx.QueryRow(ctx, `SELECT user_id::text FROM public.account_tokens WHERE token_hash = $1`, tokenHash).Scan(&userID)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrAccountTokenInvalid
		}
		if err != nil {
			return fmt.Errorf("find account token: %w", err)
		}
		if err := lockUser(ctx, tx, userID); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return domain.ErrAccountTokenInvalid
			}
			return err
		}
		used, err := tx.Exec(ctx, `UPDATE public.account_tokens SET used_at = $3
WHERE token_hash = $1 AND purpose = $2 AND used_at IS NULL AND revoked_at IS NULL AND expires_at > $3`,
			tokenHash, string(domain.TokenResetPassword), now)
		if err != nil {
			return fmt.Errorf("consume reset token: %w", err)
		}
		if used.RowsAffected() != 1 {
			return domain.ErrAccountTokenInvalid
		}
		// Only an active account: otherwise the whole transaction, token use
		// included, rolls back.
		set, err := tx.Exec(ctx, `UPDATE public.users SET password = $2 WHERE id = $1::uuid AND coalesce(active, true)`,
			userID, passwordHash)
		if err != nil {
			return fmt.Errorf("set reset password: %w", err)
		}
		if set.RowsAffected() != 1 {
			return domain.ErrAccountTokenInvalid
		}
		return s.sessions.RevokeUserTx(ctx, tx, userID)
	})
	if err != nil {
		return "", err
	}
	return userID, nil
}

func (s *Store) PendingPasswordHash(ctx context.Context, email string) (string, bool, error) {
	var hash string
	var pending bool
	// Same account choice as StateOf; the hash is returned only when pending.
	err := s.db.QueryRow(ctx, `SELECT coalesce(p.signup_state = $2 AND NOT coalesce(u.active, true), false),
  CASE WHEN coalesce(p.signup_state = $2 AND NOT coalesce(u.active, true), false) THEN u.password ELSE '' END
FROM public.users u LEFT JOIN public.user_profiles p ON p.user_id = u.id
WHERE lower(u.email) = lower($1)
ORDER BY (u.email = $1) DESC, u.created_at NULLS LAST, u.id
LIMIT 1`, email, string(domain.SignupPendingEmail)).Scan(&pending, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("pending password hash: %w", err)
	}
	return hash, pending, nil
}

func (s *Store) ActivateVerified(ctx context.Context, userID string, now time.Time) (bool, error) {
	activated := false
	err := s.inTx(ctx, "activate verified account", func(tx database.Transaction) error {
		if err := lockUser(ctx, tx, userID); err != nil {
			return err
		}
		// Only a self-registered account still pending its email is
		// activated; any other inactive account was deactivated on purpose.
		tag, err := tx.Exec(ctx, `UPDATE public.user_profiles SET signup_state = $2, email_verified_at = $3
WHERE user_id = $1::uuid AND signup_state = $4`,
			userID, string(domain.SignupVerified), now, string(domain.SignupPendingEmail))
		if err != nil {
			return fmt.Errorf("mark email verified: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE public.users SET active = true WHERE id = $1::uuid`, userID); err != nil {
			return fmt.Errorf("activate user: %w", err)
		}
		activated = true
		return nil
	})
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return activated, nil
}

func (s *Store) VerifyEmail(ctx context.Context, tokenHash string, now time.Time) (string, bool, error) {
	var userID string
	err := s.inTx(ctx, "verify email", func(tx database.Transaction) error {
		// Lock the user before the token row, in the same order as IssueToken
		// and ClearPendingSignup, so they cannot deadlock.
		err := tx.QueryRow(ctx, `SELECT user_id::text FROM public.account_tokens WHERE token_hash = $1`, tokenHash).Scan(&userID)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrAccountTokenInvalid
		}
		if err != nil {
			return fmt.Errorf("find account token: %w", err)
		}
		if err := lockUser(ctx, tx, userID); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return domain.ErrAccountTokenInvalid
			}
			return err
		}
		used, err := tx.Exec(ctx, `UPDATE public.account_tokens SET used_at = $3
WHERE token_hash = $1 AND purpose = $2 AND used_at IS NULL AND revoked_at IS NULL AND expires_at > $3`,
			tokenHash, string(domain.TokenVerifyEmail), now)
		if err != nil {
			return fmt.Errorf("consume verify token: %w", err)
		}
		if used.RowsAffected() != 1 {
			return domain.ErrAccountTokenInvalid
		}
		// Only an account still pending its email is activated. Otherwise the
		// whole transaction, token use included, rolls back.
		marked, err := tx.Exec(ctx, `UPDATE public.user_profiles SET signup_state = $2, email_verified_at = $3
WHERE user_id = $1::uuid AND signup_state = $4`,
			userID, string(domain.SignupVerified), now, string(domain.SignupPendingEmail))
		if err != nil {
			return fmt.Errorf("mark email verified: %w", err)
		}
		if marked.RowsAffected() != 1 {
			return domain.ErrAccountTokenInvalid
		}
		if _, err := tx.Exec(ctx, `UPDATE public.users SET active = true WHERE id = $1::uuid`, userID); err != nil {
			return fmt.Errorf("activate user: %w", err)
		}
		// Other verification links sent to this account stop working.
		if _, err := tx.Exec(ctx, `UPDATE public.account_tokens SET revoked_at = $3
WHERE user_id = $1::uuid AND purpose = $2 AND used_at IS NULL AND revoked_at IS NULL`,
			userID, string(domain.TokenVerifyEmail), now); err != nil {
			return fmt.Errorf("revoke verify tokens: %w", err)
		}
		return nil
	})
	if err != nil {
		return "", false, err
	}
	return userID, true, nil
}

func (s *Store) ClearPendingSignup(ctx context.Context, userID string) error {
	err := s.inTx(ctx, "clear pending signup", func(tx database.Transaction) error {
		if err := lockUser(ctx, tx, userID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE public.user_profiles SET signup_state = NULL
WHERE user_id = $1::uuid AND signup_state = $2`, userID, string(domain.SignupPendingEmail)); err != nil {
			return fmt.Errorf("clear pending signup: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE public.account_tokens SET revoked_at = now()
WHERE user_id = $1::uuid AND used_at IS NULL AND revoked_at IS NULL`, userID); err != nil {
			return fmt.Errorf("revoke account tokens: %w", err)
		}
		return nil
	})
	if errors.Is(err, domain.ErrNotFound) {
		// No such account: nothing to clear.
		return nil
	}
	return err
}

func (s *Store) SetPassword(ctx context.Context, userID, passwordHash string) error {
	tag, err := s.db.Exec(ctx, `UPDATE public.users SET password = $2 WHERE id = $1::uuid`, userID, passwordHash)
	if isInvalidID(err) {
		return domain.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("set password: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) StateOf(ctx context.Context, email string) (ports.AccountState, error) {
	var st ports.AccountState
	var kind string
	// Legacy rows may differ only in case: prefer the exact match, then the oldest.
	err := s.db.QueryRow(ctx, `SELECT u.id::text, coalesce(u.active, true),
  coalesce(p.signup_state = $2 AND NOT coalesce(u.active, true), false), coalesce(p.account_type, $3)
FROM public.users u LEFT JOIN public.user_profiles p ON p.user_id = u.id
WHERE lower(u.email) = lower($1)
ORDER BY (u.email = $1) DESC, u.created_at NULLS LAST, u.id
LIMIT 1`, email, string(domain.SignupPendingEmail), string(domain.AccountOwner)).
		Scan(&st.UserID, &st.Active, &st.PendingEmail, &kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.AccountState{}, nil
	}
	if err != nil {
		return ports.AccountState{}, fmt.Errorf("account state: %w", err)
	}
	st.Exists = true
	st.Type = domain.AccountType(kind)
	return st, nil
}

func insertToken(ctx context.Context, tx database.Transaction, userID string, purpose domain.AccountTokenPurpose, tokenHash string, expiresAt time.Time) error {
	if _, err := tx.Exec(ctx, `INSERT INTO public.account_tokens (user_id, purpose, token_hash, expires_at)
VALUES ($1::uuid, $2, $3, $4)`, userID, string(purpose), tokenHash, expiresAt); err != nil {
		return fmt.Errorf("insert account token: %w", err)
	}
	return nil
}

// lockUser locks the user row; domain.ErrNotFound when there is none.
//
// FOR NO KEY UPDATE, not FOR UPDATE: these transactions never change the
// user's key, and FOR UPDATE would also block the FOR KEY SHARE lock a
// concurrent insert referencing the user takes (a refresh rotation inserting
// its new session row). ResetPassword holds this lock and then revokes the
// sessions, while a rotation holds a session row and then inserts, so with
// FOR UPDATE the two deadlock. FOR NO KEY UPDATE still serializes these
// transactions with each other and with deactivation (an UPDATE of users).
func lockUser(ctx context.Context, tx database.Transaction, userID string) error {
	var id string
	err := tx.QueryRow(ctx, `SELECT id::text FROM public.users WHERE id = $1::uuid FOR NO KEY UPDATE`, userID).Scan(&id)
	switch {
	case errors.Is(err, pgx.ErrNoRows), isInvalidID(err):
		return domain.ErrNotFound
	case err != nil:
		return fmt.Errorf("lock user: %w", err)
	}
	return nil
}

func isInvalidID(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == invalidTextRepresentation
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
