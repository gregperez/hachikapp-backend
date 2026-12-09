package invitationstore_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/database"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/invitationstore"
	"github.com/gregperez/hachikapp-backend/internal/test/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

var now = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

// These tests expect a migrated DATABASE_TEST_URL and skip otherwise.
func newStore(t *testing.T) (*invitationstore.Store, *pgxpool.Pool) {
	t.Helper()
	dsn, err := testdb.RequireURL()
	if err != nil {
		t.Skip(err.Error())
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.account_invitations') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatalf("check schema: %v", err)
	}
	if !exists {
		t.Skip("public.account_invitations missing: run migrations first")
	}
	return invitationstore.New(database.NewPostgresPgxForTest(pool)), pool
}

func cleanupEmail(t *testing.T, pool *pgxpool.Pool, email string) {
	t.Helper()
	del := func() { _, _ = pool.Exec(context.Background(), `DELETE FROM public.users WHERE email = $1`, email) }
	del()
	t.Cleanup(del)
}

type account struct {
	password      string
	active        bool
	accountType   string
	invitations   int
	openNow       int
	acceptedCount int
}

func load(t *testing.T, pool *pgxpool.Pool, id string) account {
	t.Helper()
	var a account
	err := pool.QueryRow(context.Background(), `SELECT u.password, u.active, coalesce(p.account_type, ''),
  (SELECT count(*) FROM public.account_invitations i WHERE i.user_id = u.id),
  (SELECT count(*) FROM public.account_invitations i WHERE i.user_id = u.id AND i.used_at IS NULL AND i.expires_at > $2),
  (SELECT count(*) FROM public.account_invitations i WHERE i.user_id = u.id AND i.used_at IS NOT NULL)
FROM public.users u LEFT JOIN public.user_profiles p ON p.user_id = u.id WHERE u.id = $1::uuid`, id, now).
		Scan(&a.password, &a.active, &a.accountType, &a.invitations, &a.openNow, &a.acceptedCount)
	if err != nil {
		t.Fatalf("load account: %v", err)
	}
	return a
}

func TestInvitationStore_CreateWalkerIsInactiveWithUnusablePassword(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	cleanupEmail(t, pool, "inv-create@ex.com")
	id, err := s.CreateWalker(ctx, "inv-create", "inv-create@ex.com", "hash-create", now.Add(domain.InvitationTTL))
	if err != nil {
		t.Fatal(err)
	}
	got := load(t, pool, id)
	if got.active || got.password != invitationstore.UnusablePassword || got.accountType != "walker" || got.openNow != 1 {
		t.Fatalf("account=%+v", got)
	}
	inv, err := s.FindValid(ctx, "hash-create", now)
	if err != nil || inv.UserID != id || inv.Email != "inv-create@ex.com" || inv.Name != "inv-create" {
		t.Fatalf("FindValid=%+v err=%v", inv, err)
	}
	// The email is taken now: nothing else is created.
	if _, err := s.CreateWalker(ctx, "x", "inv-create@ex.com", "hash-create-2", now.Add(time.Hour)); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("duplicate err=%v", err)
	}
	if got := load(t, pool, id); got.invitations != 1 {
		t.Fatalf("invitations=%d after conflict", got.invitations)
	}
}

func TestInvitationStore_AcceptIsSingleUse(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	cleanupEmail(t, pool, "inv-accept@ex.com")
	id, err := s.CreateWalker(ctx, "inv-accept", "inv-accept@ex.com", "hash-accept", now.Add(domain.InvitationTTL))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Accept(ctx, "hash-accept", "$argon2id$first", now.Add(time.Hour))
	if err != nil || got != id {
		t.Fatalf("Accept=%q err=%v", got, err)
	}
	a := load(t, pool, id)
	if !a.active || a.password != "$argon2id$first" || a.acceptedCount != 1 {
		t.Fatalf("account=%+v", a)
	}
	if _, err := s.Accept(ctx, "hash-accept", "$argon2id$second", now.Add(2*time.Hour)); !errors.Is(err, domain.ErrInvitationInvalid) {
		t.Fatalf("replay err=%v", err)
	}
	if _, err := s.FindValid(ctx, "hash-accept", now.Add(2*time.Hour)); !errors.Is(err, domain.ErrInvitationInvalid) {
		t.Fatalf("FindValid after use err=%v", err)
	}
	if a := load(t, pool, id); a.password != "$argon2id$first" {
		t.Fatal("replay changed the password")
	}
	// An accepted walker gets no new link.
	if renewed, err := s.RenewPending(ctx, id, "hash-accept-2", now.Add(domain.InvitationTTL), now); err != nil || renewed {
		t.Fatalf("RenewPending after accept = %v %v", renewed, err)
	}
}

func TestInvitationStore_ConcurrentAcceptsUseTheTokenOnce(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	cleanupEmail(t, pool, "inv-race@ex.com")
	if _, err := s.CreateWalker(ctx, "inv-race", "inv-race@ex.com", "hash-race", now.Add(domain.InvitationTTL)); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Accept(ctx, "hash-race", "$argon2id$race", now)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	ok := 0
	for err := range results {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, domain.ErrInvitationInvalid):
			t.Fatalf("unexpected err=%v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d accepts succeeded, want 1", ok)
	}
}

func TestInvitationStore_ExpiredAndUnknownAreInvalid(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	cleanupEmail(t, pool, "inv-expired@ex.com")
	id, err := s.CreateWalker(ctx, "inv-expired", "inv-expired@ex.com", "hash-expired", now.Add(domain.InvitationTTL))
	if err != nil {
		t.Fatal(err)
	}
	at := now.Add(domain.InvitationTTL)
	if _, err := s.FindValid(ctx, "hash-expired", at); !errors.Is(err, domain.ErrInvitationInvalid) {
		t.Fatalf("FindValid expired err=%v", err)
	}
	for _, hash := range []string{"hash-expired", "hash-unknown"} {
		if _, err := s.Accept(ctx, hash, "$argon2id$x", at); !errors.Is(err, domain.ErrInvitationInvalid) {
			t.Fatalf("Accept %s err=%v", hash, err)
		}
	}
	if a := load(t, pool, id); a.active || a.password != invitationstore.UnusablePassword {
		t.Fatalf("account=%+v", a)
	}
}

func TestInvitationStore_RenewPendingInvalidatesOldLinks(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	cleanupEmail(t, pool, "inv-renew@ex.com")
	id, err := s.CreateWalker(ctx, "inv-renew", "inv-renew@ex.com", "hash-renew-1", now.Add(domain.InvitationTTL))
	if err != nil {
		t.Fatal(err)
	}
	renewed, err := s.RenewPending(ctx, id, "hash-renew-2", now.Add(domain.InvitationTTL), now)
	if err != nil || !renewed {
		t.Fatalf("RenewPending=%v err=%v", renewed, err)
	}
	if a := load(t, pool, id); a.invitations != 2 || a.openNow != 1 {
		t.Fatalf("account=%+v", a)
	}
	if _, err := s.Accept(ctx, "hash-renew-1", "$argon2id$old", now.Add(time.Minute)); !errors.Is(err, domain.ErrInvitationInvalid) {
		t.Fatalf("old link err=%v", err)
	}
	if _, err := s.Accept(ctx, "hash-renew-2", "$argon2id$new", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	// Accounts that were never invited (or do not exist) are not renewed.
	for _, other := range []string{"00000000-0000-4000-8000-000000000000", "not-a-uuid"} {
		if renewed, err := s.RenewPending(ctx, other, "hash-renew-x", now.Add(time.Hour), now); err != nil || renewed {
			t.Fatalf("RenewPending(%s)=%v err=%v", other, renewed, err)
		}
	}
}

func TestInvitationStore_RevokedInvitationCannotBeAcceptedNorRenewed(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	cleanupEmail(t, pool, "inv-revoke@ex.com")
	id, err := s.CreateWalker(ctx, "inv-revoke", "inv-revoke@ex.com", "hash-revoke", now.Add(domain.InvitationTTL))
	if err != nil {
		t.Fatal(err)
	}
	// An expired, unused invitation is revoked too.
	if _, err := pool.Exec(ctx, `INSERT INTO public.account_invitations (user_id, token_hash, expires_at)
VALUES ($1::uuid, 'hash-revoke-old', $2)`, id, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeOpen(ctx, id, now); err != nil {
		t.Fatal(err)
	}
	var revoked int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public.account_invitations WHERE user_id = $1::uuid AND revoked_at IS NOT NULL`, id).Scan(&revoked); err != nil || revoked != 2 {
		t.Fatalf("revoked=%d err=%v", revoked, err)
	}
	if _, err := s.FindValid(ctx, "hash-revoke", now); !errors.Is(err, domain.ErrInvitationInvalid) {
		t.Fatalf("FindValid err=%v", err)
	}
	if _, err := s.Accept(ctx, "hash-revoke", "$argon2id$x", now); !errors.Is(err, domain.ErrInvitationInvalid) {
		t.Fatalf("Accept err=%v", err)
	}
	if renewed, err := s.RenewPending(ctx, id, "hash-revoke-2", now.Add(domain.InvitationTTL), now); !errors.Is(err, domain.ErrInvitedAccountDisabled) || renewed {
		t.Fatalf("RenewPending=%v err=%v, want ErrInvitedAccountDisabled", renewed, err)
	}
	a := load(t, pool, id)
	if a.active || a.password != invitationstore.UnusablePassword || a.invitations != 2 {
		t.Fatalf("account=%+v", a)
	}
	// Unknown or malformed ids are a no-op.
	for _, other := range []string{"00000000-0000-4000-8000-000000000000", "not-a-uuid"} {
		if err := s.RevokeOpen(ctx, other, now); err != nil {
			t.Fatalf("RevokeOpen(%s) err=%v", other, err)
		}
	}
}

func TestInvitationStore_AcceptNeverOverwritesARealPassword(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	cleanupEmail(t, pool, "inv-real@ex.com")
	id, err := s.CreateWalker(ctx, "inv-real", "inv-real@ex.com", "hash-real", now.Add(domain.InvitationTTL))
	if err != nil {
		t.Fatal(err)
	}
	// The account got a real password some other way (still inactive).
	if _, err := pool.Exec(ctx, `UPDATE public.users SET password = '$argon2id$real' WHERE id = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Accept(ctx, "hash-real", "$argon2id$attacker", now); !errors.Is(err, domain.ErrInvitationInvalid) {
		t.Fatalf("Accept err=%v", err)
	}
	a := load(t, pool, id)
	if a.password != "$argon2id$real" || a.active || a.acceptedCount != 0 {
		t.Fatalf("account=%+v, want password, state and token untouched", a)
	}
	// Same for an active account with the marker (an admin activated it by hand).
	if _, err := pool.Exec(ctx, `UPDATE public.users SET password = $2, active = true WHERE id = $1::uuid`, id, invitationstore.UnusablePassword); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Accept(ctx, "hash-real", "$argon2id$attacker", now); !errors.Is(err, domain.ErrInvitationInvalid) {
		t.Fatalf("Accept on active err=%v", err)
	}
	if a := load(t, pool, id); a.password != invitationstore.UnusablePassword {
		t.Fatalf("account=%+v", a)
	}
}

func TestInvitationStore_DeactivatedAcceptedWalkerIsNotRenewed(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	cleanupEmail(t, pool, "inv-deact@ex.com")
	id, err := s.CreateWalker(ctx, "inv-deact", "inv-deact@ex.com", "hash-deact", now.Add(domain.InvitationTTL))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Accept(ctx, "hash-deact", "$argon2id$ok", now); err != nil {
		t.Fatal(err)
	}
	// Active accepted walker: nothing to renew, no error.
	if renewed, err := s.RenewPending(ctx, id, "hash-deact-2", now.Add(domain.InvitationTTL), now); err != nil || renewed {
		t.Fatalf("active RenewPending=%v err=%v", renewed, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE public.users SET active = false WHERE id = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	if renewed, err := s.RenewPending(ctx, id, "hash-deact-3", now.Add(domain.InvitationTTL), now); !errors.Is(err, domain.ErrInvitedAccountDisabled) || renewed {
		t.Fatalf("deactivated RenewPending=%v err=%v", renewed, err)
	}
	if a := load(t, pool, id); a.invitations != 1 {
		t.Fatalf("invitations=%d", a.invitations)
	}
}

// selfRegistered inserts a walker the way public signup does: inactive, a
// real password and the given signup state.
func selfRegistered(t *testing.T, pool *pgxpool.Pool, email, state string) string {
	t.Helper()
	cleanupEmail(t, pool, email)
	ctx := context.Background()
	var id string
	if err := pool.QueryRow(ctx, `INSERT INTO public.users (name, email, password, is_admin, active)
VALUES ('Paula', $1, '$argon2id$self', false, false) RETURNING id::text`, email).Scan(&id); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO public.user_profiles (user_id, account_type, signup_state)
VALUES ($1::uuid, 'walker', nullif($2, ''))`, id, state); err != nil {
		t.Fatalf("insert profile: %v", err)
	}
	return id
}

func TestInvitationStore_PendingSelfRegisteredWalkerIsNotRenewedNorRefused(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	id := selfRegistered(t, pool, "inv-self-pending@ex.com", string(domain.SignupPendingEmail))
	if renewed, err := s.RenewPending(ctx, id, "hash-self-pending", now.Add(domain.InvitationTTL), now); err != nil || renewed {
		t.Fatalf("RenewPending=%v err=%v, want false and no error", renewed, err)
	}
	if a := load(t, pool, id); a.invitations != 0 || a.password != "$argon2id$self" || a.active {
		t.Fatalf("account=%+v, want it untouched", a)
	}
	// Once an administrator deactivates it (signup state cleared) it is an
	// ordinary deactivated account.
	other := selfRegistered(t, pool, "inv-self-off@ex.com", "")
	if renewed, err := s.RenewPending(ctx, other, "hash-self-off", now.Add(domain.InvitationTTL), now); !errors.Is(err, domain.ErrInvitedAccountDisabled) || renewed {
		t.Fatalf("deactivated RenewPending=%v err=%v", renewed, err)
	}
}
