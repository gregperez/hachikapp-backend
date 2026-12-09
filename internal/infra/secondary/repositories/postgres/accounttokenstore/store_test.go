package accounttokenstore_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	authDomain "github.com/WilsonSayago/authBase/v4/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/database"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/accounttokenstore"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/refreshstore"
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
	pg := database.NewPostgresPgxForTest(pool)
	return accounttokenstore.New(pg, refreshstore.New(pg)), pool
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

// addSessions opens n refresh sessions for userID.
func addSessions(t *testing.T, pool *pgxpool.Pool, userID string, n int) {
	t.Helper()
	store := refreshstore.New(database.NewPostgresPgxForTest(pool))
	issued := time.Now().UTC()
	for i := 0; i < n; i++ {
		tokenID := fmt.Sprintf("%s-token-%d", userID, i)
		if err := store.Create(context.Background(), authDomain.RefreshSession{
			TokenID: tokenID, FamilyID: fmt.Sprintf("%s-family-%d", userID, i), UserID: userID,
			TokenHash: sha256.Sum256([]byte(tokenID)), IssuedAt: issued, ExpiresAt: issued.Add(time.Hour),
		}); err != nil {
			t.Fatalf("create refresh session: %v", err)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM public.refresh_sessions WHERE user_id = $1::uuid`, userID)
	})
}

func openSessions(t *testing.T, pool *pgxpool.Pool, userID string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM public.refresh_sessions
WHERE user_id = $1::uuid AND revoked_at IS NULL`, userID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// resetReady returns an active account with two sessions and an open reset
// token with tokenHash.
func resetReady(t *testing.T, s *accounttokenstore.Store, pool *pgxpool.Pool, email, tokenHash string) string {
	t.Helper()
	id := existingUser(t, pool, email, true)
	addSessions(t, pool, id, 2)
	if err := s.IssueToken(context.Background(), id, domain.TokenResetPassword, tokenHash, now.Add(time.Hour), now); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestAccountTokenStore_ResetPasswordSetsHashUsesTokenAndRevokesSessions(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	id := resetReady(t, s, pool, "acct-reset@example.test", "hash-reset")
	got, err := s.ResetPassword(ctx, "hash-reset", "$argon2id$new", now)
	if err != nil || got != id {
		t.Fatalf("ResetPassword=%q err=%v, want %q", got, err, id)
	}
	if a := load(t, pool, id); a.password != "$argon2id$new" || a.openReset != 0 || !a.active {
		t.Fatalf("account=%+v", a)
	}
	if n := openSessions(t, pool, id); n != 0 {
		t.Fatalf("open sessions=%d, want 0", n)
	}
	if _, err := s.ResetPassword(ctx, "hash-reset", "$argon2id$again", now); !errors.Is(err, domain.ErrAccountTokenInvalid) {
		t.Fatalf("reuse err=%v", err)
	}
}

func TestAccountTokenStore_ResetPasswordRejectsInvalidTokens(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	id := resetReady(t, s, pool, "acct-reset-invalid@example.test", "hash-reset-invalid")
	if err := s.IssueToken(ctx, id, domain.TokenVerifyEmail, "hash-reset-verify", now.Add(time.Hour), now); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, hash string
		at         time.Time
	}{
		{"expired", "hash-reset-invalid", now.Add(time.Hour)},
		{"verify purpose", "hash-reset-verify", now},
		{"unknown", "hash-reset-unknown", now},
	}
	for _, c := range cases {
		if _, err := s.ResetPassword(ctx, c.hash, "$argon2id$new", c.at); !errors.Is(err, domain.ErrAccountTokenInvalid) {
			t.Fatalf("%s err=%v", c.name, err)
		}
	}
	if a := load(t, pool, id); a.password != "$argon2id$existing" || a.openReset != 1 || a.openVerify != 1 {
		t.Fatalf("account=%+v", a)
	}
	if n := openSessions(t, pool, id); n != 2 {
		t.Fatalf("open sessions=%d", n)
	}
}

func TestAccountTokenStore_ResetPasswordOfDeactivatedAccountChangesNothing(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	id := resetReady(t, s, pool, "acct-reset-off@example.test", "hash-reset-off")
	if _, err := pool.Exec(ctx, `UPDATE public.users SET active = false WHERE id = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResetPassword(ctx, "hash-reset-off", "$argon2id$new", now); !errors.Is(err, domain.ErrAccountTokenInvalid) {
		t.Fatalf("err=%v, want ErrAccountTokenInvalid", err)
	}
	if a := load(t, pool, id); a.password != "$argon2id$existing" || a.openReset != 1 {
		t.Fatalf("account=%+v, want password and token untouched", a)
	}
}

var errRevoke = errors.New("forced revocation failure")

type failingRevoker struct{}

func (failingRevoker) RevokeUserTx(context.Context, database.Transaction, string) error {
	return errRevoke
}

func TestAccountTokenStore_ResetPasswordRollsBackWhenRevocationFails(t *testing.T) {
	good, pool := newStore(t)
	ctx := context.Background()
	id := resetReady(t, good, pool, "acct-reset-rollback@example.test", "hash-reset-rollback")
	s := accounttokenstore.New(database.NewPostgresPgxForTest(pool), failingRevoker{})
	if _, err := s.ResetPassword(ctx, "hash-reset-rollback", "$argon2id$new", now); !errors.Is(err, errRevoke) {
		t.Fatalf("err=%v, want the revocation failure", err)
	}
	if a := load(t, pool, id); a.password != "$argon2id$existing" || a.openReset != 1 {
		t.Fatalf("account=%+v, want the whole reset rolled back", a)
	}
	if n := openSessions(t, pool, id); n != 2 {
		t.Fatalf("open sessions=%d", n)
	}
	if _, err := accounttokenstore.New(database.NewPostgresPgxForTest(pool), nil).
		ResetPassword(ctx, "hash-reset-rollback", "$argon2id$new", now); err == nil {
		t.Fatal("reset without a session revoker succeeded")
	}
}

func TestAccountTokenStore_ResetPasswordRacingDeactivationNeverResetsAnInactiveAccount(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	for i := 0; i < 10; i++ {
		email := fmt.Sprintf("acct-reset-race-%d@example.test", i)
		hash := fmt.Sprintf("hash-reset-race-%d", i)
		id := resetReady(t, s, pool, email, hash)
		var wg sync.WaitGroup
		var resetErr, deactErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, resetErr = s.ResetPassword(ctx, hash, "$argon2id$new", now)
		}()
		go func() {
			defer wg.Done()
			// Deactivation as the user repository does it: row update, then sessions.
			tx, err := pool.Begin(ctx)
			if err != nil {
				deactErr = err
				return
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if _, err := tx.Exec(ctx, `UPDATE public.users SET active = false WHERE id = $1::uuid`, id); err != nil {
				deactErr = err
				return
			}
			if _, err := tx.Exec(ctx, `UPDATE public.refresh_sessions SET revoked_at = now() WHERE user_id = $1::uuid AND revoked_at IS NULL`, id); err != nil {
				deactErr = err
				return
			}
			deactErr = tx.Commit(ctx)
		}()
		wg.Wait()
		if deactErr != nil {
			t.Fatalf("deactivation: %v", deactErr)
		}
		a := load(t, pool, id)
		switch {
		case resetErr == nil:
			// The reset ran first, then the deactivation.
			if a.password != "$argon2id$new" || a.openReset != 0 {
				t.Fatalf("run %d: reset succeeded but account=%+v", i, a)
			}
		case errors.Is(resetErr, domain.ErrAccountTokenInvalid):
			if a.password != "$argon2id$existing" || a.openReset != 1 {
				t.Fatalf("run %d: refused reset changed account=%+v", i, a)
			}
		default:
			t.Fatalf("run %d: reset err=%v", i, resetErr)
		}
		if a.active || openSessions(t, pool, id) != 0 {
			t.Fatalf("run %d: account=%+v sessions=%d", i, a, openSessions(t, pool, id))
		}
	}
}

func TestAccountTokenStore_PendingPasswordHashOnlyForPendingAccounts(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	createOwner(t, s, pool, "acct-login-pending@example.test", "hash-login")
	existingUser(t, pool, "acct-login-active@example.test", true)
	existingUser(t, pool, "acct-login-off@example.test", false)
	cases := []struct {
		email   string
		hash    string
		pending bool
	}{
		{"acct-login-pending@example.test", "$argon2id$self", true},
		{"ACCT-Login-Pending@Example.TEST", "$argon2id$self", true},
		{"acct-login-active@example.test", "", false},
		{"acct-login-off@example.test", "", false},
		{"acct-login-missing@example.test", "", false},
	}
	for _, c := range cases {
		hash, pending, err := s.PendingPasswordHash(ctx, c.email)
		if err != nil || hash != c.hash || pending != c.pending {
			t.Fatalf("%s: PendingPasswordHash=%q,%v err=%v, want %q,%v", c.email, hash, pending, err, c.hash, c.pending)
		}
	}
}

// A refresh rotation inserts its new session row, which takes FOR KEY SHARE on
// the user (foreign key) and then may wait for a session row the reset is
// revoking. The reset's user lock must not conflict with that key-share lock,
// or the two transactions deadlock.
func TestAccountTokenStore_ResetPasswordDoesNotWaitForAKeyShareOnTheUser(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	id := resetReady(t, s, pool, "acct-reset-keyshare@example.test", "hash-reset-keyshare")
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT 1 FROM public.users WHERE id = $1::uuid FOR KEY SHARE`, id); err != nil {
		t.Fatal(err)
	}
	bounded, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := s.ResetPassword(bounded, "hash-reset-keyshare", "$argon2id$new", now); err != nil {
		t.Fatalf("ResetPassword while the user is key-share locked: %v", err)
	}
	if err := s.ClearPendingSignup(bounded, id); err != nil {
		t.Fatalf("ClearPendingSignup while the user is key-share locked: %v", err)
	}
}

func replacement(id string) ports.SignupReplacement {
	return ports.SignupReplacement{
		UserID: id, Name: "Vera", PasswordHash: "$argon2id$replaced", AccountType: domain.AccountVet,
		ProfessionalName: "Dra. Vera", Clinic: "Clínica Sur", TokenHash: "hash-replaced", IssueToken: true,
		ExpiresAt: now.Add(verifyTTL), Now: now, StaleBefore: time.Now().Add(-domain.PendingSignupMaxAge),
	}
}

func nameOf(t *testing.T, pool *pgxpool.Pool, id string) string {
	t.Helper()
	var name string
	if err := pool.QueryRow(context.Background(), `SELECT name FROM public.users WHERE id = $1::uuid`, id).Scan(&name); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestAccountTokenStore_ReplacePendingSignupTakesOverThePendingAccount(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	id := createOwner(t, s, pool, "acct-replace@example.test", "hash-first")
	// An administrator verified the vet data meanwhile: the new data is not.
	if _, err := pool.Exec(ctx, `UPDATE public.user_profiles SET verified_at = now() WHERE user_id = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReplacePendingSignup(ctx, replacement(id))
	if err != nil || got != (ports.ReplacedSignup{UserID: id, Replaced: true, TokenIssued: true}) {
		t.Fatalf("got=%+v err=%v", got, err)
	}
	a := load(t, pool, id)
	if a.password != "$argon2id$replaced" || a.accountType != "vet" || a.professionalName != "Dra. Vera" ||
		a.clinic != "Clínica Sur" || a.vetVerified || a.active || a.signupState != "pending_email" || a.openVerify != 1 {
		t.Fatalf("account=%+v", a)
	}
	if n := nameOf(t, pool, id); n != "Vera" {
		t.Fatalf("name=%q", n)
	}
	if _, err := s.Consume(ctx, domain.TokenVerifyEmail, "hash-first", now); !errors.Is(err, domain.ErrAccountTokenInvalid) {
		t.Fatalf("first link err=%v, want revoked", err)
	}
	if _, _, err := s.VerifyEmail(ctx, "hash-replaced", now); err != nil {
		t.Fatalf("new link: %v", err)
	}
}

func TestAccountTokenStore_ReplacePendingSignupWithoutTokenKeepsTheOpenLink(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	id := createOwner(t, s, pool, "acct-replace-keep@example.test", "hash-keep")
	r := replacement(id)
	r.IssueToken = false
	got, err := s.ReplacePendingSignup(ctx, r)
	if err != nil || !got.Replaced || got.TokenIssued {
		t.Fatalf("got=%+v err=%v", got, err)
	}
	if a := load(t, pool, id); a.password != "$argon2id$replaced" || a.openVerify != 1 {
		t.Fatalf("account=%+v", a)
	}
	if _, activated, err := s.VerifyEmail(ctx, "hash-keep", now); err != nil || !activated {
		t.Fatalf("open link activated=%v err=%v", activated, err)
	}
}

func TestAccountTokenStore_ReplacePendingSignupNeverTouchesOtherAccounts(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	verified := createOwner(t, s, pool, "acct-replace-verified@example.test", "hash-verified")
	if _, _, err := s.VerifyEmail(ctx, "hash-verified", now); err != nil {
		t.Fatal(err)
	}
	cleared := createOwner(t, s, pool, "acct-replace-cleared@example.test", "hash-cleared")
	if err := s.ClearPendingSignup(ctx, cleared); err != nil {
		t.Fatal(err)
	}
	admin := existingUser(t, pool, "acct-replace-admin@example.test", true)
	inactive := existingUser(t, pool, "acct-replace-inactive@example.test", false)
	for _, id := range []string{verified, cleared, admin, inactive, "00000000-0000-4000-8000-000000000000", "not-a-uuid"} {
		before := account{}
		if id != "not-a-uuid" && id != "00000000-0000-4000-8000-000000000000" {
			before = load(t, pool, id)
		}
		r := replacement(id)
		r.StaleBefore = time.Now().Add(time.Hour) // even "stale" ones
		got, err := s.ReplacePendingSignup(ctx, r)
		if err != nil || got.Replaced || got.TokenIssued || got.Recreated {
			t.Fatalf("%s: got=%+v err=%v", id, got, err)
		}
		if before != (account{}) {
			if after := load(t, pool, id); after != before {
				t.Fatalf("%s changed: %+v -> %+v", id, before, after)
			}
		}
	}
}

func TestAccountTokenStore_ReplacePendingSignupRecreatesAStaleAccount(t *testing.T) {
	s, pool := newStore(t)
	ctx := context.Background()
	const email = "acct-replace-stale@example.test"
	id := createOwner(t, s, pool, email, "hash-stale")
	r := replacement(id)
	r.StaleBefore = time.Now().Add(time.Hour) // created before it: stale
	r.IssueToken = false                      // a recreated account always gets a new link
	got, err := s.ReplacePendingSignup(ctx, r)
	if err != nil || !got.Replaced || !got.Recreated || !got.TokenIssued || got.UserID == id {
		t.Fatalf("got=%+v err=%v", got, err)
	}
	var old int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public.users WHERE id = $1::uuid`, id).Scan(&old); err != nil || old != 0 {
		t.Fatalf("stale account kept: %d %v", old, err)
	}
	a := load(t, pool, got.UserID)
	if a.email != email || a.password != "$argon2id$replaced" || a.accountType != "vet" || a.signupState != "pending_email" ||
		a.active || a.openVerify != 1 {
		t.Fatalf("recreated=%+v", a)
	}
	if _, err := s.Consume(ctx, domain.TokenVerifyEmail, "hash-stale", now); !errors.Is(err, domain.ErrAccountTokenInvalid) {
		t.Fatalf("stale link err=%v", err)
	}
}
