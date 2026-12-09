// Package consultations holds the owner's consultation DTOs. Vets get their
// own whitelist DTOs (dto/outputs/shared).
package consultations

import (
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

const dateLayout = "2006-01-02"

// AttachmentResponse is a file of a consultation, without its bytes: download
// it from .../consultations/{cid}/attachments/{id}.
type AttachmentResponse struct {
	ID          string `json:"id"`
	Filename    string `json:"filename" example:"ficha.jpg"`
	ContentType string `json:"contentType" enums:"image/jpeg,image/png,application/pdf"`
	CreatedAt   string `json:"createdAt"`
}

// ConsultationResponse is one consultation as its owner sees it. Locked is
// true while it is signed by a vet that keeps an active, verified access (the
// owner changes nothing); Deletable tells whether the owner may delete it
// (unsigned, or signed by a vet that lost that access). The owner never
// edits a signed consultation nor its attachments. RecordedByLabel is the
// signature copied when the vet signed it.
type ConsultationResponse struct {
	ID              string               `json:"id"`
	PetID           string               `json:"petId"`
	Kind            string               `json:"kind" enums:"control,illness,emergency,surgery,exams,dental,grooming"`
	OccurredOn      string               `json:"occurredOn" example:"2026-12-01"`
	OccurredTime    string               `json:"occurredTime,omitempty" example:"10:30"`
	DoctorName      string               `json:"doctorName,omitempty"`
	Place           string               `json:"place,omitempty"`
	WeightKg        *float64             `json:"weightKg,omitempty" example:"12.5"`
	TemperatureC    *float64             `json:"temperatureC,omitempty" example:"38.6"`
	Observations    string               `json:"observations,omitempty"`
	Diagnosis       string               `json:"diagnosis,omitempty"`
	MedicalOrder    string               `json:"medicalOrder,omitempty"`
	AttachmentCount int                  `json:"attachmentCount"`
	Attachments     []AttachmentResponse `json:"attachments"`
	Locked          bool                 `json:"locked"`
	Deletable       bool                 `json:"deletable"`
	RecordedByLabel string               `json:"recordedByLabel,omitempty" example:"Dra. Vera Soto, Clínica Sur"`
	Version         int64                `json:"version"`
	CreatedAt       string               `json:"createdAt"`
	UpdatedAt       string               `json:"updatedAt"`
}

// NewConsultationResponse builds the owner's view of a consultation.
func NewConsultationResponse(v domain.ConsultationView) ConsultationResponse {
	occurredTime := ""
	if v.OccurredTime != nil {
		occurredTime = *v.OccurredTime
	}
	return ConsultationResponse{
		ID:              v.ID,
		PetID:           v.PetID,
		Kind:            string(v.Kind),
		OccurredOn:      v.OccurredOn.UTC().Format(dateLayout),
		OccurredTime:    occurredTime,
		DoctorName:      v.DoctorName,
		Place:           v.Place,
		WeightKg:        v.WeightKg,
		TemperatureC:    v.TemperatureC,
		Observations:    v.Observations,
		Diagnosis:       v.Diagnosis,
		MedicalOrder:    v.MedicalOrder,
		AttachmentCount: v.AttachmentCount,
		Attachments:     NewAttachmentResponses(v.Attachments),
		Locked:          v.Locked,
		Deletable:       v.Deletable,
		RecordedByLabel: v.RecordedByLabel,
		Version:         v.Version,
		CreatedAt:       v.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:       v.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

// NewAttachmentResponse describes an attachment without its bytes.
func NewAttachmentResponse(a domain.ConsultationAttachment) AttachmentResponse {
	return AttachmentResponse{
		ID: a.ID, Filename: a.Filename, ContentType: a.ContentType,
		CreatedAt: a.CreatedAt.UTC().Format(time.RFC3339),
	}
}

// NewAttachmentResponses describes attachments in order, never as null.
func NewAttachmentResponses(attachments []domain.ConsultationAttachment) []AttachmentResponse {
	out := make([]AttachmentResponse, 0, len(attachments))
	for _, a := range attachments {
		out = append(out, NewAttachmentResponse(a))
	}
	return out
}
