package auth

// AcceptInvitationRequest is the body of POST /v1/invitations/accept. The
// token travels in the body, never in the URL, so it stays out of access logs.
// @Description The token from the invitation link and the password the invited walker chooses (current password policy).
type AcceptInvitationRequest struct {
	Token    string `json:"token" binding:"required,max=128" example:"q3Jx...base64url"`
	Password string `json:"password" binding:"required" example:"Paseos-Largos-2026"`
}
