package services_test

import (
	"context"
	"errors"
	"testing"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/services"
)

type memSettings struct {
	current domain.AppSettings
	err     error
	stale   bool
}

func (m *memSettings) Get(context.Context) (domain.AppSettings, error) {
	if m.err != nil {
		return domain.AppSettings{}, m.err
	}
	return m.current, nil
}

func (m *memSettings) Update(_ context.Context, expectedVersion int64, next domain.AppSettings) (domain.AppSettings, error) {
	if m.stale || expectedVersion != m.current.Version {
		return domain.AppSettings{}, domain.ErrStaleVersion
	}
	next.Version = m.current.Version + 1
	m.current = next
	return next, nil
}

type memSettingsAudit struct {
	actor  string
	fields []string
}

func (m *memSettingsAudit) SettingsChange(_ context.Context, actorID string, fields []string) {
	m.actor = actorID
	m.fields = append([]string(nil), fields...)
}

func TestSettingsServiceDefaultsAndUpdate(t *testing.T) {
	t.Parallel()
	store := &memSettings{current: domain.DefaultAppSettings()}
	audit := &memSettingsAudit{}
	svc := services.NewSettingsService(store, audit, false)
	got, err := svc.Get(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.DisplayName != "Base Console" {
		t.Fatalf("got=%+v", got)
	}
	updated, err := svc.Update(context.Background(), "actor-1", domain.AppSettingsPatch{
		Version: 1, DisplayName: "Acme Console", LogoURL: "https://cdn.example.com/a.png", DefaultLocale: "en",
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Version != 2 || updated.DisplayName != "Acme Console" {
		t.Fatalf("updated=%+v", updated)
	}
	if audit.actor != "actor-1" || len(audit.fields) != 3 {
		t.Fatalf("audit=%+v", audit)
	}
	for _, field := range audit.fields {
		if field == "jwtSecret" || field == "Acme Console" {
			t.Fatalf("audit leaked %q", field)
		}
	}
}

func TestSettingsServiceRejectsUnknownLocaleAndStaleVersion(t *testing.T) {
	t.Parallel()
	store := &memSettings{current: domain.DefaultAppSettings()}
	svc := services.NewSettingsService(store, nil, false)
	_, err := svc.Update(context.Background(), "actor-1", domain.AppSettingsPatch{
		Version: 1, DisplayName: "Acme", DefaultLocale: "fr",
	})
	if !errors.Is(err, domain.ErrInvalidSettings) {
		t.Fatalf("locale err=%v", err)
	}
	_, err = svc.Update(context.Background(), "actor-1", domain.AppSettingsPatch{
		Version: 99, DisplayName: "Acme", DefaultLocale: "es",
	})
	if !errors.Is(err, domain.ErrStaleVersion) {
		t.Fatalf("stale err=%v", err)
	}
	_, err = svc.Update(context.Background(), "actor-1", domain.AppSettingsPatch{
		Version: 0, DisplayName: "Acme", DefaultLocale: "es",
	})
	if !errors.Is(err, domain.ErrInvalidSettings) {
		t.Fatalf("version err=%v", err)
	}
}

func TestSettingsServiceSkipsNoopUpdate(t *testing.T) {
	t.Parallel()
	store := &memSettings{current: domain.DefaultAppSettings()}
	audit := &memSettingsAudit{}
	svc := services.NewSettingsService(store, audit, false)
	got, err := svc.Update(context.Background(), "actor-1", domain.AppSettingsPatch{
		Version: 1, DisplayName: "Base Console", DefaultLocale: "es",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 1 || len(audit.fields) != 0 {
		t.Fatalf("noop wrote version=%d fields=%v", got.Version, audit.fields)
	}
}

func signupPtr(v bool) *bool { return &v }

func basePatch(version int64) domain.AppSettingsPatch {
	return domain.AppSettingsPatch{Version: version, DisplayName: "Base Console", DefaultLocale: "es"}
}

func TestSettingsServicePatchWithoutSignupKeepsStoredValue(t *testing.T) {
	t.Parallel()
	for _, stored := range []*bool{nil, signupPtr(true), signupPtr(false)} {
		current := domain.DefaultAppSettings()
		current.SignupEnabled = stored
		store := &memSettings{current: current}
		svc := services.NewSettingsService(store, nil, true)
		patch := basePatch(1)
		patch.DisplayName = "Acme"
		saved, err := svc.Update(context.Background(), "actor-1", patch)
		if err != nil {
			t.Fatal(err)
		}
		if saved.DisplayName != "Acme" || !sameBoolPtr(store.current.SignupEnabled, stored) {
			t.Fatalf("stored=%v saved=%+v kept=%v", stored, saved, store.current.SignupEnabled)
		}
	}
}

func sameBoolPtr(a, b *bool) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func TestSettingsServicePinsSignupAndAuditsEffectiveChange(t *testing.T) {
	t.Parallel()
	store := &memSettings{current: domain.DefaultAppSettings()}
	audit := &memSettingsAudit{}
	svc := services.NewSettingsService(store, audit, false)
	patch := basePatch(1)
	patch.SignupEnabled = signupPtr(true)
	saved, err := svc.Update(context.Background(), "actor-1", patch)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Version != 2 || saved.SignupEnabled == nil || !*saved.SignupEnabled {
		t.Fatalf("saved=%+v", saved)
	}
	if len(audit.fields) != 1 || audit.fields[0] != "signupEnabled" {
		t.Fatalf("audit=%v", audit.fields)
	}
}

// Saving the switch from Ajustes pins it in the database even when it
// equals the deployment default; that is audited, since from then on the
// environment variable no longer decides.
func TestSettingsServicePinsSignupAndAuditsStoredChange(t *testing.T) {
	t.Parallel()
	store := &memSettings{current: domain.DefaultAppSettings()}
	audit := &memSettingsAudit{}
	svc := services.NewSettingsService(store, audit, true)
	patch := basePatch(1)
	patch.SignupEnabled = signupPtr(true)
	saved, err := svc.Update(context.Background(), "actor-1", patch)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Version != 2 || store.current.SignupEnabled == nil || !*store.current.SignupEnabled {
		t.Fatalf("value must be pinned: saved=%+v stored=%v", saved, store.current.SignupEnabled)
	}
	if len(audit.fields) != 1 || audit.fields[0] != "signupEnabled" {
		t.Fatalf("stored value changed, audit=%v", audit.fields)
	}

	// true -> false is audited too.
	audit.fields = nil
	patch = basePatch(2)
	patch.SignupEnabled = signupPtr(false)
	if _, err := svc.Update(context.Background(), "actor-1", patch); err != nil {
		t.Fatal(err)
	}
	if len(audit.fields) != 1 || audit.fields[0] != "signupEnabled" {
		t.Fatalf("true -> false audit=%v", audit.fields)
	}

	// Sending the stored value again changes nothing: no version, no audit.
	audit.fields = nil
	patch = basePatch(3)
	patch.SignupEnabled = signupPtr(false)
	again, err := svc.Update(context.Background(), "actor-1", patch)
	if err != nil {
		t.Fatal(err)
	}
	if again.Version != 3 || store.current.Version != 3 || audit.fields != nil {
		t.Fatalf("same value: version=%d stored=%d audit=%v", again.Version, store.current.Version, audit.fields)
	}
}

func TestSettingsServiceStaleVersionDoesNotFlipSignup(t *testing.T) {
	t.Parallel()
	current := domain.DefaultAppSettings()
	current.SignupEnabled = signupPtr(false)
	store := &memSettings{current: current}
	svc := services.NewSettingsService(store, nil, false)
	patch := basePatch(7)
	patch.SignupEnabled = signupPtr(true)
	_, err := svc.Update(context.Background(), "actor-1", patch)
	if !errors.Is(err, domain.ErrStaleVersion) {
		t.Fatalf("err=%v", err)
	}
	if store.current.SignupEnabled == nil || *store.current.SignupEnabled {
		t.Fatalf("stale update flipped signup: %v", store.current.SignupEnabled)
	}
}

func TestSettingsServiceSignupEnabledStoredWinsElseDefault(t *testing.T) {
	t.Parallel()
	cases := []struct {
		stored     *bool
		envDefault bool
		want       bool
	}{
		{nil, false, false},
		{nil, true, true},
		{signupPtr(true), false, true},
		{signupPtr(false), true, false},
	}
	for _, tc := range cases {
		current := domain.DefaultAppSettings()
		current.SignupEnabled = tc.stored
		svc := services.NewSettingsService(&memSettings{current: current}, nil, tc.envDefault)
		if got := svc.SignupEnabled(context.Background()); got != tc.want {
			t.Fatalf("stored=%v default=%v got=%v", tc.stored, tc.envDefault, got)
		}
	}
}

func TestSettingsServiceSignupEnabledFailsClosed(t *testing.T) {
	t.Parallel()
	svc := services.NewSettingsService(&memSettings{err: errors.New("db down")}, nil, true)
	if svc.SignupEnabled(context.Background()) {
		t.Fatal("read failure must close signup")
	}
	if services.NewSettingsService(nil, nil, true).SignupEnabled(context.Background()) {
		t.Fatal("missing store must close signup")
	}
}

func TestSettingsServiceSignupEnabledMissingRowFollowsDefault(t *testing.T) {
	t.Parallel()
	svc := services.NewSettingsService(&memSettings{err: domain.ErrNotFound}, nil, true)
	if !svc.SignupEnabled(context.Background()) {
		t.Fatal("missing row means defaults, which follow the env default")
	}
}
