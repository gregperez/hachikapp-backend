package domain

import (
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestVaccineICS(t *testing.T) {
	due := utcDate(2027, 3, 15)
	v := Vaccine{ID: "abc-123", Name: "Antirrábica, refuerzo", AppliedOn: utcDate(2026, 3, 15), PeriodKind: PeriodYearly, NextDueOn: &due, Place: "Clínica; Centro"}
	now := time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC)
	out, err := VaccineICS(v, "Luna", now)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{
		"BEGIN:VCALENDAR\r\n", "VERSION:2.0\r\n", "PRODID:", "UID:vaccine-abc-123@hachikapp\r\n",
		"DTSTAMP:20261026T120000Z\r\n", "DTSTART;VALUE=DATE:20270315\r\n", "DTEND;VALUE=DATE:20270316\r\n",
		"SUMMARY:Vacuna Antirrábica\\, refuerzo de Luna\r\n",
		"TRIGGER:-P6DT15H\r\n", "TRIGGER:PT9H\r\n", "ACTION:DISPLAY\r\n", "END:VCALENDAR\r\n",
		"Última aplicación: 2026-03-15\\, Clínica\\; Centro",
	} {
		if !strings.Contains(unfold(s), want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
	if n := strings.Count(s, "BEGIN:VALARM"); n != 2 {
		t.Fatalf("alarms %d", n)
	}
	if n := strings.Count(s, "DESCRIPTION:"); n != 3 {
		t.Fatalf("descriptions %d", n)
	}
	if strings.Contains(strings.ReplaceAll(s, "\r\n", ""), "\n") || strings.Contains(strings.ReplaceAll(s, "\r\n", ""), "\r") {
		t.Fatal("bare CR/LF")
	}
	for _, line := range strings.Split(strings.TrimSuffix(s, "\r\n"), "\r\n") {
		if len(line) > 75 {
			t.Fatalf("line too long (%d): %q", len(line), line)
		}
		if !utf8.ValidString(line) {
			t.Fatalf("invalid utf8 line %q", line)
		}
	}
}

func TestVaccineICSFoldsWithoutSplittingRunes(t *testing.T) {
	due := utcDate(2027, 3, 15)
	v := Vaccine{ID: "x", Name: strings.Repeat("ñ", 80), AppliedOn: utcDate(2026, 3, 15), NextDueOn: &due}
	out, err := VaccineICS(v, "Luna", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if !strings.Contains(s, "\r\n ") {
		t.Fatal("expected folded line")
	}
	for _, line := range strings.Split(strings.TrimSuffix(s, "\r\n"), "\r\n") {
		if len(line) > 75 || !utf8.ValidString(line) {
			t.Fatalf("bad line %q", line)
		}
	}
	if !strings.Contains(unfold(s), "SUMMARY:Vacuna "+strings.Repeat("ñ", 80)+" de Luna") {
		t.Fatal("unfolded summary mismatch")
	}
}

func TestVaccineICSWithoutNextDue(t *testing.T) {
	if _, err := VaccineICS(Vaccine{ID: "x"}, "Luna", time.Now()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err %v", err)
	}
}

func unfold(s string) string { return strings.ReplaceAll(s, "\r\n ", "") }

// A deworming event names its product and calendar, and its UID never
// collides with a vaccine's; the alarms are the vaccine ones.
func TestVaccineICSDeworming(t *testing.T) {
	due := utcDate(2027, 3, 15)
	v := Vaccine{ID: "abc-123", Kind: DoseDeworming, Name: "Interno; refuerzo", AppliedOn: utcDate(2026, 12, 15),
		PeriodKind: PeriodMonths, NextDueOn: &due}
	out, err := VaccineICS(v, "Luna", time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	s := unfold(string(out))
	for _, want := range []string{
		"PRODID:-//Hachikapp//Desparasitantes//ES\r\n", "UID:deworming-abc-123@hachikapp\r\n",
		"SUMMARY:Desparasitar a Luna: Interno\\; refuerzo\r\n", "TRIGGER:-P6DT15H\r\n", "TRIGGER:PT9H\r\n",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
	if strings.Contains(s, "Vacuna") || strings.Contains(s, "vaccine-") {
		t.Fatalf("deworming event mentions vaccines:\n%s", s)
	}
	vaccine, err := VaccineICS(Vaccine{ID: "abc-123", Name: "Antirrábica", AppliedOn: utcDate(2026, 3, 15), NextDueOn: &due}, "Luna", time.Now())
	if err != nil || !strings.Contains(string(vaccine), "PRODID:-//Hachikapp//Vacunas//ES\r\n") {
		t.Fatalf("vaccine prodid err=%v\n%s", err, vaccine)
	}
}
