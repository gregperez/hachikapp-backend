package consultationstore_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

// dose stores a dose of the fixture's pet through the dose store.
func (f fixture) dose(t *testing.T, kind domain.DoseKind, name, applied string) domain.Vaccine {
	t.Helper()
	appliedOn := date(applied)
	period, value := domain.PeriodYearly, (*int)(nil)
	if kind == domain.DoseDeworming {
		three := 3
		period, value = domain.PeriodMonths, &three
	}
	v, err := f.doses.Create(context.Background(), domain.Vaccine{
		Kind: kind, PetID: f.petID, OwnerID: f.ownerID, Name: name, SeriesKey: domain.SeriesKey(name),
		AppliedOn: appliedOn, PeriodKind: period, PeriodValue: value,
		NextDueOn: domain.ComputeNextDue(appliedOn, period, value),
	}, f.loc, now)
	if err != nil {
		t.Fatalf("create dose %s %s: %v", name, applied, err)
	}
	return v
}

// seedTimeline stores consultations and doses with every kind of tie: same
// day and time, timed and untimed on one day, the three sources on one day,
// and superseded doses. It returns the number of entries.
func (f fixture) seedTimeline(t *testing.T) int {
	t.Helper()
	for i := 0; i < 3; i++ {
		f.create(t, f.consultation("2026-12-01", "10:00"))
		f.create(t, f.consultation("2026-12-01", ""))
	}
	f.create(t, f.consultation("2026-12-01", "23:59"))
	f.create(t, f.consultation("2026-12-01", "00:00"))
	f.create(t, f.consultation("2026-11-15", ""))
	f.dose(t, domain.DoseVaccine, "Antirrábica", "2026-12-01")
	f.dose(t, domain.DoseVaccine, "Antirrábica", "2025-12-01") // superseded
	f.dose(t, domain.DoseVaccine, "Óctuple", "2026-12-01")
	f.dose(t, domain.DoseDeworming, "Drontal", "2026-12-01")
	f.dose(t, domain.DoseDeworming, "Drontal", "2026-09-01") // superseded
	f.dose(t, domain.DoseDeworming, "Bravecto", "2026-11-15")
	return 15
}

func (f fixture) page(t *testing.T, cursor *domain.HistoryCursor, limit int) ([]domain.HistoryEntry, *domain.HistoryCursor) {
	t.Helper()
	entries, next, err := f.store.Page(context.Background(), f.ownerID, f.petID, cursor, limit)
	if err != nil {
		t.Fatalf("page: %v", err)
	}
	return entries, next
}

// walk reads every page of size limit and returns the entries in order.
func (f fixture) walk(t *testing.T, limit int, between func(page int)) []domain.HistoryEntry {
	t.Helper()
	var (
		all    []domain.HistoryEntry
		cursor *domain.HistoryCursor
	)
	for page := 0; ; page++ {
		if page > 100 {
			t.Fatal("pagination does not end")
		}
		entries, next := f.page(t, cursor, limit)
		if len(entries) > limit || (next != nil && len(entries) != limit) {
			t.Fatalf("page %d: %d entries, next=%v", page, len(entries), next)
		}
		all = append(all, entries...)
		if next == nil {
			return all
		}
		if domain.CompareHistory(next.Entry(), entries[len(entries)-1]) != 0 || next.ID != entries[len(entries)-1].ID {
			t.Fatalf("page %d: next=%+v, want last entry's cursor", page, *next)
		}
		// The cursor survives its opaque encoding.
		decoded, err := domain.DecodeHistoryCursor(domain.EncodeHistoryCursor(*next))
		if err != nil {
			t.Fatal(err)
		}
		cursor = &decoded
		if between != nil {
			between(page)
		}
	}
}

func assertTimeline(t *testing.T, entries []domain.HistoryEntry) {
	t.Helper()
	seen := map[string]bool{}
	for i, e := range entries {
		key := string(e.Source) + "/" + e.ID
		if seen[key] {
			t.Fatalf("entry %d %s repeated", i, key)
		}
		seen[key] = true
		if i > 0 && domain.CompareHistory(entries[i-1], e) >= 0 {
			t.Fatalf("entries %d and %d out of order: %+v then %+v", i-1, i, entries[i-1].Cursor(), e.Cursor())
		}
		switch e.Source {
		case domain.HistoryConsultation:
			if e.Consultation == nil || e.Dose != nil || e.Consultation.ID != e.ID ||
				!e.Consultation.OccurredOn.Equal(e.OccurredOn) {
				t.Fatalf("consultation entry %d: %+v", i, e)
			}
		default:
			if e.Dose == nil || e.Consultation != nil || e.Dose.ID != e.ID || e.OccurredTime != nil ||
				!e.Dose.AppliedOn.Equal(e.OccurredOn) {
				t.Fatalf("dose entry %d: %+v", i, e)
			}
		}
	}
}

func TestHistoryMergesSourcesInOrder(t *testing.T) {
	f := newFixture(t, "consult-history-order@example.test")
	total := f.seedTimeline(t)
	all, next := f.page(t, nil, 50)
	if next != nil || len(all) != total {
		t.Fatalf("entries=%d next=%v, want %d and no next page", len(all), next, total)
	}
	assertTimeline(t, all)

	counts := map[domain.HistorySource]int{}
	superseded := 0
	for _, e := range all {
		counts[e.Source]++
		if e.Dose != nil {
			switch e.Dose.Status {
			case domain.StatusSuperseded:
				superseded++
			case "":
			default:
				t.Fatalf("dose %s status %q, want superseded or empty", e.Dose.Name, e.Dose.Status)
			}
		}
	}
	if counts[domain.HistoryConsultation] != 9 || counts[domain.HistoryVaccine] != 3 || counts[domain.HistoryDeworming] != 3 || superseded != 2 {
		t.Fatalf("counts=%v superseded=%d", counts, superseded)
	}
	// 2026-12-01: timed consultations (latest time first), then untimed ones,
	// then deworming, then vaccines.
	want := []struct {
		source domain.HistorySource
		at     string
	}{
		{domain.HistoryConsultation, "23:59"}, {domain.HistoryConsultation, "10:00"}, {domain.HistoryConsultation, "10:00"},
		{domain.HistoryConsultation, "10:00"}, {domain.HistoryConsultation, "00:00"}, {domain.HistoryConsultation, ""},
		{domain.HistoryConsultation, ""}, {domain.HistoryConsultation, ""}, {domain.HistoryDeworming, ""},
		{domain.HistoryVaccine, ""}, {domain.HistoryVaccine, ""},
	}
	for i, w := range want {
		e := all[i]
		at := ""
		if e.OccurredTime != nil {
			at = *e.OccurredTime
		}
		if e.Source != w.source || at != w.at || !e.OccurredOn.Equal(date("2026-12-01")) {
			t.Fatalf("entry %d=%s %s %s, want %s %s", i, e.Source, e.OccurredOn.Format("2006-01-02"), at, w.source, w.at)
		}
	}
}

func TestHistoryPagesVisitEachEntryOnce(t *testing.T) {
	f := newFixture(t, "consult-history-pages@example.test")
	total := f.seedTimeline(t)
	full, _ := f.page(t, nil, 50)
	for _, limit := range []int{1, 2, 3, 5, 7, total, total + 1} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			got := f.walk(t, limit, nil)
			if len(got) != total {
				t.Fatalf("walked %d entries, want %d", len(got), total)
			}
			for i := range full {
				if got[i].Source != full[i].Source || got[i].ID != full[i].ID {
					t.Fatalf("entry %d=%s/%s want %s/%s", i, got[i].Source, got[i].ID, full[i].Source, full[i].ID)
				}
			}
		})
	}
	// An exactly full last page has no next cursor.
	if entries, next := f.page(t, nil, total); len(entries) != total || next != nil {
		t.Fatalf("exact page: %d entries next=%v", len(entries), next)
	}
}

func TestHistoryWritesBetweenPages(t *testing.T) {
	f := newFixture(t, "consult-history-writes@example.test")
	total := f.seedTimeline(t)
	var newer, older, tied domain.Consultation
	got := f.walk(t, 3, func(page int) {
		if page != 0 {
			return
		}
		// Newer than the cursor: belongs to pages already read.
		newer = f.create(t, f.consultation("2026-12-08", ""))
		// Older than everything: must show up once at the end.
		older = f.create(t, f.consultation("2020-01-01", ""))
		// Same day and no time as the untimed consultations still ahead.
		tied = f.create(t, f.consultation("2026-12-01", ""))
	})
	assertTimeline(t, got)
	ids := map[string]bool{}
	for _, e := range got {
		ids[e.ID] = true
	}
	if ids[newer.ID] || !ids[older.ID] || !ids[tied.ID] {
		t.Fatalf("newer=%v older=%v tied=%v", ids[newer.ID], ids[older.ID], ids[tied.ID])
	}
	if len(got) != total+2 {
		t.Fatalf("walked %d entries, want %d", len(got), total+2)
	}
}

func TestHistoryScopes(t *testing.T) {
	f := newFixture(t, "consult-history-scope@example.test")
	ctx := context.Background()
	ownerB := createUser(t, f.pool, "consult-history-scope-b@example.test")
	f.create(t, f.consultation("2026-12-01", ""))
	f.dose(t, domain.DoseVaccine, "Antirrábica", "2026-12-01")

	if _, _, err := f.store.Page(ctx, ownerB, f.petID, nil, 10); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign owner err=%v", err)
	}
	if _, _, err := f.store.Page(ctx, f.ownerID, "not-a-uuid", nil, 10); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("invalid pet err=%v", err)
	}
	other := f.createPet(t, f.ownerID, "Toby")
	entries, next, err := f.store.Page(ctx, f.ownerID, other, nil, 10)
	if err != nil || len(entries) != 0 || next != nil {
		t.Fatalf("other pet entries=%v next=%v err=%v", entries, next, err)
	}
	// A cursor past the last entry gives an empty last page.
	end := domain.HistoryCursor{OccurredOn: date("1990-01-01"), Source: domain.HistoryVaccine, ID: "00000000-0000-0000-0000-000000000000"}
	entries, next, err = f.store.Page(ctx, f.ownerID, f.petID, &end, 10)
	if err != nil || len(entries) != 0 || next != nil {
		t.Fatalf("past the end entries=%v next=%v err=%v", entries, next, err)
	}
}
