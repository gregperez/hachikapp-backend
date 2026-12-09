// Package history holds the owner's medical history DTOs. Vets get their own
// whitelist DTOs (dto/outputs/shared).
package history

import (
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/outputs/consultations"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/outputs/vaccines"
)

// HistoryEntryResponse is one entry of a pet's medical history: a
// consultation, or a vaccine or deworming dose (superseded ones included)
// with the fields of its own section, read-only here. Exactly one of
// Consultation and Dose is set, by Source. Doses have no time.
type HistoryEntryResponse struct {
	Source       string                              `json:"source" enums:"consultation,vaccine,deworming"`
	ID           string                              `json:"id"`
	OccurredOn   string                              `json:"occurredOn" example:"2026-12-01"`
	OccurredTime string                              `json:"occurredTime,omitempty" example:"10:30"`
	Consultation *consultations.ConsultationResponse `json:"consultation,omitempty"`
	Dose         *vaccines.VaccineResponse           `json:"dose,omitempty"`
}

// HistoryPageResponse is a page of the timeline, newest first. NextCursor
// (only when HasNext) asks for the next page.
type HistoryPageResponse struct {
	Limit      int                    `json:"limit"`
	HasNext    bool                   `json:"hasNext"`
	NextCursor string                 `json:"nextCursor,omitempty"`
	Data       []HistoryEntryResponse `json:"data"`
}
