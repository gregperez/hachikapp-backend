package accounttokenstore_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/database"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/accounttokenstore"
	"github.com/gregperez/hachikapp-backend/internal/test/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

var now = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

const verifyTTL = 24 * time.Hour

// These tests expect a migrated DATABASE_TEST_URL and skip otherwise.
func newStore(t *testing.T) (*accounttokenstore.Store, *pgxpool.Pool) {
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
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.account_tokens') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatalf("check schema: %v", err)
	}
	if !exists {
		t.Skip("public.account_tokens missing: run migrations first")
	}
	return accounttokenstore.New(database.NewPostgresPgxForTest(pool)), pool
}

func cleanupEmail(t *testing.T, pool *pgxpool.Pool, email string) {
	t.Helper()
	del := func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM public.users WHERE lower(email) = lower($1)`, email)
	}
	del()
	t.Cleanup(del)
}

type account struct {
	email            string
	password         string
	active           bool
	isAdmin          bool
	accountType      string
	professionalName string
	clinic           string
	vetVerified      bool
	signupState      string
	emailVerified    bool
	tokens           int
	openVerify       int
	openReset        int
}

func load(t *testing.T, pool *pgxpool.Pool, id string) account {
	t.Helper()
	var a account
	err := pool.QueryRow(context.Background(), `SELECT u.email, u.password, coalesce(u.active, true), coalesce(u.is_admin, false),
  coalesce(p.account_type, ''), coalesce(p.professional_name, ''), coalesce(p.clinic, ''),
  p.verified_at IS NOT NULL, coalesce(p.signup_state, ''), p.email_verified_at IS NOT NULL,
  (SELECT count(*) FROM public.account_tokens k WHERE k.user_id = u.id),
  (SELECT count(*) FROM public.account_tokens k WHERE k.user_id = u.id AND k.purpose = 'verify_email'
     AND k.used_at IS NULL AND k.revoked_at IS NULL),
  (SELECT count(*) FROM public.account_tokens k WHERE k.user_id = u.id AND k.purpose = 'reset_password'
     AND k.used_at IS NULL AND k.revoked_at IS NULL)
FROM public.users u LEFT JOIN public.user_profiles p ON p.user_id = u.id WHERE u.id = $1::uuid`, id).
		Scan(&a.email, &a.password, &a.active, &a.isAdmin, &a.accountType, &a.professionalName, &a.clinic,
			&a.vetVerified, &a.signupState, &a.emailVerified, &a.tokens, &a.openVerify, &a.openReset)
	if err != nil {
		t.Fatalf("load account: %v", err)
	}
	return a
}

// existingUser inserts an account the way the admin flow does: no
// user_profiles row (an owner) and a real password.
func existingUser(t *testing.T, pool *pgxpool.Pool, email string, active bool) string {
	t.Helper()
	cleanupEmail(t, pool, email)
	var id string
	if err := pool.QueryRow(context.Background(), `INSERT INTO public.users (name, email, password, active)
VALUES ('Existing', $1, '$argon2id$existing', $2) RETURNING id::text`, email, active).Scan(&id); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	return id
}

func createOwner(t *testing.T, s *accounttokenstore.Store, pool *pgxpool.Pool, email, tokenHash string) string {
	t.Helper()
	cleanupEmail(t, pool, email)
	id, err := s.CreateSelfRegistered(context.Background(), "Ana", email, "$argon2id$self", domain.AccountOwner, "", "", tokenHash, now.Add(verifyTTL))
	if err != nil {
		t.Fatalf("CreateSelfRegistered: %v", err)
	}
	return id
}

func TestAccountTokenStore_CreateSelfRegisteredOwnerIsPending(t *testing.T) {
	s, pool := newStore(t)
	id := createOwner(t, s, pool, "acct-owner@example.test", "hash-owner")
	a := load(t, pool, id)
	if a.active || a.isAdmin || a.password != "$argon2id$self" || a.accountType != "owner" ||
		a.signupState != "pending_email" || a.emailVerified || a.tokens != 1 || a.openVerify != 1 {
		t.Fatalf("account=%+v", a)
	}
}

func TestAccountTokenStore_CreateSelfRegisteredVetIsUnverified(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	cleanupEmail(t, pool, "acct-vet@example.test")
	id, err := s.CreateSelfRegistered(ctx, "Dra. Soto", "acct-vet@example.test", "$argon2id$vet", domain.AccountVet,
		"Dra. Soto", "Clínica Norte", "hash-vet", now.Add(verifyTTL))
	if err != nil {
		t.Fatal(err)
	}
	a := load(t, pool, id)
	if a.active || a.accountType != "vet" || a.professionalName != "Dra. Soto" || a.clinic != "Clínica Norte" ||
		a.vetVerified || a.signupState != "pending_email" || a.openVerify != 1 {
		t.Fatalf("account=%+v", a)
	}
	tok, err := s.Consume(ctx, domain.TokenVerifyEmail, "hash-vet", now)
	if err != nil || tok.UserID != id || tok.Purpose != domain.TokenVerifyEmail || !tok.ExpiresAt.Equal(now.Add(verifyTTL)) || tok.ID == "" {
		t.Fatalf("Consume=%+v err=%v", tok, err)
	}
}

func TestAccountTokenStore_CreateSelfRegisteredDuplicateEmailConflicts(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	// cleanupEmail matches case-insensitively, so it also covers the other-case variant.
	id := createOwner(t, s, pool, "acct-dup@example.test", "hash-dup")
	for _, email := range []string{"acct-dup@example.test", "ACCT-Dup@Example.Test"} {
		_, err := s.CreateSelfRegistered(ctx, "Otra", email, "$argon2id$other", domain.AccountWalker, "", "", "hash-dup-2", now.Add(verifyTTL))
		if !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("%s err=%v", email, err)
		}
	}
	var users, tokens int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM public.users WHERE lower(email) = 'acct-dup@example.test'),
  (SELECT count(*) FROM public.account_tokens WHERE token_hash = 'hash-dup-2')`).Scan(&users, &tokens); err != nil {
		t.Fatal(err)
	}
	if users != 1 || tokens != 0 {
		t.Fatalf("users=%d tokens=%d after conflict", users, tokens)
	}
	if a := load(t, pool, id); a.password != "$argon2id$self" || a.accountType != "owner" {
		t.Fatalf("conflict changed the account: %+v", a)
	}
}

func TestAccountTokenStore_ConcurrentSignupsDifferentCaseCreateOne(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	emails := []string{"acct-race@example.test", "ACCT-RACE@example.test", "Acct-Race@Example.test", "acct-race@EXAMPLE.TEST"}
	cleanupEmail(t, pool, emails[0]) // case-insensitive: covers every variant
	var wg sync.WaitGroup
	results := make(chan error, len(emails))
	for i, e := range emails {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.CreateSelfRegistered(ctx, "Race", e, "$argon2id$race", domain.AccountOwner, "", "",
				"hash-race-"+string(rune('a'+i)), now.Add(verifyTTL))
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
		case !errors.Is(err, domain.ErrConflict):
			t.Fatalf("unexpected err=%v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d signups succeeded, want 1", ok)
	}
}

func TestAccountTokenStore_IssueTokenRevokesPreviousOfSamePurpose(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	id := createOwner(t, s, pool, "acct-issue@example.test", "hash-issue-v1")
	if err := s.IssueToken(ctx, id, domain.TokenResetPassword, "hash-issue-r1", now.Add(time.Hour), now); err != nil {
		t.Fatal(err)
	}
	if err := s.IssueToken(ctx, id, domain.TokenVerifyEmail, "hash-issue-v2", now.Add(verifyTTL), now); err != nil {
		t.Fatal(err)
	}
	a := load(t, pool, id)
	if a.tokens != 3 || a.openVerify != 1 || a.openReset != 1 {
		t.Fatalf("account=%+v", a)
	}
	if _, err := s.Consume(ctx, domain.TokenVerifyEmail, "hash-issue-v1", now); !errors.Is(err, domain.ErrAccountTokenInvalid) {
		t.Fatalf("revoked token err=%v", err)
	}
	// The reset token of the same user is untouched by a new verify token.
	if _, err := s.Consume(ctx, domain.TokenResetPassword, "hash-issue-r1", now); err != nil {
		t.Fatalf("reset token err=%v", err)
	}
	if _, err := s.Consume(ctx, domain.TokenVerifyEmail, "hash-issue-v2", now); err != nil {
		t.Fatalf("new token err=%v", err)
	}
}

func TestAccountTokenStore_IssueTokenUnknownUser(t *testing.T) {
	s, _ := newStore(t)
	err := s.IssueToken(context.Background(), "00000000-0000-0000-0000-000000000000", domain.TokenResetPassword, "hash-nobody", now.Add(time.Hour), now)
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("err=%v", err)
	}
}

func TestAccountTokenStore_ConsumeIsSingleUse(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	id := createOwner(t, s, pool, "acct-once@example.test", "hash-once")
	tok, err := s.Consume(ctx, domain.TokenVerifyEmail, "hash-once", now)
	if err != nil || tok.UserID != id {
		t.Fatalf("Consume=%+v err=%v", tok, err)
	}
	if _, err := s.Consume(ctx, domain.TokenVerifyEmail, "hash-once", now); !errors.Is(err, domain.ErrAccountTokenInvalid) {
		t.Fatalf("reuse err=%v", err)
	}
}

func TestAccountTokenStore_ConcurrentConsumesUseTheTokenOnce(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	createOwner(t, s, pool, "acct-consume-race@example.test", "hash-consume-race")
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Consume(ctx, domain.TokenVerifyEmail, "hash-consume-race", now)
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
		case !errors.Is(err, domain.ErrAccountTokenInvalid):
			t.Fatalf("unexpected err=%v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d consumes succeeded, want 1", ok)
	}
}

func TestAccountTokenStore_ConsumeRejectsExpiredOtherPurposeAndUnknown(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	id := createOwner(t, s, pool, "acct-invalid@example.test", "hash-invalid-v")
	if err := s.IssueToken(ctx, id, domain.TokenResetPassword, "hash-invalid-r", now.Add(time.Hour), now); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		purpose domain.AccountTokenPurpose
		hash    string
		at      time.Time
	}{
		{"expired", domain.TokenVerifyEmail, "hash-invalid-v", now.Add(verifyTTL)},
		{"verify as reset", domain.TokenResetPassword, "hash-invalid-v", now},
		{"reset as verify", domain.TokenVerifyEmail, "hash-invalid-r", now},
		{"unknown", domain.TokenVerifyEmail, "hash-invalid-unknown", now},
	}
	for _, c := range cases {
		if _, err := s.Consume(ctx, c.purpose, c.hash, c.at); !errors.Is(err, domain.ErrAccountTokenInvalid) {
			t.Fatalf("%s err=%v", c.name, err)
		}
	}
	// None of the failed attempts used the tokens.
	if a := load(t, pool, id); a.openVerify != 1 || a.openReset != 1 {
		t.Fatalf("account=%+v", a)
	}
}

func TestAccountTokenStore_ActivateVerifiedActivatesPendingOnce(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	id := createOwner(t, s, pool, "acct-activate@example.test", "hash-activate")
	ok, err := s.ActivateVerified(ctx, id, now)
	if err != nil || !ok {
		t.Fatalf("ActivateVerified=%v err=%v", ok, err)
	}
	a := load(t, pool, id)
	if !a.active || a.signupState != "verified" || !a.emailVerified {
		t.Fatalf("account=%+v", a)
	}
	if ok, err := s.ActivateVerified(ctx, id, now); err != nil || ok {
		t.Fatalf("second ActivateVerified=%v err=%v", ok, err)
	}
}

func TestAccountTokenStore_ActivateVerifiedNeverReactivatesDeactivatedAccount(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	id := createOwner(t, s, pool, "acct-deactivated@example.test", "hash-deactivated")
	if ok, err := s.ActivateVerified(ctx, id, now); err != nil || !ok {
		t.Fatalf("ActivateVerified=%v err=%v", ok, err)
	}
	// An administrator deactivates the verified account.
	if _, err := pool.Exec(ctx, `UPDATE public.users SET active = false WHERE id = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	before := load(t, pool, id)
	if ok, err := s.ActivateVerified(ctx, id, now.Add(time.Hour)); err != nil || ok {
		t.Fatalf("ActivateVerified=%v err=%v", ok, err)
	}
	if after := load(t, pool, id); after != before || after.active {
		t.Fatalf("before=%+v after=%+v", before, after)
	}

	// Accounts without a profile row (admin-created, deactivated) stay inactive too.
	other := existingUser(t, pool, "acct-deactivated-admin@example.test", false)
	if ok, err := s.ActivateVerified(ctx, other, now); err != nil || ok {
		t.Fatalf("ActivateVerified no profile=%v err=%v", ok, err)
	}
	if a := load(t, pool, other); a.active || a.signupState != "" {
		t.Fatalf("account=%+v", a)
	}
}

func TestAccountTokenStore_SetPassword(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	id := createOwner(t, s, pool, "acct-password@example.test", "hash-password")
	if err := s.SetPassword(ctx, id, "$argon2id$new"); err != nil {
		t.Fatal(err)
	}
	if a := load(t, pool, id); a.password != "$argon2id$new" {
		t.Fatalf("account=%+v", a)
	}
	if err := s.SetPassword(ctx, "00000000-0000-0000-0000-000000000000", "$argon2id$x"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown user err=%v", err)
	}
}

func TestAccountTokenStore_StateOf(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	pending := createOwner(t, s, pool, "acct-state-pending@example.test", "hash-state")
	active := existingUser(t, pool, "acct-state-active@example.test", true)
	deactivated := existingUser(t, pool, "acct-state-off@example.test", false)
	cleanupEmail(t, pool, "acct-state-walker@example.test")
	walker, err := s.CreateSelfRegistered(ctx, "Pablo", "acct-state-walker@example.test", "$argon2id$w", domain.AccountWalker, "", "", "hash-state-w", now.Add(verifyTTL))
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ActivateVerified(ctx, walker, now); err != nil || !ok {
		t.Fatalf("activate walker=%v err=%v", ok, err)
	}
	// A pending account an administrator reactivated by hand is no longer pending.
	pendingActive := createOwner(t, s, pool, "acct-state-pending-on@example.test", "hash-state-on")
	if _, err := pool.Exec(ctx, `UPDATE public.users SET active = true WHERE id = $1::uuid`, pendingActive); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		email string
		want  ports.AccountState
	}{
		{"ACCT-State-Pending@example.test", ports.AccountState{UserID: pending, Exists: true, PendingEmail: true, Type: domain.AccountOwner}},
		{"acct-state-active@example.test", ports.AccountState{UserID: active, Exists: true, Active: true, Type: domain.AccountOwner}},
		{"acct-state-off@EXAMPLE.test", ports.AccountState{UserID: deactivated, Exists: true, Type: domain.AccountOwner}},
		{"acct-state-walker@example.test", ports.AccountState{UserID: walker, Exists: true, Active: true, Type: domain.AccountWalker}},
		{"acct-state-pending-on@example.test", ports.AccountState{UserID: pendingActive, Exists: true, Active: true, Type: domain.AccountOwner}},
		{"acct-state-missing@example.test", ports.AccountState{}},
	}
	for _, c := range cases {
		got, err := s.StateOf(ctx, c.email)
		if err != nil || got != c.want {
			t.Fatalf("%s: StateOf=%+v err=%v, want %+v", c.email, got, err, c.want)
		}
	}
}

func TestAccountTokenStore_ClearPendingSignupBlocksOldVerifyLink(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	id := createOwner(t, s, pool, "acct-clear@example.test", "hash-clear-v")
	if err := s.IssueToken(ctx, id, domain.TokenResetPassword, "hash-clear-r", now.Add(time.Hour), now); err != nil {
		t.Fatal(err)
	}
	// An administrator deactivates the still pending account.
	if err := s.ClearPendingSignup(ctx, id); err != nil {
		t.Fatal(err)
	}
	a := load(t, pool, id)
	if a.active || a.signupState != "" || a.openVerify != 0 || a.openReset != 0 {
		t.Fatalf("account=%+v", a)
	}
	if _, _, err := s.VerifyEmail(ctx, "hash-clear-v", now); !errors.Is(err, domain.ErrAccountTokenInvalid) {
		t.Fatalf("VerifyEmail err=%v", err)
	}
	if _, err := s.Consume(ctx, domain.TokenVerifyEmail, "hash-clear-v", now); !errors.Is(err, domain.ErrAccountTokenInvalid) {
		t.Fatalf("Consume err=%v", err)
	}
	if ok, err := s.ActivateVerified(ctx, id, now); err != nil || ok {
		t.Fatalf("ActivateVerified=%v err=%v", ok, err)
	}
	if a := load(t, pool, id); a.active {
		t.Fatalf("reactivated: %+v", a)
	}
	// Idempotent.
	if err := s.ClearPendingSignup(ctx, id); err != nil {
		t.Fatalf("second clear err=%v", err)
	}
	st, err := s.StateOf(ctx, "acct-clear@example.test")
	if err != nil || st != (ports.AccountState{UserID: id, Exists: true, Type: domain.AccountOwner}) {
		t.Fatalf("StateOf=%+v err=%v", st, err)
	}
}

func TestAccountTokenStore_ClearPendingSignupLeavesVerifiedAndProfilelessAlone(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	id := createOwner(t, s, pool, "acct-clear-verified@example.test", "hash-clear-verified")
	if _, ok, err := s.VerifyEmail(ctx, "hash-clear-verified", now); err != nil || !ok {
		t.Fatalf("VerifyEmail=%v err=%v", ok, err)
	}
	if err := s.ClearPendingSignup(ctx, id); err != nil {
		t.Fatal(err)
	}
	if a := load(t, pool, id); a.signupState != "verified" || !a.emailVerified || !a.active {
		t.Fatalf("account=%+v", a)
	}
	other := existingUser(t, pool, "acct-clear-noprofile@example.test", true)
	if err := s.ClearPendingSignup(ctx, other); err != nil {
		t.Fatalf("no profile err=%v", err)
	}
	if err := s.ClearPendingSignup(ctx, "00000000-0000-0000-0000-000000000000"); err != nil {
		t.Fatalf("missing user err=%v", err)
	}
}

func TestAccountTokenStore_VerifyEmailActivatesOnce(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	id := createOwner(t, s, pool, "acct-verify@example.test", "hash-verify")
	got, ok, err := s.VerifyEmail(ctx, "hash-verify", now)
	if err != nil || !ok || got != id {
		t.Fatalf("VerifyEmail=%q %v err=%v", got, ok, err)
	}
	a := load(t, pool, id)
	if !a.active || a.signupState != "verified" || !a.emailVerified || a.openVerify != 0 {
		t.Fatalf("account=%+v", a)
	}
	if _, _, err := s.VerifyEmail(ctx, "hash-verify", now); !errors.Is(err, domain.ErrAccountTokenInvalid) {
		t.Fatalf("reuse err=%v", err)
	}
}

func TestAccountTokenStore_VerifyEmailRejectsInvalidTokens(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	id := createOwner(t, s, pool, "acct-verify-bad@example.test", "hash-verify-bad")
	if err := s.IssueToken(ctx, id, domain.TokenResetPassword, "hash-verify-bad-r", now.Add(time.Hour), now); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		hash string
		at   time.Time
	}{
		{"expired", "hash-verify-bad", now.Add(verifyTTL)},
		{"reset token", "hash-verify-bad-r", now},
		{"unknown", "hash-verify-unknown", now},
	}
	for _, c := range cases {
		if _, _, err := s.VerifyEmail(ctx, c.hash, c.at); !errors.Is(err, domain.ErrAccountTokenInvalid) {
			t.Fatalf("%s err=%v", c.name, err)
		}
	}
	if a := load(t, pool, id); a.active || a.signupState != "pending_email" || a.openVerify != 1 || a.openReset != 1 {
		t.Fatalf("account=%+v", a)
	}
}

func TestAccountTokenStore_VerifyEmailNeverActivatesNonPendingAccount(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	// A verify token issued to an admin-created, deactivated account.
	id := existingUser(t, pool, "acct-verify-foreign@example.test", false)
	if err := s.IssueToken(ctx, id, domain.TokenVerifyEmail, "hash-verify-foreign", now.Add(verifyTTL), now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.VerifyEmail(ctx, "hash-verify-foreign", now); !errors.Is(err, domain.ErrAccountTokenInvalid) {
		t.Fatalf("err=%v", err)
	}
	if a := load(t, pool, id); a.active || a.signupState != "" || a.emailVerified {
		t.Fatalf("account=%+v", a)
	}
}

func TestAccountTokenStore_ConcurrentVerifyEmailSucceedsOnce(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	id := createOwner(t, s, pool, "acct-verify-race@example.test", "hash-verify-race")
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok, err := s.VerifyEmail(ctx, "hash-verify-race", now)
			if err == nil && !ok {
				err = errors.New("verified without activation")
			}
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
		case !errors.Is(err, domain.ErrAccountTokenInvalid):
			t.Fatalf("unexpected err=%v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d verifies succeeded, want 1", ok)
	}
	if a := load(t, pool, id); !a.active || a.signupState != "verified" {
		t.Fatalf("account=%+v", a)
	}
}

func TestAccountTokenStore_ConcurrentIssueTokenLeavesOneOpen(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	id := createOwner(t, s, pool, "acct-issue-race@example.test", "hash-issue-race")
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- s.IssueToken(ctx, id, domain.TokenVerifyEmail, "hash-issue-race-"+string(rune('a'+i)), now.Add(verifyTTL), now)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if a := load(t, pool, id); a.tokens != 9 || a.openVerify != 1 {
		t.Fatalf("account=%+v", a)
	}
}

func TestAccountTokenStore_FindValidReadsWithoutUsing(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	id := createOwner(t, s, pool, "acct-find@example.test", "hash-find-v")
	if err := s.IssueToken(ctx, id, domain.TokenResetPassword, "hash-find-r", now.Add(time.Hour), now); err != nil {
		t.Fatal(err)
	}
	tok, err := s.FindValid(ctx, domain.TokenResetPassword, "hash-find-r", now)
	if err != nil || tok.UserID != id || tok.Purpose != domain.TokenResetPassword {
		t.Fatalf("FindValid=%+v err=%v", tok, err)
	}
	cases := []struct {
		name    string
		purpose domain.AccountTokenPurpose
		hash    string
		at      time.Time
	}{
		{"expired", domain.TokenResetPassword, "hash-find-r", now.Add(time.Hour)},
		{"verify as reset", domain.TokenResetPassword, "hash-find-v", now},
		{"reset as verify", domain.TokenVerifyEmail, "hash-find-r", now},
		{"unknown", domain.TokenResetPassword, "hash-find-unknown", now},
	}
	for _, c := range cases {
		if _, err := s.FindValid(ctx, c.purpose, c.hash, c.at); !errors.Is(err, domain.ErrAccountTokenInvalid) {
			t.Fatalf("%s err=%v", c.name, err)
		}
	}
	// Reading does not use the token: it still works once.
	if _, err := s.Consume(ctx, domain.TokenResetPassword, "hash-find-r", now); err != nil {
		t.Fatalf("consume after find: %v", err)
	}
	if _, err := s.FindValid(ctx, domain.TokenResetPassword, "hash-find-r", now); !errors.Is(err, domain.ErrAccountTokenInvalid) {
		t.Fatalf("used token err=%v", err)
	}
}
