package vaccines

// VaccineResponse is one applied vaccine dose. Locked is true for a dose
// signed by a vet: its owner cannot change or delete it, nor its files.
// RecordedByLabel is the signature copied when the vet signed it. SignedByMe
// is set on a vet's list for the doses that vet signed, the only ones it may
// change.
type VaccineResponse struct {
	ID              string `json:"id"`
	PetID           string `json:"petId"`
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
	SignedByMe      bool   `json:"signedByMe,omitempty"`
	Status          string `json:"status" enums:"superseded,single,overdue,due_soon,up_to_date"`
	Version         int64  `json:"version"`
	CreatedAt       string `json:"createdAt"`
	UpdatedAt       string `json:"updatedAt"`
}
