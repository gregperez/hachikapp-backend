package vaccinestore_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

// deworming builds a normalized deworming dose as the service would.
func (f fixture) deworming(name, applied string, kind domain.VaccinePeriodKind, value *int) domain.Vaccine {
	v := f.dose(name, applied, kind, value)
	v.Kind = domain.DoseDeworming
	return v
}

func TestSameNameInBothKindsKeepsTwoSeries(t *testing.T) {
	f := newFixture(t, "deworming-series@example.test")
	ctx := context.Background()
	vaccine := f.create(t, f.dose("Antirrábica", "2026-01-10", domain.PeriodYearly, nil))
	deworming := f.create(t, f.deworming("antirrábica", "2026-05-10", domain.PeriodYearly, nil))
	if vaccine.Kind != domain.DoseVaccine || deworming.Kind != domain.DoseDeworming {
		t.Fatalf("kinds vaccine=%q deworming=%q", vaccine.Kind, deworming.Kind)
	}
	if vaccine.SeriesKey != deworming.SeriesKey {
		t.Fatalf("series keys differ: %q %q", vaccine.SeriesKey, deworming.SeriesKey)
	}
	// Creating the later deworming must not cancel the vaccine's reminders.
	f.expectScheduled(t, vaccine.ID, date("2027-01-10"), allPending)
	f.expectScheduled(t, deworming.ID, date("2027-05-10"), allPending)

	// A newer vaccine supersedes only the vaccine series.
	newer := f.create(t, f.dose("ANTIRRÁBICA", "2026-05-20", domain.PeriodYearly, nil))
	if f.pendingCount(t, vaccine.ID) != 0 {
		t.Fatalf("old vaccine reminders=%v", f.reminders(t, vaccine.ID))
	}
	f.expectScheduled(t, newer.ID, date("2027-05-20"), allPending)
	f.expectScheduled(t, deworming.ID, date("2027-05-10"), allPending)

	// Deleting the newer vaccine restores the old vaccine, not the deworming.
	if err := f.store.Delete(ctx, f.ownerID, f.petID, domain.DoseVaccine, newer.ID, f.loc, now); err != nil {
		t.Fatal(err)
	}
	f.expectScheduled(t, vaccine.ID, date("2027-01-10"), allPending)
	f.expectScheduled(t, deworming.ID, date("2027-05-10"), allPending)

	// Editing the deworming recomputes only its own series.
	edit := deworming
	edit.AppliedOn = date("2025-12-01")
	edit.NextDueOn = domain.ComputeNextDue(edit.AppliedOn, edit.PeriodKind, edit.PeriodValue)
	if _, err := f.store.Update(ctx, edit, deworming.Version, f.loc, now); err != nil {
		t.Fatal(err)
	}
	f.expectScheduled(t, deworming.ID, date("2026-12-01"), allPending)
	f.expectScheduled(t, vaccine.ID, date("2027-01-10"), allPending)
}

func TestListAndGetAreScopedByKind(t *testing.T) {
	f := newFixture(t, "deworming-scope@example.test")
	ctx := context.Background()
	vaccine := f.create(t, f.dose("Antirrábica", "2026-01-10", domain.PeriodYearly, nil))
	deworming := f.create(t, f.deworming("Antiparasitario interno", "2026-05-10", domain.PeriodMonths, intp(3)))
	if err := f.store.PutFile(ctx, f.ownerID, f.petID, domain.DoseDeworming, deworming.ID,
		domain.VaccineFile{Kind: domain.VaccineFilePhoto, ContentType: "image/jpeg", Data: []byte{1}}); err != nil {
		t.Fatal(err)
	}

	for kind, want := range map[domain.DoseKind]string{domain.DoseVaccine: vaccine.ID, domain.DoseDeworming: deworming.ID} {
		list, err := f.store.List(ctx, f.ownerID, f.petID, kind)
		if err != nil || len(list) != 1 || list[0].ID != want || list[0].Kind != kind {
			t.Fatalf("%s list=%+v err=%v", kind, list, err)
		}
		got, err := f.store.Get(ctx, f.ownerID, f.petID, kind, want)
		if err != nil || got.ID != want || got.Kind != kind {
			t.Fatalf("%s get=%+v err=%v", kind, got, err)
		}
	}

	// The id of one kind is not found through the other.
	for _, c := range []struct {
		kind domain.DoseKind
		dose domain.Vaccine
	}{{domain.DoseDeworming, vaccine}, {domain.DoseVaccine, deworming}} {
		check := func(op string, err error) {
			t.Helper()
			if !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("%s %s with %s id: %v", c.kind, op, c.dose.Kind, err)
			}
		}
		_, err := f.store.Get(ctx, f.ownerID, f.petID, c.kind, c.dose.ID)
		check("get", err)
		edit := c.dose
		edit.Kind = c.kind
		edit.Place = "Otra"
		_, err = f.store.Update(ctx, edit, c.dose.Version, f.loc, now)
		check("update", err)
		check("delete", f.store.Delete(ctx, f.ownerID, f.petID, c.kind, c.dose.ID, f.loc, now))
		check("put file", f.store.PutFile(ctx, f.ownerID, f.petID, c.kind, c.dose.ID,
			domain.VaccineFile{Kind: domain.VaccineFilePhoto, ContentType: "image/jpeg", Data: []byte{2}}))
		_, err = f.store.GetFile(ctx, f.ownerID, f.petID, c.kind, c.dose.ID, domain.VaccineFilePhoto)
		check("get file", err)
		check("delete file", f.store.DeleteFile(ctx, f.ownerID, f.petID, c.kind, c.dose.ID, domain.VaccineFilePhoto))
	}

	// Both doses are untouched.
	for kind, d := range map[domain.DoseKind]domain.Vaccine{domain.DoseVaccine: vaccine, domain.DoseDeworming: deworming} {
		got, err := f.store.Get(ctx, f.ownerID, f.petID, kind, d.ID)
		if err != nil || got.Version != d.Version || got.Place != d.Place {
			t.Fatalf("%s changed: %+v err=%v", kind, got, err)
		}
	}
	file, err := f.store.GetFile(ctx, f.ownerID, f.petID, domain.DoseDeworming, deworming.ID, domain.VaccineFilePhoto)
	if err != nil || len(file.Data) != 1 || file.Data[0] != 1 {
		t.Fatalf("deworming photo=%+v err=%v", file, err)
	}

	// An empty list of one kind still tells a known pet from a foreign one.
	other := f.createPet(t, f.ownerID, "Toby")
	if empty, err := f.store.List(ctx, f.ownerID, other, domain.DoseDeworming); err != nil || len(empty) != 0 {
		t.Fatalf("empty list=%v err=%v", empty, err)
	}
	ownerB := createUser(t, f.pool, "deworming-scope-b@example.test")
	if _, err := f.store.List(ctx, ownerB, f.petID, domain.DoseDeworming); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign list: %v", err)
	}
}

func TestLimit200PerKind(t *testing.T) {
	f := newFixture(t, "deworming-limit@example.test")
	ctx := context.Background()
	if _, err := f.pool.Exec(ctx, `INSERT INTO public.pet_vaccines (pet_id, owner_id, kind, name, series_key, applied_on, period_kind, period_value, next_due_on)
SELECT $1::uuid, $2::uuid, 'deworming', 'Producto ' || g, 'producto ' || g, DATE '2026-01-01', 'months', 3, DATE '2026-04-01'
FROM generate_series(1, $3::int) AS g`, f.petID, f.ownerID, domain.MaxDosesPerPetKind); err != nil {
		t.Fatal(err)
	}
	_, err := f.store.Create(ctx, f.deworming("Collar", "2026-05-10", domain.PeriodMonths, intp(6)), f.loc, now)
	if !errors.Is(err, domain.ErrDewormingLimitReached) || errors.Is(err, domain.ErrVaccineLimitReached) {
		t.Fatalf("201st deworming: %v", err)
	}
	// Vaccines have their own 200.
	f.create(t, f.dose("Antirrábica", "2026-05-10", domain.PeriodYearly, nil))
	if _, err := f.pool.Exec(ctx, `INSERT INTO public.pet_vaccines (pet_id, owner_id, name, series_key, applied_on, period_kind)
SELECT $1::uuid, $2::uuid, 'Dosis ' || g, 'dosis ' || g, DATE '2026-01-01', 'single'
FROM generate_series(1, $3::int - 1) AS g`, f.petID, f.ownerID, domain.MaxDosesPerPetKind); err != nil {
		t.Fatal(err)
	}
	_, err = f.store.Create(ctx, f.dose("Óctuple", "2026-05-10", domain.PeriodYearly, nil), f.loc, now)
	if !errors.Is(err, domain.ErrVaccineLimitReached) {
		t.Fatalf("201st vaccine: %v", err)
	}
	for _, kind := range []domain.DoseKind{domain.DoseVaccine, domain.DoseDeworming} {
		list, err := f.store.List(ctx, f.ownerID, f.petID, kind)
		if err != nil || len(list) != domain.MaxDosesPerPetKind {
			t.Fatalf("%s list len=%d err=%v", kind, len(list), err)
		}
	}
}

func TestShortDewormingCycleSkipsDueSoon(t *testing.T) {
	f := newFixture(t, "deworming-short@example.test")
	ctx := context.Background()
	monthly := f.create(t, f.deworming("Antiparasitario externo", "2026-06-01", domain.PeriodMonths, intp(1)))
	got := f.reminders(t, monthly.ID)
	want := domain.ReminderTimes(date("2026-07-01"), f.loc)
	if _, ok := got[domain.ReminderDueSoon]; ok || len(got) != 2 {
		t.Fatalf("monthly deworming reminders=%v", got)
	}
	for _, k := range []domain.ReminderKind{domain.ReminderDueToday, domain.ReminderOverdue} {
		if got[k].status != "pending" || !got[k].fireAt.Equal(want[k]) {
			t.Fatalf("%s=%+v want %s", k, got[k], want[k])
		}
	}

	// Lengthening the cycle adds due_soon; shortening it again cancels it.
	edit := monthly
	edit.PeriodValue = intp(2)
	edit.NextDueOn = domain.ComputeNextDue(edit.AppliedOn, edit.PeriodKind, edit.PeriodValue)
	longer, err := f.store.Update(ctx, edit, monthly.Version, f.loc, now)
	if err != nil {
		t.Fatal(err)
	}
	f.expectScheduled(t, monthly.ID, date("2026-08-01"), allPending)
	edit = longer
	edit.PeriodKind, edit.PeriodValue = domain.PeriodWeeks, intp(4)
	edit.NextDueOn = domain.ComputeNextDue(edit.AppliedOn, edit.PeriodKind, edit.PeriodValue)
	if _, err := f.store.Update(ctx, edit, longer.Version, f.loc, now); err != nil {
		t.Fatal(err)
	}
	got = f.reminders(t, monthly.ID)
	if got[domain.ReminderDueSoon].status != "cancelled" || f.pendingCount(t, monthly.ID) != 2 {
		t.Fatalf("after shortening=%v", got)
	}

	// A monthly vaccine keeps its three reminders.
	vaccine := f.create(t, f.dose("Antiparasitario externo", "2026-06-01", domain.PeriodMonths, intp(1)))
	f.expectScheduled(t, vaccine.ID, date("2026-07-01"), allPending)
}

func TestFireDueDewormingNotices(t *testing.T) {
	f := newFixture(t, "deworming-fire@example.test")
	ctx := context.Background()
	d := f.create(t, f.deworming("Collar antipulgas", "2026-01-10", domain.PeriodMonths, intp(6)))
	v := f.create(t, f.dose("Collar antipulgas", "2026-01-10", domain.PeriodMonths, intp(6)))
	times := domain.ReminderTimes(date("2026-07-10"), f.loc)
	for _, k := range []domain.ReminderKind{domain.ReminderDueSoon, domain.ReminderDueToday, domain.ReminderOverdue} {
		fired, cancelled, err := f.store.FireDue(ctx, times[k].Add(time.Hour), 50, true, stale)
		if err != nil || fired < 2 || cancelled != 0 {
			t.Fatalf("%s fired=%d cancelled=%d err=%v", k, fired, cancelled, err)
		}
	}
	byDose := func(id string) map[string]string {
		rows, err := f.pool.Query(ctx, `SELECT kind, payload::text FROM public.notifications WHERE vaccine_id = $1::uuid`, id)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[string]string{}
		for rows.Next() {
			var k, p string
			if err := rows.Scan(&k, &p); err != nil {
				t.Fatal(err)
			}
			out[k] = p
		}
		return out
	}
	dn := byDose(d.ID)
	if len(dn) != 3 || dn["deworming_due_soon"] == "" || dn["deworming_due"] == "" || dn["deworming_overdue"] == "" {
		t.Fatalf("deworming notices=%v", dn)
	}
	for _, payload := range dn {
		for _, want := range []string{`"petName": "Luna"`, `"productName": "Collar antipulgas"`, `"dueOn": "2026-07-10"`,
			`"appliedOn": "2026-01-10"`, `"place": "Clínica Norte"`, `"vetName": "Dra. Soto"`} {
			if !strings.Contains(payload, want) {
				t.Fatalf("payload %s lacks %s", payload, want)
			}
		}
		if strings.Contains(payload, "vaccineName") {
			t.Fatalf("deworming payload has vaccineName: %s", payload)
		}
	}
	vn := byDose(v.ID)
	if len(vn) != 3 || vn["vaccine_due_soon"] == "" || vn["vaccine_due"] == "" || vn["vaccine_overdue"] == "" {
		t.Fatalf("vaccine notices=%v", vn)
	}
	for _, payload := range vn {
		if !strings.Contains(payload, `"vaccineName": "Collar antipulgas"`) || strings.Contains(payload, "productName") {
			t.Fatalf("vaccine payload=%s", payload)
		}
	}
	// Deworming reminders send right away, like vaccine ones.
	if n := f.deliveries(t); n != 6 {
		t.Fatalf("deliveries=%d want 6", n)
	}
}

func TestFireDueChecksSeriesByKind(t *testing.T) {
	f := newFixture(t, "deworming-current@example.test")
	ctx := context.Background()
	d := f.create(t, f.deworming("Antirrábica", "2026-01-10", domain.PeriodYearly, nil))
	// A later vaccine with the same name is another series: the deworming
	// stays the latest of its own and its reminder fires.
	f.create(t, f.dose("Antirrábica", "2026-03-01", domain.PeriodYearly, nil))
	fired, _, err := f.store.FireDue(ctx, f.dueSoonAt("2027-01-10").Add(time.Hour), 50, false, stale)
	if err != nil || fired != 1 {
		t.Fatalf("fired=%d err=%v", fired, err)
	}
	if st, _ := f.status(t, d.ID, domain.ReminderDueSoon); st != "sent" {
		t.Fatalf("status=%s", st)
	}
}
