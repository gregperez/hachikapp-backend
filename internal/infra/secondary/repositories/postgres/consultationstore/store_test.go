package consultationstore_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
	_ "time/tzdata" // America/Santiago without system zone data

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/database"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/consultationstore"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/petstore"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/vaccinestore"
	"github.com/gregperez/hachikapp-backend/internal/test/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

// now is fixed so dose reminders do not depend on the wall clock.
var now = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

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
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.pet_consultation_files') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatalf("check schema: %v", err)
	}
	if !exists {
		t.Skip("public.pet_consultation_files missing: run migrations first")
	}
	return pool
}

type fixture struct {
	pool    *pgxpool.Pool
	store   *consultationstore.Store
	doses   *vaccinestore.Store
	pets    *petstore.Store
	ownerID string
	petID   string
	loc     *time.Location
}

func newFixture(t *testing.T, email string) fixture {
	t.Helper()
	pool := testPool(t)
	db := database.NewPostgresPgxForTest(pool)
	loc, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatal(err)
	}
	f := fixture{pool: pool, store: consultationstore.New(db), doses: vaccinestore.New(db), pets: petstore.New(db), loc: loc}
	f.ownerID = createUser(t, pool, email)
	f.petID = f.createPet(t, f.ownerID, "Luna")
	return f
}

func createUser(t *testing.T, pool *pgxpool.Pool, email string) string {
	t.Helper()
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `DELETE FROM public.users WHERE email = $1`, email); err != nil {
		t.Fatalf("cleanup user: %v", err)
	}
	var id string
	if err := pool.QueryRow(ctx, `INSERT INTO public.users (name, email, password, active)
VALUES ('Consultation Owner', $1, 'x', true) RETURNING id::text`, email).Scan(&id); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM public.pet_tags WHERE owner_id = $1::uuid`, id)
		_, _ = pool.Exec(bg, `DELETE FROM public.users WHERE id = $1::uuid`, id)
	})
	return id
}

func (f fixture) createPet(t *testing.T, ownerID, name string) string {
	t.Helper()
	pet, err := f.pets.Create(context.Background(), ownerID, domain.NormalizePetDetails(domain.PetDetails{
		Name:    name,
		Species: domain.PetSpeciesDog,
		Owner:   domain.PetOwnerContact{FullName: "Wilson", Phone: "+56 9 1234 5678"},
	}))
	if err != nil {
		t.Fatalf("create pet: %v", err)
	}
	return pet.ID
}

func date(s string) time.Time {
	d, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return d
}

func strp(s string) *string   { return &s }
func f64p(v float64) *float64 { return &v }

// consultation builds a normalized consultation of the fixture's pet, as the
// service would. at is HH:MM or "" for no time.
func (f fixture) consultation(on, at string) domain.Consultation {
	c := domain.Consultation{
		PetID: f.petID, OwnerID: f.ownerID, Kind: domain.ConsultationControl, OccurredOn: date(on),
		DoctorName: "Dra. Soto", Place: "Clínica Norte",
	}
	if at != "" {
		c.OccurredTime = strp(at)
	}
	return c
}

func (f fixture) create(t *testing.T, c domain.Consultation) domain.Consultation {
	t.Helper()
	got, err := f.store.Create(context.Background(), c)
	if err != nil {
		t.Fatalf("create consultation %s: %v", c.OccurredOn.Format("2006-01-02"), err)
	}
	return got
}

func TestCreateGetRoundTrip(t *testing.T) {
	f := newFixture(t, "consult-roundtrip@example.test")
	ctx := context.Background()
	in := f.consultation("2026-11-30", "09:45")
	in.Kind = domain.ConsultationIllness
	in.WeightKg, in.TemperatureC = f64p(12.35), f64p(38.6)
	in.Observations, in.Diagnosis, in.MedicalOrder = "Decaído\nNo come", "Gastritis", "Dieta blanda"
	created := f.create(t, in)
	if created.ID == "" || created.Version != 1 || created.AttachmentCount != 0 || created.CreatedAt.IsZero() ||
		created.OwnerID != f.ownerID || created.PetID != f.petID || created.Signed() {
		t.Fatalf("created=%+v", created)
	}
	got, err := f.store.Get(ctx, f.ownerID, f.petID, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != domain.ConsultationIllness || !got.OccurredOn.Equal(date("2026-11-30")) || got.OccurredTime == nil ||
		*got.OccurredTime != "09:45" || got.DoctorName != "Dra. Soto" || got.Place != "Clínica Norte" ||
		got.WeightKg == nil || *got.WeightKg != 12.35 || got.TemperatureC == nil || *got.TemperatureC != 38.6 ||
		got.Observations != "Decaído\nNo come" || got.Diagnosis != "Gastritis" || got.MedicalOrder != "Dieta blanda" {
		t.Fatalf("got=%+v", got)
	}
	if got.OccurredOn.Location() != time.UTC || got.CreatedAt.Location() != time.UTC {
		t.Fatalf("times not UTC: %v %v", got.OccurredOn, got.CreatedAt)
	}

	untimed := f.create(t, f.consultation("2026-11-30", ""))
	got, err = f.store.Get(ctx, f.ownerID, f.petID, untimed.ID)
	if err != nil || got.OccurredTime != nil || got.WeightKg != nil || got.TemperatureC != nil {
		t.Fatalf("untimed=%+v err=%v", got, err)
	}
}

func TestSignedRoundTripAndSurvivesVetDeletion(t *testing.T) {
	f := newFixture(t, "consult-signed@example.test")
	vetID := createUser(t, f.pool, "consult-signed-vet@example.test")
	ctx := context.Background()
	in := f.consultation("2026-12-01", "")
	in.RecordedBy, in.RecordedByLabel = vetID, "Dra. Vera Soto, Clínica Sur"
	c := f.create(t, in)
	if c.RecordedBy != vetID || c.RecordedByLabel != "Dra. Vera Soto, Clínica Sur" || c.OwnerID != f.ownerID || !c.Signed() {
		t.Fatalf("signed=%+v", c)
	}
	if _, err := f.pool.Exec(ctx, `DELETE FROM public.users WHERE id = $1::uuid`, vetID); err != nil {
		t.Fatal(err)
	}
	got, err := f.store.Get(ctx, f.ownerID, f.petID, c.ID)
	if err != nil || got.RecordedBy != "" || !got.Signed() {
		t.Fatalf("after vet deletion=%+v err=%v", got, err)
	}
	// Still locked for the owner in the store.
	edit := got
	edit.Diagnosis = "x"
	if _, err := f.store.Update(ctx, edit, got.Version); !errors.Is(err, domain.ErrConsultationLocked) {
		t.Fatalf("owner update err=%v, want locked", err)
	}
}

func TestUpdateVersionAndSigner(t *testing.T) {
	f := newFixture(t, "consult-update@example.test")
	vetID := createUser(t, f.pool, "consult-update-vet@example.test")
	otherVet := createUser(t, f.pool, "consult-update-other@example.test")
	ctx := context.Background()

	c := f.create(t, f.consultation("2026-10-01", "10:00"))
	edit := c
	edit.Kind, edit.OccurredTime, edit.WeightKg, edit.Diagnosis = domain.ConsultationDental, nil, f64p(9.5), "Sarro"
	if _, err := f.store.Update(ctx, edit, c.Version+3); !errors.Is(err, domain.ErrStaleVersion) {
		t.Fatalf("future version err=%v", err)
	}
	updated, err := f.store.Update(ctx, edit, c.Version)
	if err != nil || updated.Version != c.Version+1 || updated.Kind != domain.ConsultationDental ||
		updated.OccurredTime != nil || *updated.WeightKg != 9.5 || updated.Diagnosis != "Sarro" || !updated.CreatedAt.Equal(c.CreatedAt) {
		t.Fatalf("updated=%+v err=%v", updated, err)
	}
	if _, err := f.store.Update(ctx, edit, c.Version); !errors.Is(err, domain.ErrStaleVersion) {
		t.Fatalf("old version err=%v", err)
	}
	// A vet cannot claim an owner's consultation.
	claim := updated
	claim.RecordedBy, claim.RecordedByLabel = vetID, "Dra. X"
	if _, err := f.store.Update(ctx, claim, updated.Version); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("vet update of owner consultation err=%v", err)
	}

	in := f.consultation("2026-10-02", "")
	in.RecordedBy, in.RecordedByLabel = vetID, "Dra. X"
	signed := f.create(t, in)
	edit = signed
	edit.Diagnosis = "Otitis"
	edit.RecordedBy = otherVet
	if _, err := f.store.Update(ctx, edit, signed.Version); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("other vet update err=%v", err)
	}
	edit.RecordedBy = ""
	if _, err := f.store.Update(ctx, edit, signed.Version); !errors.Is(err, domain.ErrConsultationLocked) {
		t.Fatalf("owner update err=%v", err)
	}
	edit.RecordedBy = vetID
	got, err := f.store.Update(ctx, edit, signed.Version)
	if err != nil || got.Diagnosis != "Otitis" || got.RecordedBy != vetID || got.RecordedByLabel != "Dra. X" {
		t.Fatalf("signer update=%+v err=%v", got, err)
	}
}

func TestLimit500(t *testing.T) {
	f := newFixture(t, "consult-limit@example.test")
	ctx := context.Background()
	if _, err := f.pool.Exec(ctx, `INSERT INTO public.pet_consultations (pet_id, owner_id, kind, occurred_on)
SELECT $1::uuid, $2::uuid, 'control', DATE '2026-01-01'
FROM generate_series(1, $3::int - 1)`, f.petID, f.ownerID, domain.MaxConsultationsPerPet); err != nil {
		t.Fatal(err)
	}
	vetID := createUser(t, f.pool, "consult-limit-vet@example.test")
	f.create(t, f.consultation("2026-05-10", ""))
	// The limit counts signed consultations too.
	signed := f.consultation("2026-05-11", "")
	signed.RecordedBy, signed.RecordedByLabel = vetID, "Dra. X"
	if _, err := f.store.Create(ctx, signed); !errors.Is(err, domain.ErrConsultationLimitReached) {
		t.Fatalf("501st consultation err=%v", err)
	}
	list, err := f.store.List(ctx, f.ownerID, f.petID)
	if err != nil || len(list) != domain.MaxConsultationsPerPet {
		t.Fatalf("list len=%d err=%v", len(list), err)
	}
	// Another pet of the same owner has its own limit.
	other := f.consultation("2026-05-10", "")
	other.PetID = f.createPet(t, f.ownerID, "Toby")
	f.create(t, other)
}

func TestConcurrentCreatesRespectLimit(t *testing.T) {
	f := newFixture(t, "consult-limit-race@example.test")
	ctx := context.Background()
	if _, err := f.pool.Exec(ctx, `INSERT INTO public.pet_consultations (pet_id, owner_id, kind, occurred_on)
SELECT $1::uuid, $2::uuid, 'control', DATE '2026-01-01'
FROM generate_series(1, $3::int - 2)`, f.petID, f.ownerID, domain.MaxConsultationsPerPet); err != nil {
		t.Fatal(err)
	}
	const workers = 6
	errs := make([]error, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, errs[i] = f.store.Create(ctx, f.consultation("2026-05-10", ""))
		}(i)
	}
	close(start)
	wg.Wait()
	ok, limited := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, domain.ErrConsultationLimitReached):
			limited++
		default:
			t.Fatalf("create err=%v", err)
		}
	}
	if ok != 2 || limited != workers-2 {
		t.Fatalf("ok=%d limited=%d", ok, limited)
	}
}

func TestListOrderAndEmpty(t *testing.T) {
	f := newFixture(t, "consult-list@example.test")
	ctx := context.Background()
	if list, err := f.store.List(ctx, f.ownerID, f.petID); err != nil || len(list) != 0 {
		t.Fatalf("empty list=%v err=%v", list, err)
	}
	a := f.create(t, f.consultation("2026-10-01", ""))
	b := f.create(t, f.consultation("2026-10-01", "08:00"))
	c := f.create(t, f.consultation("2026-10-02", ""))
	d := f.create(t, f.consultation("2026-10-01", "18:30"))
	list, err := f.store.List(ctx, f.ownerID, f.petID)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{c.ID, d.ID, b.ID, a.ID}
	if len(list) != len(want) {
		t.Fatalf("list len=%d", len(list))
	}
	for i, id := range want {
		if list[i].ID != id {
			t.Fatalf("list[%d]=%s want %s", i, list[i].ID, id)
		}
	}
}

func TestDeleteAndPetCascade(t *testing.T) {
	f := newFixture(t, "consult-cascade@example.test")
	ctx := context.Background()
	c := f.create(t, f.consultation("2026-10-01", ""))
	if _, err := f.store.PutAttachment(ctx, f.ownerID, f.petID, c.ID, pdf("a.pdf")); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Delete(ctx, f.ownerID, f.petID, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Get(ctx, f.ownerID, f.petID, c.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("get deleted err=%v", err)
	}
	if err := f.store.Delete(ctx, f.ownerID, f.petID, c.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("delete twice err=%v", err)
	}
	if n := f.fileCount(t, c.ID); n != 0 {
		t.Fatalf("files after delete=%d", n)
	}

	kept := f.create(t, f.consultation("2026-10-02", ""))
	if _, err := f.store.PutAttachment(ctx, f.ownerID, f.petID, kept.ID, pdf("b.pdf")); err != nil {
		t.Fatal(err)
	}
	if err := f.pets.Delete(ctx, f.ownerID, f.petID); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM public.pet_consultations WHERE pet_id = $1::uuid`, f.petID).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 || f.fileCount(t, kept.ID) != 0 {
		t.Fatalf("after pet delete consultations=%d files=%d", rows, f.fileCount(t, kept.ID))
	}
}

func (f fixture) fileCount(t *testing.T, consultationID string) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(context.Background(), `SELECT count(*) FROM public.pet_consultation_files WHERE consultation_id = $1::uuid`,
		consultationID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestForeignScopesAreNotFound(t *testing.T) {
	f := newFixture(t, "consult-scope-a@example.test")
	ctx := context.Background()
	ownerB := createUser(t, f.pool, "consult-scope-b@example.test")
	otherPet := f.createPet(t, f.ownerID, "Toby")
	c := f.create(t, f.consultation("2026-10-01", ""))
	att, err := f.store.PutAttachment(ctx, f.ownerID, f.petID, c.ID, pdf("a.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	// A consultation of the other pet, with its own attachment.
	otherIn := f.consultation("2026-10-01", "")
	otherIn.PetID = otherPet
	otherC := f.create(t, otherIn)
	otherAtt, err := f.store.PutAttachment(ctx, f.ownerID, otherPet, otherC.ID, pdf("b.pdf"))
	if err != nil {
		t.Fatal(err)
	}

	type scope struct{ name, owner, pet, id, aid string }
	const zero = "00000000-0000-0000-0000-000000000000"
	scopes := []scope{
		{"foreign owner", ownerB, f.petID, c.ID, att.ID},
		{"other pet", f.ownerID, otherPet, c.ID, att.ID},
		{"unknown id", f.ownerID, f.petID, zero, att.ID},
		{"invalid id", f.ownerID, f.petID, "not-a-uuid", att.ID},
		{"invalid pet", f.ownerID, "not-a-uuid", c.ID, att.ID},
		{"invalid owner", "not-a-uuid", f.petID, c.ID, att.ID},
	}
	for _, s := range scopes {
		t.Run(s.name, func(t *testing.T) {
			check := func(op string, err error) {
				t.Helper()
				if !errors.Is(err, domain.ErrNotFound) {
					t.Fatalf("%s: %v", op, err)
				}
			}
			_, err := f.store.Get(ctx, s.owner, s.pet, s.id)
			check("get", err)
			edit := c
			edit.OwnerID, edit.PetID, edit.ID = s.owner, s.pet, s.id
			_, err = f.store.Update(ctx, edit, c.Version)
			check("update", err)
			check("delete", f.store.Delete(ctx, s.owner, s.pet, s.id))
			_, err = f.store.PutAttachment(ctx, s.owner, s.pet, s.id, pdf("x.pdf"))
			check("put attachment", err)
			_, err = f.store.GetAttachment(ctx, s.owner, s.pet, s.id, s.aid)
			check("get attachment", err)
			check("delete attachment", f.store.DeleteAttachment(ctx, s.owner, s.pet, s.id, s.aid))
		})
	}
	// An attachment of another consultation, through this consultation.
	for _, aid := range []string{otherAtt.ID, zero, "not-a-uuid"} {
		if _, err := f.store.GetAttachment(ctx, f.ownerID, f.petID, c.ID, aid); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("get attachment %s err=%v", aid, err)
		}
		if err := f.store.DeleteAttachment(ctx, f.ownerID, f.petID, c.ID, aid); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("delete attachment %s err=%v", aid, err)
		}
	}
	if _, err := f.store.GetAttachment(ctx, f.ownerID, otherPet, otherC.ID, att.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("attachment through other consultation err=%v", err)
	}

	if _, err := f.store.List(ctx, ownerB, f.petID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("list foreign err=%v", err)
	}
	if _, err := f.store.List(ctx, f.ownerID, "not-a-uuid"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("list invalid err=%v", err)
	}
	foreign := f.consultation("2026-10-01", "")
	foreign.OwnerID = ownerB
	if _, err := f.store.Create(ctx, foreign); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("create foreign err=%v", err)
	}

	// Everything is untouched for the real owner.
	got, err := f.store.Get(ctx, f.ownerID, f.petID, c.ID)
	if err != nil || got.Version != c.Version || got.AttachmentCount != 1 {
		t.Fatalf("owner get=%+v err=%v", got, err)
	}
	if _, err := f.store.GetAttachment(ctx, f.ownerID, otherPet, otherC.ID, otherAtt.ID); err != nil {
		t.Fatalf("other attachment gone: %v", err)
	}
}
