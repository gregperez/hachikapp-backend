package domain

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// Vaccine limits. They mirror the CHECK constraints of migration 000022.
// They apply to both dose kinds.
const (
	MaxVaccineNameLength  = 80
	MaxVaccineVetLength   = 80
	MaxVaccinePlaceLength = 120
	MaxVaccineWeeks       = 52
	MaxVaccineMonths      = 36
	// MaxDosesPerPetKind caps the records of one kind (vaccines, dewormings) per pet.
	MaxDosesPerPetKind = 200
	// MaxVaccinesPerPet is the historical name of MaxDosesPerPetKind.
	MaxVaccinesPerPet = MaxDosesPerPetKind

	maxManualDueYears   = 5
	dueSoonWindowDays   = 14
	reminderHour        = 9
	reminderLeadDays    = 7
	reminderOverdueDays = 7
	// shortCycleWeeks is the longest deworming cycle that skips the due_soon
	// reminder (one month counts as four weeks).
	shortCycleWeeks     = 4
	vaccineFieldName    = "name"
	vaccineFieldApplied = "appliedOn"
	vaccineFieldKind    = "periodKind"
	vaccineFieldValue   = "periodValue"
	vaccineFieldNextDue = "nextDueOn"
	vaccineFieldVet     = "vetName"
	vaccineFieldPlace   = "place"
	vaccineDateLayout   = "2006-01-02"
)

// MaxVaccineSignatureLength mirrors pet_vaccines.recorded_by_label.
const MaxVaccineSignatureLength = 160

var (
	// ErrVaccineLimitReached is returned when a pet already has MaxDosesPerPetKind vaccines (maps to HTTP 409).
	ErrVaccineLimitReached = errors.New("vaccine limit reached")
	// ErrDewormingLimitReached is returned when a pet already has MaxDosesPerPetKind dewormings (maps to HTTP 409).
	ErrDewormingLimitReached = errors.New("deworming limit reached")
	// ErrVaccineLocked is returned when the owner tries to change or delete a
	// dose signed by a vet, or its files (maps to HTTP 409).
	ErrVaccineLocked = errors.New("vaccine is locked")
)

// DoseKind tells vaccines and dewormings apart. Both share the pet_vaccines
// tables (historical name); each kind has its own series, limit and notices.
type DoseKind string

const (
	DoseVaccine   DoseKind = "vaccine"
	DoseDeworming DoseKind = "deworming"
)

// OrDefault returns the kind, or DoseVaccine for the zero value.
func (k DoseKind) OrDefault() DoseKind {
	if k == "" {
		return DoseVaccine
	}
	return k
}

type VaccinePeriodKind string

const (
	PeriodSingle VaccinePeriodKind = "single"
	PeriodWeeks  VaccinePeriodKind = "weeks"
	PeriodMonths VaccinePeriodKind = "months"
	PeriodYearly VaccinePeriodKind = "yearly"
)

// VaccineStatus is the status shown to the owner, computed on read.
type VaccineStatus string

const (
	StatusSuperseded VaccineStatus = "superseded"
	StatusSingle     VaccineStatus = "single"
	StatusOverdue    VaccineStatus = "overdue"
	StatusDueSoon    VaccineStatus = "due_soon"
	StatusUpToDate   VaccineStatus = "up_to_date"
)

type ReminderKind string

const (
	ReminderDueSoon  ReminderKind = "due_soon"
	ReminderDueToday ReminderKind = "due_today"
	ReminderOverdue  ReminderKind = "overdue"
)

// VaccineInput is the owner-editable payload of a dose. Dates are YYYY-MM-DD.
type VaccineInput struct {
	Name        string
	AppliedOn   string
	PeriodKind  VaccinePeriodKind
	PeriodValue *int
	NextDueOn   string
	VetName     string
	Place       string
	Version     int64
}

// Vaccine is one applied dose of either kind (the zero Kind is a vaccine). AppliedOn and NextDueOn are calendar dates held
// as 00:00 UTC so a PostgreSQL date round-trips unchanged. OwnerID is always
// the pet's owner; a dose signed by a vet carries the vet's account in
// RecordedBy (empty once that account is deleted) and a copy of the signature,
// taken from the vet's profile when signing, in RecordedByLabel.
type Vaccine struct {
	ID, PetID, OwnerID, Name, SeriesKey string
	Kind                                DoseKind
	AppliedOn                           time.Time
	PeriodKind                          VaccinePeriodKind
	PeriodValue                         *int
	NextDueOn                           *time.Time
	NextDueManual                       bool
	VetName, Place                      string
	HasPhoto, HasCertificate            bool
	RecordedBy, RecordedByLabel         string
	Version                             int64
	CreatedAt, UpdatedAt                time.Time
}

// Signed reports whether a vet signed the dose. The signature copy outlives
// the vet's account, so a dose stays signed after RecordedBy is cleared.
func (v Vaccine) Signed() bool {
	return v.RecordedBy != "" || v.RecordedByLabel != ""
}

// VaccineView is a dose with its computed display status. Locked means the
// dose is signed, so its owner can no longer change it; SignedByViewer is set
// on a vet's views for the doses that vet signed (the ones it may edit).
type VaccineView struct {
	Vaccine
	Status         VaccineStatus
	Locked         bool
	SignedByViewer bool
}

// NewVaccineView builds the view of v with its status.
func NewVaccineView(v Vaccine, status VaccineStatus) VaccineView {
	return VaccineView{Vaccine: v, Status: status, Locked: v.Signed()}
}

// VaccineSignature builds the signature a vet puts on a dose from its
// profile: the vet name and place columns, and the label shown to the owner
// ("Dra. X, Clínica Y"), each cut to its column size.
func VaccineSignature(p Profile) (vetName, place, label string) {
	name := collapseSpaces(p.ProfessionalName)
	clinic := collapseSpaces(p.Clinic)
	label = name
	if clinic != "" {
		if label != "" {
			label += ", "
		}
		label += clinic
	}
	return cutRunes(name, MaxVaccineVetLength), cutRunes(clinic, MaxVaccinePlaceLength), cutRunes(label, MaxVaccineSignatureLength)
}

func cutRunes(value string, limit int) string {
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	return strings.TrimSpace(string([]rune(value)[:limit]))
}

// NormalizeVaccineInput trims and collapses whitespace of the text fields and
// drops the period value and manual due date that do not apply to the kind.
func NormalizeVaccineInput(in VaccineInput) VaccineInput {
	out := in
	out.Name = collapseSpaces(in.Name)
	out.VetName = collapseSpaces(in.VetName)
	out.Place = collapseSpaces(in.Place)
	out.AppliedOn = strings.TrimSpace(in.AppliedOn)
	out.NextDueOn = strings.TrimSpace(in.NextDueOn)
	out.PeriodKind = VaccinePeriodKind(strings.ToLower(strings.TrimSpace(string(in.PeriodKind))))
	switch out.PeriodKind {
	case PeriodSingle:
		out.PeriodValue = nil
		out.NextDueOn = ""
	case PeriodYearly:
		out.PeriodValue = nil
	}
	return out
}

// ValidateVaccineInput reports every invalid field. today is a calendar date in
// America/Santiago (see TodayIn); an application date after it is "future".
// Validation normalizes internally (a stray nextDueOn on a single dose is
// accepted), so callers must also call NormalizeVaccineInput before persisting.
func ValidateVaccineInput(in VaccineInput, today time.Time) error {
	in = NormalizeVaccineInput(in)
	var issues []PetFieldIssue
	add := func(field, code string) { issues = append(issues, PetFieldIssue{Field: field, Code: code}) }

	checkVaccineText(in.Name, vaccineFieldName, MaxVaccineNameLength, true, add)
	checkVaccineText(in.VetName, vaccineFieldVet, MaxVaccineVetLength, false, add)
	checkVaccineText(in.Place, vaccineFieldPlace, MaxVaccinePlaceLength, false, add)

	var applied *time.Time
	if in.AppliedOn == "" {
		add(vaccineFieldApplied, "required")
	} else if d, err := time.Parse(vaccineDateLayout, in.AppliedOn); err != nil {
		add(vaccineFieldApplied, "invalid")
	} else if d.After(dateOnly(today)) {
		add(vaccineFieldApplied, "future")
	} else {
		applied = &d
	}

	switch in.PeriodKind {
	case PeriodSingle, PeriodYearly:
	case PeriodWeeks:
		checkPeriodValue(in.PeriodValue, MaxVaccineWeeks, add)
	case PeriodMonths:
		checkPeriodValue(in.PeriodValue, MaxVaccineMonths, add)
	case "":
		add(vaccineFieldKind, "required")
	default:
		add(vaccineFieldKind, "invalid")
	}

	if in.NextDueOn != "" {
		due, err := time.Parse(vaccineDateLayout, in.NextDueOn)
		switch {
		case err != nil:
			add(vaccineFieldNextDue, "invalid")
		case applied != nil:
			if !due.After(*applied) || due.After(AddMonthsClamped(*applied, 12*maxManualDueYears)) {
				add(vaccineFieldNextDue, "range")
			}
		}
	}

	if len(issues) == 0 {
		return nil
	}
	sortIssues(issues)
	return &PetValidationError{Issues: issues}
}

// ValidateDoseInput validates in like ValidateVaccineInput and also rejects
// a single dose for dewormings (field periodKind, code invalid): a deworming
// that does not repeat has nothing to remind.
func ValidateDoseInput(kind DoseKind, in VaccineInput, today time.Time) error {
	err := ValidateVaccineInput(in, today)
	if kind.OrDefault() != DoseDeworming || NormalizeVaccineInput(in).PeriodKind != PeriodSingle {
		return err
	}
	var ve *PetValidationError
	if !errors.As(err, &ve) {
		ve = &PetValidationError{}
	}
	ve.Issues = append(ve.Issues, PetFieldIssue{Field: vaccineFieldKind, Code: "invalid"})
	sortIssues(ve.Issues)
	return ve
}

func checkVaccineText(value, field string, maxLen int, required bool, add func(string, string)) {
	switch {
	case value == "":
		if required {
			add(field, "required")
		}
	case !utf8.ValidString(value):
		add(field, "invalid")
	case hasControl(value):
		add(field, "control")
	case utf8.RuneCountInString(value) > maxLen:
		add(field, "max")
	}
}

func checkPeriodValue(value *int, maxValue int, add func(string, string)) {
	switch {
	case value == nil:
		add(vaccineFieldValue, "required")
	case *value < 1 || *value > maxValue:
		add(vaccineFieldValue, "range")
	}
}

// SeriesKey groups doses of the same vaccine: lowercase with collapsed spaces.
func SeriesKey(name string) string {
	return strings.ToLower(collapseSpaces(name))
}

// AddMonthsClamped adds n months, capping the day to the last day of the target month.
func AddMonthsClamped(t time.Time, n int) time.Time {
	year, month, day := t.Date()
	total := int(month) - 1 + n
	year += total / 12
	total %= 12
	if total < 0 {
		total += 12
		year--
	}
	target := time.Month(total + 1)
	if last := daysIn(year, target); day > last {
		day = last
	}
	return time.Date(year, target, day, 0, 0, 0, 0, time.UTC)
}

func daysIn(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func dateOnly(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// ComputeNextDue returns the automatic next dose date, or nil when none applies.
func ComputeNextDue(applied time.Time, kind VaccinePeriodKind, value *int) *time.Time {
	base := dateOnly(applied)
	var due time.Time
	switch kind {
	case PeriodWeeks:
		if value == nil {
			return nil
		}
		due = base.AddDate(0, 0, 7**value)
	case PeriodMonths:
		if value == nil {
			return nil
		}
		due = AddMonthsClamped(base, *value)
	case PeriodYearly:
		due = AddMonthsClamped(base, 12)
	default:
		return nil
	}
	return &due
}

// VaccineStatusOf computes the displayed status comparing calendar dates.
// The 14-day due_soon window is inclusive at both ends.
func VaccineStatusOf(v Vaccine, latestInSeries bool, today time.Time) VaccineStatus {
	if !latestInSeries {
		return StatusSuperseded
	}
	if v.PeriodKind == PeriodSingle {
		return StatusSingle
	}
	if v.NextDueOn == nil {
		return StatusUpToDate
	}
	day := dateOnly(today)
	due := dateOnly(*v.NextDueOn)
	switch {
	case due.Before(day):
		return StatusOverdue
	case !due.After(day.AddDate(0, 0, dueSoonWindowDays)):
		return StatusDueSoon
	default:
		return StatusUpToDate
	}
}

// ReminderTimes returns the three reminder instants at 09:00 local time in loc
// for the calendar date of nextDue (its instant is ignored).
func ReminderTimes(nextDue time.Time, loc *time.Location) map[ReminderKind]time.Time {
	if loc == nil {
		loc = time.UTC
	}
	y, m, d := nextDue.Date()
	at := func(offset int) time.Time {
		return time.Date(y, m, d+offset, reminderHour, 0, 0, 0, loc)
	}
	return map[ReminderKind]time.Time{
		ReminderDueSoon:  at(-reminderLeadDays),
		ReminderDueToday: at(0),
		ReminderOverdue:  at(reminderOverdueDays),
	}
}

// ReminderTimesFor returns the reminders of dose v (none without a next due
// date). Vaccines get the three of ReminderTimes. Dewormings with a cycle of
// four weeks or less (one month counts as four weeks) skip due_soon, so a
// monthly product does not send three emails a month.
func ReminderTimesFor(v Vaccine, loc *time.Location) map[ReminderKind]time.Time {
	if v.NextDueOn == nil {
		return map[ReminderKind]time.Time{}
	}
	times := ReminderTimes(*v.NextDueOn, loc)
	if v.Kind.OrDefault() == DoseDeworming && shortCycle(v.PeriodKind, v.PeriodValue) {
		delete(times, ReminderDueSoon)
	}
	return times
}

func shortCycle(kind VaccinePeriodKind, value *int) bool {
	if value == nil {
		return false
	}
	switch kind {
	case PeriodWeeks:
		return *value <= shortCycleWeeks
	case PeriodMonths:
		return *value <= 1
	}
	return false
}

// TodayIn returns the calendar date of now in loc as 00:00 UTC.
func TodayIn(loc *time.Location, now time.Time) time.Time {
	return dateOnly(now.In(loc))
}
