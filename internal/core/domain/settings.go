package domain

import (
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	DefaultDisplayName   = "Base Console"
	DefaultLocale        = "es"
	MaxDisplayNameLength = 80
	MaxLogoURLLength     = 2048

	// DefaultMinPasswordRunes is the minimum password length while no admin
	// has saved one in Ajustes.
	DefaultMinPasswordRunes = 8
	// MinPasswordRunesFloor and MinPasswordRunesCeiling bound the configurable
	// minimum password length (inclusive).
	MinPasswordRunesFloor   = 8
	MinPasswordRunesCeiling = 64
)

// AppSettings is the singleton typed application configuration.
type AppSettings struct {
	DisplayName   string
	LogoURL       string
	DefaultLocale string
	// SignupEnabled is the stored public-signup switch; nil follows the
	// deployment default (SIGNUP_ENABLED). Read it through SignupOn.
	SignupEnabled *bool
	// PasswordMinLength is the stored minimum password length in runes; nil
	// uses DefaultMinPasswordRunes. Read it through PasswordMinOn.
	PasswordMinLength *int
	Version           int64
	UpdatedAt         time.Time
	UpdatedBy         string
}

// SignupOn reports whether public signup is open: the stored value when an
// admin has saved one, otherwise envDefault.
func (s AppSettings) SignupOn(envDefault bool) bool {
	if s.SignupEnabled != nil {
		return *s.SignupEnabled
	}
	return envDefault
}

// PasswordMinOn returns the minimum password length in force: the stored
// value when an admin has saved one, otherwise DefaultMinPasswordRunes.
func (s AppSettings) PasswordMinOn() int {
	if s.PasswordMinLength != nil {
		return *s.PasswordMinLength
	}
	return DefaultMinPasswordRunes
}

// PublicAppSettings is the unauthenticated branding subset.
type PublicAppSettings struct {
	DisplayName   string
	LogoURL       string
	DefaultLocale string
}

// AppSettingsPatch is the closed set of writable administrative fields.
type AppSettingsPatch struct {
	Version       int64
	DisplayName   string
	LogoURL       string
	DefaultLocale string
	// SignupEnabled nil keeps the current stored value.
	SignupEnabled *bool
	// PasswordMinLength nil keeps the current stored value.
	PasswordMinLength *int
}

var allowedLocales = map[string]struct{}{
	"es":    {},
	"en":    {},
	"es-CL": {},
	"en-US": {},
}

var allowedSettingKeys = map[string]struct{}{
	"version":       {},
	"displayName":   {},
	"logoUrl":       {},
	"defaultLocale": {},
	"signupEnabled": {},
	// passwordMinLength contains "password", so it would match the protected
	// needles; the allowlist is checked first.
	"passwordMinLength": {},
}

var protectedSettingKeys = map[string]struct{}{
	"jwt":           {},
	"jwtSecret":     {},
	"jwtKey":        {},
	"dsn":           {},
	"databaseUrl":   {},
	"database":      {},
	"cors":          {},
	"apiKey":        {},
	"password":      {},
	"token":         {},
	"refreshToken":  {},
	"encryptionKey": {},
	"clientSecret":  {},
	"oidc":          {},
	"timeout":       {},
}

// DefaultAppSettings returns the compiled-in branding defaults.
func DefaultAppSettings() AppSettings {
	return AppSettings{
		DisplayName:   DefaultDisplayName,
		LogoURL:       "",
		DefaultLocale: DefaultLocale,
		Version:       1,
		UpdatedBy:     AuditActorSystem,
	}
}

// PublicView strips version and actor metadata.
func PublicView(settings AppSettings) PublicAppSettings {
	return PublicAppSettings{
		DisplayName:   settings.DisplayName,
		LogoURL:       settings.LogoURL,
		DefaultLocale: settings.DefaultLocale,
	}
}

// KnownLocale reports whether locale is in the closed set.
func KnownLocale(locale string) bool {
	_, ok := allowedLocales[locale]
	return ok
}

// IsAllowedSettingKey reports whether the JSON field is writable.
func IsAllowedSettingKey(key string) bool {
	_, ok := allowedSettingKeys[key]
	return ok
}

// IsProtectedSettingKey reports operational/secret keys that must never be accepted.
func IsProtectedSettingKey(key string) bool {
	if _, ok := protectedSettingKeys[key]; ok {
		return true
	}
	lower := strings.ToLower(key)
	for needle := range protectedSettingKeys {
		if strings.Contains(lower, strings.ToLower(needle)) {
			return true
		}
	}
	return false
}

// NormalizeAppSettings trims and applies defaults for empty optional fields.
func NormalizeAppSettings(settings AppSettings) AppSettings {
	settings.DisplayName = compactSettingText(settings.DisplayName)
	settings.LogoURL = strings.TrimSpace(settings.LogoURL)
	settings.DefaultLocale = strings.TrimSpace(settings.DefaultLocale)
	if settings.DisplayName == "" {
		settings.DisplayName = DefaultDisplayName
	}
	if settings.DefaultLocale == "" {
		settings.DefaultLocale = DefaultLocale
	}
	if settings.UpdatedBy == "" {
		settings.UpdatedBy = AuditActorSystem
	}
	return settings
}

// ValidateAppSettings checks display name, logo URL, locale and, when
// stored, the minimum password length.
func ValidateAppSettings(settings AppSettings) error {
	name := compactSettingText(settings.DisplayName)
	if name == "" {
		return fmt.Errorf("%w: displayName is required", ErrInvalidSettings)
	}
	if utf8.RuneCountInString(name) > MaxDisplayNameLength {
		return fmt.Errorf("%w: displayName exceeds %d characters", ErrInvalidSettings, MaxDisplayNameLength)
	}
	if err := ValidateLogoURL(settings.LogoURL); err != nil {
		return err
	}
	locale := strings.TrimSpace(settings.DefaultLocale)
	if !KnownLocale(locale) {
		return fmt.Errorf("%w: defaultLocale is not supported", ErrInvalidSettings)
	}
	if minLen := settings.PasswordMinLength; minLen != nil && (*minLen < MinPasswordRunesFloor || *minLen > MinPasswordRunesCeiling) {
		return fmt.Errorf("%w: passwordMinLength must be between %d and %d", ErrInvalidSettings, MinPasswordRunesFloor, MinPasswordRunesCeiling)
	}
	return nil
}

// ValidateLogoURL accepts empty, https URLs, or same-origin paths.
func ValidateLogoURL(raw string) error {
	value := strings.TrimSpace(raw)
	if value == "" {
		return nil
	}
	if utf8.RuneCountInString(value) > MaxLogoURLLength {
		return fmt.Errorf("%w: logoUrl exceeds %d characters", ErrInvalidSettings, MaxLogoURLLength)
	}
	lower := strings.ToLower(value)
	for _, needle := range []string{"javascript:", "data:", "vbscript:"} {
		if strings.HasPrefix(lower, needle) {
			return fmt.Errorf("%w: logoUrl scheme is not allowed", ErrInvalidSettings)
		}
	}
	if strings.HasPrefix(value, "/") {
		if strings.HasPrefix(value, "//") {
			return fmt.Errorf("%w: logoUrl must be a same-origin path", ErrInvalidSettings)
		}
		return nil
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || !strings.EqualFold(parsed.Scheme, "https") {
		return fmt.Errorf("%w: logoUrl must be an https URL or a path", ErrInvalidSettings)
	}
	return nil
}

// ChangedSettingFields returns allowlisted field names whose stored values
// differ. signupEnabled is compared as stored, so pinning it (NULL -> a value
// equal to the deployment default) is listed: from then on the database, not
// SIGNUP_ENABLED, decides. passwordMinLength follows the same stored rule.
func ChangedSettingFields(before, after AppSettings) []string {
	fields := make([]string, 0, 5)
	if before.DisplayName != after.DisplayName {
		fields = append(fields, "displayName")
	}
	if before.LogoURL != after.LogoURL {
		fields = append(fields, "logoUrl")
	}
	if before.DefaultLocale != after.DefaultLocale {
		fields = append(fields, "defaultLocale")
	}
	if !sameStoredBool(before.SignupEnabled, after.SignupEnabled) {
		fields = append(fields, "signupEnabled")
	}
	if !sameStoredInt(before.PasswordMinLength, after.PasswordMinLength) {
		fields = append(fields, "passwordMinLength")
	}
	return fields
}

func sameStoredBool(a, b *bool) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func sameStoredInt(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func compactSettingText(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	prevSpace := false
	for _, r := range trimmed {
		if unicode.IsControl(r) {
			continue
		}
		if unicode.IsSpace(r) {
			if prevSpace {
				continue
			}
			b.WriteRune(' ')
			prevSpace = true
			continue
		}
		prevSpace = false
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}
