package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	authBaseDomain "github.com/WilsonSayago/authBase/v4/core/domain"
	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core/authz"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/services"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto"
	settingsdto "github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/outputs/settings"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/ginadapter"
)

type stubSettingsUC struct {
	current domain.AppSettings
	err     error
	patch   domain.AppSettingsPatch
	actor   string
}

func (s *stubSettingsUC) Get(context.Context) (domain.AppSettings, error) {
	if s.err != nil {
		return domain.AppSettings{}, s.err
	}
	return s.current, nil
}

func (s *stubSettingsUC) Update(_ context.Context, actorID string, patch domain.AppSettingsPatch) (domain.AppSettings, error) {
	s.actor = actorID
	s.patch = patch
	if s.err != nil {
		return domain.AppSettings{}, s.err
	}
	next := s.current
	next.DisplayName = patch.DisplayName
	next.LogoURL = patch.LogoURL
	next.DefaultLocale = patch.DefaultLocale
	if patch.SignupEnabled != nil {
		next.SignupEnabled = patch.SignupEnabled
	}
	if patch.PasswordMinLength != nil {
		next.PasswordMinLength = patch.PasswordMinLength
	}
	next.Version = patch.Version + 1
	next.UpdatedBy = actorID
	s.current = next
	return next, nil
}

func settingsUser() domain.User {
	return domain.User{UserGeneric: authBaseDomain.NewUserGeneric("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "Ada", "ada@example.com", nil, true, true)}
}

func TestSettingsPublicOmitsVersionAndSecrets(t *testing.T) {
	gin.SetMode(gin.TestMode)
	uc := &stubSettingsUC{current: domain.AppSettings{
		DisplayName: "Acme", LogoURL: "/logo.svg", DefaultLocale: "en", Version: 4,
		UpdatedAt: time.Date(2026, 9, 28, 18, 0, 0, 0, time.UTC), UpdatedBy: "actor-1",
	}}
	ctrl := NewSettingsController(guardAuthz{}, uc, false, gin.New(), nil)
	w := httptest.NewRecorder()
	engine := gin.New()
	engine.GET("/v1/settings/public", ctrl.Public())
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/settings/public", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Header().Get("ETag"), "4") {
		t.Fatalf("etag=%q", w.Header().Get("ETag"))
	}
	body := w.Body.String()
	for _, leaked := range []string{"version", "updatedBy", "jwt", "postgres://", "ada@example.com"} {
		if strings.Contains(body, leaked) {
			t.Fatalf("leaked %q in %s", leaked, body)
		}
	}
	var envelope dto.ResponseDto
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(envelope.Data)
	var pub settingsdto.PublicSettingsResponse
	if err := json.Unmarshal(raw, &pub); err != nil {
		t.Fatal(err)
	}
	if pub.DisplayName != "Acme" || pub.DefaultLocale != "en" {
		t.Fatalf("public=%+v", pub)
	}
}

func TestSettingsUpdateForbiddenWithoutPermission(t *testing.T) {
	gin.SetMode(gin.TestMode)
	uc := &stubSettingsUC{current: domain.DefaultAppSettings()}
	ctrl := NewSettingsController(guardAuthz{user: settingsUser(), deny: true}, uc, false, gin.New(), nil)
	w := httptest.NewRecorder()
	engine := gin.New()
	engine.PUT("/v1/settings", ginadapter.Middleware(ctrl.authorization.AuthorizeJWT()), ginadapter.Middleware(ctrl.authorization.PoliciesGuard(ginadapter.Handler(ctrl.Update()), nil, authz.EntitySettings, authz.Update)))
	req := httptest.NewRequest(http.MethodPut, "/v1/settings", strings.NewReader(`{"version":1,"displayName":"Acme","defaultLocale":"es","signupEnabled":true}`))
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if uc.actor != "" || uc.patch.SignupEnabled != nil || uc.current.SignupEnabled != nil {
		t.Fatalf("forbidden request reached the use case: patch=%+v", uc.patch)
	}
}

func TestSettingsGetRequiresPermission(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctrl := NewSettingsController(guardAuthz{user: settingsUser(), deny: true}, &stubSettingsUC{current: domain.DefaultAppSettings()}, false, gin.New(), nil)
	w := httptest.NewRecorder()
	engine := gin.New()
	engine.GET("/v1/settings", ginadapter.Middleware(ctrl.authorization.AuthorizeJWT()), ginadapter.Middleware(ctrl.authorization.PoliciesGuard(ginadapter.Handler(ctrl.Get()), nil, authz.EntitySettings, authz.Read)))
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/settings", nil))
	if w.Code != http.StatusForbidden {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestSettingsUpdateRejectsUnknownAndProtectedKeys(t *testing.T) {
	gin.SetMode(gin.TestMode)
	uc := &stubSettingsUC{current: domain.DefaultAppSettings()}
	ctrl := NewSettingsController(guardAuthz{user: settingsUser()}, uc, false, gin.New(), nil)
	engine := gin.New()
	engine.PUT("/v1/settings", ctrl.Update())

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/v1/settings", strings.NewReader(`{"version":1,"displayName":"Acme","jwtSecret":"s3cret","defaultLocale":"es"}`))
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("protected status=%d body=%s", w.Code, w.Body.String())
	}
	if uc.patch.DisplayName != "" {
		t.Fatal("protected payload must not reach the use case")
	}

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/v1/settings", strings.NewReader(`{"version":1,"displayName":"Acme","featureFlag":true,"defaultLocale":"es"}`))
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestSettingsUpdateConflict(t *testing.T) {
	gin.SetMode(gin.TestMode)
	uc := &stubSettingsUC{current: domain.DefaultAppSettings(), err: domain.ErrStaleVersion}
	ctrl := NewSettingsController(guardAuthz{user: settingsUser()}, uc, false, gin.New(), nil)
	engine := gin.New()
	engine.PUT("/v1/settings", ctrl.Update())
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/v1/settings", strings.NewReader(`{"version":1,"displayName":"Acme","logoUrl":"","defaultLocale":"es"}`))
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestSettingsUpdateSuccess(t *testing.T) {
	gin.SetMode(gin.TestMode)
	uc := &stubSettingsUC{current: domain.DefaultAppSettings()}
	ctrl := NewSettingsController(guardAuthz{user: settingsUser()}, uc, false, gin.New(), nil)
	engine := gin.New()
	engine.PUT("/v1/settings", ctrl.Update())
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/v1/settings", strings.NewReader(`{"version":1,"displayName":"Acme","logoUrl":"https://cdn.example.com/a.png","defaultLocale":"en"}`))
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if uc.actor == "" || uc.patch.DisplayName != "Acme" {
		t.Fatalf("patch=%+v actor=%s", uc.patch, uc.actor)
	}
	if strings.Contains(w.Body.String(), "https://cdn.example.com/a.png") == false {
		t.Fatalf("missing logo: %s", w.Body.String())
	}
}

func settingsBoolPtr(v bool) *bool { return &v }

func decodeSettingsResponse(t *testing.T, w *httptest.ResponseRecorder) settingsdto.SettingsResponse {
	t.Helper()
	var envelope struct {
		Data settingsdto.SettingsResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Data
}

func TestSettingsGetReportsEffectiveSignup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		stored     *bool
		envDefault bool
		want       bool
	}{
		{nil, true, true},
		{nil, false, false},
		{settingsBoolPtr(true), false, true},
		{settingsBoolPtr(false), true, false},
	}
	for _, tc := range cases {
		current := domain.DefaultAppSettings()
		current.SignupEnabled = tc.stored
		ctrl := NewSettingsController(guardAuthz{user: settingsUser()}, &stubSettingsUC{current: current}, tc.envDefault, gin.New(), nil)
		engine := gin.New()
		engine.GET("/v1/settings", ctrl.Get())
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/settings", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), `"signupEnabled":`) {
			t.Fatalf("signupEnabled missing: %s", w.Body.String())
		}
		if got := decodeSettingsResponse(t, w).SignupEnabled; got != tc.want {
			t.Fatalf("stored=%v default=%v got=%v", tc.stored, tc.envDefault, got)
		}
	}
}

func TestSettingsUpdateWithoutSignupKeyLeavesItUnset(t *testing.T) {
	gin.SetMode(gin.TestMode)
	current := domain.DefaultAppSettings()
	current.SignupEnabled = settingsBoolPtr(true)
	uc := &stubSettingsUC{current: current}
	ctrl := NewSettingsController(guardAuthz{user: settingsUser()}, uc, false, gin.New(), nil)
	engine := gin.New()
	engine.PUT("/v1/settings", ctrl.Update())
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/v1/settings", strings.NewReader(`{"version":1,"displayName":"Acme","defaultLocale":"es"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if uc.patch.SignupEnabled != nil {
		t.Fatalf("absent key must not reach the patch: %v", *uc.patch.SignupEnabled)
	}
	if !decodeSettingsResponse(t, w).SignupEnabled {
		t.Fatalf("stored value must be kept: %s", w.Body.String())
	}
}

func TestSettingsUpdateSignupKeyReachesPatch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, value := range []bool{true, false} {
		uc := &stubSettingsUC{current: domain.DefaultAppSettings()}
		ctrl := NewSettingsController(guardAuthz{user: settingsUser()}, uc, !value, gin.New(), nil)
		engine := gin.New()
		engine.PUT("/v1/settings", ctrl.Update())
		body := `{"version":1,"displayName":"Base Console","defaultLocale":"es","signupEnabled":` + map[bool]string{true: "true", false: "false"}[value] + `}`
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/v1/settings", strings.NewReader(body)))
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		if uc.patch.SignupEnabled == nil || *uc.patch.SignupEnabled != value {
			t.Fatalf("patch=%+v", uc.patch)
		}
		if decodeSettingsResponse(t, w).SignupEnabled != value {
			t.Fatalf("response must carry the saved value over the default: %s", w.Body.String())
		}
	}
}

func TestSettingsUpdateRejectsNonBooleanSignup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	uc := &stubSettingsUC{current: domain.DefaultAppSettings()}
	ctrl := NewSettingsController(guardAuthz{user: settingsUser()}, uc, false, gin.New(), nil)
	engine := gin.New()
	engine.PUT("/v1/settings", ctrl.Update())
	w := httptest.NewRecorder()
	// A quoted boolean is a string, not a boolean.
	body := `{"version":1,"displayName":"Acme","defaultLocale":"es","signupEnabled":"` + strconv.FormatBool(true) + `"}`
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/v1/settings", strings.NewReader(body)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if uc.actor != "" {
		t.Fatal("invalid payload must not reach the use case")
	}
}

func TestToSettingsResponseUsesEffectiveSignup(t *testing.T) {
	settings := domain.DefaultAppSettings()
	if !toSettingsResponse(settings, true).SignupEnabled || toSettingsResponse(settings, false).SignupEnabled {
		t.Fatal("NULL must follow the default")
	}
	settings.SignupEnabled = settingsBoolPtr(false)
	if toSettingsResponse(settings, true).SignupEnabled {
		t.Fatal("stored value must win over the default")
	}
}

func settingsIntPtr(v int) *int { return &v }

// memSettingsStore backs the real SettingsService so validation runs end to end.
type memSettingsStore struct{ current domain.AppSettings }

func (m *memSettingsStore) Get(context.Context) (domain.AppSettings, error) { return m.current, nil }

func (m *memSettingsStore) Update(_ context.Context, expectedVersion int64, next domain.AppSettings) (domain.AppSettings, error) {
	if expectedVersion != m.current.Version {
		return domain.AppSettings{}, domain.ErrStaleVersion
	}
	next.Version = m.current.Version + 1
	m.current = next
	return next, nil
}

func TestSettingsGetReportsEffectivePasswordMin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		stored *int
		want   int
	}{{nil, 8}, {settingsIntPtr(12), 12}, {settingsIntPtr(64), 64}} {
		current := domain.DefaultAppSettings()
		current.PasswordMinLength = tc.stored
		ctrl := NewSettingsController(guardAuthz{user: settingsUser()}, &stubSettingsUC{current: current}, false, gin.New(), nil)
		engine := gin.New()
		engine.GET("/v1/settings", ctrl.Get())
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/settings", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), `"passwordMinLength":`+strconv.Itoa(tc.want)) {
			t.Fatalf("stored=%v want %d: %s", tc.stored, tc.want, w.Body.String())
		}
	}
}

func TestSettingsUpdateWithoutPasswordMinKeepsStoredValue(t *testing.T) {
	gin.SetMode(gin.TestMode)
	current := domain.DefaultAppSettings()
	current.PasswordMinLength = settingsIntPtr(20)
	store := &memSettingsStore{current: current}
	ctrl := NewSettingsController(guardAuthz{user: settingsUser()}, services.NewSettingsService(store, nil, false), false, gin.New(), nil)
	engine := gin.New()
	engine.PUT("/v1/settings", ctrl.Update())
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/v1/settings", strings.NewReader(`{"version":1,"displayName":"Acme","defaultLocale":"es"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if store.current.PasswordMinLength == nil || *store.current.PasswordMinLength != 20 {
		t.Fatalf("stored value must be kept: %v", store.current.PasswordMinLength)
	}
	if got := decodeSettingsResponse(t, w).PasswordMinLength; got != 20 {
		t.Fatalf("response=%d body=%s", got, w.Body.String())
	}
}

func TestSettingsUpdatePasswordMinReachesStore(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, value := range []int{8, 12, 64} {
		store := &memSettingsStore{current: domain.DefaultAppSettings()}
		ctrl := NewSettingsController(guardAuthz{user: settingsUser()}, services.NewSettingsService(store, nil, false), false, gin.New(), nil)
		engine := gin.New()
		engine.PUT("/v1/settings", ctrl.Update())
		body := `{"version":1,"displayName":"Base Console","defaultLocale":"es","passwordMinLength":` + strconv.Itoa(value) + `}`
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/v1/settings", strings.NewReader(body)))
		if w.Code != http.StatusOK {
			t.Fatalf("%d: status=%d body=%s", value, w.Code, w.Body.String())
		}
		if store.current.PasswordMinLength == nil || *store.current.PasswordMinLength != value {
			t.Fatalf("%d: stored=%v", value, store.current.PasswordMinLength)
		}
		if got := decodeSettingsResponse(t, w).PasswordMinLength; got != value {
			t.Fatalf("%d: response=%d", value, got)
		}
	}
}

func TestSettingsUpdateRejectsInvalidPasswordMin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, raw := range []string{`7`, `65`, `0`, `-8`, `"12"`, `12.5`, `1e1`, `null`, `true`, `[12]`} {
		current := domain.DefaultAppSettings()
		current.PasswordMinLength = settingsIntPtr(12)
		store := &memSettingsStore{current: current}
		ctrl := NewSettingsController(guardAuthz{user: settingsUser()}, services.NewSettingsService(store, nil, false), false, gin.New(), nil)
		engine := gin.New()
		engine.PUT("/v1/settings", ctrl.Update())
		body := `{"version":1,"displayName":"Acme","defaultLocale":"es","passwordMinLength":` + raw + `}`
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/v1/settings", strings.NewReader(body)))
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: status=%d body=%s", raw, w.Code, w.Body.String())
		}
		if store.current.Version != 1 || *store.current.PasswordMinLength != 12 || store.current.DisplayName != "Base Console" {
			t.Fatalf("%s: rejected payload was written: %+v", raw, store.current)
		}
	}
}
