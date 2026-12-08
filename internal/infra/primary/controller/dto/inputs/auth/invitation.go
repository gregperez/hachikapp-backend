package auth

// AcceptInvitationRequest is the body of POST /v1/invitations/{token}/accept.
// @Description The password the invited walker chooses (current password policy).
type AcceptInvitationRequest struct {
	Password string `json:"password" binding:"required" example:"Paseos-Largos-2026"`
}
