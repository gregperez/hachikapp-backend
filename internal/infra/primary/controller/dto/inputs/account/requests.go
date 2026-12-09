// Package account holds the request bodies of public self-registration and
// password recovery. Tokens travel in these bodies, never in URLs, so they
// stay out of access logs.
package account

// SignupRequest is the body of POST /v1/auth/signup.
// @Description A new self-registered account. accountType is owner, vet or walker; a vet also gives professionalName and clinic. The password follows the current policy (at least passwordMinLength characters from GET /v1/public/config, 8 to 64 as set in Ajustes; at most 128; not containing the name or email).
type SignupRequest struct {
	Name             string `json:"name" binding:"required,max=120" example:"Ana Pérez"`
	Email            string `json:"email" binding:"required,email,max=254" example:"ana@example.test"`
	Password         string `json:"password" binding:"required,max=128" example:"Huellas-Felices-2026"`
	AccountType      string `json:"accountType" binding:"required,oneof=owner vet walker" enums:"owner,vet,walker" example:"owner"`
	ProfessionalName string `json:"professionalName,omitempty" binding:"required_if=AccountType vet,max=120" example:"Dra. Vera Ruiz"`
	Clinic           string `json:"clinic,omitempty" binding:"required_if=AccountType vet,max=120" example:"Clínica Sur"`
}

// EmailRequest is the body of POST /v1/auth/resend-verification and
// POST /v1/auth/forgot-password.
// @Description The email address the link is for.
type EmailRequest struct {
	Email string `json:"email" binding:"required,email,max=254" example:"ana@example.test"`
}

// VerifyEmailRequest is the body of POST /v1/auth/verify-email.
// @Description The token from the verification link <frontend>/verificar/<token>.
type VerifyEmailRequest struct {
	Token string `json:"token" binding:"required,max=128" example:"q3Jx...base64url"`
}

// ResetPasswordRequest is the body of POST /v1/auth/reset-password.
// @Description The token from the reset link <frontend>/restablecer/<token> and the new password (current policy).
type ResetPasswordRequest struct {
	Token    string `json:"token" binding:"required,max=128" example:"q3Jx...base64url"`
	Password string `json:"password" binding:"required,max=128" example:"Huellas-Felices-2026"`
}
