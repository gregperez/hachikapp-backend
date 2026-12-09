// Package accessstore implements the profile and shared-access port on
// PostgreSQL: account profiles and the per-pet access of vets and walkers.
package accessstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/database"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/notifystore"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/petstore"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	invalidTextRepresentation = "22P02"
	foreignKeyViolation       = "23503"

	// maxPatients bounds ListPatients.
	maxPatients = 500

	accessColumns = `a.id::text, a.pet_id::text, a.user_id::text, a.kind, a.status,
a.requested_at, a.decided_at, a.revoked_at`
	returningAccess = `RETURNING id::text, pet_id::text, user_id::text, kind, status, requested_at, decided_at, revoked_at`
)

// Store persists profiles and pet access.
type Store struct {
	db *database.PostgresPgx
}

func New(db *database.PostgresPgx) *Store {
	return &Store{db: db}
}

var _ ports.AccessPort = (*Store)(nil)

func (s *Store) GetProfile(ctx context.Context, userID string) (domain.Profile, error) {
	p := domain.Profile{UserID: userID, AccountType: domain.AccountOwner}
	var kind, state string
	err := s.db.QueryRow(ctx, `SELECT account_type, professional_name, clinic, verified_at, coalesce(signup_state, '')
FROM public.user_profiles WHERE user_id = $1::uuid`, userID).
		Scan(&kind, &p.ProfessionalName, &p.Clinic, &p.VerifiedAt, &state)
	switch {
	case errors.Is(err, pgx.ErrNoRows), isInvalidID(err):
		return p, nil
	case err != nil:
		return domain.Profile{}, fmt.Errorf("get profile: %w", err)
	}
	p.AccountType = domain.AccountType(kind)
	p.SignupState = domain.SignupState(state)
	p.VerifiedAt = utcPtr(p.VerifiedAt)
	return p, nil
}

// UpsertProfile stores p. SignupState is written only when the row is
// created: an existing row keeps its state, so a read-modify-write of the
// profile (such as vet verification) never undoes an email verification that
// happened in between. Signup state changes go through AccountTokenPort.
func (s *Store) UpsertProfile(ctx context.Context, p domain.Profile) (domain.Profile, error) {
	_, err := s.db.Exec(ctx, `INSERT INTO public.user_profiles (user_id, account_type, professional_name, clinic, verified_at, signup_state)
VALUES ($1::uuid, $2, $3, $4, $5, NULLIF($6, ''))
ON CONFLICT (user_id) DO UPDATE SET
    account_type = EXCLUDED.account_type,
    professional_name = EXCLUDED.professional_name,
    clinic = EXCLUDED.clinic,
    verified_at = EXCLUDED.verified_at`,
		p.UserID, string(p.AccountType), p.ProfessionalName, p.Clinic, p.VerifiedAt, string(p.SignupState))
	if err != nil {
		return domain.Profile{}, mapErr("upsert profile", err)
	}
	return s.GetProfile(ctx, p.UserID)
}

func (s *Store) CreateRequest(ctx context.Context, petID, vetID string, now time.Time, notify ports.AccessNotice) (domain.PetAccess, error) {
	var a domain.PetAccess
	err := s.inTx(ctx, "create access request", func(tx database.Transaction) error {
		// The no-op update makes RETURNING yield the existing open access;
		// xmax = 0 only for a row this statement inserted.
		var created bool
		var err error
		a, err = scanAccess(tx.QueryRow(ctx, `INSERT INTO public.pet_access (pet_id, user_id, kind, status, requested_at)
VALUES ($1::uuid, $2::uuid, 'vet', 'pending', $3)
ON CONFLICT (pet_id, user_id) WHERE status IN ('pending', 'active')
DO UPDATE SET status = public.pet_access.status `+returningAccess+`, (xmax = 0)`, petID, vetID, now), &created)
		if err != nil {
			return mapErr("create access request", err)
		}
		if !created {
			return nil
		}
		return s.notice(ctx, tx, notify, a, now)
	})
	if err != nil {
		return domain.PetAccess{}, err
	}
	return a, nil
}

func (s *Store) FindPetsByChip(ctx context.Context, chip string) ([]domain.Pet, error) {
	rows, err := s.db.Query(ctx, `SELECT `+petstore.Columns+`
FROM public.pets WHERE chip_number = $1 ORDER BY created_at, id`, chip)
	if err != nil {
		return nil, mapErr("find pets by chip", err)
	}
	return collectPets(rows, "find pets by chip")
}

// Grant inserts an active row or activates the open row of the same kind. An
// open row of another kind is returned unchanged: the conflict update only
// applies to the same kind, and the fallback SELECT reads the statement's
// snapshot, where the conflicting row is visible. The prev CTE reads that same
// snapshot, so "activated" is false when the row already was active.
func (s *Store) Grant(ctx context.Context, petID, userID string, kind domain.AccountType, now time.Time, notify ports.AccessNotice) (domain.PetAccess, error) {
	var a domain.PetAccess
	err := s.inTx(ctx, "grant access", func(tx database.Transaction) error {
		var activated bool
		var err error
		a, err = scanAccess(tx.QueryRow(ctx, `WITH prev AS (
SELECT status FROM public.pet_access
WHERE pet_id = $1::uuid AND user_id = $2::uuid AND status IN ('pending', 'active')
), up AS (
INSERT INTO public.pet_access AS a (pet_id, user_id, kind, status, requested_at, decided_at)
VALUES ($1::uuid, $2::uuid, $3, 'active', $4, $4)
ON CONFLICT (pet_id, user_id) WHERE status IN ('pending', 'active')
DO UPDATE SET status = 'active', decided_at = COALESCE(a.decided_at, EXCLUDED.decided_at)
WHERE a.kind = EXCLUDED.kind
RETURNING `+accessColumns+`
)
SELECT up.*, NOT EXISTS (SELECT 1 FROM prev WHERE prev.status = 'active') FROM up
UNION ALL
SELECT `+accessColumns+`, false FROM public.pet_access a
WHERE a.pet_id = $1::uuid AND a.user_id = $2::uuid AND a.status IN ('pending', 'active')
  AND NOT EXISTS (SELECT 1 FROM up)
LIMIT 1`,
			petID, userID, string(kind), now), &activated)
		if err != nil {
			return mapErr("grant access", err)
		}
		if !activated {
			return nil
		}
		return s.notice(ctx, tx, notify, a, now)
	})
	if err != nil {
		return domain.PetAccess{}, err
	}
	return a, nil
}

// Decide approves or rejects a pending access of a pet owned by ownerID. An
// approval only applies when the requester is not a vet or is a verified vet,
// checked in the same UPDATE; a pending request of a suspended vet answers
// domain.ErrVetSuspended on approve (rejecting it is allowed).
func (s *Store) Decide(ctx context.Context, ownerID, accessID string, approve bool, now time.Time, notify ports.AccessNotice) (domain.PetAccess, error) {
	status := domain.AccessRejected
	if approve {
		status = domain.AccessActive
	}
	var a domain.PetAccess
	err := s.inTx(ctx, "decide access", func(tx database.Transaction) error {
		var err error
		a, err = scanAccess(tx.QueryRow(ctx, `UPDATE public.pet_access a SET status = $3, decided_at = $4
FROM public.pets p
WHERE a.id = $1::uuid AND p.id = a.pet_id AND p.owner_id = $2::uuid AND a.status = 'pending'
  AND (NOT $5 OR a.kind <> 'vet' OR EXISTS (
    SELECT 1 FROM public.user_profiles up
    WHERE up.user_id = a.user_id AND up.account_type = 'vet' AND up.verified_at IS NOT NULL))
RETURNING `+accessColumns, accessID, ownerID, string(status), now, approve))
		if err == nil {
			return s.notice(ctx, tx, notify, a, now)
		}
		if !approve || !errors.Is(err, pgx.ErrNoRows) {
			return mapErr("decide access", err)
		}
		// Nothing was approved; tell a suspended vet's pending request apart
		// from a missing or foreign one.
		var pending bool
		if qerr := tx.QueryRow(ctx, `SELECT EXISTS (
SELECT 1 FROM public.pet_access a JOIN public.pets p ON p.id = a.pet_id
WHERE a.id = $1::uuid AND p.owner_id = $2::uuid AND a.status = 'pending')`, accessID, ownerID).Scan(&pending); qerr != nil {
			return mapErr("decide access", qerr)
		}
		if pending {
			return domain.ErrVetSuspended
		}
		return domain.ErrNotFound
	})
	if err != nil {
		return domain.PetAccess{}, err
	}
	return a, nil
}

func (s *Store) Revoke(ctx context.Context, ownerID, accessID string, now time.Time) (domain.PetAccess, error) {
	a, err := scanAccess(s.db.QueryRow(ctx, `UPDATE public.pet_access a SET status = 'revoked', revoked_at = $3
FROM public.pets p
WHERE a.id = $1::uuid AND p.id = a.pet_id AND p.owner_id = $2::uuid AND a.status = 'active'
RETURNING `+accessColumns, accessID, ownerID, now))
	if err != nil {
		return domain.PetAccess{}, mapErr("revoke access", err)
	}
	return a, nil
}

func (s *Store) ListForPet(ctx context.Context, ownerID, petID string) ([]domain.PetAccess, error) {
	rows, err := s.db.Query(ctx, `SELECT `+accessColumns+`
FROM public.pet_access a
JOIN public.pets p ON p.id = a.pet_id
WHERE a.pet_id = $1::uuid AND p.owner_id = $2::uuid AND a.status IN ('pending', 'active')
ORDER BY a.requested_at DESC, a.id DESC`, petID, ownerID)
	if err != nil {
		return nil, mapErr("list pet access", err)
	}
	defer rows.Close()
	list := make([]domain.PetAccess, 0)
	for rows.Next() {
		a, err := scanAccess(rows)
		if err != nil {
			return nil, fmt.Errorf("scan access: %w", err)
		}
		list = append(list, a)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr("list pet access", err)
	}
	if len(list) == 0 {
		// Tell an empty list apart from an unknown or foreign pet.
		var owned bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.pets WHERE id = $1::uuid AND owner_id = $2::uuid)`,
			petID, ownerID).Scan(&owned); err != nil {
			return nil, mapErr("list pet access", err)
		}
		if !owned {
			return nil, domain.ErrNotFound
		}
	}
	return list, nil
}

func (s *Store) ActiveFor(ctx context.Context, userID, petID string, kind domain.AccountType) (domain.PetAccess, error) {
	a, err := scanAccess(s.db.QueryRow(ctx, `SELECT `+accessColumns+`
FROM public.pet_access a
WHERE a.user_id = $1::uuid AND a.pet_id = $2::uuid AND a.kind = $3 AND a.status = 'active'`,
		userID, petID, string(kind)))
	if err != nil {
		return domain.PetAccess{}, mapErr("get active access", err)
	}
	return a, nil
}

func (s *Store) ListPatients(ctx context.Context, userID string) ([]domain.Pet, error) {
	rows, err := s.db.Query(ctx, `SELECT `+petstore.Columns+`
FROM public.pets
WHERE id IN (SELECT pet_id FROM public.pet_access WHERE user_id = $1::uuid AND status = 'active')
ORDER BY lower(name), id
LIMIT $2`, userID, maxPatients)
	if err != nil {
		return nil, mapErr("list patients", err)
	}
	return collectPets(rows, "list patients")
}

func (s *Store) LastRejection(ctx context.Context, vetID, petID string) (time.Time, bool, error) {
	var at *time.Time
	err := s.db.QueryRow(ctx, `SELECT max(decided_at) FROM public.pet_access
WHERE user_id = $1::uuid AND pet_id = $2::uuid AND status = 'rejected'`, vetID, petID).Scan(&at)
	if err != nil {
		if isInvalidID(err) {
			return time.Time{}, false, nil
		}
		return time.Time{}, false, fmt.Errorf("last rejection: %w", err)
	}
	if at == nil {
		return time.Time{}, false, nil
	}
	return at.UTC(), true, nil
}

// notice stores notify's notification for the changed access inside tx.
func (s *Store) notice(ctx context.Context, tx database.Transaction, notify ports.AccessNotice, changed domain.PetAccess, now time.Time) error {
	if notify == nil {
		return nil
	}
	var petName string
	if err := tx.QueryRow(ctx, `SELECT name FROM public.pets WHERE id = $1::uuid`, changed.PetID).Scan(&petName); err != nil {
		return mapErr("read pet for notice", err)
	}
	draft := notify(changed, petName)
	if draft == nil {
		return nil
	}
	if err := notifystore.InsertEvent(ctx, tx, *draft, "", "", now); err != nil {
		return fmt.Errorf("notify access change: %w", err)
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

func collectPets(rows pgx.Rows, op string) ([]domain.Pet, error) {
	defer rows.Close()
	pets := make([]domain.Pet, 0)
	for rows.Next() {
		pet, err := petstore.ScanRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan pet: %w", err)
		}
		pets = append(pets, pet)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(op, err)
	}
	return pets, nil
}

func isInvalidID(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == invalidTextRepresentation
}

// mapErr turns missing rows, malformed ids and dangling references into
// domain.ErrNotFound and wraps anything else with the operation name.
func mapErr(op string, err error) error {
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return domain.ErrNotFound
	case errors.As(err, &pgErr) && (pgErr.Code == invalidTextRepresentation || pgErr.Code == foreignKeyViolation):
		return domain.ErrNotFound
	}
	return fmt.Errorf("%s: %w", op, err)
}

// scanAccess reads the access columns, then any extra columns into extra.
func scanAccess(row pgx.Row, extra ...any) (domain.PetAccess, error) {
	var (
		a            domain.PetAccess
		kind, status string
	)
	dest := append([]any{&a.ID, &a.PetID, &a.UserID, &kind, &status, &a.RequestedAt, &a.DecidedAt, &a.RevokedAt}, extra...)
	if err := row.Scan(dest...); err != nil {
		return domain.PetAccess{}, err
	}
	a.Kind = domain.AccountType(kind)
	a.Status = domain.AccessStatus(status)
	a.RequestedAt = a.RequestedAt.UTC()
	a.DecidedAt = utcPtr(a.DecidedAt)
	a.RevokedAt = utcPtr(a.RevokedAt)
	return a, nil
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}
