package shared

import (
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

// TestSharedVaccine_JSONKeysAreTheWhitelist fills every field of the domain
// view and requires exactly the whitelisted keys: a new key, from this DTO or
// copied from the owner's, fails here until it is reviewed for vets.
func TestSharedVaccine_JSONKeysAreTheWhitelist(t *testing.T) {
	due := time.Date(2027, 3, 14, 0, 0, 0, 0, time.UTC)
	months := 6
	view := domain.NewVaccineView(domain.Vaccine{
		ID: "7b0c1d2e-3f40-4a51-8b62-9c73d84e95fa", PetID: "pet-secret-id", OwnerID: "owner-secret-id",
		Name: "Antirrábica", SeriesKey: "series-secret", AppliedOn: time.Date(2026, 3, 14, 0, 0, 0, 0, time.UTC),
		PeriodKind: domain.PeriodMonths, PeriodValue: &months, NextDueOn: &due, NextDueManual: true,
		VetName: "Dra. Vera Soto", Place: "Clínica Sur", HasPhoto: true, HasCertificate: true,
		RecordedBy: "vet-secret-id", RecordedByLabel: "Dra. Vera Soto, Clínica Sur", Version: 3,
		CreatedAt: time.Date(2026, 3, 14, 12, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2026, 3, 15, 12, 0, 0, 0, time.UTC),
	}, domain.StatusUpToDate)
	view.SignedByViewer = true

	resp := NewVaccineResponse(view)
	got := keys(t, resp)
	want := []string{
		"id", "name", "appliedOn", "periodKind", "periodValue", "nextDueOn", "nextDueManual",
		"vetName", "place", "hasPhoto", "hasCertificate", "locked", "recordedByLabel", "signedByMe",
		"status", "version",
	}
	if len(got) != len(want) {
		names := make([]string, 0, len(got))
		for k := range got {
			names = append(names, k)
		}
		sort.Strings(names)
		t.Fatalf("keys=%v, want exactly %v", names, want)
	}
	for _, k := range want {
		if !got[k] {
			t.Fatalf("missing key %q in %v", k, got)
		}
	}
	text := jsonText(t, resp)
	for _, secret := range []string{"pet-secret-id", "owner-secret-id", "vet-secret-id", "series-secret", "2026-03-14T12", "2026-03-15T12"} {
		if strings.Contains(text, secret) {
			t.Fatalf("vet dose json leaks %q: %s", secret, text)
		}
	}
	if !resp.Locked || !resp.SignedByMe || resp.NextDueOn != "2027-03-14" || resp.AppliedOn != "2026-03-14" || resp.Place != "Clínica Sur" {
		t.Fatalf("resp=%+v", resp)
	}
}
