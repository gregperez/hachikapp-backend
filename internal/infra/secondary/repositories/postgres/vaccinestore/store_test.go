package vaccinestore_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
	_ "time/tzdata" // America/Santiago without system zone data

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/database"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/petstore"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/vaccinestore"
	"github.com/gregperez/hachikapp-backend/internal/test/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

// now is fixed so reminder states do not depend on the wall clock.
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
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.vaccine_reminders') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatalf("check schema: %v", err)
	}
	if !exists {
		t.Skip("public.vaccine_reminders missing: run migrations first")
	}
	return pool
}

type fixture struct {
	pool    *pgxpool.Pool
	store   *vaccinestore.Store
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
	f := fixture{pool: pool, store: vaccinestore.New(db), pets: petstore.New(db), loc: loc}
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
VALUES ('Vaccine Owner', $1, 'x', true) RETURNING id::text`, email).Scan(&id); err != nil {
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

func intp(v int) *int { return &v }

// dose builds a normalized dose as the service would.
func (f fixture) dose(name, applied string, kind domain.VaccinePeriodKind, value *int) domain.Vaccine {
	appliedOn := date(applied)
	return domain.Vaccine{
		PetID: f.petID, OwnerID: f.ownerID, Name: name, SeriesKey: domain.SeriesKey(name),
		AppliedOn: appliedOn, PeriodKind: kind, PeriodValue: value,
		NextDueOn: domain.ComputeNextDue(appliedOn, kind, value),
		VetName:   "Dra. Soto", Place: "Clínica Norte",
	}
}

func (f fixture) create(t *testing.T, v domain.Vaccine) domain.Vaccine {
	t.Helper()
	got, err := f.store.Create(context.Background(), v, f.loc, now)
	if err != nil {
		t.Fatalf("create %s %s: %v", v.Name, v.AppliedOn.Format("2006-01-02"), err)
	}
	return got
}

type reminder struct {
	status string
	fireAt time.Time
}

func (f fixture) reminders(t *testing.T, vaccineID string) map[domain.ReminderKind]reminder {
	t.Helper()
	rows, err := f.pool.Query(context.Background(), `SELECT kind, status, fire_at FROM public.vaccine_reminders WHERE vaccine_id = $1::uuid`, vaccineID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[domain.ReminderKind]reminder{}
	for rows.Next() {
		var kind string
		var r reminder
		if err := rows.Scan(&kind, &r.status, &r.fireAt); err != nil {
			t.Fatal(err)
		}
		out[domain.ReminderKind(kind)] = r
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func (f fixture) pendingCount(t *testing.T, vaccineID string) int {
	t.Helper()
	n := 0
	for _, r := range f.reminders(t, vaccineID) {
		if r.status == "pending" {
			n++
		}
	}
	return n
}

// expectScheduled checks all three reminders exist at their 09:00 Santiago times with the given statuses.
func (f fixture) expectScheduled(t *testing.T, vaccineID string, nextDue time.Time, statuses map[domain.ReminderKind]string) {
	t.Helper()
	got := f.reminders(t, vaccineID)
	want := domain.ReminderTimes(nextDue, f.loc)
	if len(got) != 3 {
		t.Fatalf("reminders=%v, want 3", got)
	}
	for kind, at := range want {
		r, ok := got[kind]
		if !ok {
			t.Fatalf("missing %s reminder", kind)
		}
		if !r.fireAt.Equal(at) {
			t.Fatalf("%s fire_at=%s want %s", kind, r.fireAt, at)
		}
		if r.status != statuses[kind] {
			t.Fatalf("%s status=%s want %s", kind, r.status, statuses[kind])
		}
	}
}

var allPending = map[domain.ReminderKind]string{
	domain.ReminderDueSoon: "pending", domain.ReminderDueToday: "pending", domain.ReminderOverdue: "pending",
}

func TestCreateSchedulesThreeReminders(t *testing.T) {
	f := newFixture(t, "vaccine-create@example.test")
	v := f.dose("Antirrábica", "2026-06-01", domain.PeriodMonths, intp(1))
	got := f.create(t, v)
	if got.ID == "" || got.Version != 1 || got.CreatedAt.IsZero() || got.UpdatedAt.IsZero() {
		t.Fatalf("created=%+v", got)
	}
	if got.Name != "Antirrábica" || got.SeriesKey != "antirrábica" || got.PetID != f.petID || got.OwnerID != f.ownerID {
		t.Fatalf("created=%+v", got)
	}
	if !got.AppliedOn.Equal(date("2026-06-01")) || got.NextDueOn == nil || !got.NextDueOn.Equal(date("2026-07-01")) {
		t.Fatalf("dates applied=%s next=%v", got.AppliedOn, got.NextDueOn)
	}
	if got.PeriodKind != domain.PeriodMonths || got.PeriodValue == nil || *got.PeriodValue != 1 || got.NextDueManual {
		t.Fatalf("period=%+v", got)
	}
	if got.VetName != "Dra. Soto" || got.Place != "Clínica Norte" || got.HasPhoto || got.HasCertificate {
		t.Fatalf("details=%+v", got)
	}
	f.expectScheduled(t, got.ID, date("2026-07-01"), allPending)

	read, err := f.store.Get(context.Background(), f.ownerID, f.petID, domain.DoseVaccine, got.ID)
	if err != nil || read.ID != got.ID || !read.AppliedOn.Equal(got.AppliedOn) || read.Version != 1 {
		t.Fatalf("get=%+v err=%v", read, err)
	}
}

func TestRemindersInPastAreCancelled(t *testing.T) {
	f := newFixture(t, "vaccine-past@example.test")
	v := f.dose("Óctuple", "2026-05-01", domain.PeriodMonths, intp(1))
	due := date("2026-06-04")
	v.NextDueOn, v.NextDueManual = &due, true
	got := f.create(t, v)
	if !got.NextDueManual || !got.NextDueOn.Equal(due) {
		t.Fatalf("manual due=%+v", got)
	}
	f.expectScheduled(t, got.ID, due, map[domain.ReminderKind]string{
		domain.ReminderDueSoon: "cancelled", domain.ReminderDueToday: "pending", domain.ReminderOverdue: "pending",
	})
}

func TestNewDoseSupersedesPrevious(t *testing.T) {
	f := newFixture(t, "vaccine-supersede@example.test")
	first := f.create(t, f.dose("Antirrábica", "2026-01-10", domain.PeriodYearly, nil))
	f.expectScheduled(t, first.ID, date("2027-01-10"), allPending)
	second := f.create(t, f.dose("ANTIRRÁBICA", "2026-05-10", domain.PeriodYearly, nil))
	if f.pendingCount(t, first.ID) != 0 || len(f.reminders(t, first.ID)) != 3 {
		t.Fatalf("first reminders=%v", f.reminders(t, first.ID))
	}
	f.expectScheduled(t, second.ID, date("2027-05-10"), allPending)

	other := f.create(t, f.dose("Óctuple", "2026-03-01", domain.PeriodYearly, nil))
	if f.pendingCount(t, second.ID) != 3 || f.pendingCount(t, other.ID) != 3 {
		t.Fatal("another series must not cancel antirrábica")
	}
	list, err := f.store.List(context.Background(), f.ownerID, f.petID, domain.DoseVaccine)
	if err != nil || len(list) != 3 {
		t.Fatalf("list=%v err=%v", list, err)
	}
	if list[0].ID != second.ID || list[1].ID != other.ID || list[2].ID != first.ID {
		t.Fatalf("order=%s,%s,%s", list[0].Name, list[1].Name, list[2].Name)
	}
}

func TestSeriesRecomputeOnEdit(t *testing.T) {
	f := newFixture(t, "vaccine-edit@example.test")
	first := f.create(t, f.dose("Antirrábica", "2026-01-10", domain.PeriodYearly, nil))
	second := f.create(t, f.dose("Antirrábica", "2026-05-10", domain.PeriodYearly, nil))

	edit := second
	edit.AppliedOn = date("2025-12-01")
	edit.NextDueOn = domain.ComputeNextDue(edit.AppliedOn, edit.PeriodKind, edit.PeriodValue)
	updated, err := f.store.Update(context.Background(), edit, second.Version, f.loc, now)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Version != 2 || !updated.AppliedOn.Equal(date("2025-12-01")) || !updated.CreatedAt.Equal(second.CreatedAt) {
		t.Fatalf("updated=%+v", updated)
	}
	f.expectScheduled(t, first.ID, date("2027-01-10"), allPending)
	if f.pendingCount(t, second.ID) != 0 {
		t.Fatalf("second reminders=%v", f.reminders(t, second.ID))
	}

	// Moving it back to the latest date reschedules its reminders at the new due date.
	edit = updated
	edit.AppliedOn = date("2026-05-20")
	edit.NextDueOn = domain.ComputeNextDue(edit.AppliedOn, edit.PeriodKind, edit.PeriodValue)
	if _, err := f.store.Update(context.Background(), edit, updated.Version, f.loc, now); err != nil {
		t.Fatal(err)
	}
	f.expectScheduled(t, second.ID, date("2027-05-20"), allPending)
	if f.pendingCount(t, first.ID) != 0 {
		t.Fatalf("first reminders=%v", f.reminders(t, first.ID))
	}
}

func TestRenameMovesSeries(t *testing.T) {
	f := newFixture(t, "vaccine-rename@example.test")
	rabies1 := f.create(t, f.dose("Antirrábica", "2026-01-10", domain.PeriodYearly, nil))
	octuple := f.create(t, f.dose("Óctuple", "2026-02-01", domain.PeriodYearly, nil))
	rabies2 := f.create(t, f.dose("Antirrábica", "2026-05-10", domain.PeriodYearly, nil))

	edit := rabies2
	edit.Name, edit.SeriesKey = "Óctuple", domain.SeriesKey("Óctuple")
	moved, err := f.store.Update(context.Background(), edit, rabies2.Version, f.loc, now)
	if err != nil {
		t.Fatal(err)
	}
	if moved.SeriesKey != "óctuple" {
		t.Fatalf("series=%q", moved.SeriesKey)
	}
	f.expectScheduled(t, rabies1.ID, date("2027-01-10"), allPending)
	f.expectScheduled(t, rabies2.ID, date("2027-05-10"), allPending)
	if f.pendingCount(t, octuple.ID) != 0 {
		t.Fatalf("octuple reminders=%v", f.reminders(t, octuple.ID))
	}
}

func TestDeleteLatestRestoresPrevious(t *testing.T) {
	f := newFixture(t, "vaccine-delete@example.test")
	first := f.create(t, f.dose("Antirrábica", "2026-01-10", domain.PeriodYearly, nil))
	second := f.create(t, f.dose("Antirrábica", "2026-05-10", domain.PeriodYearly, nil))
	if err := f.store.Delete(context.Background(), f.ownerID, f.petID, domain.DoseVaccine, second.ID, f.loc, now); err != nil {
		t.Fatal(err)
	}
	f.expectScheduled(t, first.ID, date("2027-01-10"), allPending)
	if got := f.reminders(t, second.ID); len(got) != 0 {
		t.Fatalf("deleted dose reminders=%v", got)
	}
	if _, err := f.store.Get(context.Background(), f.ownerID, f.petID, domain.DoseVaccine, second.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("get deleted: %v", err)
	}
	if err := f.store.Delete(context.Background(), f.ownerID, f.petID, domain.DoseVaccine, second.ID, f.loc, now); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
}

func TestSentRemindersUntouched(t *testing.T) {
	f := newFixture(t, "vaccine-sent@example.test")
	first := f.create(t, f.dose("Antirrábica", "2026-01-10", domain.PeriodYearly, nil))
	before := f.reminders(t, first.ID)[domain.ReminderDueSoon]
	if _, err := f.pool.Exec(context.Background(), `UPDATE public.vaccine_reminders SET status = 'sent', sent_at = now()
WHERE vaccine_id = $1::uuid AND kind = 'due_soon'`, first.ID); err != nil {
		t.Fatal(err)
	}

	edit := first
	edit.AppliedOn = date("2026-02-10")
	edit.NextDueOn = domain.ComputeNextDue(edit.AppliedOn, edit.PeriodKind, edit.PeriodValue)
	if _, err := f.store.Update(context.Background(), edit, first.Version, f.loc, now); err != nil {
		t.Fatal(err)
	}
	got := f.reminders(t, first.ID)
	if got[domain.ReminderDueSoon].status != "sent" || !got[domain.ReminderDueSoon].fireAt.Equal(before.fireAt) {
		t.Fatalf("sent reminder changed: %+v", got[domain.ReminderDueSoon])
	}
	want := domain.ReminderTimes(date("2027-02-10"), f.loc)
	if got[domain.ReminderDueToday].status != "pending" || !got[domain.ReminderDueToday].fireAt.Equal(want[domain.ReminderDueToday]) {
		t.Fatalf("due_today=%+v", got[domain.ReminderDueToday])
	}

	f.create(t, f.dose("Antirrábica", "2026-05-10", domain.PeriodYearly, nil))
	got = f.reminders(t, first.ID)
	if got[domain.ReminderDueSoon].status != "sent" || got[domain.ReminderDueToday].status != "cancelled" || got[domain.ReminderOverdue].status != "cancelled" {
		t.Fatalf("after supersede=%+v", got)
	}
}

func TestSingleHasNoReminders(t *testing.T) {
	f := newFixture(t, "vaccine-single@example.test")
	yearly := f.create(t, f.dose("Antirrábica", "2026-01-10", domain.PeriodYearly, nil))
	single := f.create(t, f.dose("Antirrábica", "2026-05-10", domain.PeriodSingle, nil))
	if single.NextDueOn != nil || single.PeriodValue != nil {
		t.Fatalf("single=%+v", single)
	}
	if got := f.reminders(t, single.ID); len(got) != 0 {
		t.Fatalf("single reminders=%v", got)
	}
	if f.pendingCount(t, yearly.ID) != 0 {
		t.Fatalf("superseded yearly reminders=%v", f.reminders(t, yearly.ID))
	}
}

func TestLimit200(t *testing.T) {
	f := newFixture(t, "vaccine-limit@example.test")
	if _, err := f.pool.Exec(context.Background(), `INSERT INTO public.pet_vaccines (pet_id, owner_id, name, series_key, applied_on, period_kind)
SELECT $1::uuid, $2::uuid, 'Dosis ' || g, 'dosis ' || g, DATE '2026-01-01', 'single'
FROM generate_series(1, $3::int - 1) AS g`, f.petID, f.ownerID, domain.MaxVaccinesPerPet); err != nil {
		t.Fatal(err)
	}
	f.create(t, f.dose("Antirrábica", "2026-05-10", domain.PeriodYearly, nil))
	_, err := f.store.Create(context.Background(), f.dose("Óctuple", "2026-05-10", domain.PeriodYearly, nil), f.loc, now)
	if !errors.Is(err, domain.ErrVaccineLimitReached) {
		t.Fatalf("201st dose: %v", err)
	}
	list, err := f.store.List(context.Background(), f.ownerID, f.petID, domain.DoseVaccine)
	if err != nil || len(list) != domain.MaxVaccinesPerPet {
		t.Fatalf("list len=%d err=%v", len(list), err)
	}
}

func TestStaleVersion(t *testing.T) {
	f := newFixture(t, "vaccine-stale@example.test")
	v := f.create(t, f.dose("Antirrábica", "2026-01-10", domain.PeriodYearly, nil))
	edit := v
	edit.Place = "Otra clínica"
	if _, err := f.store.Update(context.Background(), edit, v.Version+5, f.loc, now); !errors.Is(err, domain.ErrStaleVersion) {
		t.Fatalf("future version: %v", err)
	}
	updated, err := f.store.Update(context.Background(), edit, v.Version, f.loc, now)
	if err != nil || updated.Version != v.Version+1 || updated.Place != "Otra clínica" {
		t.Fatalf("updated=%+v err=%v", updated, err)
	}
	if _, err := f.store.Update(context.Background(), edit, v.Version, f.loc, now); !errors.Is(err, domain.ErrStaleVersion) {
		t.Fatalf("old version: %v", err)
	}
}

func TestForeignOwnerNotFound(t *testing.T) {
	f := newFixture(t, "vaccine-owner-a@example.test")
	ctx := context.Background()
	ownerB := createUser(t, f.pool, "vaccine-owner-b@example.test")
	otherPet := f.createPet(t, f.ownerID, "Toby")
	v := f.create(t, f.dose("Antirrábica", "2026-01-10", domain.PeriodYearly, nil))
	if err := f.store.PutFile(ctx, f.ownerID, f.petID, domain.DoseVaccine, v.ID, domain.VaccineFile{Kind: domain.VaccineFilePhoto, ContentType: "image/jpeg", Data: []byte{1}}); err != nil {
		t.Fatal(err)
	}

	type scope struct{ name, owner, pet, id string }
	scopes := []scope{
		{"foreign owner", ownerB, f.petID, v.ID},
		{"other pet", f.ownerID, otherPet, v.ID},
		{"unknown id", f.ownerID, f.petID, "00000000-0000-0000-0000-000000000000"},
		{"invalid id", f.ownerID, f.petID, "not-a-uuid"},
		{"invalid pet", f.ownerID, "not-a-uuid", v.ID},
		{"invalid owner", "not-a-uuid", f.petID, v.ID},
	}
	for _, s := range scopes {
		t.Run(s.name, func(t *testing.T) {
			check := func(op string, err error) {
				t.Helper()
				if !errors.Is(err, domain.ErrNotFound) {
					t.Fatalf("%s: %v", op, err)
				}
			}
			_, err := f.store.Get(ctx, s.owner, s.pet, domain.DoseVaccine, s.id)
			check("get", err)
			edit := v
			edit.OwnerID, edit.PetID, edit.ID = s.owner, s.pet, s.id
			_, err = f.store.Update(ctx, edit, v.Version, f.loc, now)
			check("update", err)
			check("delete", f.store.Delete(ctx, s.owner, s.pet, domain.DoseVaccine, s.id, f.loc, now))
			check("put file", f.store.PutFile(ctx, s.owner, s.pet, domain.DoseVaccine, s.id, domain.VaccineFile{Kind: domain.VaccineFileCertificate, ContentType: "application/pdf", Data: []byte("%PDF-")}))
			_, err = f.store.GetFile(ctx, s.owner, s.pet, domain.DoseVaccine, s.id, domain.VaccineFilePhoto)
			check("get file", err)
			check("delete file", f.store.DeleteFile(ctx, s.owner, s.pet, domain.DoseVaccine, s.id, domain.VaccineFilePhoto))
		})
	}

	_, err := f.store.List(ctx, ownerB, f.petID, domain.DoseVaccine)
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("list foreign: %v", err)
	}
	_, err = f.store.List(ctx, f.ownerID, "not-a-uuid", domain.DoseVaccine)
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("list invalid: %v", err)
	}
	foreign := f.dose("Óctuple", "2026-01-10", domain.PeriodYearly, nil)
	foreign.OwnerID = ownerB
	if _, err := f.store.Create(ctx, foreign, f.loc, now); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("create foreign: %v", err)
	}

	// The real owner still sees the untouched dose and its file.
	got, err := f.store.Get(ctx, f.ownerID, f.petID, domain.DoseVaccine, v.ID)
	if err != nil || got.Version != v.Version || !got.HasPhoto {
		t.Fatalf("owner get=%+v err=%v", got, err)
	}
	if empty, err := f.store.List(ctx, f.ownerID, otherPet, domain.DoseVaccine); err != nil || len(empty) != 0 {
		t.Fatalf("other pet list=%v err=%v", empty, err)
	}
}

func TestConcurrentCreatesKeepOneActiveSeries(t *testing.T) {
	f := newFixture(t, "vaccine-concurrent@example.test")
	ctx := context.Background()
	for round := 0; round < 5; round++ {
		petID := f.createPet(t, f.ownerID, "Concurrente")
		dates := []string{"2026-01-01", "2026-01-04", "2026-01-02", "2026-01-03"}
		ids := make([]string, len(dates))
		errs := make([]error, len(dates))
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i, d := range dates {
			wg.Add(1)
			go func(i int, d string) {
				defer wg.Done()
				v := f.dose("Antirrábica", d, domain.PeriodYearly, nil)
				v.PetID = petID
				<-start
				got, err := f.store.Create(ctx, v, f.loc, now)
				ids[i], errs[i] = got.ID, err
			}(i, d)
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d create %s: %v", round, dates[i], err)
			}
		}
		for i, d := range dates {
			pending := f.pendingCount(t, ids[i])
			if d == "2026-01-04" {
				f.expectScheduled(t, ids[i], date("2027-01-04"), allPending)
			} else if pending != 0 {
				t.Fatalf("round %d dose %s pending=%d", round, d, pending)
			}
		}
	}
}

func TestFilesRoundTripAndCascade(t *testing.T) {
	f := newFixture(t, "vaccine-files@example.test")
	ctx := context.Background()
	v := f.create(t, f.dose("Antirrábica", "2026-01-10", domain.PeriodYearly, nil))
	at := time.Date(2026, 6, 1, 15, 4, 5, 0, time.UTC)
	photo := domain.VaccineFile{Kind: domain.VaccineFilePhoto, ContentType: "image/jpeg", Filename: "carnet.jpg", Data: []byte{0xff, 0xd8, 1, 2}, UpdatedAt: at}
	cert := domain.VaccineFile{Kind: domain.VaccineFileCertificate, ContentType: "application/pdf", Filename: "certificado.pdf", Data: []byte("%PDF-1.7 test")}
	if err := f.store.PutFile(ctx, f.ownerID, f.petID, domain.DoseVaccine, v.ID, photo); err != nil {
		t.Fatal(err)
	}
	got, err := f.store.Get(ctx, f.ownerID, f.petID, domain.DoseVaccine, v.ID)
	if err != nil || !got.HasPhoto || got.HasCertificate || got.Version != v.Version {
		t.Fatalf("after photo=%+v err=%v", got, err)
	}
	if _, err := f.store.GetFile(ctx, f.ownerID, f.petID, domain.DoseVaccine, v.ID, domain.VaccineFileCertificate); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing certificate: %v", err)
	}
	if err := f.store.PutFile(ctx, f.ownerID, f.petID, domain.DoseVaccine, v.ID, cert); err != nil {
		t.Fatal(err)
	}
	read, err := f.store.GetFile(ctx, f.ownerID, f.petID, domain.DoseVaccine, v.ID, domain.VaccineFilePhoto)
	if err != nil || read.Kind != photo.Kind || read.ContentType != photo.ContentType || read.Filename != photo.Filename ||
		!bytes.Equal(read.Data, photo.Data) || !read.UpdatedAt.Equal(at) {
		t.Fatalf("photo=%+v err=%v", read, err)
	}
	readCert, err := f.store.GetFile(ctx, f.ownerID, f.petID, domain.DoseVaccine, v.ID, domain.VaccineFileCertificate)
	if err != nil || !bytes.Equal(readCert.Data, cert.Data) || readCert.Filename != cert.Filename || readCert.UpdatedAt.IsZero() {
		t.Fatalf("certificate=%+v err=%v", readCert, err)
	}

	replaced := domain.VaccineFile{Kind: domain.VaccineFilePhoto, ContentType: "image/png", Filename: "nuevo.png", Data: []byte{0x89, 'P', 'N', 'G'}}
	if err := f.store.PutFile(ctx, f.ownerID, f.petID, domain.DoseVaccine, v.ID, replaced); err != nil {
		t.Fatal(err)
	}
	read, err = f.store.GetFile(ctx, f.ownerID, f.petID, domain.DoseVaccine, v.ID, domain.VaccineFilePhoto)
	if err != nil || read.ContentType != "image/png" || read.Filename != "nuevo.png" || !bytes.Equal(read.Data, replaced.Data) {
		t.Fatalf("replaced=%+v err=%v", read, err)
	}

	if err := f.store.DeleteFile(ctx, f.ownerID, f.petID, domain.DoseVaccine, v.ID, domain.VaccineFilePhoto); err != nil {
		t.Fatal(err)
	}
	if err := f.store.DeleteFile(ctx, f.ownerID, f.petID, domain.DoseVaccine, v.ID, domain.VaccineFilePhoto); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
	got, err = f.store.Get(ctx, f.ownerID, f.petID, domain.DoseVaccine, v.ID)
	if err != nil || got.HasPhoto || !got.HasCertificate || got.Version != v.Version {
		t.Fatalf("after delete photo=%+v err=%v", got, err)
	}
	list, err := f.store.List(ctx, f.ownerID, f.petID, domain.DoseVaccine)
	if err != nil || len(list) != 1 || list[0].HasPhoto || !list[0].HasCertificate {
		t.Fatalf("list=%+v err=%v", list, err)
	}

	if err := f.store.Delete(ctx, f.ownerID, f.petID, domain.DoseVaccine, v.ID, f.loc, now); err != nil {
		t.Fatal(err)
	}
	var files int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM public.pet_vaccine_files WHERE vaccine_id = $1::uuid`, v.ID).Scan(&files); err != nil || files != 0 {
		t.Fatalf("files after delete=%d err=%v", files, err)
	}
}

// The migration lets notifications target a vaccine instead of a tag.
func TestNotificationTargetCheck(t *testing.T) {
	f := newFixture(t, "vaccine-notification@example.test")
	ctx := context.Background()
	v := f.create(t, f.dose("Antirrábica", "2026-01-10", domain.PeriodYearly, nil))
	if _, err := f.pool.Exec(ctx, `INSERT INTO public.notifications (user_id, kind, pet_id, vaccine_id)
VALUES ($1::uuid, 'vaccine_due_soon', $2::uuid, $3::uuid)`, f.ownerID, f.petID, v.ID); err != nil {
		t.Fatalf("vaccine notification: %v", err)
	}
	_, err := f.pool.Exec(ctx, `INSERT INTO public.notifications (user_id, kind, pet_id) VALUES ($1::uuid, 'vaccine_due', $2::uuid)`, f.ownerID, f.petID)
	if err == nil || !strings.Contains(err.Error(), "notifications_target_chk") {
		t.Fatalf("vaccine notification without vaccine: %v", err)
	}
	_, err = f.pool.Exec(ctx, `INSERT INTO public.notifications (user_id, kind, pet_id) VALUES ($1::uuid, 'tag_scanned', $2::uuid)`, f.ownerID, f.petID)
	if err == nil || !strings.Contains(err.Error(), "notifications_target_chk") {
		t.Fatalf("tag notification without tag: %v", err)
	}
	_, err = f.pool.Exec(ctx, `INSERT INTO public.notifications (user_id, kind, pet_id, vaccine_id) VALUES ($1::uuid, 'vaccine_reminder', $2::uuid, $3::uuid)`, f.ownerID, f.petID, v.ID)
	if err == nil || !strings.Contains(err.Error(), "notifications_kind_chk") {
		t.Fatalf("unknown kind: %v", err)
	}
	if err := f.store.Delete(ctx, f.ownerID, f.petID, domain.DoseVaccine, v.ID, f.loc, now); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM public.notifications WHERE user_id = $1::uuid`, f.ownerID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("notifications after dose delete=%d err=%v", n, err)
	}
}

// An unrelated edit must not cancel a reminder that is late but still pending
// (the dispatcher may still deliver it within its grace window).
func TestLatePendingReminderSurvivesEdit(t *testing.T) {
	f := newFixture(t, "vaccine-late@example.test")
	v := f.create(t, f.dose("Antirrábica", "2026-01-10", domain.PeriodYearly, nil))
	dueSoon := domain.ReminderTimes(date("2027-01-10"), f.loc)[domain.ReminderDueSoon]
	later := dueSoon.Add(time.Hour)

	edit := v
	edit.VetName = "Dr. Rojas"
	if _, err := f.store.Update(context.Background(), edit, v.Version, f.loc, later); err != nil {
		t.Fatal(err)
	}
	f.expectScheduled(t, v.ID, date("2027-01-10"), allPending)

	// A due date change still re-derives: the moved due_soon is now in the past.
	edit.Version = v.Version + 1
	edit.AppliedOn = date("2026-01-12")
	edit.NextDueOn = domain.ComputeNextDue(edit.AppliedOn, edit.PeriodKind, edit.PeriodValue)
	if _, err := f.store.Update(context.Background(), edit, edit.Version, f.loc, later.Add(48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.expectScheduled(t, v.ID, date("2027-01-12"), map[domain.ReminderKind]string{
		domain.ReminderDueSoon: "cancelled", domain.ReminderDueToday: "pending", domain.ReminderOverdue: "pending",
	})
}

func TestEditToSingleCancelsReminders(t *testing.T) {
	f := newFixture(t, "vaccine-to-single@example.test")
	v := f.create(t, f.dose("Antirrábica", "2026-01-10", domain.PeriodYearly, nil))
	f.expectScheduled(t, v.ID, date("2027-01-10"), allPending)
	edit := v
	edit.PeriodKind, edit.PeriodValue, edit.NextDueOn, edit.NextDueManual = domain.PeriodSingle, nil, nil, false
	updated, err := f.store.Update(context.Background(), edit, v.Version, f.loc, now)
	if err != nil {
		t.Fatal(err)
	}
	if updated.PeriodKind != domain.PeriodSingle || updated.NextDueOn != nil {
		t.Fatalf("updated=%+v", updated)
	}
	got := f.reminders(t, v.ID)
	if len(got) != 3 {
		t.Fatalf("reminders=%v", got)
	}
	for kind, r := range got {
		if r.status != "cancelled" {
			t.Fatalf("%s status=%s want cancelled", kind, r.status)
		}
	}
}
