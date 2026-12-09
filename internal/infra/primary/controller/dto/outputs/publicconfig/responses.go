// Package publicconfig holds the public configuration response.
package publicconfig

// PublicConfigResponse is the public configuration the web front end reads
// before login.
// @Description Public feature switches. signupEnabled tells whether "Crear cuenta" is offered.
type PublicConfigResponse struct {
	SignupEnabled bool `json:"signupEnabled"`
}
