package vaccines

// VaccineRequest is the body of POST /v1/pets/{id}/vaccines and
// PUT /v1/pets/{id}/vaccines/{vid}.
// @Description Vaccine dose. Version is required on update. A nextDueOn sets a manual due date.
type VaccineRequest struct {
	Version     int64  `json:"version,omitempty" example:"1"`
	Name        string `json:"name" example:"Antirrábica"`
	AppliedOn   string `json:"appliedOn" example:"2026-03-14"`
	PeriodKind  string `json:"periodKind" enums:"single,weeks,months,yearly" example:"yearly"`
	PeriodValue *int   `json:"periodValue,omitempty" example:"3"`
	NextDueOn   string `json:"nextDueOn,omitempty" example:"2027-03-14"`
	VetName     string `json:"vetName,omitempty" example:"Dra. Pérez"`
	Place       string `json:"place,omitempty" example:"Clínica Veterinaria Ñuñoa"`
}
