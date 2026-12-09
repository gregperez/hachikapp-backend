package domain

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
)

// History page sizes: a page holds 1 to MaxHistoryPageLimit entries,
// DefaultHistoryPageLimit when the caller does not choose.
const (
	DefaultHistoryPageLimit = 20
	MaxHistoryPageLimit     = 50
)

// ErrInvalidHistoryCursor is returned for a history cursor that cannot be
// decoded (maps to HTTP 422).
var ErrInvalidHistoryCursor = errors.New("invalid history cursor")

// HistorySource tells the kinds of medical history entries apart.
type HistorySource string

const (
	HistoryConsultation HistorySource = "consultation"
	HistoryVaccine      HistorySource = "vaccine"
	HistoryDeworming    HistorySource = "deworming"
)

func (s HistorySource) valid() bool {
	return s == HistoryConsultation || s == HistoryVaccine || s == HistoryDeworming
}

// HistoryEntry is one entry of a pet's medical history timeline: a
// consultation, or a vaccine or deworming dose (superseded ones included).
// OccurredOn is a calendar date held as 00:00 UTC; OccurredTime is HH:MM and
// is always nil for doses. Exactly one of Consultation and Dose is set; their
// viewer flags (Locked, Deletable, SignedByViewer) are set by the service.
type HistoryEntry struct {
	Source       HistorySource
	ID           string
	OccurredOn   time.Time
	OccurredTime *string
	Consultation *ConsultationView
	Dose         *VaccineView
}

// NewConsultationHistoryEntry wraps a consultation as a timeline entry.
func NewConsultationHistoryEntry(c Consultation) HistoryEntry {
	return HistoryEntry{
		Source: HistoryConsultation, ID: c.ID,
		OccurredOn: dateOnly(c.OccurredOn), OccurredTime: c.OccurredTime,
		Consultation: &ConsultationView{Consultation: c},
	}
}

// NewDoseHistoryEntry wraps a vaccine or deworming dose as a timeline entry
// dated by its application day, without time.
func NewDoseHistoryEntry(v VaccineView) HistoryEntry {
	source := HistoryVaccine
	if v.Kind.OrDefault() == DoseDeworming {
		source = HistoryDeworming
	}
	return HistoryEntry{Source: source, ID: v.ID, OccurredOn: dateOnly(v.AppliedOn), Dose: &v}
}

// CompareHistory orders the timeline, newest first: date DESC, time DESC
// (entries without time last in their day), source ASC, id DESC. It returns
// a negative number when a comes before b. IDs compare as canonical
// lower-case UUID text, which matches PostgreSQL's uuid order.
func CompareHistory(a, b HistoryEntry) int {
	if c := dateOnly(b.OccurredOn).Compare(dateOnly(a.OccurredOn)); c != 0 {
		return c
	}
	switch {
	case a.OccurredTime != nil && b.OccurredTime == nil:
		return -1
	case a.OccurredTime == nil && b.OccurredTime != nil:
		return 1
	case a.OccurredTime != nil:
		if c := strings.Compare(*b.OccurredTime, *a.OccurredTime); c != 0 {
			return c
		}
	}
	if c := strings.Compare(string(a.Source), string(b.Source)); c != 0 {
		return c
	}
	return strings.Compare(b.ID, a.ID)
}

// HistoryCursor is the sort key of the last entry of a page; the next page
// holds the entries that CompareHistory puts after it.
type HistoryCursor struct {
	OccurredOn   time.Time
	OccurredTime *string
	Source       HistorySource
	ID           string
}

// Cursor returns the sort key of e.
func (e HistoryEntry) Cursor() HistoryCursor {
	return HistoryCursor{OccurredOn: dateOnly(e.OccurredOn), OccurredTime: e.OccurredTime, Source: e.Source, ID: e.ID}
}

// Entry returns an entry with the cursor's sort key and no data, to compare
// against real entries with CompareHistory.
func (c HistoryCursor) Entry() HistoryEntry {
	return HistoryEntry{Source: c.Source, ID: c.ID, OccurredOn: c.OccurredOn, OccurredTime: c.OccurredTime}
}

const (
	historyCursorVersion = 1
	maxHistoryCursorSize = 256
)

type historyCursorPayload struct {
	Version int    `json:"v"`
	On      string `json:"on"`
	At      string `json:"at,omitempty"`
	Source  string `json:"src"`
	ID      string `json:"id"`
}

// EncodeHistoryCursor serializes c as opaque Base64URL.
func EncodeHistoryCursor(c HistoryCursor) string {
	p := historyCursorPayload{
		Version: historyCursorVersion,
		On:      c.OccurredOn.Format(vaccineDateLayout),
		Source:  string(c.Source),
		ID:      c.ID,
	}
	if c.OccurredTime != nil {
		p.At = *c.OccurredTime
	}
	// Marshalling a struct of strings and an int cannot fail.
	raw, _ := json.Marshal(p)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// DecodeHistoryCursor parses a cursor made by EncodeHistoryCursor. Any
// malformed, tampered or oversized cursor yields ErrInvalidHistoryCursor.
func DecodeHistoryCursor(raw string) (HistoryCursor, error) {
	if raw == "" || len(raw) > maxHistoryCursorSize {
		return HistoryCursor{}, ErrInvalidHistoryCursor
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return HistoryCursor{}, ErrInvalidHistoryCursor
	}
	var p historyCursorPayload
	dec := json.NewDecoder(bytes.NewReader(decoded))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return HistoryCursor{}, ErrInvalidHistoryCursor
	}
	if _, err := dec.Token(); err != io.EOF {
		return HistoryCursor{}, ErrInvalidHistoryCursor
	}
	on, err := time.Parse(vaccineDateLayout, p.On)
	source := HistorySource(p.Source)
	if err != nil || p.Version != historyCursorVersion || !source.valid() || !isCanonicalUUID(p.ID) {
		return HistoryCursor{}, ErrInvalidHistoryCursor
	}
	c := HistoryCursor{OccurredOn: on, Source: source, ID: p.ID}
	if p.At != "" {
		if _, ok := parseClock(p.At); !ok || source != HistoryConsultation {
			return HistoryCursor{}, ErrInvalidHistoryCursor
		}
		at := p.At
		c.OccurredTime = &at
	}
	return c, nil
}

// isCanonicalUUID accepts only the lower-case 8-4-4-4-12 form PostgreSQL prints.
func isCanonicalUUID(value string) bool {
	if len(value) != 36 || value != strings.ToLower(value) {
		return false
	}
	for _, i := range []int{8, 13, 18, 23} {
		if value[i] != '-' {
			return false
		}
	}
	b, err := hex.DecodeString(strings.ReplaceAll(value, "-", ""))
	return err == nil && len(b) == 16
}
