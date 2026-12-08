package dto

// AuthDto represents the authentication response containing access and refresh tokens
// @swagger:model
// @Description Authentication response model containing JWT tokens for user authentication
type AuthDto struct {
	AccessToken  string `json:"accessToken" example:"eyJhbGciOiJIUzI1..."` // 🔹 Token JWT de acceso
	RefreshToken string `json:"refreshToken" example:"eyJhbGciOiJIUzI1..."`
}

// LoginDto is the password login response: the tokens plus the account type
// of the signed-in user and, for vets, whether an administrator verified them.
// @swagger:model
type LoginDto struct {
	AccessToken  string `json:"accessToken" example:"eyJhbGciOiJIUzI1..."`
	RefreshToken string `json:"refreshToken" example:"eyJhbGciOiJIUzI1..."`
	AccountType  string `json:"accountType" example:"owner" enums:"owner,vet,walker"`
	Verified     bool   `json:"verified" example:"false"`
}
