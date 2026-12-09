package domain

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func utcDate(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func intPtr(n int) *int { return &n }

func TestComputeNextDue(t *testing.T) {
	cases := []struct {
		name    string
		applied time.Time
		kind    VaccinePeriodKind
		value   *int
		want    *time.Time
	}{
		{"single", utcDate(2026, 1, 1), PeriodSingle, nil, nil},
		{"weeks", utcDate(2026, 1, 1), PeriodWeeks, intPtr(3), ptrTime(utcDate(2026, 1, 22))},
		{"months clamp", utcDate(2026, 1, 31), PeriodMonths, intPtr(1), ptrTime(utcDate(2026, 2, 28))},
		{"months clamp leap", utcDate(2028, 1, 31), PeriodMonths, intPtr(1), ptrTime(utcDate(2028, 2, 29))},
		{"yearly leap day", utcDate(2028, 2, 29), PeriodYearly, nil, ptrTime(utcDate(2029, 2, 28))},
		{"months 12", utcDate(2026, 3, 15), PeriodMonths, intPtr(12), ptrTime(utcDate(2027, 3, 15))},
		{"weeks without value", utcDate(2026, 1, 1), PeriodWeeks, nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ComputeNextDue(tc.applied, tc.kind, tc.value)
			if (got == nil) != (tc.want == nil) || (got != nil && !got.Equal(*tc.want)) {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

func ptrTime(t time.Time) *time.Time { return &t }

func issueMap(err error) map[string]string {
	out := map[string]string{}
	var ve *PetValidationError
	if errors.As(err, &ve) {
		for _, i := range ve.Issues {
			out[i.Field] = i.Code
		}
	}
	return out
}

func TestValidateVaccineInput(t *testing.T) {
	today := utcDate(2026, 10, 26)
	valid := VaccineInput{Name: "Antirrábica", AppliedOn: "2026-10-01", PeriodKind: PeriodYearly}
	with := func(f func(*VaccineInput)) VaccineInput { in := valid; f(&in); return in }
	cases := []struct {
		name  string
		in    VaccineInput
		field string
		code  string
	}{
		{"empty name", with(func(i *VaccineInput) { i.Name = "" }), "name", "required"},
		{"long name", with(func(i *VaccineInput) { i.Name = strings.Repeat("a", 81) }), "name", "max"},
		{"control", with(func(i *VaccineInput) { i.Name = "a\x07b" }), "name", "control"},
		{"future", with(func(i *VaccineInput) { i.AppliedOn = "2026-10-27" }), "appliedOn", "future"},
		{"malformed date", with(func(i *VaccineInput) { i.AppliedOn = "26/10/2026" }), "appliedOn", "invalid"},
		{"empty date", with(func(i *VaccineInput) { i.AppliedOn = "" }), "appliedOn", "required"},
		{"bad kind", with(func(i *VaccineInput) { i.PeriodKind = "daily" }), "periodKind", "invalid"},
		{"weeks 0", with(func(i *VaccineInput) { i.PeriodKind = PeriodWeeks; i.PeriodValue = intPtr(0) }), "periodValue", "range"},
		{"weeks 53", with(func(i *VaccineInput) { i.PeriodKind = PeriodWeeks; i.PeriodValue = intPtr(53) }), "periodValue", "range"},
		{"weeks nil", with(func(i *VaccineInput) { i.PeriodKind = PeriodWeeks }), "periodValue", "required"},
		{"months 37", with(func(i *VaccineInput) { i.PeriodKind = PeriodMonths; i.PeriodValue = intPtr(37) }), "periodValue", "range"},
		{"due equals applied", with(func(i *VaccineInput) { i.NextDueOn = "2026-10-01" }), "nextDueOn", "range"},
		{"due 6y", with(func(i *VaccineInput) { i.NextDueOn = "2032-10-01" }), "nextDueOn", "range"},
		{"due malformed", with(func(i *VaccineInput) { i.NextDueOn = "x" }), "nextDueOn", "invalid"},
		{"vet", with(func(i *VaccineInput) { i.VetName = strings.Repeat("v", 81) }), "vetName", "max"},
		{"place", with(func(i *VaccineInput) { i.Place = strings.Repeat("p", 121) }), "place", "max"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateVaccineInput(tc.in, today)
			if got := issueMap(err)[tc.field]; got != tc.code {
				t.Fatalf("err=%v want %s:%s", err, tc.field, tc.code)
			}
			if !errors.Is(err, ErrInvalidPet) {
				t.Fatal("must unwrap to ErrInvalidPet")
			}
		})
	}
	ok := []VaccineInput{
		valid,
		with(func(i *VaccineInput) { i.AppliedOn = "2026-10-26" }),
		with(func(i *VaccineInput) { i.NextDueOn = "2031-10-01" }),
		with(func(i *VaccineInput) {
			i.PeriodKind = PeriodMonths
			i.PeriodValue = intPtr(36)
			i.Name = strings.Repeat("a", 80)
		}),
	}
	for i, in := range ok {
		if err := ValidateVaccineInput(in, today); err != nil {
			t.Fatalf("valid %d: %v", i, err)
		}
	}
}

func TestNormalizeVaccineInput(t *testing.T) {
	got := NormalizeVaccineInput(VaccineInput{Name: "  Triple   felina ", VetName: " Dr.  X ", Place: "  Clínica\t Sur", PeriodKind: PeriodSingle, PeriodValue: intPtr(3), NextDueOn: "2027-01-01"})
	if got.Name != "Triple felina" || got.VetName != "Dr. X" || got.Place != "Clínica Sur" {
		t.Fatalf("%+v", got)
	}
	if got.PeriodValue != nil || got.NextDueOn != "" {
		t.Fatalf("single must drop value/nextDue: %+v", got)
	}
}

func TestSeriesKey(t *testing.T) {
	if SeriesKey("  Antirrábica  ") != SeriesKey("antirrábica") {
		t.Fatal("keys differ")
	}
	if got := SeriesKey("Triple  felina"); got != "triple felina" {
		t.Fatalf("got %q", got)
	}
}

func TestVaccineStatusOf(t *testing.T) {
	today := utcDate(2026, 10, 26)
	due := func(d time.Time) Vaccine {
		return Vaccine{PeriodKind: PeriodYearly, NextDueOn: &d}
	}
	cases := []struct {
		name   string
		v      Vaccine
		latest bool
		want   VaccineStatus
	}{
		{"superseded", due(utcDate(2027, 1, 1)), false, StatusSuperseded},
		{"single", Vaccine{PeriodKind: PeriodSingle}, true, StatusSingle},
		{"overdue", due(utcDate(2026, 10, 25)), true, StatusOverdue},
		{"due today", due(today), true, StatusDueSoon},
		{"day 14 inclusive", due(utcDate(2026, 11, 9)), true, StatusDueSoon},
		{"day 15", due(utcDate(2026, 11, 10)), true, StatusUpToDate},
		{"time of day ignored", due(time.Date(2026, 10, 26, 23, 0, 0, 0, time.UTC)), true, StatusDueSoon},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := VaccineStatusOf(tc.v, tc.latest, today); got != tc.want {
				t.Fatalf("got %s want %s", got, tc.want)
			}
		})
	}
}

func TestReminderTimesAcrossDST(t *testing.T) {
	loc, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Skip("tzdata unavailable")
	}
	for _, due := range []time.Time{utcDate(2026, 4, 8), utcDate(2026, 9, 10)} {
		got := ReminderTimes(due, loc)
		want := map[ReminderKind]time.Time{
			ReminderDueSoon:  time.Date(due.Year(), due.Month(), due.Day()-7, 9, 0, 0, 0, loc),
			ReminderDueToday: time.Date(due.Year(), due.Month(), due.Day(), 9, 0, 0, 0, loc),
			ReminderOverdue:  time.Date(due.Year(), due.Month(), due.Day()+7, 9, 0, 0, 0, loc),
		}
		if len(got) != 3 {
			t.Fatalf("got %d reminders", len(got))
		}
		for k, w := range want {
			g := got[k]
			if !g.Equal(w) || g.Hour() != 9 || g.Location() != loc {
				t.Fatalf("%s: got %v want %v", k, g, w)
			}
		}
	}
	// 2026-04-08: DST ended 2026-04-04 (UTC-3 -> UTC-4); due_soon (04-01) is still UTC-3.
	r := ReminderTimes(utcDate(2026, 4, 8), loc)
	if _, off := r[ReminderDueSoon].Zone(); off != -3*3600 {
		t.Fatalf("due_soon offset %d", off)
	}
	if _, off := r[ReminderDueToday].Zone(); off != -4*3600 {
		t.Fatalf("due_today offset %d", off)
	}
	// 2026-09-10: DST starts 2026-09-06 (UTC-4 -> UTC-3); due_soon (09-03) is UTC-4.
	r = ReminderTimes(utcDate(2026, 9, 10), loc)
	if _, off := r[ReminderDueSoon].Zone(); off != -4*3600 {
		t.Fatalf("sep due_soon offset %d", off)
	}
	if _, off := r[ReminderOverdue].Zone(); off != -3*3600 {
		t.Fatalf("sep overdue offset %d", off)
	}
}

func TestTodayIn(t *testing.T) {
	loc, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Skip("tzdata unavailable")
	}
	now := time.Date(2026, 10, 27, 1, 30, 0, 0, time.UTC) // 2026-10-26 22:30 in Santiago (UTC-3)
	if got := TodayIn(loc, now); !got.Equal(utcDate(2026, 10, 26)) || got.Location() != time.UTC {
		t.Fatalf("got %v", got)
	}
}

func TestValidateAcceptsSingleWithStrayNextDue(t *testing.T) {
	in := VaccineInput{Name: "Rabia", AppliedOn: "2026-10-01", PeriodKind: PeriodSingle, NextDueOn: "2026-10-01"}
	if err := ValidateVaccineInput(in, utcDate(2026, 10, 26)); err != nil {
		t.Fatal(err)
	}
}

func TestVaccineStatusNonSingleWithoutNextDue(t *testing.T) {
	if got := VaccineStatusOf(Vaccine{PeriodKind: PeriodYearly}, true, utcDate(2026, 10, 26)); got != StatusUpToDate {
		t.Fatal(got)
	}
}

func TestReminderTimesNilLocFallsBackToUTC(t *testing.T) {
	got := ReminderTimes(utcDate(2026, 4, 8), nil)
	if g := got[ReminderDueToday]; g.Location() != time.UTC || g.Hour() != 9 {
		t.Fatal(g)
	}
}

func TestVaccineSignature(t *testing.T) {
	name, place, label := VaccineSignature(Profile{ProfessionalName: "  Dra.  Vera Soto ", Clinic: "Clínica  Sur"})
	if name != "Dra. Vera Soto" || place != "Clínica Sur" || label != "Dra. Vera Soto, Clínica Sur" {
		t.Fatalf("got %q %q %q", name, place, label)
	}
	if _, _, label := VaccineSignature(Profile{ProfessionalName: "Dr. Solo"}); label != "Dr. Solo" {
		t.Fatalf("no clinic label=%q", label)
	}
	long := strings.Repeat("ñ", 120)
	name, place, label = VaccineSignature(Profile{ProfessionalName: long, Clinic: long})
	if len([]rune(name)) != MaxVaccineVetLength || len([]rune(place)) != MaxVaccinePlaceLength || len([]rune(label)) != MaxVaccineSignatureLength {
		t.Fatalf("lengths %d %d %d", len([]rune(name)), len([]rune(place)), len([]rune(label)))
	}
}

func TestVaccineSignedAndLocked(t *testing.T) {
	cases := []struct {
		v    Vaccine
		want bool
	}{
		{Vaccine{}, false},
		{Vaccine{RecordedBy: "vet"}, true},
		{Vaccine{RecordedByLabel: "Dra. X"}, true}, // the vet account was deleted
	}
	for _, c := range cases {
		if c.v.Signed() != c.want || NewVaccineView(c.v, StatusSingle).Locked != c.want {
			t.Fatalf("%+v signed=%v want %v", c.v, c.v.Signed(), c.want)
		}
	}
}

func TestValidateDoseInputRejectsSingleForDeworming(t *testing.T) {
	today := utcDate(2026, 12, 9)
	in := VaccineInput{Name: "Antiparasitario interno", AppliedOn: "2026-12-01", PeriodKind: PeriodSingle}
	err := ValidateDoseInput(DoseDeworming, in, today)
	if got := issueMap(err)["periodKind"]; got != "invalid" {
		t.Fatalf("err=%v want periodKind:invalid", err)
	}
	if !errors.Is(err, ErrInvalidPet) {
		t.Fatal("must unwrap to ErrInvalidPet")
	}
	// Other issues are still reported next to it, in field order.
	in.Name = ""
	var ve *PetValidationError
	if !errors.As(ValidateDoseInput(DoseDeworming, in, today), &ve) || len(ve.Issues) != 2 ||
		ve.Issues[0].Field != "name" || ve.Issues[1].Field != "periodKind" {
		t.Fatalf("issues=%+v", ve)
	}
	// Single stays valid for vaccines, also through the zero kind.
	in.Name = "Antirrábica"
	for _, k := range []DoseKind{DoseVaccine, ""} {
		if err := ValidateDoseInput(k, in, today); err != nil {
			t.Fatalf("kind %q: %v", k, err)
		}
	}
}

func TestValidateDoseInputSameRulesForBothKinds(t *testing.T) {
	today := utcDate(2026, 12, 9)
	base := VaccineInput{Name: "Collar antipulgas", AppliedOn: "2026-12-01", PeriodKind: PeriodMonths, PeriodValue: intPtr(6)}
	with := func(f func(*VaccineInput)) VaccineInput { in := base; f(&in); return in }
	valid := []VaccineInput{
		base,
		with(func(i *VaccineInput) { i.PeriodKind = PeriodYearly; i.PeriodValue = nil }),
		with(func(i *VaccineInput) { i.PeriodKind = PeriodWeeks; i.PeriodValue = intPtr(1) }),
		with(func(i *VaccineInput) { i.PeriodKind = PeriodWeeks; i.PeriodValue = intPtr(52) }),
		with(func(i *VaccineInput) { i.PeriodValue = intPtr(36); i.Name = strings.Repeat("a", 80) }),
		with(func(i *VaccineInput) { i.AppliedOn = "2026-12-09"; i.NextDueOn = "2027-01-15" }),
		with(func(i *VaccineInput) {
			i.VetName = "Dra. Vera"
			i.Place = "Clínica Sur"
			i.PeriodKind = " Weeks "
			i.PeriodValue = intPtr(4)
		}),
	}
	for _, k := range []DoseKind{DoseVaccine, DoseDeworming} {
		for i, in := range valid {
			if err := ValidateDoseInput(k, in, today); err != nil {
				t.Fatalf("%s valid %d: %v", k, i, err)
			}
		}
		for _, bad := range []struct {
			in          VaccineInput
			field, code string
		}{
			{with(func(i *VaccineInput) { i.Name = "" }), "name", "required"},
			{with(func(i *VaccineInput) { i.PeriodKind = "daily" }), "periodKind", "invalid"},
			{with(func(i *VaccineInput) { i.PeriodKind = "" }), "periodKind", "required"},
			{with(func(i *VaccineInput) { i.PeriodValue = intPtr(37) }), "periodValue", "range"},
			{with(func(i *VaccineInput) { i.AppliedOn = "2026-12-10" }), "appliedOn", "future"},
		} {
			if got := issueMap(ValidateDoseInput(k, bad.in, today))[bad.field]; got != bad.code {
				t.Fatalf("%s %+v: got %s:%q want %s", k, bad.in, bad.field, got, bad.code)
			}
		}
	}
}

func TestDewormingStatusNeverSingle(t *testing.T) {
	today := utcDate(2026, 12, 9)
	due := utcDate(2027, 3, 9)
	for _, pk := range []VaccinePeriodKind{PeriodWeeks, PeriodMonths, PeriodYearly} {
		v := Vaccine{Kind: DoseDeworming, PeriodKind: pk, PeriodValue: intPtr(3), NextDueOn: &due}
		if got := VaccineStatusOf(v, true, today); got != StatusUpToDate {
			t.Fatalf("%s: got %s", pk, got)
		}
	}
}

func TestReminderTimesFor(t *testing.T) {
	loc, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Skip("tzdata unavailable")
	}
	due := utcDate(2026, 4, 8) // DST ends 2026-04-04: due_soon (04-01) is UTC-3, the rest UTC-4.
	dose := func(kind DoseKind, pk VaccinePeriodKind, n int) Vaccine {
		v := Vaccine{Kind: kind, PeriodKind: pk, NextDueOn: &due}
		if pk != PeriodYearly {
			v.PeriodValue = intPtr(n)
		}
		return v
	}
	cases := []struct {
		name    string
		v       Vaccine
		dueSoon bool
	}{
		{"deworming 4 weeks", dose(DoseDeworming, PeriodWeeks, 4), false},
		{"deworming 1 week", dose(DoseDeworming, PeriodWeeks, 1), false},
		{"deworming 1 month", dose(DoseDeworming, PeriodMonths, 1), false},
		{"deworming 5 weeks", dose(DoseDeworming, PeriodWeeks, 5), true},
		{"deworming 2 months", dose(DoseDeworming, PeriodMonths, 2), true},
		{"deworming yearly", dose(DoseDeworming, PeriodYearly, 0), true},
		{"vaccine 1 month", dose(DoseVaccine, PeriodMonths, 1), true},
		{"vaccine 2 weeks", dose(DoseVaccine, PeriodWeeks, 2), true},
		{"zero kind 1 month", dose("", PeriodMonths, 1), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ReminderTimesFor(tc.v, loc)
			want := ReminderTimes(due, loc)
			if !tc.dueSoon {
				delete(want, ReminderDueSoon)
			}
			if len(got) != len(want) {
				t.Fatalf("got %v want %v", got, want)
			}
			for k, w := range want {
				g, ok := got[k]
				if !ok || !g.Equal(w) || g.Hour() != 9 || g.Location() != loc {
					t.Fatalf("%s: got %v want %v", k, g, w)
				}
			}
			if _, off := got[ReminderDueToday].Zone(); off != -4*3600 {
				t.Fatalf("due_today offset %d", off)
			}
		})
	}
	if got := ReminderTimesFor(Vaccine{Kind: DoseDeworming, PeriodKind: PeriodYearly}, loc); len(got) != 0 {
		t.Fatalf("no next due must give no reminders: %v", got)
	}
}

func TestDoseLimits(t *testing.T) {
	if MaxDosesPerPetKind != 200 || MaxVaccinesPerPet != MaxDosesPerPetKind {
		t.Fatal("limit must be 200 per pet and kind")
	}
	if errors.Is(ErrDewormingLimitReached, ErrVaccineLimitReached) {
		t.Fatal("limit errors must be distinct")
	}
}
