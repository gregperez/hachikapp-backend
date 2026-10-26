package vaccines

// VaccineResponse is one applied vaccine dose.
type VaccineResponse struct {
	ID             string `json:"id"`
	PetID          string `json:"petId"`
	Name           string `json:"name" example:"Antirrábica"`
	AppliedOn      string `json:"appliedOn" example:"2026-03-14"`
	PeriodKind     string `json:"periodKind" enums:"single,weeks,months,yearly"`
	PeriodValue    *int   `json:"periodValue,omitempty"`
	NextDueOn      string `json:"nextDueOn,omitempty" example:"2027-03-14"`
	NextDueManual  bool   `json:"nextDueManual"`
	VetName        string `json:"vetName,omitempty"`
	Place          string `json:"place,omitempty"`
	HasPhoto       bool   `json:"hasPhoto"`
	HasCertificate bool   `json:"hasCertificate"`
	Status         string `json:"status" enums:"superseded,single,overdue,due_soon,up_to_date"`
	Version        int64  `json:"version"`
	CreatedAt      string `json:"createdAt"`
	UpdatedAt      string `json:"updatedAt"`
}
