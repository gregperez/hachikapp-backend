package vaccinestore_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

const signature = "Dra. Vera Soto, Clínica Sur"

// signed builds a dose of the fixture's pet signed by vetID.
func (f fixture) signed(vetID, name, applied string) domain.Vaccine {
	v := f.dose(name, applied, domain.PeriodYearly, nil)
	v.VetName, v.Place = "Dra. Vera Soto", "Clínica Sur"
	v.RecordedBy, v.RecordedByLabel = vetID, signature
	return v
}

func TestSignedDoseRoundTripsAndRemindersGoToOwner(t *testing.T) {
	f := newFixture(t, "vaccine-signed-owner@example.test")
	vetID := createUser(t, f.pool, "vaccine-signed-vet@example.test")
	ctx := context.Background()

	own := f.create(t, f.dose("Antirrábica", "2026-01-10", domain.PeriodYearly, nil))
	sig := f.create(t, f.signed(vetID, "antirrábica ", "2026-05-02"))
	if sig.RecordedBy != vetID || sig.RecordedByLabel != signature || sig.OwnerID != f.ownerID || !sig.Signed() {
		t.Fatalf("created signed dose=%+v", sig)
	}
	got, err := f.store.Get(ctx, f.ownerID, f.petID, domain.DoseVaccine, sig.ID)
	if err != nil || got.RecordedBy != vetID || got.RecordedByLabel != signature {
		t.Fatalf("get=%+v err=%v", got, err)
	}
	if own.Signed() || own.RecordedBy != "" || own.RecordedByLabel != "" {
		t.Fatalf("owner dose looks signed: %+v", own)
	}

	// Same series: the signed dose is the latest and holds the reminders.
	if n := f.pendingCount(t, own.ID); n != 0 {
		t.Fatalf("owner dose pending=%d, want 0", n)
	}
	f.expectScheduled(t, sig.ID, date("2027-05-02"), allPending)

	fired, _, err := f.store.FireDue(ctx, f.dueSoonAt("2027-05-02").Add(time.Hour), 50, false, stale)
	if err != nil || fired != 1 {
		t.Fatalf("fired=%d err=%v", fired, err)
	}
	if ns := f.notices(t); len(ns) != 1 || ns[0].kind != "vaccine_due_soon" {
		t.Fatalf("owner notices=%v", ns)
	}
	var vetNotices int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM public.notifications WHERE user_id = $1::uuid`, vetID).Scan(&vetNotices); err != nil {
		t.Fatal(err)
	}
	if vetNotices != 0 {
		t.Fatalf("vet got %d notices", vetNotices)
	}
}

func TestSignedDoseUpdateKeepsSigner(t *testing.T) {
	f := newFixture(t, "vaccine-signed-update@example.test")
	vetID := createUser(t, f.pool, "vaccine-signed-update-vet@example.test")
	otherVet := createUser(t, f.pool, "vaccine-signed-update-other@example.test")
	ctx := context.Background()
	sig := f.create(t, f.signed(vetID, "Óctuple", "2026-03-01"))

	// The owner (no signer) cannot touch it.
	edit := sig
	edit.RecordedBy, edit.RecordedByLabel, edit.VetName = "", "", "Otro"
	if _, err := f.store.Update(ctx, edit, sig.Version, f.loc, now); !errors.Is(err, domain.ErrVaccineLocked) {
		t.Fatalf("owner update err=%v, want locked", err)
	}
	// Another vet sees no such dose.
	edit.RecordedBy, edit.RecordedByLabel = otherVet, "Dr. Otro"
	if _, err := f.store.Update(ctx, edit, sig.Version, f.loc, now); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("other vet update err=%v, want not found", err)
	}
	got, err := f.store.Get(ctx, f.ownerID, f.petID, domain.DoseVaccine, sig.ID)
	if err != nil || got.Version != sig.Version || got.VetName != "Dra. Vera Soto" || got.RecordedByLabel != signature {
		t.Fatalf("dose changed: %+v err=%v", got, err)
	}

	// The signer may; the service passes the stored signature back unchanged.
	mine := sig
	mine.AppliedOn = date("2026-03-02")
	mine.NextDueOn = domain.ComputeNextDue(mine.AppliedOn, domain.PeriodYearly, nil)
	updated, err := f.store.Update(ctx, mine, sig.Version, f.loc, now)
	if err != nil {
		t.Fatal(err)
	}
	if updated.RecordedBy != vetID || updated.RecordedByLabel != signature || updated.VetName != "Dra. Vera Soto" ||
		updated.Place != "Clínica Sur" || updated.Version != sig.Version+1 {
		t.Fatalf("updated=%+v", updated)
	}
	f.expectScheduled(t, sig.ID, date("2027-03-02"), allPending)

	// An owner dose stays editable by the owner and is not the vet's.
	own := f.create(t, f.dose("Tos", "2026-03-01", domain.PeriodYearly, nil))
	own.Place = "Casa"
	if _, err := f.store.Update(ctx, own, own.Version, f.loc, now); err != nil {
		t.Fatalf("owner update own dose: %v", err)
	}
	own.RecordedBy = vetID
	if _, err := f.store.Update(ctx, own, own.Version+1, f.loc, now); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("vet update of owner dose err=%v, want not found", err)
	}
}

func TestSignedDoseSurvivesVetDeletionStillLocked(t *testing.T) {
	f := newFixture(t, "vaccine-signed-gone@example.test")
	vetID := createUser(t, f.pool, "vaccine-signed-gone-vet@example.test")
	ctx := context.Background()
	sig := f.create(t, f.signed(vetID, "Antirrábica", "2026-03-01"))

	if _, err := f.pool.Exec(ctx, `DELETE FROM public.users WHERE id = $1::uuid`, vetID); err != nil {
		t.Fatal(err)
	}
	got, err := f.store.Get(ctx, f.ownerID, f.petID, domain.DoseVaccine, sig.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.RecordedBy != "" || got.RecordedByLabel != signature || !got.Signed() {
		t.Fatalf("after vet deletion=%+v", got)
	}
	got.VetName = "Otro"
	if _, err := f.store.Update(ctx, got, got.Version, f.loc, now); !errors.Is(err, domain.ErrVaccineLocked) {
		t.Fatalf("owner update err=%v, want locked", err)
	}
}

func TestDeleteSignedDoseRestoresPreviousReminders(t *testing.T) {
	f := newFixture(t, "vaccine-signed-delete@example.test")
	vetID := createUser(t, f.pool, "vaccine-signed-delete-vet@example.test")
	ctx := context.Background()
	own := f.create(t, f.dose("Antirrábica", "2026-01-10", domain.PeriodYearly, nil))
	sig := f.create(t, f.signed(vetID, "Antirrábica", "2026-05-02"))
	if f.pendingCount(t, own.ID) != 0 {
		t.Fatal("owner dose should be superseded")
	}
	if err := f.store.Delete(ctx, f.ownerID, f.petID, domain.DoseVaccine, sig.ID, f.loc, now); err != nil {
		t.Fatal(err)
	}
	f.expectScheduled(t, own.ID, date("2027-01-10"), allPending)
}
