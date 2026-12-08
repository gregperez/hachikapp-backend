package shared

// VaccineRequest is the body of POST /v1/shared/pets/{id}/vaccines and
// PUT /v1/shared/pets/{id}/vaccines/{vid}. It has no vetName or place: the
// server fills them, and the signature, from the vet's profile, so a body
// carrying them is rejected as an unknown field.
// @Description Vaccine dose signed by the calling vet. Version is required on update. A nextDueOn sets a manual due date.
type VaccineRequest struct {
	Version     int64  `json:"version,omitempty" example:"1"`
	Name        string `json:"name" example:"Antirrábica"`
	AppliedOn   string `json:"appliedOn" example:"2026-03-14"`
	PeriodKind  string `json:"periodKind" enums:"single,weeks,months,yearly" example:"yearly"`
	PeriodValue *int   `json:"periodValue,omitempty" example:"3"`
	NextDueOn   string `json:"nextDueOn,omitempty" example:"2027-03-14"`
}
