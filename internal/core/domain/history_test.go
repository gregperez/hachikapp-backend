package domain

import (
	"encoding/base64"
	"errors"
	"math/rand"
	"sort"
	"testing"
	"time"
)

func strPtr(s string) *string { return &s }

func day(s string) time.Time {
	d, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return d
}

func consultationEntry(id string, on string, at *string) HistoryEntry {
	return NewConsultationHistoryEntry(Consultation{ID: id, OccurredOn: day(on), OccurredTime: at})
}

func doseEntry(id string, kind DoseKind, on string, status VaccineStatus) HistoryEntry {
	return NewDoseHistoryEntry(NewVaccineView(Vaccine{ID: id, Kind: kind, AppliedOn: day(on)}, status))
}

func TestHistoryEntryConstructors(t *testing.T) {
	c := consultationEntry("00000000-0000-0000-0000-000000000001", "2026-12-01", strPtr("10:00"))
	if c.Source != HistoryConsultation || c.Consultation == nil || c.Dose != nil || *c.OccurredTime != "10:00" {
		t.Fatalf("consultation entry: %+v", c)
	}
	v := doseEntry("00000000-0000-0000-0000-000000000002", DoseVaccine, "2026-12-01", StatusSuperseded)
	if v.Source != HistoryVaccine || v.Dose == nil || v.Consultation != nil || v.OccurredTime != nil || v.Dose.Status != StatusSuperseded {
		t.Fatalf("vaccine entry: %+v", v)
	}
	if d := doseEntry("00000000-0000-0000-0000-000000000003", DoseDeworming, "2026-12-01", StatusUpToDate); d.Source != HistoryDeworming {
		t.Fatalf("deworming source %q", d.Source)
	}
	// The zero dose kind is a vaccine.
	if z := doseEntry("00000000-0000-0000-0000-000000000004", "", "2026-12-01", StatusSingle); z.Source != HistoryVaccine {
		t.Fatalf("zero kind source %q", z.Source)
	}
}

// The expected timeline, newest first: date DESC, time DESC with untimed
// entries last in their day, then source, then id DESC. Superseded doses are
// ordinary entries.
func expectedTimeline() []HistoryEntry {
	return []HistoryEntry{
		consultationEntry("00000000-0000-0000-0000-000000000010", "2026-12-09", strPtr("10:00")),
		consultationEntry("00000000-0000-0000-0000-000000000011", "2026-12-09", strPtr("08:00")),
		consultationEntry("00000000-0000-0000-0000-000000000003", "2026-12-09", strPtr("08:00")),
		// Same day, no time: after every timed entry; consultation < deworming < vaccine.
		consultationEntry("00000000-0000-0000-0000-000000000004", "2026-12-09", nil),
		doseEntry("00000000-0000-0000-0000-000000000009", DoseDeworming, "2026-12-09", StatusUpToDate),
		doseEntry("00000000-0000-0000-0000-000000000002", DoseDeworming, "2026-12-09", StatusSuperseded),
		doseEntry("00000000-0000-0000-0000-000000000001", DoseVaccine, "2026-12-09", StatusSuperseded),
		// Previous day: even 23:59 comes after every entry of the newer day.
		consultationEntry("00000000-0000-0000-0000-000000000005", "2026-12-08", strPtr("23:59")),
		doseEntry("00000000-0000-0000-0000-000000000006", DoseVaccine, "2026-12-08", StatusUpToDate),
		consultationEntry("00000000-0000-0000-0000-000000000007", "2025-01-01", strPtr("00:00")),
	}
}

func TestCompareHistory_Order(t *testing.T) {
	want := expectedTimeline()
	for i := range want {
		for j := range want {
			got := CompareHistory(want[i], want[j])
			switch {
			case i < j && got >= 0, i > j && got <= 0, i == j && got != 0:
				t.Fatalf("CompareHistory(%d %s, %d %s) = %d", i, want[i].ID, j, want[j].ID, got)
			}
		}
	}
	shuffled := append([]HistoryEntry(nil), want...)
	rand.New(rand.NewSource(1)).Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
	sort.SliceStable(shuffled, func(i, j int) bool { return CompareHistory(shuffled[i], shuffled[j]) < 0 })
	for i := range want {
		if shuffled[i].ID != want[i].ID || shuffled[i].Source != want[i].Source {
			t.Fatalf("position %d: got %s/%s want %s/%s", i, shuffled[i].Source, shuffled[i].ID, want[i].Source, want[i].ID)
		}
	}
}

func TestHistoryCursor_RoundTrip(t *testing.T) {
	for _, e := range expectedTimeline() {
		c := e.Cursor()
		raw := EncodeHistoryCursor(c)
		got, err := DecodeHistoryCursor(raw)
		if err != nil {
			t.Fatalf("decode %q: %v", raw, err)
		}
		if !got.OccurredOn.Equal(c.OccurredOn) || got.Source != c.Source || got.ID != c.ID ||
			(got.OccurredTime == nil) != (c.OccurredTime == nil) ||
			(got.OccurredTime != nil && *got.OccurredTime != *c.OccurredTime) {
			t.Fatalf("round trip: got %+v want %+v", got, c)
		}
		if CompareHistory(got.Entry(), e) != 0 {
			t.Fatalf("cursor entry does not sort with its entry: %+v", got)
		}
	}
}

func TestDecodeHistoryCursor_Corrupt(t *testing.T) {
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	const id = "00000000-0000-0000-0000-000000000001"
	cases := map[string]string{
		"empty":          "",
		"not base64":     "%%%",
		"not json":       enc("hello"),
		"trailing json":  enc(`{"v":1,"on":"2026-12-01","src":"consultation","id":"` + id + `"}{}`),
		"unknown field":  enc(`{"v":1,"on":"2026-12-01","src":"consultation","id":"` + id + `","x":1}`),
		"bad version":    enc(`{"v":2,"on":"2026-12-01","src":"consultation","id":"` + id + `"}`),
		"bad date":       enc(`{"v":1,"on":"2026-13-01","src":"consultation","id":"` + id + `"}`),
		"bad time":       enc(`{"v":1,"on":"2026-12-01","at":"7:00","src":"consultation","id":"` + id + `"}`),
		"bad source":     enc(`{"v":1,"on":"2026-12-01","src":"surgery","id":"` + id + `"}`),
		"bad id":         enc(`{"v":1,"on":"2026-12-01","src":"vaccine","id":"x"}`),
		"dose with time": enc(`{"v":1,"on":"2026-12-01","at":"07:00","src":"vaccine","id":"` + id + `"}`),
		"too large":      enc(`{"v":1,"on":"2026-12-01","src":"vaccine","id":"` + id + `","pad":"` + string(make([]byte, 2048)) + `"}`),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := DecodeHistoryCursor(raw); !errors.Is(err, ErrInvalidHistoryCursor) {
				t.Fatalf("want ErrInvalidHistoryCursor, got %v", err)
			}
		})
	}
}
