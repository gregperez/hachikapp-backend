package domain

import (
	"errors"
	"math"
	"strings"
	"time"
)

// Consultation limits. Field sizes and ranges mirror the CHECK constraints of
// migration 000028.
const (
	MaxConsultationsPerPet        = 500
	MaxAttachmentsPerConsultation = 10
	MaxConsultationImageBytes     = 1 << 20
	MaxConsultationPDFBytes       = 5 << 20

	MaxConsultationDoctorLength       = 80
	MaxConsultationPlaceLength        = 120
	MaxConsultationObservationsLength = 2000
	MaxConsultationDiagnosisLength    = 1000
	MaxConsultationMedicalOrderLength = 2000
	MinConsultationWeightKg           = 0.01
	MaxConsultationWeightKg           = 150.0
	MinConsultationTemperatureC       = 30.0
	MaxConsultationTemperatureC       = 45.0

	// EarliestConsultationYear is the oldest year a consultation may carry,
	// the same floor as a pet's birth date (and a guard for dates such as
	// year 0 that the database cannot hold).
	EarliestConsultationYear = 1980

	consultationTimeLayout = "15:04"
)

var (
	// ErrConsultationLimitReached is returned when a pet already has MaxConsultationsPerPet consultations (maps to HTTP 409).
	ErrConsultationLimitReached = errors.New("consultation limit reached")
	// ErrAttachmentLimitReached is returned when a consultation already has MaxAttachmentsPerConsultation attachments (maps to HTTP 409).
	ErrAttachmentLimitReached = errors.New("attachment limit reached")
	// ErrConsultationLocked is returned when a caller may not change or
	// delete a consultation, or its attachments, because of its signature (maps to HTTP 409).
	ErrConsultationLocked = errors.New("consultation is locked")
	// ErrInvalidConsultationAttachment is returned for an empty or unsupported
	// attachment, or one whose content does not match its declared type (maps to HTTP 422).
	ErrInvalidConsultationAttachment = errors.New("invalid consultation attachment")
	// ErrConsultationAttachmentTooLarge is returned for an image over
	// MaxConsultationImageBytes or a PDF over MaxConsultationPDFBytes (maps to HTTP 413).
	ErrConsultationAttachmentTooLarge = errors.New("consultation attachment too large")
)

// ConsultationKind is the type of a consultation. Vaccines and dewormings
// are not consultation kinds: they keep their own sections.
type ConsultationKind string

const (
	ConsultationControl   ConsultationKind = "control"
	ConsultationIllness   ConsultationKind = "illness"
	ConsultationEmergency ConsultationKind = "emergency"
	ConsultationSurgery   ConsultationKind = "surgery"
	ConsultationExams     ConsultationKind = "exams"
	ConsultationDental    ConsultationKind = "dental"
	ConsultationGrooming  ConsultationKind = "grooming"
)

// Valid reports whether k is one of the known kinds.
func (k ConsultationKind) Valid() bool {
	switch k {
	case ConsultationControl, ConsultationIllness, ConsultationEmergency, ConsultationSurgery,
		ConsultationExams, ConsultationDental, ConsultationGrooming:
		return true
	}
	return false
}

// ConsultationInput is the editable payload of a consultation. OccurredOn is
// YYYY-MM-DD and OccurredTime HH:MM (empty when the time is unknown).
type ConsultationInput struct {
	Kind         ConsultationKind
	OccurredOn   string
	OccurredTime string
	DoctorName   string
	Place        string
	WeightKg     *float64
	TemperatureC *float64
	Observations string
	Diagnosis    string
	MedicalOrder string
	Version      int64
}

// Consultation is one entry of a pet's medical history. OccurredOn is a
// calendar date held as 00:00 UTC; OccurredTime is HH:MM or nil. OwnerID is
// always the pet's owner; a consultation signed by a vet carries the vet's
// account in RecordedBy (empty once that account is deleted) and a copy of
// its signature in RecordedByLabel. Its weight never changes the pet's.
// Attachments lists its files in upload order, metadata only (Data is nil);
// stores fill it on every read.
type Consultation struct {
	ID, PetID, OwnerID          string
	Kind                        ConsultationKind
	OccurredOn                  time.Time
	OccurredTime                *string
	DoctorName, Place           string
	WeightKg, TemperatureC      *float64
	Observations                string
	Diagnosis                   string
	MedicalOrder                string
	AttachmentCount             int
	Attachments                 []ConsultationAttachment
	RecordedBy, RecordedByLabel string
	Version                     int64
	CreatedAt, UpdatedAt        time.Time
}

// Signed reports whether a vet signed the consultation. The signature copy
// outlives the vet's account, so it stays signed after RecordedBy is cleared.
func (c Consultation) Signed() bool {
	return c.RecordedBy != "" || c.RecordedByLabel != ""
}

// ConsultationView is a consultation as one viewer sees it. For the owner,
// Locked means it is signed by a vet that still holds an active, verified
// access to the pet, and Deletable that the owner may delete it (unsigned, or
// signed by a vet that lost that access). The owner never edits a signed
// consultation nor its attachments, locked or not. For a vet, SignedByViewer
// marks the consultations that vet signed (the only ones it may change).
type ConsultationView struct {
	Consultation
	Locked         bool
	Deletable      bool
	SignedByViewer bool
}

// ConsultationAttachment is a file of a consultation: a JPEG/PNG image or a PDF.
type ConsultationAttachment struct {
	ID, ConsultationID, ContentType, Filename string
	Data                                      []byte
	CreatedAt                                 time.Time
}

// NormalizeConsultationInput trims the fields, collapses the whitespace of
// the single-line texts, turns CR/CRLF into LF in the multi-line ones and
// rounds the weight to two decimals and the temperature to one.
func NormalizeConsultationInput(in ConsultationInput) ConsultationInput {
	out := in
	out.Kind = ConsultationKind(strings.ToLower(strings.TrimSpace(string(in.Kind))))
	out.OccurredOn = strings.TrimSpace(in.OccurredOn)
	out.OccurredTime = strings.TrimSpace(in.OccurredTime)
	out.DoctorName = collapseSpaces(in.DoctorName)
	out.Place = collapseSpaces(in.Place)
	out.Observations = normalizeMultiline(in.Observations)
	out.Diagnosis = normalizeMultiline(in.Diagnosis)
	out.MedicalOrder = normalizeMultiline(in.MedicalOrder)
	out.WeightKg = roundedPtr(in.WeightKg, 100)
	out.TemperatureC = roundedPtr(in.TemperatureC, 10)
	return out
}

func normalizeMultiline(value string) string {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.ReplaceAll(value, "\r", "\n")
	return strings.TrimSpace(value)
}

func roundedPtr(value *float64, scale float64) *float64 {
	if value == nil {
		return nil
	}
	rounded := math.Round(*value*scale) / scale
	return &rounded
}

// ValidateConsultationInput reports every invalid field. The date may not be
// after today in loc (UTC when nil) nor before EarliestConsultationYear, and a time on today may not be after the
// current minute there. Validation normalizes internally, so callers must
// also call NormalizeConsultationInput before persisting.
func ValidateConsultationInput(in ConsultationInput, now time.Time, loc *time.Location) error {
	in = NormalizeConsultationInput(in)
	if loc == nil {
		loc = time.UTC
	}
	local := now.In(loc)
	var issues []PetFieldIssue
	add := func(field, code string) { issues = append(issues, PetFieldIssue{Field: field, Code: code}) }

	switch {
	case in.Kind == "":
		add("kind", "required")
	case !in.Kind.Valid():
		add("kind", "invalid")
	}

	isToday := false
	if in.OccurredOn == "" {
		add("occurredOn", "required")
	} else if d, err := time.Parse(vaccineDateLayout, in.OccurredOn); err != nil {
		add("occurredOn", "invalid")
	} else if today := dateOnly(local); d.After(today) {
		add("occurredOn", "future")
	} else if d.Year() < EarliestConsultationYear {
		add("occurredOn", "too_old")
	} else {
		isToday = d.Equal(today)
	}

	if in.OccurredTime != "" {
		if at, ok := parseClock(in.OccurredTime); !ok {
			add("occurredTime", "invalid")
		} else if isToday && at > local.Hour()*60+local.Minute() {
			add("occurredTime", "future")
		}
	}

	checkVaccineText(in.DoctorName, "doctorName", MaxConsultationDoctorLength, false, add)
	checkVaccineText(in.Place, "place", MaxConsultationPlaceLength, false, add)
	checkVaccineText(in.Observations, "observations", MaxConsultationObservationsLength, false, add)
	checkVaccineText(in.Diagnosis, "diagnosis", MaxConsultationDiagnosisLength, false, add)
	checkVaccineText(in.MedicalOrder, "medicalOrder", MaxConsultationMedicalOrderLength, false, add)

	if !inRange(in.WeightKg, MinConsultationWeightKg, MaxConsultationWeightKg) {
		add("weightKg", "range")
	}
	if !inRange(in.TemperatureC, MinConsultationTemperatureC, MaxConsultationTemperatureC) {
		add("temperatureC", "range")
	}

	if len(issues) == 0 {
		return nil
	}
	sortIssues(issues)
	return &PetValidationError{Issues: issues}
}

// inRange reports whether an optional value is absent or within [lo, hi].
// NaN is out of range.
func inRange(value *float64, lo, hi float64) bool {
	return value == nil || (*value >= lo && *value <= hi)
}

// parseClock parses a strict HH:MM time into minutes since midnight.
func parseClock(value string) (int, bool) {
	if len(value) != len(consultationTimeLayout) {
		return 0, false
	}
	t, err := time.Parse(consultationTimeLayout, value)
	if err != nil {
		return 0, false
	}
	return t.Hour()*60 + t.Minute(), true
}
