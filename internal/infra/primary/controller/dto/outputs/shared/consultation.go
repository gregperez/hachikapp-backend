package shared

import (
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

// ConsultationAttachmentResponse is a file of a patient's consultation,
// without its bytes: download it from .../attachments/{id}.
type ConsultationAttachmentResponse struct {
	ID          string `json:"id"`
	Filename    string `json:"filename" example:"ficha.jpg"`
	ContentType string `json:"contentType" enums:"image/jpeg,image/png,application/pdf"`
	CreatedAt   string `json:"createdAt"`
}

// ConsultationResponse is one consultation as a vet sees it on a patient. It
// is an explicit whitelist built from the domain view, never from the owner's
// DTO: no pet, owner or signer ids and no owner flags. RecordedByLabel is the
// signature of a signed consultation; SignedByMe marks the ones the caller
// signed, the only ones it may change. The owner's own consultations are
// shown whole, with their attachments.
type ConsultationResponse struct {
	ID              string                           `json:"id"`
	Kind            string                           `json:"kind" enums:"control,illness,emergency,surgery,exams,dental,grooming"`
	OccurredOn      string                           `json:"occurredOn" example:"2026-12-01"`
	OccurredTime    string                           `json:"occurredTime,omitempty" example:"10:30"`
	DoctorName      string                           `json:"doctorName,omitempty"`
	Place           string                           `json:"place,omitempty"`
	WeightKg        *float64                         `json:"weightKg,omitempty" example:"12.5"`
	TemperatureC    *float64                         `json:"temperatureC,omitempty" example:"38.6"`
	Observations    string                           `json:"observations,omitempty"`
	Diagnosis       string                           `json:"diagnosis,omitempty"`
	MedicalOrder    string                           `json:"medicalOrder,omitempty"`
	AttachmentCount int                              `json:"attachmentCount"`
	Attachments     []ConsultationAttachmentResponse `json:"attachments"`
	RecordedByLabel string                           `json:"recordedByLabel,omitempty" example:"Dra. Vera Soto, Clínica Sur"`
	SignedByMe      bool                             `json:"signedByMe"`
	Version         int64                            `json:"version"`
}

// NewConsultationResponse builds the vet's view of a consultation.
func NewConsultationResponse(v domain.ConsultationView) ConsultationResponse {
	occurredTime := ""
	if v.OccurredTime != nil {
		occurredTime = *v.OccurredTime
	}
	return ConsultationResponse{
		ID:              v.ID,
		Kind:            string(v.Kind),
		OccurredOn:      v.OccurredOn.UTC().Format(vaccineDateLayout),
		OccurredTime:    occurredTime,
		DoctorName:      v.DoctorName,
		Place:           v.Place,
		WeightKg:        v.WeightKg,
		TemperatureC:    v.TemperatureC,
		Observations:    v.Observations,
		Diagnosis:       v.Diagnosis,
		MedicalOrder:    v.MedicalOrder,
		AttachmentCount: v.AttachmentCount,
		Attachments:     NewConsultationAttachmentResponses(v.Attachments),
		RecordedByLabel: v.RecordedByLabel,
		SignedByMe:      v.SignedByViewer,
		Version:         v.Version,
	}
}

// NewConsultationAttachmentResponse describes an attachment without its bytes.
func NewConsultationAttachmentResponse(a domain.ConsultationAttachment) ConsultationAttachmentResponse {
	return ConsultationAttachmentResponse{
		ID: a.ID, Filename: a.Filename, ContentType: a.ContentType,
		CreatedAt: a.CreatedAt.UTC().Format(time.RFC3339),
	}
}

// NewConsultationAttachmentResponses describes attachments in order, never as null.
func NewConsultationAttachmentResponses(attachments []domain.ConsultationAttachment) []ConsultationAttachmentResponse {
	out := make([]ConsultationAttachmentResponse, 0, len(attachments))
	for _, a := range attachments {
		out = append(out, NewConsultationAttachmentResponse(a))
	}
	return out
}
