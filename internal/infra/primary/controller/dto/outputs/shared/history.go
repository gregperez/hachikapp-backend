package shared

import "github.com/gregperez/hachikapp-backend/internal/core/domain"

// HistoryEntryResponse is one entry of a patient's medical history as a vet
// sees it: a consultation, or a vaccine or deworming dose with the same
// fields the vet sees in those sections. Exactly one of Consultation and
// Dose is set, by Source. Doses have no time.
type HistoryEntryResponse struct {
	Source       string                `json:"source" enums:"consultation,vaccine,deworming"`
	ID           string                `json:"id"`
	OccurredOn   string                `json:"occurredOn" example:"2026-12-01"`
	OccurredTime string                `json:"occurredTime,omitempty" example:"10:30"`
	Consultation *ConsultationResponse `json:"consultation,omitempty"`
	Dose         *VaccineResponse      `json:"dose,omitempty"`
}

// HistoryPageResponse is a page of the timeline, newest first. NextCursor
// (only when HasNext) asks for the next page.
type HistoryPageResponse struct {
	Limit      int                    `json:"limit"`
	HasNext    bool                   `json:"hasNext"`
	NextCursor string                 `json:"nextCursor,omitempty"`
	Data       []HistoryEntryResponse `json:"data"`
}

// NewHistoryEntryResponse builds the vet's view of a timeline entry.
func NewHistoryEntryResponse(e domain.HistoryEntry) HistoryEntryResponse {
	out := HistoryEntryResponse{
		Source:     string(e.Source),
		ID:         e.ID,
		OccurredOn: e.OccurredOn.UTC().Format(vaccineDateLayout),
	}
	if e.OccurredTime != nil {
		out.OccurredTime = *e.OccurredTime
	}
	if e.Consultation != nil {
		c := NewConsultationResponse(*e.Consultation)
		out.Consultation = &c
	}
	if e.Dose != nil {
		d := NewVaccineResponse(*e.Dose)
		out.Dose = &d
	}
	return out
}
