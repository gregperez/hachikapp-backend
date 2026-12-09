package shared

import "github.com/gregperez/hachikapp-backend/internal/core/domain"

const vaccineDateLayout = "2006-01-02"

// VaccineResponse is one dose (a vaccine or a deworming, by route) as a vet
// sees it on a patient. It is an explicit whitelist built from the domain
// view, never from the owner's DTO, so a field added for owners does not
// reach vets. VetName and Place are the texts stored with the dose; Locked is
// true for signed doses; SignedByMe marks the doses the caller signed, the
// only ones it may change.
type VaccineResponse struct {
	ID              string `json:"id"`
	Name            string `json:"name" example:"Antirrábica"`
	AppliedOn       string `json:"appliedOn" example:"2026-03-14"`
	PeriodKind      string `json:"periodKind" enums:"single,weeks,months,yearly"`
	PeriodValue     *int   `json:"periodValue,omitempty"`
	NextDueOn       string `json:"nextDueOn,omitempty" example:"2027-03-14"`
	NextDueManual   bool   `json:"nextDueManual"`
	VetName         string `json:"vetName,omitempty"`
	Place           string `json:"place,omitempty"`
	HasPhoto        bool   `json:"hasPhoto"`
	HasCertificate  bool   `json:"hasCertificate"`
	Locked          bool   `json:"locked"`
	RecordedByLabel string `json:"recordedByLabel,omitempty" example:"Dra. Vera Soto, Clínica Sur"`
	SignedByMe      bool   `json:"signedByMe"`
	Status          string `json:"status" enums:"superseded,single,overdue,due_soon,up_to_date"`
	Version         int64  `json:"version"`
}

// NewVaccineResponse builds the vet's view of a dose.
func NewVaccineResponse(v domain.VaccineView) VaccineResponse {
	nextDue := ""
	if v.NextDueOn != nil {
		nextDue = v.NextDueOn.UTC().Format(vaccineDateLayout)
	}
	return VaccineResponse{
		ID:              v.ID,
		Name:            v.Name,
		AppliedOn:       v.AppliedOn.UTC().Format(vaccineDateLayout),
		PeriodKind:      string(v.PeriodKind),
		PeriodValue:     v.PeriodValue,
		NextDueOn:       nextDue,
		NextDueManual:   v.NextDueManual,
		VetName:         v.VetName,
		Place:           v.Place,
		HasPhoto:        v.HasPhoto,
		HasCertificate:  v.HasCertificate,
		Locked:          v.Locked,
		RecordedByLabel: v.RecordedByLabel,
		SignedByMe:      v.SignedByViewer,
		Status:          string(v.Status),
		Version:         v.Version,
	}
}
