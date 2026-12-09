package settings

// PublicSettingsResponse is the unauthenticated branding subset.
// @Description Public branding fields available before and after login.
type PublicSettingsResponse struct {
	DisplayName   string `json:"displayName"`
	LogoURL       string `json:"logoUrl"`
	DefaultLocale string `json:"defaultLocale"`
}

// SettingsResponse is the administrative view of application settings.
// @Description Typed application settings including optimistic version.
type SettingsResponse struct {
	DisplayName   string `json:"displayName"`
	LogoURL       string `json:"logoUrl"`
	DefaultLocale string `json:"defaultLocale"`
	// SignupEnabled is the effective public-signup switch.
	SignupEnabled bool `json:"signupEnabled"`
	// PasswordMinLength is the minimum password length in force (8 when no
	// admin has saved one).
	PasswordMinLength int    `json:"passwordMinLength" example:"8"`
	Version           int64  `json:"version"`
	UpdatedAt         string `json:"updatedAt,omitempty"`
	UpdatedBy         string `json:"updatedBy,omitempty"`
}

// UpdateSettingsRequest is the closed writable payload.
// @Description Allowlisted application settings. Unknown or protected keys are rejected.
type UpdateSettingsRequest struct {
	Version       int64  `json:"version"`
	DisplayName   string `json:"displayName"`
	LogoURL       string `json:"logoUrl"`
	DefaultLocale string `json:"defaultLocale"`
	// SignupEnabled opens or closes public signup. Omit it to keep the current value.
	SignupEnabled *bool `json:"signupEnabled,omitempty"`
	// PasswordMinLength is the minimum password length, an integer from 8 to
	// 64. Omit it to keep the current value.
	PasswordMinLength *int `json:"passwordMinLength,omitempty" minimum:"8" maximum:"64" example:"8"`
}
