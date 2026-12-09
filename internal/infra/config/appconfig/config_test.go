package appconfig_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gregperez/hachikapp-backend/internal/infra/config/appconfig"
)

func TestLoadFromEnv(t *testing.T) {
	// A DATABASE_URL exported in the developer shell would override DB_* below.
	t.Setenv("DATABASE_URL", "")
	t.Setenv("DB_HOST", "localhost")
	t.Setenv("DB_PORT", "5432")
	t.Setenv("DB_NAME", "base_golang_test")
	t.Setenv("DB_USER", "postgres")
	t.Setenv("DB_PASSWORD", "secret-password-value")
	t.Setenv("DB_SSLMODE", "disable")
	t.Setenv("APP_ENV", "development")
	t.Setenv("CORS_ALLOWED_ORIGINS", "http://localhost:3000")

	cfg, err := appconfig.Load(appconfig.DatabaseConfig{})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	dsn, err := cfg.Database.DSN()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dsn, "sslmode=disable") {
		t.Fatalf("dsn=%s", dsn)
	}
	if !strings.Contains(dsn, "base_golang_test") {
		t.Fatalf("dsn missing db name: %s", dsn)
	}
	if len(cfg.CORS.AllowedOrigins) != 1 {
		t.Fatalf("cors=%v", cfg.CORS.AllowedOrigins)
	}
}

func TestValidateRejectsMissingPassword(t *testing.T) {
	cfg := appconfig.Defaults()
	cfg.Database.Password = ""
	cfg.Database.SSLMode = "disable"
	cfg.Runtime.Environment = "development"
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "database.password") {
		t.Fatalf("err=%v", err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatal("error must not include secret material")
	}
}

func TestProductionRejectsDisableSSL(t *testing.T) {
	cfg := appconfig.Defaults()
	cfg.Database.Password = "real-production-password-value"
	cfg.Database.SSLMode = "disable"
	cfg.Runtime.Environment = "production"
	cfg.CORS.AllowedOrigins = []string{"https://app.example.com"}
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "database.sslMode") {
		t.Fatalf("err=%v", err)
	}
}

func TestProductionRejectsSwagger(t *testing.T) {
	cfg := appconfig.Defaults()
	cfg.Database.Password = "real-production-password-value"
	cfg.Database.SSLMode = "require"
	cfg.Runtime.Environment = "production"
	cfg.CORS.AllowedOrigins = []string{"https://app.example.com"}
	cfg.Docs.SwaggerEnabled = true
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "swaggerEnabled") {
		t.Fatalf("err=%v", err)
	}
}

func TestCORSStarWithCredentialsRejected(t *testing.T) {
	cfg := appconfig.Defaults()
	cfg.Database.Password = "secret-password-value"
	cfg.Database.SSLMode = "disable"
	cfg.Runtime.Environment = "development"
	cfg.CORS.AllowCredentials = true
	cfg.CORS.AllowedOrigins = []string{"*"}
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "cors.allowedOrigins") {
		t.Fatalf("err=%v", err)
	}
}

func TestDATABASE_URLOverrides(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://u:p@localhost:5432/base_golang_test?sslmode=disable")
	t.Setenv("APP_ENV", "test")
	cfg, err := appconfig.Load(appconfig.DatabaseConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MustDSN() != "postgres://u:p@localhost:5432/base_golang_test?sslmode=disable" {
		t.Fatalf("dsn=%s", cfg.MustDSN())
	}
	if cfg.Database.SSLMode != "disable" {
		t.Fatalf("sslMode=%s want disable from URL", cfg.Database.SSLMode)
	}
}

func TestProductionRejectsInsecureDATABASE_URL(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://u:change-me-local@localhost:5432/db?sslmode=disable")
	t.Setenv("APP_ENV", "production")
	t.Setenv("CORS_ALLOWED_ORIGINS", "https://app.example.com")
	_, err := appconfig.Load(appconfig.DatabaseConfig{})
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "change-me") || strings.Contains(err.Error(), "password=") {
		t.Fatalf("must not leak secret material: %v", err)
	}
	if !strings.Contains(err.Error(), "database.sslMode") && !strings.Contains(err.Error(), "database.password") {
		t.Fatalf("err=%v", err)
	}
}

func TestLoadRejectsInvalidIntEnv(t *testing.T) {
	t.Setenv("DB_HOST", "localhost")
	t.Setenv("DB_PORT", "5432")
	t.Setenv("DB_NAME", "base_golang_test")
	t.Setenv("DB_USER", "postgres")
	t.Setenv("DB_PASSWORD", "secret-password-value")
	t.Setenv("DB_SSLMODE", "disable")
	t.Setenv("APP_ENV", "development")
	t.Setenv("DB_MAX_CONNS", "not-a-number")
	_, err := appconfig.Load(appconfig.DatabaseConfig{})
	if err == nil || !strings.Contains(err.Error(), "database.maxConns") {
		t.Fatalf("err=%v", err)
	}
}

func TestLoadRejectsInvalidBoolEnv(t *testing.T) {
	t.Setenv("DB_HOST", "localhost")
	t.Setenv("DB_PORT", "5432")
	t.Setenv("DB_NAME", "base_golang_test")
	t.Setenv("DB_USER", "postgres")
	t.Setenv("DB_PASSWORD", "secret-password-value")
	t.Setenv("DB_SSLMODE", "disable")
	t.Setenv("APP_ENV", "development")
	t.Setenv("SWAGGER_ENABLED", "maybe")
	_, err := appconfig.Load(appconfig.DatabaseConfig{})
	if err == nil || !strings.Contains(err.Error(), "docs.swaggerEnabled") {
		t.Fatalf("err=%v", err)
	}
}

func TestLoadAuthenticationSecuritySettings(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://u:p@localhost:5432/test?sslmode=disable")
	t.Setenv("APP_ENV", "test")
	t.Setenv("AUTH_PASSWORD_BLOCKLIST", "first blocked phrase,second blocked phrase")
	t.Setenv("AUTH_LOGIN_ACCOUNT_LIMIT", "7")
	t.Setenv("AUTH_LOGIN_ORIGIN_LIMIT", "30")
	t.Setenv("AUTH_REFRESH_FAMILY_LIMIT", "12")
	t.Setenv("AUTH_RATE_LIMIT_WINDOW", "20m")
	t.Setenv("AUTH_RATE_LIMIT_MAX_ENTRIES", "500")
	t.Setenv("AUTH_TRUSTED_PROXY_CIDRS", "10.0.0.0/8,2001:db8::/32")

	cfg, err := appconfig.Load(appconfig.DatabaseConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Auth.LoginAccountLimit != 7 ||
		cfg.Auth.LoginOriginLimit != 30 ||
		cfg.Auth.RefreshFamilyLimit != 12 ||
		cfg.Auth.RateLimitMaxEntries != 500 {
		t.Fatalf("auth limits=%+v", cfg.Auth)
	}
	if len(cfg.Auth.TrustedProxyCIDRs) != 2 {
		t.Fatalf("auth lists=%+v", cfg.Auth)
	}
	// AUTH_PASSWORD_BLOCKLIST extends the built-in list, it does not replace it.
	builtIn := appconfig.Defaults().Auth.PasswordBlocklist
	got := cfg.Auth.PasswordBlocklist
	if len(got) != len(builtIn)+2 || got[0] != builtIn[0] ||
		got[len(got)-2] != "first blocked phrase" || got[len(got)-1] != "second blocked phrase" {
		t.Fatalf("blocklist has %d entries (built-in %d), tail=%q", len(got), len(builtIn), got[len(got)-2:])
	}
}

func TestLoadOIDCGoogleSettings(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://u:p@localhost:5432/test?sslmode=disable")
	t.Setenv("APP_ENV", "test")
	t.Setenv("OIDC_ENABLED", "true")
	t.Setenv("OIDC_ENCRYPTION_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	t.Setenv("OIDC_GOOGLE_CLIENT_ID", "google-client-id")
	t.Setenv("OIDC_GOOGLE_CLIENT_SECRET", "google-client-secret-value")
	t.Setenv("OIDC_GOOGLE_REDIRECT_URI", "https://api.example.com/v1/auth/oidc/google/callback")
	t.Setenv("OIDC_GOOGLE_ALLOWED_DESTINATIONS", "https://app.example.com/auth/oidc")

	cfg, err := appconfig.Load(appconfig.DatabaseConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Auth.OIDC.Enabled {
		t.Fatal("expected OIDC enabled")
	}
	provider, ok := cfg.Auth.OIDC.Provider("google")
	if !ok {
		t.Fatal("google provider missing")
	}
	if provider.Issuer != "https://accounts.google.com" || provider.ClientID != "google-client-id" {
		t.Fatalf("provider=%+v", provider)
	}
	if len(provider.AllowedFinalDestinations) != 1 {
		t.Fatalf("destinations=%v", provider.AllowedFinalDestinations)
	}
}

func TestProductionRejectsHTTPIssuer(t *testing.T) {
	cfg := appconfig.Defaults()
	cfg.Database.Password = "real-production-password-value"
	cfg.Database.SSLMode = "require"
	cfg.Runtime.Environment = "production"
	cfg.CORS.AllowedOrigins = []string{"https://app.example.com"}
	cfg.Auth.OIDC.Enabled = true
	cfg.Auth.OIDC.EncryptionKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	cfg.Auth.OIDC.Providers = []appconfig.OIDCProviderConfig{{
		Name:                     "google",
		Issuer:                   "http://accounts.google.com",
		ClientID:                 "client",
		ClientSecret:             "real-google-client-secret",
		RedirectURI:              "https://api.example.com/v1/auth/oidc/google/callback",
		AllowedFinalDestinations: []string{"https://app.example.com/auth/oidc"},
	}}
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "auth.oidc.providers.issuer") {
		t.Fatalf("err=%v", err)
	}
}

func TestOIDCRejectsWildcardDestination(t *testing.T) {
	cfg := appconfig.Defaults()
	cfg.Database.Password = "secret-password-value"
	cfg.Database.SSLMode = "disable"
	cfg.Auth.OIDC.Enabled = true
	cfg.Auth.OIDC.EncryptionKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	cfg.Auth.OIDC.Providers = []appconfig.OIDCProviderConfig{{
		Name:                     "google",
		Issuer:                   "https://accounts.google.com",
		ClientID:                 "client",
		ClientSecret:             "real-google-client-secret",
		RedirectURI:              "https://api.example.com/v1/auth/oidc/google/callback",
		AllowedFinalDestinations: []string{"https://*.example.com/auth"},
	}}
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "wildcard") {
		t.Fatalf("err=%v", err)
	}
}

func TestTokenKeysRejectAmbiguousAlgorithm(t *testing.T) {
	cfg := appconfig.Defaults()
	cfg.Database.Password = "secret-password-value"
	cfg.Database.SSLMode = "disable"
	cfg.Auth.TokenKeys.Algorithm = "none"
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "auth.tokenKeys.algorithm") {
		t.Fatalf("err=%v", err)
	}
}

func TestTokenKeysEd25519RequiresDistinctKids(t *testing.T) {
	cfg := appconfig.Defaults()
	cfg.Database.Password = "secret-password-value"
	cfg.Database.SSLMode = "disable"
	cfg.Auth.TokenKeys.Algorithm = "ed25519"
	cfg.Auth.TokenKeys.AccessKID = "same"
	cfg.Auth.TokenKeys.RefreshKID = "same"
	cfg.Auth.TokenKeys.AccessKeyPath = "/tmp/access.pem"
	cfg.Auth.TokenKeys.RefreshKeyPath = "/tmp/refresh.pem"
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "auth.tokenKeys.refreshKid") {
		t.Fatalf("err=%v", err)
	}
}

func TestTokenKeysEd25519RejectsIdenticalActivePaths(t *testing.T) {
	cfg := appconfig.Defaults()
	cfg.Database.Password = "secret-password-value"
	cfg.Database.SSLMode = "disable"
	cfg.Auth.TokenKeys.Algorithm = "ed25519"
	cfg.Auth.TokenKeys.AccessKID = "access-1"
	cfg.Auth.TokenKeys.RefreshKID = "refresh-1"
	cfg.Auth.TokenKeys.AccessKeyPath = "/run/keys/shared.pem"
	cfg.Auth.TokenKeys.RefreshKeyPath = "/run/keys/shared.pem"
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "auth.tokenKeys.refreshKeyPath") {
		t.Fatalf("err=%v", err)
	}
}

func TestLoadTokenKeysSettings(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://u:p@localhost:5432/test?sslmode=disable")
	t.Setenv("APP_ENV", "test")
	t.Setenv("JWT_ALG", "ed25519")
	t.Setenv("JWT_ACCESS_KID", "access-1")
	t.Setenv("JWT_REFRESH_KID", "refresh-1")
	t.Setenv("JWT_ED25519_ACCESS_KEY_PATH", "/run/keys/access.pem")
	t.Setenv("JWT_ED25519_REFRESH_KEY_PATH", "/run/keys/refresh.pem")
	t.Setenv("JWT_HMAC_OVERLAP", "true")

	cfg, err := appconfig.Load(appconfig.DatabaseConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Auth.TokenKeys.AlgorithmNorm() != appconfig.TokenAlgEd25519 {
		t.Fatalf("alg=%s", cfg.Auth.TokenKeys.Algorithm)
	}
	if !cfg.Auth.TokenKeys.HMACOverlap || cfg.Auth.TokenKeys.AccessKID != "access-1" {
		t.Fatalf("keys=%+v", cfg.Auth.TokenKeys)
	}
}

func TestValidateRejectsInvalidTrustedProxyCIDR(t *testing.T) {
	cfg := appconfig.Defaults()
	cfg.Database.Password = "secret-password-value"
	cfg.Database.SSLMode = "disable"
	cfg.Auth.TrustedProxyCIDRs = []string{"not-a-cidr"}
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "auth.trustedProxyCIDRs") {
		t.Fatalf("err=%v", err)
	}
}

func validProductionConfig() appconfig.Config {
	cfg := appconfig.Defaults()
	cfg.Database.Password = "real-production-password-value"
	cfg.Database.SSLMode = "require"
	cfg.Runtime.Environment = "production"
	cfg.CORS.AllowedOrigins = []string{"https://app.example.com"}
	cfg.Public.BaseURL = "https://app.example.com"
	cfg.Public.VisitorPepper = strings.Repeat("p", 40)
	cfg.Notifications.SMTP = appconfig.SMTPConfig{Host: "smtp.example.com", Port: 587, From: "no-reply@example.com"}
	return cfg
}

func TestPublicConfigFromEnv(t *testing.T) {
	t.Setenv("DB_PASSWORD", "secret-password-value")
	t.Setenv("DB_SSLMODE", "disable")
	t.Setenv("APP_ENV", "development")

	cfg, err := appconfig.Load(appconfig.DatabaseConfig{})
	if err != nil {
		t.Fatalf("Load defaults: %v", err)
	}
	if cfg.Public.BaseURL != "http://localhost:3000" || cfg.Public.VisitorPepper != "dev-only-tag-pepper" {
		t.Fatalf("defaults=%+v", cfg.Public)
	}

	t.Setenv("PUBLIC_BASE_URL", "https://hachik.example.com/")
	t.Setenv("TAG_VISITOR_PEPPER", "custom-pepper-value")
	cfg, err = appconfig.Load(appconfig.DatabaseConfig{})
	if err != nil {
		t.Fatalf("Load env: %v", err)
	}
	if cfg.Public.BaseURL != "https://hachik.example.com" {
		t.Fatalf("base url=%q", cfg.Public.BaseURL)
	}
	if cfg.Public.VisitorPepper != "custom-pepper-value" {
		t.Fatalf("pepper not loaded")
	}
}

func TestPublicBaseURLValidation(t *testing.T) {
	for _, bad := range []string{"", "localhost:3000", "/relative", "ftp://x.com", "http://", "https://x.com/path", "https://x.com?q=1", "https://x.com/#f"} {
		cfg := appconfig.Defaults()
		cfg.Database.Password = "pw-value"
		cfg.Public.BaseURL = bad
		err := cfg.Validate()
		if err == nil || !strings.Contains(err.Error(), "public.baseURL") {
			t.Fatalf("base=%q err=%v", bad, err)
		}
	}
	cfg := appconfig.Defaults()
	cfg.Database.Password = "pw-value"
	cfg.Public.VisitorPepper = ""
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "public.visitorPepper") {
		t.Fatalf("empty pepper err=%v", err)
	}
}

func TestProductionRejectsDefaultPepper(t *testing.T) {
	if err := validProductionConfig().Validate(); err != nil {
		t.Fatalf("valid production config: %v", err)
	}
	for _, pepper := range []string{appconfig.Defaults().Public.VisitorPepper, "short-pepper", strings.Repeat("p", 31)} {
		cfg := validProductionConfig()
		cfg.Public.VisitorPepper = pepper
		err := cfg.Validate()
		if err == nil || !strings.Contains(err.Error(), "public.visitorPepper") {
			t.Fatalf("pepper len=%d err=%v", len(pepper), err)
		}
		if strings.Contains(err.Error(), pepper) {
			t.Fatal("error must not include the pepper")
		}
	}
}

func TestProductionRequiresHTTPSPublicBaseURL(t *testing.T) {
	cfg := validProductionConfig()
	cfg.Public.BaseURL = "http://app.example.com"
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "public.baseURL") {
		t.Fatalf("err=%v", err)
	}
}

func TestTrustedProxyWarning(t *testing.T) {
	cfg := validProductionConfig()
	cfg.Auth.TrustedProxyCIDRs = nil
	w := cfg.TrustedProxyWarning()
	if !strings.Contains(w, "AUTH_TRUSTED_PROXY_CIDRS") || !strings.Contains(w, "every visitor") {
		t.Fatalf("production without trusted proxies: warning=%q", w)
	}
	for _, route := range []string{"signup", "verify-email", "resend-verification", "forgot-password", "reset-password",
		"one IP bucket for the whole site", "5/hour", "20/hour"} {
		if !strings.Contains(w, route) {
			t.Fatalf("warning does not mention %q: %q", route, w)
		}
	}

	cfg.Auth.TrustedProxyCIDRs = []string{"10.0.0.0/8"}
	if w := cfg.TrustedProxyWarning(); w != "" {
		t.Fatalf("with trusted proxies: warning=%q", w)
	}

	dev := appconfig.Defaults()
	dev.Auth.TrustedProxyCIDRs = nil
	if w := dev.TrustedProxyWarning(); w != "" {
		t.Fatalf("development: warning=%q", w)
	}
}

func TestResendSenderWarning(t *testing.T) {
	cfg := validProductionConfig()
	cfg.Notifications.Resend = appconfig.ResendConfig{APIKey: "re_test_key_not_real", From: appconfig.DefaultResendFrom}
	w := cfg.ResendSenderWarning()
	if !strings.Contains(w, "RESEND_FROM") || !strings.Contains(w, "only the Resend account owner can receive mail until a domain is verified") {
		t.Fatalf("default sender in production: warning=%q", w)
	}
	if strings.Contains(w, "re_test_key_not_real") {
		t.Fatal("warning leaks the API key")
	}
	cfg.Notifications.Resend.From = "Hachikapp <onboarding@resend.dev>"
	if w := cfg.ResendSenderWarning(); w == "" {
		t.Fatal("default sender with a display name: no warning")
	}
	cfg.Notifications.Resend.From = "no-reply@example.test"
	if w := cfg.ResendSenderWarning(); w != "" {
		t.Fatalf("own sender: warning=%q", w)
	}
	cfg.Notifications.Resend = appconfig.ResendConfig{From: appconfig.DefaultResendFrom}
	if w := cfg.ResendSenderWarning(); w != "" {
		t.Fatalf("no Resend key: warning=%q", w)
	}
	dev := appconfig.Defaults()
	dev.Notifications.Resend = appconfig.ResendConfig{APIKey: "re_test_key_not_real", From: appconfig.DefaultResendFrom}
	if w := dev.ResendSenderWarning(); w != "" {
		t.Fatalf("development: warning=%q", w)
	}
}

func TestNotificationsConfigFromEnv(t *testing.T) {
	t.Setenv("DB_PASSWORD", "secret-password-value")
	t.Setenv("DB_SSLMODE", "disable")
	t.Setenv("APP_ENV", "development")

	cfg, err := appconfig.Load(appconfig.DatabaseConfig{})
	if err != nil {
		t.Fatalf("Load defaults: %v", err)
	}
	if !cfg.Notifications.Enabled || cfg.Notifications.SMTP.Port != 587 || cfg.Notifications.SMTP.Host != "" {
		t.Fatalf("defaults=%+v", cfg.Notifications)
	}

	t.Setenv("NOTIFICATIONS_ENABLED", "false")
	t.Setenv("SMTP_HOST", "smtp.example.com")
	t.Setenv("SMTP_PORT", "2525")
	t.Setenv("SMTP_USER", "mailer")
	t.Setenv("SMTP_PASSWORD", "s3cret-smtp")
	t.Setenv("SMTP_FROM", "Hachikapp <no-reply@example.com>")
	cfg, err = appconfig.Load(appconfig.DatabaseConfig{})
	if err != nil {
		t.Fatalf("Load env: %v", err)
	}
	n := cfg.Notifications
	if n.Enabled || n.SMTP.Host != "smtp.example.com" || n.SMTP.Port != 2525 || n.SMTP.User != "mailer" ||
		n.SMTP.Password != "s3cret-smtp" || n.SMTP.From != "Hachikapp <no-reply@example.com>" {
		t.Fatalf("notifications=%+v", n)
	}

	t.Setenv("SMTP_PORT", "abc")
	if _, err := appconfig.Load(appconfig.DatabaseConfig{}); err == nil {
		t.Fatal("expected error for non-numeric SMTP_PORT")
	}
}

func TestSMTPValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*appconfig.Config)
		field  string
	}{
		{"bad from", func(c *appconfig.Config) { c.Notifications.SMTP.From = "not an address" }, "notifications.smtp.from"},
		{"empty from", func(c *appconfig.Config) { c.Notifications.SMTP.From = "" }, "notifications.smtp.from"},
		{"port zero", func(c *appconfig.Config) { c.Notifications.SMTP.Port = 0 }, "notifications.smtp.port"},
		{"port high", func(c *appconfig.Config) { c.Notifications.SMTP.Port = 70000 }, "notifications.smtp.port"},
	} {
		cfg := validProductionConfig()
		cfg.Runtime.Environment = "development"
		cfg.Notifications.SMTP = appconfig.SMTPConfig{Host: "smtp.example.com", Port: 587, From: "a@example.com"}
		tc.mutate(&cfg)
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Fatalf("%s: err=%v", tc.name, err)
		}
	}
}

func TestProductionRequiresACompleteSMTPOrResendMailer(t *testing.T) {
	cfg := validProductionConfig()
	cfg.Notifications.Enabled = true
	cfg.Notifications.SMTP = appconfig.SMTPConfig{Port: 587}
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "notifications.smtp.host") {
		t.Fatalf("missing host err=%v", err)
	}

	cfg.Notifications.SMTP.Host = "smtp.example.com"
	err = cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "notifications.smtp.from") {
		t.Fatalf("missing from err=%v", err)
	}

	cfg.Notifications.SMTP.From = "no-reply@example.com"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid: %v", err)
	}
}

// Password recovery is always on (and signup may be): production must have
// a real mailer whatever NOTIFICATIONS_ENABLED and SIGNUP_ENABLED say,
// otherwise the log mailer would answer "email sent" and send nothing.
func TestProductionRequiresAMailerWhateverTheSwitches(t *testing.T) {
	for _, notifications := range []bool{true, false} {
		for _, signup := range []bool{true, false} {
			cfg := validProductionConfig()
			cfg.Notifications.Enabled = notifications
			cfg.Signup.Enabled = signup
			cfg.Notifications.SMTP = appconfig.SMTPConfig{Port: 587}
			err := cfg.Validate()
			if err == nil || !strings.Contains(err.Error(), "notifications.smtp.host") {
				t.Fatalf("notifications=%v signup=%v: no mailer err=%v", notifications, signup, err)
			}
			cfg.Notifications.SMTP = appconfig.SMTPConfig{Host: "smtp.example.com", Port: 587}
			if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "notifications.smtp.from") {
				t.Fatalf("notifications=%v signup=%v: smtp without from err=%v", notifications, signup, err)
			}
			cfg.Notifications.SMTP = appconfig.SMTPConfig{Port: 587}
			cfg.Notifications.Resend = appconfig.ResendConfig{APIKey: "re_test_key_not_real", From: "no-reply@example.test"}
			if err := cfg.Validate(); err != nil {
				t.Fatalf("notifications=%v signup=%v: resend configured: %v", notifications, signup, err)
			}
		}
	}
}

func TestDevelopmentAllowsTheLogMailer(t *testing.T) {
	cfg := appconfig.Defaults()
	cfg.Database.Password = "secret-password-value"
	cfg.Database.SSLMode = "disable"
	cfg.Runtime.Environment = "development"
	cfg.Signup.Enabled = true
	cfg.Notifications.SMTP = appconfig.SMTPConfig{Port: 587}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("development without a mailer: %v", err)
	}
}

func TestSMTPPasswordNeverInErrors(t *testing.T) {
	const pw = "s3cret-smtp-password"
	cfg := validProductionConfig()
	cfg.Notifications.SMTP = appconfig.SMTPConfig{Host: "smtp.example.com", Port: 0, User: "u", Password: pw, From: "bad"}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), pw) {
		t.Fatal("error leaks the SMTP password")
	}
	cfg.Notifications.SMTP.Port = 587
	if err := cfg.Validate(); err == nil || strings.Contains(err.Error(), pw) {
		t.Fatalf("err=%v", err)
	}
	if strings.Contains(fmt.Sprintf("%v %+v", cfg.Notifications.SMTP, cfg.Notifications.SMTP), pw) {
		t.Fatal("formatting SMTPConfig leaks the password")
	}
}

func TestResendAndSignupConfigFromEnv(t *testing.T) {
	t.Setenv("DB_PASSWORD", "secret-password-value")
	t.Setenv("DB_SSLMODE", "disable")
	t.Setenv("APP_ENV", "development")

	cfg, err := appconfig.Load(appconfig.DatabaseConfig{})
	if err != nil {
		t.Fatalf("Load defaults: %v", err)
	}
	if cfg.Notifications.Resend.APIKey != "" || cfg.Notifications.Resend.From != "onboarding@resend.dev" || cfg.Signup.Enabled {
		t.Fatalf("defaults resend=%v signup=%+v", cfg.Notifications.Resend, cfg.Signup)
	}

	t.Setenv("RESEND_API_KEY", "  re_test_key_not_real  ")
	t.Setenv("RESEND_FROM", "Hachikapp <no-reply@example.test>")
	t.Setenv("SIGNUP_ENABLED", "true")
	cfg, err = appconfig.Load(appconfig.DatabaseConfig{})
	if err != nil {
		t.Fatalf("Load env: %v", err)
	}
	r := cfg.Notifications.Resend
	if r.APIKey != "re_test_key_not_real" || r.From != "Hachikapp <no-reply@example.test>" || !cfg.Signup.Enabled {
		t.Fatalf("resend=%v signup=%+v", r, cfg.Signup)
	}

	t.Setenv("SIGNUP_ENABLED", "maybe")
	if _, err := appconfig.Load(appconfig.DatabaseConfig{}); err == nil || !strings.Contains(err.Error(), "signup.enabled") {
		t.Fatalf("expected signup.enabled error, got %v", err)
	}
	t.Setenv("SIGNUP_ENABLED", "false")

	t.Setenv("RESEND_FROM", "not an address")
	if _, err := appconfig.Load(appconfig.DatabaseConfig{}); err == nil || !strings.Contains(err.Error(), "notifications.resend.from") {
		t.Fatalf("expected resend.from error, got %v", err)
	}
}

func TestProductionAcceptsResendInsteadOfSMTP(t *testing.T) {
	cfg := validProductionConfig()
	cfg.Notifications.Enabled = true
	cfg.Notifications.SMTP = appconfig.SMTPConfig{Port: 587}
	cfg.Notifications.Resend = appconfig.ResendConfig{APIKey: "re_test_key_not_real", From: "no-reply@example.test"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("resend configured: %v", err)
	}
}

func TestResendKeyNeverInErrorsOrFormatting(t *testing.T) {
	const key = "re_secret_key_not_real_value"
	cfg := validProductionConfig()
	cfg.Notifications.Resend = appconfig.ResendConfig{APIKey: key, From: "bad"}
	err := cfg.Validate()
	if err == nil || strings.Contains(err.Error(), key) {
		t.Fatalf("err=%v", err)
	}
	r := cfg.Notifications.Resend
	if strings.Contains(fmt.Sprintf("%v %+v %#v %s", r, r, r, r), key) {
		t.Fatal("formatting ResendConfig leaks the key")
	}
	n := cfg.Notifications
	if strings.Contains(fmt.Sprintf("%v %+v", n, n), key) {
		t.Fatal("formatting NotificationsConfig leaks the key")
	}
}

func TestLoadServerAddressFromPORT(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("DB_HOST", "localhost")
	t.Setenv("DB_PORT", "5432")
	t.Setenv("DB_NAME", "base_golang_test")
	t.Setenv("DB_USER", "postgres")
	t.Setenv("DB_PASSWORD", "secret-password-value")
	t.Setenv("DB_SSLMODE", "disable")
	t.Setenv("APP_ENV", "development")
	t.Setenv("CORS_ALLOWED_ORIGINS", "http://localhost:3000")
	t.Setenv("SERVER_ADDR", "")
	t.Setenv("PORT", "10000")

	cfg, err := appconfig.Load(appconfig.DatabaseConfig{})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Server.Address != ":10000" {
		t.Fatalf("address=%q, want :10000", cfg.Server.Address)
	}

	t.Setenv("SERVER_ADDR", "127.0.0.1:9000")
	cfg, err = appconfig.Load(appconfig.DatabaseConfig{})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Server.Address != "127.0.0.1:9000" {
		t.Fatalf("SERVER_ADDR must win over PORT, got %q", cfg.Server.Address)
	}
}
