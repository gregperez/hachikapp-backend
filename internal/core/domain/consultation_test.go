package domain

import (
	"strings"
	"testing"
	"time"
)

func floatPtr(f float64) *float64 { return &f }

func TestValidateConsultationInput(t *testing.T) {
	loc, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatal(err)
	}
	// 2026-12-09 10:30:45 in Santiago.
	now := time.Date(2026, 12, 9, 10, 30, 45, 0, loc)
	valid := ConsultationInput{Kind: ConsultationControl, OccurredOn: "2026-12-01"}
	with := func(f func(*ConsultationInput)) ConsultationInput { in := valid; f(&in); return in }
	cases := []struct {
		name  string
		in    ConsultationInput
		field string
		code  string
	}{
		{"only date and kind", valid, "", ""},
		{"every field", with(func(in *ConsultationInput) {
			in.Kind = ConsultationSurgery
			in.OccurredTime = "08:15"
			in.DoctorName = strings.Repeat("d", MaxConsultationDoctorLength)
			in.Place = strings.Repeat("p", MaxConsultationPlaceLength)
			in.WeightKg = floatPtr(12.34)
			in.TemperatureC = floatPtr(38.5)
			in.Observations = "línea 1\nlínea 2"
			in.Diagnosis = strings.Repeat("x", MaxConsultationDiagnosisLength)
			in.MedicalOrder = strings.Repeat("o", MaxConsultationMedicalOrderLength)
		}), "", ""},
		{"kind missing", with(func(in *ConsultationInput) { in.Kind = "" }), "kind", "required"},
		{"kind vaccine", with(func(in *ConsultationInput) { in.Kind = "vaccine" }), "kind", "invalid"},
		{"kind deworming", with(func(in *ConsultationInput) { in.Kind = "deworming" }), "kind", "invalid"},
		{"kind upper case", with(func(in *ConsultationInput) { in.Kind = " Dental " }), "", ""},
		{"date missing", with(func(in *ConsultationInput) { in.OccurredOn = "" }), "occurredOn", "required"},
		{"date invalid", with(func(in *ConsultationInput) { in.OccurredOn = "2026-02-30" }), "occurredOn", "invalid"},
		{"date future", with(func(in *ConsultationInput) { in.OccurredOn = "2026-12-10" }), "occurredOn", "future"},
		{"date year zero", with(func(in *ConsultationInput) { in.OccurredOn = "0000-01-01" }), "occurredOn", "too_old"},
		{"date before 1980", with(func(in *ConsultationInput) { in.OccurredOn = "1979-12-31" }), "occurredOn", "too_old"},
		{"date in 1980", with(func(in *ConsultationInput) { in.OccurredOn = "1980-01-01" }), "", ""},
		{"date today", with(func(in *ConsultationInput) { in.OccurredOn = "2026-12-09" }), "", ""},
		{"today time now", with(func(in *ConsultationInput) { in.OccurredOn = "2026-12-09"; in.OccurredTime = "10:30" }), "", ""},
		{"today time future", with(func(in *ConsultationInput) { in.OccurredOn = "2026-12-09"; in.OccurredTime = "10:31" }), "occurredTime", "future"},
		{"past day late time", with(func(in *ConsultationInput) { in.OccurredOn = "2026-12-08"; in.OccurredTime = "23:59" }), "", ""},
		{"time invalid", with(func(in *ConsultationInput) { in.OccurredTime = "25:00" }), "occurredTime", "invalid"},
		{"time without padding", with(func(in *ConsultationInput) { in.OccurredTime = "9:05" }), "occurredTime", "invalid"},
		{"time with seconds", with(func(in *ConsultationInput) { in.OccurredTime = "09:05:00" }), "occurredTime", "invalid"},
		{"doctor too long", with(func(in *ConsultationInput) { in.DoctorName = strings.Repeat("d", MaxConsultationDoctorLength+1) }), "doctorName", "max"},
		{"place too long", with(func(in *ConsultationInput) { in.Place = strings.Repeat("p", MaxConsultationPlaceLength+1) }), "place", "max"},
		{"weight min", with(func(in *ConsultationInput) { in.WeightKg = floatPtr(0.01) }), "", ""},
		{"weight max", with(func(in *ConsultationInput) { in.WeightKg = floatPtr(150) }), "", ""},
		{"weight over", with(func(in *ConsultationInput) { in.WeightKg = floatPtr(150.01) }), "weightKg", "range"},
		{"weight zero", with(func(in *ConsultationInput) { in.WeightKg = floatPtr(0) }), "weightKg", "range"},
		{"weight rounds to zero", with(func(in *ConsultationInput) { in.WeightKg = floatPtr(0.004) }), "weightKg", "range"},
		{"temperature min", with(func(in *ConsultationInput) { in.TemperatureC = floatPtr(30) }), "", ""},
		{"temperature max", with(func(in *ConsultationInput) { in.TemperatureC = floatPtr(45) }), "", ""},
		{"temperature over", with(func(in *ConsultationInput) { in.TemperatureC = floatPtr(45.1) }), "temperatureC", "range"},
		{"temperature under", with(func(in *ConsultationInput) { in.TemperatureC = floatPtr(29.9) }), "temperatureC", "range"},
		{"observations too long", with(func(in *ConsultationInput) {
			in.Observations = strings.Repeat("o", MaxConsultationObservationsLength+1)
		}), "observations", "max"},
		{"observations control", with(func(in *ConsultationInput) { in.Observations = "a\x00b" }), "observations", "control"},
		{"diagnosis too long", with(func(in *ConsultationInput) { in.Diagnosis = strings.Repeat("x", MaxConsultationDiagnosisLength+1) }), "diagnosis", "max"},
		{"diagnosis tab", with(func(in *ConsultationInput) { in.Diagnosis = "a\tb" }), "diagnosis", "control"},
		{"medical order too long", with(func(in *ConsultationInput) {
			in.MedicalOrder = strings.Repeat("o", MaxConsultationMedicalOrderLength+1)
		}), "medicalOrder", "max"},
		{"medical order invalid utf8", with(func(in *ConsultationInput) { in.MedicalOrder = "\xff" }), "medicalOrder", "invalid"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateConsultationInput(tc.in, now, loc)
			if tc.field == "" {
				if err != nil {
					t.Fatalf("want valid, got %v", err)
				}
				return
			}
			issues := issueMap(err)
			if issues[tc.field] != tc.code {
				t.Fatalf("want %s:%s, got %v", tc.field, tc.code, err)
			}
			if len(issues) != 1 {
				t.Fatalf("want only %s, got %v", tc.field, err)
			}
		})
	}
}

func TestValidateConsultationInput_NaNWeightAndTemperature(t *testing.T) {
	nan := 0.0
	nan = nan / nan
	in := ConsultationInput{Kind: ConsultationIllness, OccurredOn: "2026-01-01", WeightKg: &nan, TemperatureC: &nan}
	issues := issueMap(ValidateConsultationInput(in, time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC), nil))
	if issues["weightKg"] != "range" || issues["temperatureC"] != "range" {
		t.Fatalf("NaN must be out of range: %v", issues)
	}
}

func TestValidateConsultationInput_ReportsEveryField(t *testing.T) {
	in := ConsultationInput{Kind: "x", OccurredOn: "bad", OccurredTime: "x", WeightKg: floatPtr(-1), TemperatureC: floatPtr(50)}
	issues := issueMap(ValidateConsultationInput(in, time.Now(), time.UTC))
	for _, f := range []string{"kind", "occurredOn", "occurredTime", "weightKg", "temperatureC"} {
		if issues[f] == "" {
			t.Errorf("missing issue for %s: %v", f, issues)
		}
	}
}

func TestValidateConsultationInput_TooOldWithOtherIssues(t *testing.T) {
	in := ConsultationInput{Kind: "x", OccurredOn: "1979-06-01", WeightKg: floatPtr(-1)}
	issues := issueMap(ValidateConsultationInput(in, time.Now(), time.UTC))
	if issues["occurredOn"] != "too_old" || issues["kind"] != "invalid" || issues["weightKg"] != "range" {
		t.Fatalf("issues=%v", issues)
	}
}

func TestNormalizeConsultationInput(t *testing.T) {
	in := NormalizeConsultationInput(ConsultationInput{
		Kind:         " Grooming ",
		OccurredOn:   " 2026-12-01 ",
		OccurredTime: " 08:15 ",
		DoctorName:   "  Dra.   Vera ",
		Place:        " Clínica \n Sur ",
		WeightKg:     floatPtr(12.345),
		TemperatureC: floatPtr(38.46),
		Observations: "  uno\r\ndos\rtres  ",
		Diagnosis:    "  otitis  ",
		MedicalOrder: "\n reposo \n",
		Version:      3,
	})
	if in.Kind != ConsultationGrooming || in.OccurredOn != "2026-12-01" || in.OccurredTime != "08:15" {
		t.Fatalf("kind/date/time: %+v", in)
	}
	if in.DoctorName != "Dra. Vera" || in.Place != "Clínica Sur" {
		t.Fatalf("names: %q %q", in.DoctorName, in.Place)
	}
	if *in.WeightKg != 12.35 && *in.WeightKg != 12.34 {
		t.Fatalf("weight %v", *in.WeightKg)
	}
	if *in.TemperatureC != 38.5 {
		t.Fatalf("temperature %v", *in.TemperatureC)
	}
	if in.Observations != "uno\ndos\ntres" || in.Diagnosis != "otitis" || in.MedicalOrder != "reposo" {
		t.Fatalf("texts: %q %q %q", in.Observations, in.Diagnosis, in.MedicalOrder)
	}
	if in.Version != 3 {
		t.Fatalf("version %d", in.Version)
	}
}

func TestConsultationKinds(t *testing.T) {
	want := []ConsultationKind{"control", "illness", "emergency", "surgery", "exams", "dental", "grooming"}
	got := []ConsultationKind{ConsultationControl, ConsultationIllness, ConsultationEmergency, ConsultationSurgery, ConsultationExams, ConsultationDental, ConsultationGrooming}
	for i := range want {
		if got[i] != want[i] || !got[i].Valid() {
			t.Fatalf("kind %d = %q want %q", i, got[i], want[i])
		}
	}
	for _, k := range []ConsultationKind{"", "vaccine", "deworming", "Control"} {
		if k.Valid() {
			t.Fatalf("%q must be invalid", k)
		}
	}
}

func TestConsultationSigned(t *testing.T) {
	if (Consultation{}).Signed() {
		t.Fatal("unsigned")
	}
	if !(Consultation{RecordedBy: "u"}).Signed() || !(Consultation{RecordedByLabel: "Dra. X"}).Signed() {
		t.Fatal("signed by account or by label")
	}
}

func TestConsultationLimits(t *testing.T) {
	if MaxConsultationsPerPet != 500 || MaxAttachmentsPerConsultation != 10 ||
		MaxConsultationImageBytes != 1<<20 || MaxConsultationPDFBytes != 5<<20 {
		t.Fatal("limits changed")
	}
	for _, err := range []error{ErrConsultationLimitReached, ErrAttachmentLimitReached, ErrConsultationLocked} {
		if err == nil || err.Error() == "" {
			t.Fatal("errors must be defined")
		}
	}
}
