// Package publicconfig holds the public configuration response.
package publicconfig

// PublicConfigResponse is the public configuration the web front end reads
// before login.
// @Description Public settings. signupEnabled tells whether "Crear cuenta" is offered; passwordMinLength is the minimum password length in force (8 to 64).
type PublicConfigResponse struct {
	SignupEnabled bool `json:"signupEnabled"`
	// PasswordMinLength is the minimum length, in characters, of a new or
	// changed password right now (8 while no admin has saved one).
	PasswordMinLength int `json:"passwordMinLength" example:"8"`
}
