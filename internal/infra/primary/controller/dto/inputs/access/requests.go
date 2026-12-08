package access

// ChipRequest is the body of POST /v1/access/requests/by-chip.
// @Description Chip number as the vet reads it; spaces, hyphens and dots are ignored. 9 to 15 digits.
type ChipRequest struct {
	Chip string `json:"chip" binding:"required,max=64" example:"900123456789012"`
}

// TagRequest is the body of POST /v1/access/requests/by-tag.
// @Description Code of the scanned tag (the public profile does not expose the pet id).
type TagRequest struct {
	Code string `json:"code" binding:"required,max=32" example:"K7M2Q9XR4P"`
}

// InviteWalkerRequest is the body of POST /v1/pets/{id}/access/walkers.
// @Description Email of the walker. A new email gets an invitation to create its password.
type InviteWalkerRequest struct {
	Email string `json:"email" binding:"required,email,max=254" example:"paseador@example.com"`
}
