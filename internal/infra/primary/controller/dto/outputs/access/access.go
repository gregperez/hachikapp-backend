package access

// AccessResponse is one row of a pet's "who has access" list.
// @Description A vet request (pending) or an active vet or walker access. For a vet, name and clinic come from the professional profile and verified=false means the vet is suspended.
type AccessResponse struct {
	ID          string `json:"id" example:"2f1c5a0e-6a43-4f8e-9a51-0c2f3f9b7d11"`
	Kind        string `json:"kind" enums:"vet,walker" example:"vet"`
	Status      string `json:"status" enums:"pending,active" example:"pending"`
	Name        string `json:"name" example:"Dra. Vera Soto"`
	Clinic      string `json:"clinic,omitempty" example:"Clínica Sur"`
	Verified    bool   `json:"verified" example:"true"`
	RequestedAt string `json:"requestedAt" example:"2026-12-08T12:00:00Z"`
	DecidedAt   string `json:"decidedAt,omitempty" example:"2026-12-09T08:30:00Z"`
}

// RequestAck acknowledges an access request without revealing whether any pet matched.
type RequestAck struct {
	Message string `json:"message" example:"Si el chip existe, avisamos a sus dueños."`
}
