package services_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/services"
)

type historyFixture struct {
	*vetConsultationFixture
	history *services.HistoryService
}

func newHistoryFixture(t *testing.T) *historyFixture {
	t.Helper()
	cf := newVetConsultationFixture(t)
	santiago, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatalf("load zone: %v", err)
	}
	f := &historyFixture{vetConsultationFixture: cf}
	f.history = services.NewHistoryService(cf.store, accessPets{store: cf.access}, santiago).
		WithVetAccess(sharedAccess{cf.access}, cf.shared).
		WithClock(func() time.Time { return cf.now })
	return f
}

func day(s string) time.Time {
	d, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return d
}

// addDose adds a yearly dose of pet A due next.
func (f *historyFixture) addDose(id string, kind domain.DoseKind, applied, due string, superseded bool, signer string) {
	d := day(due)
	f.store.AddDose(domain.Vaccine{
		ID: id, Kind: kind, PetID: accPetA, OwnerID: accOwnerA, Name: "Dosis " + id[len(id)-2:],
		AppliedOn: day(applied), PeriodKind: domain.PeriodYearly, NextDueOn: &d, RecordedBy: signer,
	}, superseded)
}

func validationField(err error) string {
	var verr *domain.PetValidationError
	if !errors.As(err, &verr) || len(verr.Issues) != 1 {
		return ""
	}
	return verr.Issues[0].Field + "=" + verr.Issues[0].Code
}

func TestHistoryPageForOwner(t *testing.T) {
	f := newHistoryFixture(t)
	ctx := context.Background()
	f.give(accVet, domain.AccountVet, domain.AccessActive)
	own := f.ownerCreate(t, consultationOn("2026-12-05"))
	signed := f.vetCreate(t, accVet, consultationOn("2026-12-06"))
	// Today is 2026-12-08 in Santiago.
	f.addDose("d0000000-0000-4000-8000-000000000001", domain.DoseVaccine, "2026-12-07", "2026-12-20", false, "")
	f.addDose("d0000000-0000-4000-8000-000000000002", domain.DoseVaccine, "2025-12-07", "2026-12-07", true, "")
	f.addDose("d0000000-0000-4000-8000-000000000003", domain.DoseDeworming, "2026-01-01", "2026-04-01", false, accVet)

	entries, next, err := f.history.Page(ctx, accOwnerA, accPetA, "", 0)
	if err != nil || next != "" || len(entries) != 5 {
		t.Fatalf("entries=%d next=%q err=%v", len(entries), next, err)
	}
	status := map[string]domain.VaccineStatus{}
	for _, e := range entries {
		switch {
		case e.Dose != nil:
			status[e.ID] = e.Dose.Status
			if e.Dose.SignedByViewer {
				t.Fatalf("owner dose %s signedByViewer", e.ID)
			}
		case e.ID == own.ID:
			if e.Consultation.Locked || !e.Consultation.Deletable {
				t.Fatalf("own consultation flags=%+v", e.Consultation)
			}
		case e.ID == signed.ID:
			if !e.Consultation.Locked || e.Consultation.Deletable || e.Consultation.SignedByViewer {
				t.Fatalf("signed consultation flags=%+v", e.Consultation)
			}
		}
	}
	if status["d0000000-0000-4000-8000-000000000001"] != domain.StatusDueSoon ||
		status["d0000000-0000-4000-8000-000000000002"] != domain.StatusSuperseded ||
		status["d0000000-0000-4000-8000-000000000003"] != domain.StatusOverdue {
		t.Fatalf("statuses=%v", status)
	}
	if entries[0].ID != "d0000000-0000-4000-8000-000000000001" || entries[1].ID != signed.ID || entries[2].ID != own.ID {
		t.Fatalf("order=%s %s %s", entries[0].ID, entries[1].ID, entries[2].ID)
	}

	// The signer lost the access: deletable, not locked.
	f.setStatus(accVet, domain.AccessRevoked)
	entries, _, err = f.history.Page(ctx, accOwnerA, accPetA, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.ID == signed.ID && (e.Consultation.Locked || !e.Consultation.Deletable) {
			t.Fatalf("revoked signer flags=%+v", e.Consultation)
		}
	}
}

func TestHistoryPagingAndLimits(t *testing.T) {
	f := newHistoryFixture(t)
	ctx := context.Background()
	for i := 0; i < 25; i++ {
		f.ownerCreate(t, consultationOn("2026-11-01"))
	}
	first, next, err := f.history.Page(ctx, accOwnerA, accPetA, "", 0)
	if err != nil || len(first) != domain.DefaultHistoryPageLimit || next == "" {
		t.Fatalf("default page=%d next=%q err=%v", len(first), next, err)
	}
	rest, last, err := f.history.Page(ctx, accOwnerA, accPetA, next, domain.MaxHistoryPageLimit)
	if err != nil || len(rest) != 5 || last != "" {
		t.Fatalf("second page=%d next=%q err=%v", len(rest), last, err)
	}
	if domain.CompareHistory(first[len(first)-1], rest[0]) >= 0 {
		t.Fatal("second page does not follow the first")
	}
	one, _, err := f.history.Page(ctx, accOwnerA, accPetA, "", 1)
	if err != nil || len(one) != 1 {
		t.Fatalf("limit 1=%d err=%v", len(one), err)
	}

	before := f.store.Calls()
	for _, limit := range []int{-1, domain.MaxHistoryPageLimit + 1} {
		if _, _, err := f.history.Page(ctx, accOwnerA, accPetA, "", limit); validationField(err) != "limit=range" {
			t.Fatalf("limit %d err=%v", limit, err)
		}
	}
	for _, cursor := range []string{"garbage", next + "x", "eyJ2IjoxfQ"} {
		if _, _, err := f.history.Page(ctx, accOwnerA, accPetA, cursor, 0); !errors.Is(err, domain.ErrInvalidHistoryCursor) {
			t.Fatalf("cursor %q err=%v", cursor, err)
		}
	}
	if f.store.Calls() != before {
		t.Fatal("invalid paging reached the store")
	}

	if _, _, err := f.history.Page(ctx, accOwnerB, accPetA, "", 0); !isNotFound(err) {
		t.Fatalf("foreign owner err=%v", err)
	}
	if _, _, err := f.history.Page(ctx, accOwnerA, "not-a-uuid", "", 0); !isNotFound(err) {
		t.Fatalf("invalid pet err=%v", err)
	}
}

func TestHistoryPageAsVet(t *testing.T) {
	f := newHistoryFixture(t)
	ctx := context.Background()
	f.give(accVet, domain.AccountVet, domain.AccessActive)
	f.give(accVet2, domain.AccountVet, domain.AccessActive)
	own := f.ownerCreate(t, consultationOn("2026-12-01"))
	mine := f.vetCreate(t, accVet, consultationOn("2026-12-02"))
	theirs := f.vetCreate(t, accVet2, consultationOn("2026-12-03"))
	f.addDose("d0000000-0000-4000-8000-000000000011", domain.DoseVaccine, "2026-12-04", "2027-12-04", false, accVet)
	f.addDose("d0000000-0000-4000-8000-000000000012", domain.DoseDeworming, "2026-12-04", "2027-12-04", false, accVet2)

	entries, next, err := f.history.PageAsVet(ctx, accVet, accPetA, "", 0)
	if err != nil || next != "" || len(entries) != 5 {
		t.Fatalf("vet entries=%d next=%q err=%v", len(entries), next, err)
	}
	mineBy := map[string]bool{}
	for _, e := range entries {
		if e.Consultation != nil {
			mineBy[e.ID] = e.Consultation.SignedByViewer
		} else {
			mineBy[e.ID] = e.Dose.SignedByViewer
			if e.Dose.Status != domain.StatusUpToDate {
				t.Fatalf("dose %s status %q", e.ID, e.Dose.Status)
			}
		}
	}
	if mineBy[own.ID] || !mineBy[mine.ID] || mineBy[theirs.ID] ||
		!mineBy["d0000000-0000-4000-8000-000000000011"] || mineBy["d0000000-0000-4000-8000-000000000012"] {
		t.Fatalf("signedByViewer=%v", mineBy)
	}

	f.setStatus(accVet, domain.AccessRevoked)
	f.give(accWalker, domain.AccountWalker, domain.AccessActive)
	f.give(accVetSuspended, domain.AccountVet, domain.AccessActive)
	before := f.store.Calls()
	for _, user := range []string{accVet, accWalker, accVetSuspended, accOwnerB} {
		if _, _, err := f.history.PageAsVet(ctx, user, accPetA, "", 0); !isNotFound(err) {
			t.Fatalf("%s err=%v", user, err)
		}
	}
	if _, _, err := f.history.PageAsVet(ctx, accVet2, accPetB, "", 0); !isNotFound(err) {
		t.Fatalf("foreign pet err=%v", err)
	}
	if f.store.Calls() != before {
		t.Fatal("a denied request reached the store")
	}
	// Bad paging is rejected for an allowed vet as well.
	if _, _, err := f.history.PageAsVet(ctx, accVet2, accPetA, "garbage", 0); !errors.Is(err, domain.ErrInvalidHistoryCursor) {
		t.Fatalf("vet cursor err=%v", err)
	}
}
