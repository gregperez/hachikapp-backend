package accessstore_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/database"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/accessstore"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/petstore"
	"github.com/gregperez/hachikapp-backend/internal/test/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var now = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

// These tests expect a migrated DATABASE_TEST_URL and skip otherwise.
func testPool(t *testing.T) *pgxpool.Pool {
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
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.pet_access') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatalf("check schema: %v", err)
	}
	if !exists {
		t.Skip("public.pet_access missing: run migrations first")
	}
	return pool
}

type fixture struct {
	pool  *pgxpool.Pool
	store *accessstore.Store
	pets  *petstore.Store
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	pool := testPool(t)
	db := database.NewPostgresPgxForTest(pool)
	return fixture{pool: pool, store: accessstore.New(db), pets: petstore.New(db)}
}

func (f fixture) user(t *testing.T, email string) string {
	t.Helper()
	ctx := context.Background()
	if _, err := f.pool.Exec(ctx, `DELETE FROM public.users WHERE email = $1`, email); err != nil {
		t.Fatalf("cleanup user: %v", err)
	}
	var id string
	if err := f.pool.QueryRow(ctx, `INSERT INTO public.users (name, email, password, active)
VALUES ('Access Test', $1, 'x', true) RETURNING id::text`, email).Scan(&id); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = f.pool.Exec(context.Background(), `DELETE FROM public.users WHERE id = $1::uuid`, id)
	})
	return id
}

// vet creates a user with a vet profile; verified sets verified_at.
func (f fixture) vet(t *testing.T, email string, verified bool) string {
	t.Helper()
	id := f.user(t, email)
	p := domain.Profile{UserID: id, AccountType: domain.AccountVet, ProfessionalName: "Dra. Test", Clinic: "Clinica"}
	if verified {
		at := now
		p.VerifiedAt = &at
	}
	if _, err := f.store.UpsertProfile(context.Background(), p); err != nil {
		t.Fatalf("upsert vet profile: %v", err)
	}
	return id
}

func (f fixture) pet(t *testing.T, ownerID, name, chip string) string {
	t.Helper()
	pet, err := f.pets.Create(context.Background(), ownerID, domain.NormalizePetDetails(domain.PetDetails{
		Name:       name,
		Species:    domain.PetSpeciesDog,
		ChipNumber: chip,
		Owner:      domain.PetOwnerContact{FullName: "Wilson", Phone: "+56 9 1234 5678"},
	}))
	if err != nil {
		t.Fatalf("create pet: %v", err)
	}
	return pet.ID
}

func TestAccessStore_GetProfileDefaultsToOwnerAndUpsert(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	vet := f.user(t, "access-profile-vet@example.test")

	p, err := f.store.GetProfile(ctx, vet)
	if err != nil || p.AccountType != domain.AccountOwner || p.VerifiedAt != nil || p.UserID != vet {
		t.Fatalf("default profile = %+v, %v", p, err)
	}
	verified := now
	got, err := f.store.UpsertProfile(ctx, domain.Profile{UserID: vet, AccountType: domain.AccountVet, ProfessionalName: "Dra. Soto", Clinic: "Clínica Norte", VerifiedAt: &verified})
	if err != nil {
		t.Fatal(err)
	}
	if got.AccountType != domain.AccountVet || got.ProfessionalName != "Dra. Soto" || got.Clinic != "Clínica Norte" || !got.IsVerifiedVet() {
		t.Fatalf("profile = %+v", got)
	}
	got, err = f.store.UpsertProfile(ctx, domain.Profile{UserID: vet, AccountType: domain.AccountVet, ProfessionalName: "Dra. Soto", Clinic: "Otra"})
	if err != nil || got.Clinic != "Otra" || got.VerifiedAt != nil {
		t.Fatalf("second upsert = %+v, %v", got, err)
	}
}

func TestAccessStore_ProfileSignupStateIsSetOnCreateOnly(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	id := f.user(t, "access-profile-signup@example.test")

	got, err := f.store.UpsertProfile(ctx, domain.Profile{UserID: id, AccountType: domain.AccountWalker, SignupState: domain.SignupPendingEmail})
	if err != nil || got.SignupState != domain.SignupPendingEmail {
		t.Fatalf("created profile = %+v, %v", got, err)
	}
	// A later upsert with another (or no) state keeps the stored one.
	got, err = f.store.UpsertProfile(ctx, domain.Profile{UserID: id, AccountType: domain.AccountWalker, SignupState: domain.SignupVerified})
	if err != nil || got.SignupState != domain.SignupPendingEmail {
		t.Fatalf("updated profile = %+v, %v", got, err)
	}
	got, err = f.store.UpsertProfile(ctx, domain.Profile{UserID: id, AccountType: domain.AccountWalker})
	if err != nil || got.SignupState != domain.SignupPendingEmail {
		t.Fatalf("updated profile without state = %+v, %v", got, err)
	}

	// Profiles created by the admin flow have no signup state.
	other := f.user(t, "access-profile-nosignup@example.test")
	got, err = f.store.UpsertProfile(ctx, domain.Profile{UserID: other, AccountType: domain.AccountVet, ProfessionalName: "Dr. X", Clinic: "C"})
	if err != nil || got.SignupState != "" {
		t.Fatalf("admin profile = %+v, %v", got, err)
	}
	var stored *string
	if err := f.pool.QueryRow(ctx, `SELECT signup_state FROM public.user_profiles WHERE user_id = $1::uuid`, other).Scan(&stored); err != nil || stored != nil {
		t.Fatalf("stored signup_state = %v, %v", stored, err)
	}
}

func TestAccessStore_UniqueActivePerPetUser(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner := f.user(t, "access-uq-owner@example.test")
	vet := f.vet(t, "access-uq-vet@example.test", true)
	petID := f.pet(t, owner, "Luna", "")

	first, err := f.store.CreateRequest(ctx, petID, vet, now, nil)
	if err != nil || first.Status != domain.AccessPending || first.Kind != domain.AccountVet {
		t.Fatalf("first request = %+v, %v", first, err)
	}
	again, err := f.store.CreateRequest(ctx, petID, vet, now.Add(time.Hour), nil)
	if err != nil || again.ID != first.ID {
		t.Fatalf("duplicate pending request = %+v, %v; want %s", again, err, first.ID)
	}
	if _, err := f.store.Decide(ctx, owner, first.ID, true, now, nil); err != nil {
		t.Fatal(err)
	}
	again, err = f.store.CreateRequest(ctx, petID, vet, now.Add(2*time.Hour), nil)
	if err != nil || again.ID != first.ID || again.Status != domain.AccessActive {
		t.Fatalf("request over active = %+v, %v", again, err)
	}
	granted, err := f.store.Grant(ctx, petID, vet, domain.AccountVet, now, nil)
	if err != nil || granted.ID != first.ID {
		t.Fatalf("grant over active = %+v, %v", granted, err)
	}
	var open int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM public.pet_access WHERE pet_id = $1::uuid AND user_id = $2::uuid`, petID, vet).Scan(&open); err != nil || open != 1 {
		t.Fatalf("rows = %d, %v; want 1", open, err)
	}
	// The index, not only the upserts, forbids a second open row.
	_, err = f.pool.Exec(ctx, `INSERT INTO public.pet_access (pet_id, user_id, kind, status) VALUES ($1::uuid, $2::uuid, 'vet', 'pending')`, petID, vet)
	if err == nil {
		t.Fatal("second open row inserted")
	}
	// After a revocation a new row is allowed.
	if _, err := f.store.Revoke(ctx, owner, first.ID, now); err != nil {
		t.Fatal(err)
	}
	fresh, err := f.store.Grant(ctx, petID, vet, domain.AccountVet, now, nil)
	if err != nil || fresh.ID == first.ID || fresh.Status != domain.AccessActive {
		t.Fatalf("grant after revoke = %+v, %v", fresh, err)
	}
}

func TestAccessStore_ActiveForIgnoresRevoked(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner := f.user(t, "access-active-owner@example.test")
	vet := f.vet(t, "access-active-vet@example.test", true)
	walker := f.user(t, "access-active-walker@example.test")
	petID := f.pet(t, owner, "Luna", "")

	req, err := f.store.CreateRequest(ctx, petID, vet, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ActiveFor(ctx, vet, petID, domain.AccountVet); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("pending ActiveFor err = %v, want ErrNotFound", err)
	}
	if _, err := f.store.Decide(ctx, owner, req.ID, true, now, nil); err != nil {
		t.Fatal(err)
	}
	a, err := f.store.ActiveFor(ctx, vet, petID, domain.AccountVet)
	if err != nil || a.ID != req.ID || a.DecidedAt == nil {
		t.Fatalf("active = %+v, %v", a, err)
	}
	if _, err := f.store.ActiveFor(ctx, vet, petID, domain.AccountWalker); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("wrong kind err = %v, want ErrNotFound", err)
	}
	revoked, err := f.store.Revoke(ctx, owner, req.ID, now.Add(time.Hour))
	if err != nil || revoked.Status != domain.AccessRevoked || revoked.RevokedAt == nil {
		t.Fatalf("revoked = %+v, %v", revoked, err)
	}
	if _, err := f.store.ActiveFor(ctx, vet, petID, domain.AccountVet); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("revoked ActiveFor err = %v, want ErrNotFound", err)
	}
	if _, err := f.store.Revoke(ctx, owner, req.ID, now); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("second revoke err = %v, want ErrNotFound", err)
	}
	if _, err := f.store.Grant(ctx, petID, walker, domain.AccountWalker, now, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ActiveFor(ctx, walker, petID, domain.AccountWalker); err != nil {
		t.Fatalf("walker ActiveFor: %v", err)
	}
}

func TestAccessStore_DecideAndRevokeAreOwnerScoped(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner := f.user(t, "access-scope-owner@example.test")
	other := f.user(t, "access-scope-other@example.test")
	vet := f.user(t, "access-scope-vet@example.test")
	petID := f.pet(t, owner, "Luna", "")
	req, err := f.store.CreateRequest(ctx, petID, vet, now, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := f.store.Decide(ctx, other, req.ID, true, now, nil); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign decide err = %v, want ErrNotFound", err)
	}
	if _, err := f.store.Decide(ctx, owner, "not-a-uuid", true, now, nil); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("bad id decide err = %v, want ErrNotFound", err)
	}
	rejected, err := f.store.Decide(ctx, owner, req.ID, false, now, nil)
	if err != nil || rejected.Status != domain.AccessRejected || rejected.DecidedAt == nil {
		t.Fatalf("reject = %+v, %v", rejected, err)
	}
	if _, err := f.store.Decide(ctx, owner, req.ID, true, now, nil); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("decide twice err = %v, want ErrNotFound", err)
	}
	if _, err := f.store.ListForPet(ctx, other, petID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign list err = %v, want ErrNotFound", err)
	}
	list, err := f.store.ListForPet(ctx, owner, petID)
	if err != nil || len(list) != 0 {
		t.Fatalf("list after reject = %+v, %v", list, err)
	}

	at, ok, err := f.store.LastRejection(ctx, vet, petID)
	if err != nil || !ok || !at.Equal(now) {
		t.Fatalf("LastRejection = %v, %v, %v", at, ok, err)
	}
	if _, ok, err := f.store.LastRejection(ctx, other, petID); err != nil || ok {
		t.Fatalf("LastRejection other = %v, %v", ok, err)
	}

	again, err := f.store.CreateRequest(ctx, petID, vet, now.Add(time.Hour), nil)
	if err != nil || again.ID == req.ID || again.Status != domain.AccessPending {
		t.Fatalf("request after rejection = %+v, %v", again, err)
	}
	if _, err := f.store.Revoke(ctx, other, again.ID, now); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign revoke err = %v, want ErrNotFound", err)
	}
	list, err = f.store.ListForPet(ctx, owner, petID)
	if err != nil || len(list) != 1 || list[0].ID != again.ID {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if _, err := f.store.CreateRequest(ctx, "00000000-0000-0000-0000-000000000000", vet, now, nil); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown pet err = %v, want ErrNotFound", err)
	}
}

func TestAccessStore_DecideRefusesToApproveSuspendedVet(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner := f.user(t, "access-susp-owner@example.test")
	other := f.user(t, "access-susp-other@example.test")
	vet := f.vet(t, "access-susp-vet@example.test", false)
	petID := f.pet(t, owner, "Luna", "")
	req, err := f.store.CreateRequest(ctx, petID, vet, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Decide(ctx, owner, req.ID, true, now, nil); !errors.Is(err, domain.ErrVetSuspended) {
		t.Fatalf("approve suspended err = %v, want ErrVetSuspended", err)
	}
	if _, err := f.store.Decide(ctx, other, req.ID, true, now, nil); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign approve err = %v, want ErrNotFound", err)
	}
	if _, err := f.store.ActiveFor(ctx, vet, petID, domain.AccountVet); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("suspended vet became active: %v", err)
	}
	// Restoring the verification makes the same request approvable.
	verified := now
	if _, err := f.store.UpsertProfile(ctx, domain.Profile{UserID: vet, AccountType: domain.AccountVet,
		ProfessionalName: "Dra. Test", Clinic: "Clinica", VerifiedAt: &verified}); err != nil {
		t.Fatal(err)
	}
	approved, err := f.store.Decide(ctx, owner, req.ID, true, now, nil)
	if err != nil || approved.Status != domain.AccessActive {
		t.Fatalf("approve after restore = %+v, %v", approved, err)
	}

	// Rejecting a suspended vet's request is allowed.
	vet2 := f.vet(t, "access-susp-vet2@example.test", false)
	req2, err := f.store.CreateRequest(ctx, petID, vet2, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	rejected, err := f.store.Decide(ctx, owner, req2.ID, false, now, nil)
	if err != nil || rejected.Status != domain.AccessRejected {
		t.Fatalf("reject suspended = %+v, %v", rejected, err)
	}
}

func TestAccessStore_GrantLeavesOtherKindUnchanged(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner := f.user(t, "access-xk-owner@example.test")
	vet := f.vet(t, "access-xk-vet@example.test", true)
	petID := f.pet(t, owner, "Luna", "")
	req, err := f.store.CreateRequest(ctx, petID, vet, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.store.Grant(ctx, petID, vet, domain.AccountWalker, now.Add(time.Hour), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != req.ID || got.Kind != domain.AccountVet || got.Status != domain.AccessPending || got.DecidedAt != nil {
		t.Fatalf("cross-kind grant = %+v, want the pending vet row unchanged", got)
	}
	if _, err := f.store.ActiveFor(ctx, vet, petID, domain.AccountWalker); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("walker access created: %v", err)
	}
	// Same kind still activates the open row.
	same, err := f.store.Grant(ctx, petID, vet, domain.AccountVet, now, nil)
	if err != nil || same.ID != req.ID || same.Status != domain.AccessActive {
		t.Fatalf("same-kind grant = %+v, %v", same, err)
	}
}

func TestAccessStore_FindPetsByChipReturnsAllOwners(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	const chip = "985112345678901"
	ownerA := f.user(t, "access-chip-a@example.test")
	ownerB := f.user(t, "access-chip-b@example.test")
	a := f.pet(t, ownerA, "Luna", chip)
	b := f.pet(t, ownerB, "Rocky", "985 112 345 678 901") // stored normalized
	f.pet(t, ownerA, "Sin chip", "")
	f.pet(t, ownerB, "Otro", "985112345678999")

	pets, err := f.store.FindPetsByChip(ctx, chip)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, p := range pets {
		if p.ChipNumber != chip {
			t.Fatalf("pet %s chip = %q", p.ID, p.ChipNumber)
		}
		got = append(got, p.ID)
	}
	want := []string{a, b}
	sort.Strings(got)
	sort.Strings(want)
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("pets = %v, want %v", got, want)
	}
	none, err := f.store.FindPetsByChip(ctx, "111111111")
	if err != nil || len(none) != 0 {
		t.Fatalf("no match = %v, %v", none, err)
	}
}

func TestAccessStore_ListPatientsOnlyActive(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner := f.user(t, "access-pat-owner@example.test")
	vet := f.user(t, "access-pat-vet@example.test")
	pActive := f.pet(t, owner, "Zeta", "")
	pPending := f.pet(t, owner, "Beta", "")
	pRevoked := f.pet(t, owner, "Alfa", "")
	if _, err := f.store.Grant(ctx, pActive, vet, domain.AccountVet, now, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CreateRequest(ctx, pPending, vet, now, nil); err != nil {
		t.Fatal(err)
	}
	g, err := f.store.Grant(ctx, pRevoked, vet, domain.AccountVet, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Revoke(ctx, owner, g.ID, now); err != nil {
		t.Fatal(err)
	}
	pets, err := f.store.ListPatients(ctx, vet)
	if err != nil || len(pets) != 1 || pets[0].ID != pActive {
		t.Fatalf("patients = %+v, %v", pets, err)
	}
}

// TestMigration_000023_DownThenUp runs the whole migration chain on a scratch
// database (never the shared one, other packages use it in parallel).
func TestMigration_000023_DownThenUp(t *testing.T) {
	dsn, err := testdb.RequireURL()
	if err != nil {
		t.Skip(err.Error())
	}
	ctx := context.Background()
	u, _ := url.Parse(dsn)
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer admin.Close(ctx)
	const scratch = "base_golang_test_mig23"
	if _, err := admin.Exec(ctx, `DROP DATABASE IF EXISTS `+scratch); err != nil {
		t.Skipf("cannot manage scratch database: %v", err)
	}
	if _, err := admin.Exec(ctx, `CREATE DATABASE `+scratch); err != nil {
		t.Skipf("cannot create scratch database: %v", err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), `DROP DATABASE IF EXISTS `+scratch+` WITH (FORCE)`) })
	u.Path = "/" + scratch
	conn, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatalf("connect scratch: %v", err)
	}
	defer conn.Close(ctx)

	dir := filepath.Join("..", "..", "..", "..", "..", "resources", "sql", "migrations")
	run := func(name string) {
		t.Helper()
		body, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(ctx, string(body)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := conn.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS "uuid-ossp"`); err != nil {
		t.Fatal(err)
	}
	ups, err := filepath.Glob(filepath.Join(dir, "*.up.sql"))
	if err != nil || len(ups) == 0 {
		t.Fatalf("migrations: %v %v", ups, err)
	}
	sort.Strings(ups)
	for _, up := range ups {
		run(filepath.Base(up))
	}
	exists := func(table string) bool {
		var ok bool
		if err := conn.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, "public."+table).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	columnExists := func(table, column string) bool {
		var ok bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name = $1 AND column_name = $2)`, table, column).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	tables := []string{"user_profiles", "pet_access", "pet_walker_comments", "account_invitations"}
	for _, tb := range tables {
		if !exists(tb) {
			t.Fatalf("after up: %s missing", tb)
		}
	}

	// Seed a notification of a new kind plus a tag one that must survive the down.
	var owner, pet string
	if err := conn.QueryRow(ctx, `INSERT INTO public.users (name, email, password) VALUES ('o', 'mig@example.test', 'x') RETURNING id::text`).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, `INSERT INTO public.pets (owner_id, name, species, owner_full_name, owner_phone) VALUES ($1::uuid, 'Luna', 'dog', 'W', '+56 9 1234 5678') RETURNING id::text`, owner).Scan(&pet); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO public.notifications (user_id, kind, pet_id) VALUES ($1::uuid, 'access_requested', $2::uuid)`, owner, pet); err != nil {
		t.Fatalf("access notification without tag: %v", err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO public.notifications (user_id, kind, pet_id) VALUES ($1::uuid, 'tag_scanned', $2::uuid)`, owner, pet); err == nil {
		t.Fatal("tag notification without tag accepted")
	}

	run("000023_perfiles.down.sql")
	for _, tb := range tables {
		if exists(tb) {
			t.Fatalf("after down: %s still exists", tb)
		}
	}
	if columnExists("pet_vaccines", "recorded_by") || columnExists("pet_vaccines", "recorded_by_label") {
		t.Fatal("after down: pet_vaccines signature columns remain")
	}
	var left int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM public.notifications WHERE kind = 'access_requested'`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("new-kind notifications after down = %d, %v", left, err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO public.notifications (user_id, kind, pet_id) VALUES ($1::uuid, 'walker_comment', $2::uuid)`, owner, pet); err == nil {
		t.Fatal("down left the new kinds allowed")
	}

	run("000023_perfiles.up.sql")
	for _, tb := range tables {
		if !exists(tb) {
			t.Fatalf("after second up: %s missing", tb)
		}
	}
	if !columnExists("pet_vaccines", "recorded_by") || !columnExists("pet_vaccines", "recorded_by_label") {
		t.Fatal("after second up: pet_vaccines signature columns missing")
	}
	if _, err := conn.Exec(ctx, `INSERT INTO public.notifications (user_id, kind, pet_id) VALUES ($1::uuid, 'walker_comment', $2::uuid)`, owner, pet); err != nil {
		t.Fatalf("walker_comment after second up: %v", err)
	}
}

// notices returns kind/recipient/petName/decision of the user's notifications,
// with "+email" when an email delivery exists.
func (f fixture) notices(t *testing.T, userID string) []string {
	t.Helper()
	rows, err := f.pool.Query(context.Background(), `SELECT n.kind, n.pet_id::text, n.tag_id IS NULL,
COALESCE(n.payload->>'petName', ''), COALESCE(n.payload->>'decision', ''),
EXISTS (SELECT 1 FROM public.notification_deliveries d WHERE d.notification_id = n.id)
FROM public.notifications n WHERE n.user_id = $1::uuid ORDER BY n.created_at, n.id`, userID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var kind, petID, petName, decision string
		var tagless, email bool
		if err := rows.Scan(&kind, &petID, &tagless, &petName, &decision, &email); err != nil {
			t.Fatal(err)
		}
		s := kind + "|" + petName + "|" + decision
		if !tagless {
			s += "|tag"
		}
		if email {
			s += "+email"
		}
		out = append(out, s)
	}
	return out
}

func notifyAs(kind domain.NotificationKind, userID string, email bool, seen *[]domain.PetAccess) func(domain.PetAccess, string) *domain.NotificationDraft {
	return func(a domain.PetAccess, petName string) *domain.NotificationDraft {
		*seen = append(*seen, a)
		return &domain.NotificationDraft{UserID: userID, PetID: a.PetID, Kind: kind, Email: email,
			Payload: domain.NotificationPayload{PetName: petName, Decision: string(a.Status)}}
	}
}

func TestAccessStore_NoticesStoredWithTheChange(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner := f.user(t, "access-notice-owner@example.test")
	vet := f.vet(t, "access-notice-vet@example.test", true)
	walker := f.user(t, "access-notice-walker@example.test")
	petID := f.pet(t, owner, "Luna", "")

	// A new request notifies once; the duplicate request does not.
	var seen []domain.PetAccess
	req, err := f.store.CreateRequest(ctx, petID, vet, now, notifyAs(domain.NotificationAccessRequested, owner, true, &seen))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CreateRequest(ctx, petID, vet, now.Add(time.Minute), notifyAs(domain.NotificationAccessRequested, owner, true, &seen)); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0].ID != req.ID || seen[0].Status != domain.AccessPending {
		t.Fatalf("request notices for %+v", seen)
	}
	if got := f.notices(t, owner); len(got) != 1 || got[0] != "access_requested|Luna|pending+email" {
		t.Fatalf("owner notices = %v", got)
	}

	// The decision notifies with the decided row.
	seen = nil
	if _, err := f.store.Decide(ctx, owner, req.ID, true, now, notifyAs(domain.NotificationAccessDecided, vet, true, &seen)); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0].Status != domain.AccessActive || seen[0].UserID != vet {
		t.Fatalf("decision notices for %+v", seen)
	}
	if got := f.notices(t, vet); len(got) != 1 || got[0] != "access_decided|Luna|active+email" {
		t.Fatalf("vet notices = %v", got)
	}

	// A grant notifies when it activates access, not when it already was active.
	seen = nil
	if _, err := f.store.Grant(ctx, petID, walker, domain.AccountWalker, now, notifyAs(domain.NotificationAccessDecided, walker, false, &seen)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Grant(ctx, petID, walker, domain.AccountWalker, now.Add(time.Minute), notifyAs(domain.NotificationAccessDecided, walker, false, &seen)); err != nil {
		t.Fatal(err)
	}
	if got := f.notices(t, walker); len(seen) != 1 || len(got) != 1 || got[0] != "access_decided|Luna|active" {
		t.Fatalf("walker notices = %v (seen %+v)", got, seen)
	}

	// A grant of another kind over the vet's open row changes nothing and notifies nobody.
	seen = nil
	if _, err := f.store.Grant(ctx, petID, vet, domain.AccountWalker, now, notifyAs(domain.NotificationAccessDecided, vet, false, &seen)); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 0 || len(f.notices(t, vet)) != 1 {
		t.Fatalf("cross-kind grant notified: %+v", seen)
	}

	// A failed decision notifies nobody.
	if _, err := f.store.Decide(ctx, owner, req.ID, false, now, notifyAs(domain.NotificationAccessDecided, vet, true, &seen)); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("decide again err = %v", err)
	}
	if len(seen) != 0 {
		t.Fatalf("failed decision notified: %+v", seen)
	}
}

// A notice that cannot be stored rolls the access change back.
func TestAccessStore_NoticeFailureRollsBackTheChange(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner := f.user(t, "access-rollback-owner@example.test")
	vet := f.vet(t, "access-rollback-vet@example.test", true)
	petID := f.pet(t, owner, "Luna", "")
	broken := func(a domain.PetAccess, _ string) *domain.NotificationDraft {
		// tag_scanned needs a tag: the CHECK constraint rejects it.
		return &domain.NotificationDraft{UserID: owner, PetID: a.PetID, Kind: domain.NotificationTagScanned}
	}
	if _, err := f.store.CreateRequest(ctx, petID, vet, now, broken); err == nil {
		t.Fatal("expected the notice to fail")
	}
	var n int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM public.pet_access WHERE pet_id = $1::uuid`, petID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("access rows = %d, want 0 after rollback", n)
	}

	req, err := f.store.CreateRequest(ctx, petID, vet, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Decide(ctx, owner, req.ID, true, now, broken); err == nil {
		t.Fatal("expected the decision notice to fail")
	}
	var status string
	if err := f.pool.QueryRow(ctx, `SELECT status FROM public.pet_access WHERE id = $1::uuid`, req.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "pending" {
		t.Fatalf("status = %s, want pending after rollback", status)
	}
}
