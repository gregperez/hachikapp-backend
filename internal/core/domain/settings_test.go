package domain_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

func TestDefaultAppSettings(t *testing.T) {
	t.Parallel()
	got := domain.DefaultAppSettings()
	if got.DisplayName != "Base Console" || got.DefaultLocale != "es" || got.Version != 1 {
		t.Fatalf("defaults=%+v", got)
	}
	pub := domain.PublicView(got)
	if pub.DisplayName != got.DisplayName || pub.LogoURL != "" {
		t.Fatalf("public=%+v", pub)
	}
}

func TestValidateAppSettings(t *testing.T) {
	t.Parallel()
	valid := domain.DefaultAppSettings()
	if err := domain.ValidateAppSettings(valid); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		mut  func(*domain.AppSettings)
		want error
		frag string
	}{
		{"empty name", func(s *domain.AppSettings) { s.DisplayName = "   " }, domain.ErrInvalidSettings, "displayName"},
		{"long name", func(s *domain.AppSettings) { s.DisplayName = strings.Repeat("a", 81) }, domain.ErrInvalidSettings, "displayName"},
		{"bad locale", func(s *domain.AppSettings) { s.DefaultLocale = "fr" }, domain.ErrInvalidSettings, "defaultLocale"},
		{"js logo", func(s *domain.AppSettings) { s.LogoURL = "javascript:alert(1)" }, domain.ErrInvalidSettings, "logoUrl"},
		{"http logo", func(s *domain.AppSettings) { s.LogoURL = "http://example.com/logo.png" }, domain.ErrInvalidSettings, "logoUrl"},
		{"protocol-relative", func(s *domain.AppSettings) { s.LogoURL = "//cdn.example/logo.png" }, domain.ErrInvalidSettings, "logoUrl"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := domain.DefaultAppSettings()
			tc.mut(&s)
			err := domain.ValidateAppSettings(s)
			if !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.frag) {
				t.Fatalf("err=%v want %v containing %q", err, tc.want, tc.frag)
			}
		})
	}
	ok := domain.DefaultAppSettings()
	ok.LogoURL = "https://cdn.example.com/logo.png"
	if err := domain.ValidateAppSettings(ok); err != nil {
		t.Fatal(err)
	}
	ok.LogoURL = "/branding/logo.svg"
	if err := domain.ValidateAppSettings(ok); err != nil {
		t.Fatal(err)
	}
}

func TestSettingKeyAllowlist(t *testing.T) {
	t.Parallel()
	if !domain.IsAllowedSettingKey("displayName") || !domain.IsAllowedSettingKey("signupEnabled") || domain.IsAllowedSettingKey("jwtSecret") {
		t.Fatal("allowlist")
	}
	if !domain.IsProtectedSettingKey("jwtSecret") || !domain.IsProtectedSettingKey("databaseUrl") || !domain.IsProtectedSettingKey("corsOrigins") {
		t.Fatal("protected keys")
	}
	if domain.IsProtectedSettingKey("displayName") {
		t.Fatal("displayName must not be treated as protected")
	}
}

func TestChangedSettingFields(t *testing.T) {
	t.Parallel()
	before := domain.DefaultAppSettings()
	after := before
	after.DisplayName = "Acme"
	after.DefaultLocale = "en"
	got := domain.ChangedSettingFields(before, after)
	if len(got) != 2 || got[0] != "displayName" || got[1] != "defaultLocale" {
		t.Fatalf("fields=%v", got)
	}
}

func boolPtr(v bool) *bool { return &v }

func TestSignupOnFollowsStoredValueElseDefault(t *testing.T) {
	t.Parallel()
	cases := []struct {
		stored     *bool
		envDefault bool
		want       bool
	}{
		{nil, false, false},
		{nil, true, true},
		{boolPtr(true), false, true},
		{boolPtr(false), true, false},
	}
	for _, tc := range cases {
		s := domain.AppSettings{SignupEnabled: tc.stored}
		if got := s.SignupOn(tc.envDefault); got != tc.want {
			t.Fatalf("stored=%v default=%v got=%v want=%v", tc.stored, tc.envDefault, got, tc.want)
		}
	}
}

// signupEnabled is listed whenever the stored value changes, whatever the
// deployment default: pinning it (NULL -> value) is a change too.
func TestChangedSettingFieldsSignupUsesStoredValue(t *testing.T) {
	t.Parallel()
	with := func(v *bool) domain.AppSettings {
		s := domain.DefaultAppSettings()
		s.SignupEnabled = v
		return s
	}
	cases := []struct {
		name          string
		before, after *bool
		listed        bool
	}{
		{"null to true", nil, boolPtr(true), true},
		{"null to false", nil, boolPtr(false), true},
		{"true to false", boolPtr(true), boolPtr(false), true},
		{"true to null", boolPtr(true), nil, true},
		{"true kept", boolPtr(true), boolPtr(true), false},
		{"null kept", nil, nil, false},
	}
	for _, tc := range cases {
		got := domain.ChangedSettingFields(with(tc.before), with(tc.after))
		if listed := len(got) == 1 && got[0] == "signupEnabled"; listed != tc.listed || (!tc.listed && len(got) != 0) {
			t.Fatalf("%s: fields=%v", tc.name, got)
		}
	}
}

func intPtr(v int) *int { return &v }

func TestPasswordMinLengthConstants(t *testing.T) {
	t.Parallel()
	if domain.DefaultMinPasswordRunes != 8 || domain.MinPasswordRunesFloor != 8 || domain.MinPasswordRunesCeiling != 64 {
		t.Fatalf("default=%d floor=%d ceiling=%d", domain.DefaultMinPasswordRunes, domain.MinPasswordRunesFloor, domain.MinPasswordRunesCeiling)
	}
	if !domain.IsAllowedSettingKey("passwordMinLength") {
		t.Fatal("passwordMinLength must be writable")
	}
}

func TestPasswordMinOnStoredValueElseDefault(t *testing.T) {
	t.Parallel()
	if got := (domain.AppSettings{}).PasswordMinOn(); got != 8 {
		t.Fatalf("NULL must read as the default 8, got %d", got)
	}
	if got := (domain.AppSettings{PasswordMinLength: intPtr(12)}).PasswordMinOn(); got != 12 {
		t.Fatalf("stored value must win, got %d", got)
	}
}

func TestValidateAppSettingsPasswordMinLengthRange(t *testing.T) {
	t.Parallel()
	for _, v := range []int{8, 12, 64} {
		s := domain.DefaultAppSettings()
		s.PasswordMinLength = intPtr(v)
		if err := domain.ValidateAppSettings(s); err != nil {
			t.Fatalf("%d must be accepted: %v", v, err)
		}
	}
	for _, v := range []int{-1, 0, 7, 65, 128} {
		s := domain.DefaultAppSettings()
		s.PasswordMinLength = intPtr(v)
		err := domain.ValidateAppSettings(s)
		if !errors.Is(err, domain.ErrInvalidSettings) || !strings.Contains(err.Error(), "passwordMinLength") {
			t.Fatalf("%d must be rejected, err=%v", v, err)
		}
	}
}

func TestChangedSettingFieldsPasswordMinUsesStoredValue(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name          string
		before, after *int
		listed        bool
	}{
		{"null to null", nil, nil, false},
		{"pin default", nil, intPtr(8), true},
		{"raise", intPtr(8), intPtr(12), true},
		{"same", intPtr(12), intPtr(12), false},
	}
	for _, tc := range cases {
		before := domain.DefaultAppSettings()
		before.PasswordMinLength = tc.before
		after := before
		after.PasswordMinLength = tc.after
		got := domain.ChangedSettingFields(before, after)
		if listed := len(got) == 1 && got[0] == "passwordMinLength"; listed != tc.listed || (!tc.listed && len(got) != 0) {
			t.Fatalf("%s: fields=%v", tc.name, got)
		}
	}
}
