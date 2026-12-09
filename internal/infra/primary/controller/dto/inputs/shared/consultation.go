package shared

// ConsultationRequest is the body of POST /v1/shared/pets/{id}/consultations
// and PUT /v1/shared/pets/{id}/consultations/{cid}. It has no doctorName or
// place: the server fills them, and the signature, from the vet's profile, so
// a body carrying them is rejected as an unknown field.
// @Description Consultation signed by the calling vet. Only kind and occurredOn are required; version is required on update. occurredTime is HH:MM.
type ConsultationRequest struct {
	Version      int64    `json:"version,omitempty" example:"1"`
	Kind         string   `json:"kind" enums:"control,illness,emergency,surgery,exams,dental,grooming" example:"control"`
	OccurredOn   string   `json:"occurredOn" example:"2026-12-01"`
	OccurredTime string   `json:"occurredTime,omitempty" example:"10:30"`
	WeightKg     *float64 `json:"weightKg,omitempty" example:"12.5"`
	TemperatureC *float64 `json:"temperatureC,omitempty" example:"38.6"`
	Observations string   `json:"observations,omitempty" example:"Decaído desde ayer."`
	Diagnosis    string   `json:"diagnosis,omitempty" example:"Otitis externa"`
	MedicalOrder string   `json:"medicalOrder,omitempty" example:"Gotas óticas cada 12 horas por 7 días."`
}
