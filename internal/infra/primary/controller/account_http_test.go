package controller

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/core/services"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/httpapi"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/ratelimit"
)

// stubSignup records calls and answers err. Whether signup is open is the
// controller's switch, not the stub's.
type stubSignup struct {
	err                        error
	signups, verifies, resends int
	lastSignup                 core.SignupInput
	lastToken, lastResend      string
}

func (s *stubSignup) Signup(_ context.Context, in core.SignupInput) error {
	s.signups++
	s.lastSignup = in
	return s.err
}

func (s *stubSignup) VerifyEmail(_ context.Context, token string) error {
	s.verifies++
	s.lastToken = token
	return s.err
}

func (s *stubSignup) ResendVerification(_ context.Context, email string) error {
	s.resends++
	s.lastResend = email
	return s.err
}

type stubRecovery struct {
	err                       error
	forgots, resets           int
	forgotEmail, forgotIP     string
	resetToken, resetPassword string
}

func (s *stubRecovery) Forgot(_ context.Context, email, ip string) error {
	s.forgots++
	s.forgotEmail, s.forgotIP = email, ip
	return s.err
}

func (s *stubRecovery) Reset(_ context.Context, token, password string) error {
	s.resets++
	s.resetToken, s.resetPassword = token, password
	return s.err
}

// toggleSwitch is a signup switch an admin can flip while the engine runs.
type toggleSwitch struct {
	on      atomic.Bool
	lookups atomic.Int32
}

func (s *toggleSwitch) SignupEnabled(context.Context) bool {
	s.lookups.Add(1)
	return s.on.Load()
}

func accountEngine(t *testing.T, signup *stubSignup, recovery *stubRecovery, enabled bool) *gin.Engine {
	t.Helper()
	sw := &toggleSwitch{}
	sw.on.Store(enabled)
	return accountEngineWithSwitch(t, signup, recovery, sw)
}

func accountEngineWithSwitch(t *testing.T, signup *stubSignup, recovery *stubRecovery, sw ports.SignupSwitch) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	limiter, err := ratelimit.NewMemory(ratelimit.Config{Scopes: ratelimit.AccountScopes(), MaxEntries: 100})
	if err != nil {
		t.Fatal(err)
	}
	engine := gin.New()
	NewAccountController(signup, recovery, sw, limiter, nil, []byte("pepper"), engine).RunController()
	return engine
}

const (
	signupJSON   = `{"name":"Ana Pérez","email":"ana@example.test","password":"Huellas-Felices-2026","accountType":"owner"}`
	vetJSON      = `{"name":"Vera","email":"vera@example.test","password":"Huellas-Felices-2026","accountType":"vet","professionalName":"Dra. Vera Ruiz","clinic":"Clínica Sur"}`
	tokenJSON    = `{"token":"tok-1"}`
	emailJSON    = `{"email":"ana@example.test"}`
	resetJSON    = `{"token":"tok-1","password":"Huellas-Felices-2026"}`
	acceptedBody = "Si el correo es válido, te enviamos instrucciones."
)

func acceptedMessage(t *testing.T, body []byte) string {
	t.Helper()
	var env struct {
		Status  int    `json:"status"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("body %s: %v", body, err)
	}
	if env.Status != http.StatusAccepted {
		t.Fatalf("envelope status=%d", env.Status)
	}
	return env.Message
}

func TestAccountHTTP_SignupAnswersTheSame202(t *testing.T) {
	signup := &stubSignup{}
	engine := accountEngine(t, signup, &stubRecovery{}, true)
	var first string
	for _, body := range []string{signupJSON, vetJSON} {
		w := doPet(engine, http.MethodPost, "/v1/auth/signup", body, "application/json")
		if w.Code != http.StatusAccepted || acceptedMessage(t, w.Body.Bytes()) != acceptedBody {
			t.Fatalf("code=%d body=%s", w.Code, w.Body.String())
		}
		if first == "" {
			first = w.Body.String()
		} else if w.Body.String() != first {
			t.Fatalf("answers differ: %s vs %s", first, w.Body.String())
		}
	}
	in := signup.lastSignup
	if in.Email != "vera@example.test" || in.AccountType != domain.AccountVet || in.ProfessionalName != "Dra. Vera Ruiz" ||
		in.Clinic != "Clínica Sur" || in.Password != "Huellas-Felices-2026" || in.Name != "Vera" {
		t.Fatalf("input=%+v", in)
	}
	if in.IP == "" {
		t.Fatal("signup got no client IP")
	}
}

func TestAccountHTTP_ValidationErrors(t *testing.T) {
	long := strings.Repeat("a", 121)
	cases := []struct {
		name, path, body string
	}{
		{"signup missing name", "/v1/auth/signup", `{"email":"a@example.test","password":"Huellas-Felices-2026","accountType":"owner"}`},
		{"signup bad email", "/v1/auth/signup", `{"name":"A","email":"nope","password":"Huellas-Felices-2026","accountType":"owner"}`},
		{"signup admin type", "/v1/auth/signup", `{"name":"A","email":"a@example.test","password":"Huellas-Felices-2026","accountType":"admin"}`},
		{"signup vet without clinic", "/v1/auth/signup", `{"name":"A","email":"a@example.test","password":"Huellas-Felices-2026","accountType":"vet","professionalName":"Dra"}`},
		{"signup long name", "/v1/auth/signup", `{"name":"` + long + `","email":"a@example.test","password":"Huellas-Felices-2026","accountType":"owner"}`},
		{"signup long password", "/v1/auth/signup", `{"name":"A","email":"a@example.test","password":"` + strings.Repeat("p", 129) + `","accountType":"owner"}`},
		{"verify without token", "/v1/auth/verify-email", `{"token":""}`},
		{"resend bad email", "/v1/auth/resend-verification", `{"email":"nope"}`},
		{"forgot without email", "/v1/auth/forgot-password", `{"email":""}`},
		{"reset without password", "/v1/auth/reset-password", `{"token":"tok-1"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			signup, recovery := &stubSignup{}, &stubRecovery{}
			w := doPet(accountEngine(t, signup, recovery, true), http.MethodPost, tc.path, tc.body, "application/json")
			if w.Code != http.StatusUnprocessableEntity || decodeProblem(t, w).Code != httpapi.CodeValidation {
				t.Fatalf("code=%d body=%s", w.Code, w.Body.String())
			}
			if signup.signups+signup.verifies+signup.resends+recovery.forgots+recovery.resets != 0 {
				t.Fatal("an invalid body reached the service")
			}
		})
	}
	// Unknown fields are a 400 like every other route.
	w := doPet(accountEngine(t, &stubSignup{}, &stubRecovery{}, true), http.MethodPost, "/v1/auth/forgot-password",
		`{"email":"a@example.test","isAdmin":true}`, "application/json")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unknown field code=%d", w.Code)
	}
}

func TestAccountHTTP_ServiceValidationErrorsAre422(t *testing.T) {
	for _, err := range []error{domain.ErrWeakPassword, domain.ErrInvalidProfile} {
		w := doPet(accountEngine(t, &stubSignup{err: err}, &stubRecovery{}, true), http.MethodPost, "/v1/auth/signup", signupJSON, "application/json")
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%v: code=%d", err, w.Code)
		}
		w = doPet(accountEngine(t, &stubSignup{}, &stubRecovery{err: err}, true), http.MethodPost, "/v1/auth/reset-password", resetJSON, "application/json")
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("reset %v: code=%d", err, w.Code)
		}
	}
}

func TestAccountHTTP_VerifyEmail(t *testing.T) {
	signup := &stubSignup{}
	w := doPet(accountEngine(t, signup, &stubRecovery{}, true), http.MethodPost, "/v1/auth/verify-email", tokenJSON, "application/json")
	if w.Code != http.StatusNoContent || signup.lastToken != "tok-1" {
		t.Fatalf("code=%d token=%q", w.Code, signup.lastToken)
	}
	assertTokenRouteHeaders(t, w.Header())
}

func TestAccountHTTP_InvalidTokensAnswerOne404(t *testing.T) {
	for path, bodies := range map[string][]string{
		"/v1/auth/verify-email":   {`{"token":"tok-1"}`, `{"token":"other"}`},
		"/v1/auth/reset-password": {resetJSON, `{"token":"other","password":"Huellas-Felices-2026"}`},
	} {
		engine := accountEngine(t, &stubSignup{err: domain.ErrAccountTokenInvalid}, &stubRecovery{err: domain.ErrAccountTokenInvalid}, true)
		var first string
		for _, body := range bodies {
			w := doPet(engine, http.MethodPost, path, body, "application/json")
			p := decodeProblem(t, w)
			if w.Code != http.StatusNotFound || p.Code != httpapi.CodeNotFound || p.Detail != httpapi.AccountLinkInvalidDetail {
				t.Fatalf("%s: code=%d problem=%+v", path, w.Code, p)
			}
			assertTokenRouteHeaders(t, w.Header())
			got := strings.Replace(w.Body.String(), p.RequestID, "", 1)
			if first == "" {
				first = got
			} else if got != first {
				t.Fatalf("%s answers differ: %s vs %s", path, first, got)
			}
		}
	}
}

func TestAccountHTTP_ResendAndForgotAnswer202(t *testing.T) {
	signup, recovery := &stubSignup{}, &stubRecovery{}
	engine := accountEngine(t, signup, recovery, true)
	resend := doPet(engine, http.MethodPost, "/v1/auth/resend-verification", emailJSON, "application/json")
	forgot := doPet(engine, http.MethodPost, "/v1/auth/forgot-password", emailJSON, "application/json")
	if resend.Code != http.StatusAccepted || acceptedMessage(t, resend.Body.Bytes()) != acceptedBody {
		t.Fatalf("resend code=%d body=%s", resend.Code, resend.Body.String())
	}
	if forgot.Code != http.StatusAccepted || forgot.Body.String() != resend.Body.String() {
		t.Fatalf("forgot code=%d body=%s", forgot.Code, forgot.Body.String())
	}
	if signup.lastResend != "ana@example.test" || recovery.forgotEmail != "ana@example.test" || recovery.forgotIP == "" {
		t.Fatalf("resend=%q forgot=%q ip=%q", signup.lastResend, recovery.forgotEmail, recovery.forgotIP)
	}
}

func TestAccountHTTP_ResetPassword(t *testing.T) {
	recovery := &stubRecovery{}
	w := doPet(accountEngine(t, &stubSignup{}, recovery, true), http.MethodPost, "/v1/auth/reset-password", resetJSON, "application/json")
	if w.Code != http.StatusNoContent || recovery.resetToken != "tok-1" || recovery.resetPassword != "Huellas-Felices-2026" {
		t.Fatalf("code=%d call=%+v", w.Code, recovery)
	}
	assertTokenRouteHeaders(t, w.Header())
}

func TestAccountHTTP_SignupDisabledHidesSignupButNotRecovery(t *testing.T) {
	signup, recovery := &stubSignup{}, &stubRecovery{}
	engine := accountEngine(t, signup, recovery, false)
	for _, tc := range []struct{ path, body string }{
		{"/v1/auth/signup", signupJSON},
		{"/v1/auth/verify-email", tokenJSON},
		{"/v1/auth/resend-verification", emailJSON},
	} {
		w := doPet(engine, http.MethodPost, tc.path, tc.body, "application/json")
		if w.Code != http.StatusNotFound || decodeProblem(t, w).Code != httpapi.CodeNotFound {
			t.Fatalf("%s: code=%d body=%s", tc.path, w.Code, w.Body.String())
		}
	}
	if signup.signups+signup.verifies+signup.resends != 0 {
		t.Fatal("a disabled signup route reached the service")
	}
	if w := doPet(engine, http.MethodPost, "/v1/auth/forgot-password", emailJSON, "application/json"); w.Code != http.StatusAccepted {
		t.Fatalf("forgot code=%d", w.Code)
	}
	if w := doPet(engine, http.MethodPost, "/v1/auth/reset-password", resetJSON, "application/json"); w.Code != http.StatusNoContent {
		t.Fatalf("reset code=%d", w.Code)
	}
	// ErrSignupDisabled maps to the same 404 wherever it comes from.
	w := doPet(accountEngine(t, &stubSignup{err: core.ErrSignupDisabled}, recovery, true), http.MethodPost, "/v1/auth/signup", signupJSON, "application/json")
	if w.Code != http.StatusNotFound {
		t.Fatalf("service disabled code=%d", w.Code)
	}
}

func TestAccountHTTP_ServiceRateLimitIs429WithRetryAfter(t *testing.T) {
	limited := &core.RateLimitedError{RetryAfter: 30 * time.Minute}
	for _, tc := range []struct {
		path, body string
		signup     *stubSignup
		recovery   *stubRecovery
	}{
		{"/v1/auth/signup", signupJSON, &stubSignup{err: limited}, &stubRecovery{}},
		{"/v1/auth/forgot-password", emailJSON, &stubSignup{}, &stubRecovery{err: limited}},
	} {
		w := doPet(accountEngine(t, tc.signup, tc.recovery, true), http.MethodPost, tc.path, tc.body, "application/json")
		if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "1800" ||
			decodeProblem(t, w).Code != httpapi.CodeTooManyRequests {
			t.Fatalf("%s: code=%d headers=%v", tc.path, w.Code, w.Header())
		}
	}
}

func TestAccountHTTP_ControllerIPLimits(t *testing.T) {
	for _, tc := range []struct {
		path, body string
		limit      int
	}{
		{"/v1/auth/verify-email", tokenJSON, 20},
		{"/v1/auth/resend-verification", emailJSON, 5},
		{"/v1/auth/reset-password", resetJSON, 20},
	} {
		signup, recovery := &stubSignup{}, &stubRecovery{}
		engine := accountEngine(t, signup, recovery, true)
		for i := 0; i < tc.limit; i++ {
			if w := doPet(engine, http.MethodPost, tc.path, tc.body, "application/json"); w.Code >= 400 {
				t.Fatalf("%s attempt %d code=%d", tc.path, i, w.Code)
			}
		}
		w := doPet(engine, http.MethodPost, tc.path, tc.body, "application/json")
		if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
			t.Fatalf("%s: code=%d headers=%v", tc.path, w.Code, w.Header())
		}
		if calls := signup.verifies + signup.resends + recovery.resets; calls != tc.limit {
			t.Fatalf("%s reached the service %d times, want %d", tc.path, calls, tc.limit)
		}
	}
}

func TestAccountHTTP_InternalErrorsAreRedacted(t *testing.T) {
	boom := errors.New("db down for ana@example.test")
	w := doPet(accountEngine(t, &stubSignup{err: boom}, &stubRecovery{}, true), http.MethodPost, "/v1/auth/signup", signupJSON, "application/json")
	if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "db down") || strings.Contains(w.Body.String(), "@") {
		t.Fatalf("code=%d body=%s", w.Code, w.Body.String())
	}
}

func TestAccountHTTP_PublicConfig(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		w := doPet(accountEngine(t, &stubSignup{}, &stubRecovery{}, enabled), http.MethodGet, "/v1/public/config", "", "")
		var env struct {
			Status int `json:"status"`
			Data   struct {
				SignupEnabled *bool `json:"signupEnabled"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		if w.Code != http.StatusOK || env.Status != http.StatusOK || env.Data.SignupEnabled == nil || *env.Data.SignupEnabled != enabled {
			t.Fatalf("enabled=%v code=%d body=%s", enabled, w.Code, w.Body.String())
		}
		// The switch can change at any moment: no cache may keep an old answer.
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control=%q, want no-store", got)
		}
	}
}

// failingSettingsStore cannot read the settings row.
type failingSettingsStore struct{}

func (failingSettingsStore) Get(context.Context) (domain.AppSettings, error) {
	return domain.AppSettings{}, errors.New("settings down")
}

func (failingSettingsStore) Update(context.Context, int64, domain.AppSettings) (domain.AppSettings, error) {
	return domain.AppSettings{}, errors.New("settings down")
}

func publicPasswordMin(t *testing.T, engine *gin.Engine) int {
	t.Helper()
	w := doPet(engine, http.MethodGet, "/v1/public/config", "", "")
	var env struct {
		Data struct {
			PasswordMinLength *int `json:"passwordMinLength"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || w.Code != http.StatusOK || env.Data.PasswordMinLength == nil {
		t.Fatalf("config code=%d body=%s err=%v", w.Code, w.Body.String(), err)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control=%q, want no-store", got)
	}
	return *env.Data.PasswordMinLength
}

// The public config carries the minimum password length in force, read on
// every request; 8 without a policy or when the settings cannot be read.
func TestAccountHTTP_PublicConfigCarriesThePasswordMinimum(t *testing.T) {
	gin.SetMode(gin.TestMode)
	if got := publicPasswordMin(t, accountEngine(t, &stubSignup{}, &stubRecovery{}, true)); got != 8 {
		t.Fatalf("no policy: passwordMinLength=%d, want 8", got)
	}

	store := &memSettingsStore{current: domain.DefaultAppSettings()}
	settings := services.NewSettingsService(store, nil, false)
	engine := gin.New()
	NewAccountController(&stubSignup{}, &stubRecovery{}, settings, nil, nil, []byte("pepper"), engine).
		WithPasswordPolicy(settings).RunController()
	if got := publicPasswordMin(t, engine); got != 8 {
		t.Fatalf("nothing saved: passwordMinLength=%d, want 8", got)
	}
	for _, minLength := range []int{20, 12} {
		patch := domain.AppSettingsPatch{Version: store.current.Version, DisplayName: store.current.DisplayName,
			DefaultLocale: store.current.DefaultLocale, PasswordMinLength: settingsIntPtr(minLength)}
		if _, err := settings.Update(context.Background(), "admin", patch); err != nil {
			t.Fatal(err)
		}
		if got := publicPasswordMin(t, engine); got != minLength {
			t.Fatalf("saved %d: passwordMinLength=%d", minLength, got)
		}
	}

	broken := services.NewSettingsService(failingSettingsStore{}, nil, false)
	engine = gin.New()
	NewAccountController(&stubSignup{}, &stubRecovery{}, broken, nil, nil, []byte("pepper"), engine).
		WithPasswordPolicy(broken).RunController()
	if got := publicPasswordMin(t, engine); got != 8 {
		t.Fatalf("unreadable settings: passwordMinLength=%d, want 8", got)
	}
}

// An admin flipping the switch takes effect on the next request, without
// building the controller again.
func TestAccountHTTP_SignupSwitchIsAskedPerRequest(t *testing.T) {
	signup, sw := &stubSignup{}, &toggleSwitch{}
	engine := accountEngineWithSwitch(t, signup, &stubRecovery{}, sw)
	publicSignup := func() bool {
		t.Helper()
		w := doPet(engine, http.MethodGet, "/v1/public/config", "", "")
		var env struct {
			Data struct {
				SignupEnabled bool `json:"signupEnabled"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || w.Code != http.StatusOK {
			t.Fatalf("config code=%d body=%s err=%v", w.Code, w.Body.String(), err)
		}
		return env.Data.SignupEnabled
	}

	if w := doPet(engine, http.MethodPost, "/v1/auth/signup", signupJSON, "application/json"); w.Code != http.StatusNotFound {
		t.Fatalf("off: signup code=%d", w.Code)
	}
	if publicSignup() {
		t.Fatal("off: public config says signup is on")
	}

	sw.on.Store(true)
	for _, tc := range []struct {
		path, body string
		want       int
	}{
		{"/v1/auth/signup", signupJSON, http.StatusAccepted},
		{"/v1/auth/verify-email", tokenJSON, http.StatusNoContent},
		{"/v1/auth/resend-verification", emailJSON, http.StatusAccepted},
	} {
		if w := doPet(engine, http.MethodPost, tc.path, tc.body, "application/json"); w.Code != tc.want {
			t.Fatalf("on: %s code=%d body=%s", tc.path, w.Code, w.Body.String())
		}
	}
	if !publicSignup() {
		t.Fatal("on: public config says signup is off")
	}
	if signup.signups != 1 || signup.verifies != 1 || signup.resends != 1 {
		t.Fatalf("on: service calls signup=%d verify=%d resend=%d", signup.signups, signup.verifies, signup.resends)
	}

	sw.on.Store(false)
	if w := doPet(engine, http.MethodPost, "/v1/auth/resend-verification", emailJSON, "application/json"); w.Code != http.StatusNotFound {
		t.Fatalf("off again: resend code=%d", w.Code)
	}
	if publicSignup() {
		t.Fatal("off again: public config says signup is on")
	}
	if n := sw.lookups.Load(); n != 8 {
		t.Fatalf("switch lookups=%d, want one per signup-gated request and config read (8)", n)
	}
}

// failingSettings is a settings store whose reads always fail.
type failingSettings struct{}

func (failingSettings) Get(context.Context) (domain.AppSettings, error) {
	return domain.AppSettings{}, errors.New("database down")
}

func (failingSettings) Update(context.Context, int64, domain.AppSettings) (domain.AppSettings, error) {
	return domain.AppSettings{}, errors.New("database down")
}

// With the settings unreadable the switch fails closed: signup stays hidden
// even when the deployment default is on, and recovery keeps working.
func TestAccountHTTP_UnreadableSwitchKeepsSignupClosed(t *testing.T) {
	signup := &stubSignup{}
	engine := accountEngineWithSwitch(t, signup, &stubRecovery{}, services.NewSettingsService(failingSettings{}, nil, true))
	for _, tc := range []struct{ path, body string }{
		{"/v1/auth/signup", signupJSON},
		{"/v1/auth/verify-email", tokenJSON},
		{"/v1/auth/resend-verification", emailJSON},
	} {
		w := doPet(engine, http.MethodPost, tc.path, tc.body, "application/json")
		if w.Code != http.StatusNotFound || decodeProblem(t, w).Code != httpapi.CodeNotFound {
			t.Fatalf("%s: code=%d body=%s", tc.path, w.Code, w.Body.String())
		}
	}
	if signup.signups+signup.verifies+signup.resends != 0 {
		t.Fatal("a closed signup route reached the service")
	}
	if w := doPet(engine, http.MethodGet, "/v1/public/config", "", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"signupEnabled":false`) {
		t.Fatalf("config code=%d body=%s", w.Code, w.Body.String())
	}
	if w := doPet(engine, http.MethodPost, "/v1/auth/forgot-password", emailJSON, "application/json"); w.Code != http.StatusAccepted {
		t.Fatalf("forgot code=%d", w.Code)
	}
}

func TestAccountHTTP_RoutesArePublic(t *testing.T) {
	// No Authorization header anywhere above: every route answered without
	// a session. A token in the path is not a route.
	w := doPet(accountEngine(t, &stubSignup{}, &stubRecovery{}, true), http.MethodPost, "/v1/auth/verify-email/tok-1", "", "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("code=%d", w.Code)
	}
}

func assertTokenRouteHeaders(t *testing.T, h http.Header) {
	t.Helper()
	if h.Get("Cache-Control") != "no-store" || h.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("headers=%v", h)
	}
}
