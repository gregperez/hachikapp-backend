package bootstrap_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/WilsonSayago/authBase/v4/infra/secundary"
	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/bootstrap"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/appconfig"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/database"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/controller"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/httpapi"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/accounttokenstore"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/refreshstore"
	"github.com/gregperez/hachikapp-backend/internal/test/testdb"
)

func TestBootstrap_RegistersAccountRoutes(t *testing.T) {
	t.Parallel()
	app := compose(t, testLogger(nil), nil)
	registered := map[string]bool{}
	for _, route := range app.Engine.Routes() {
		registered[route.Method+" "+route.Path] = true
	}
	for _, want := range []string{
		"GET /v1/public/config",
		"POST /v1/auth/signup",
		"POST /v1/auth/verify-email",
		"POST /v1/auth/resend-verification",
		"POST /v1/auth/forgot-password",
		"POST /v1/auth/reset-password",
	} {
		if !registered[want] {
			t.Errorf("route %q is not registered by the composition root", want)
		}
	}
}

// Against the database: SIGNUP_ENABLED is only the default while no admin
// has saved the switch; once saved, the stored value wins and a change is
// seen by the next request, without composing the application again.
func TestBootstrap_PublicConfigFollowsTheSignupSetting(t *testing.T) {
	dsn, err := testdb.RequireURL()
	if err != nil {
		t.Skip(err.Error())
	}
	pool := openProbePool(t, dsn)
	ctx := context.Background()
	var migrated bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = 'app_settings' AND column_name = 'signup_enabled')`).Scan(&migrated); err != nil || !migrated {
		t.Skip("public.app_settings.signup_enabled missing: run migrations first")
	}
	store := func(value *bool) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO public.app_settings (id, display_name, default_locale, signup_enabled)
			VALUES (1, 'Base Console', 'es', $1)
			ON CONFLICT (id) DO UPDATE SET signup_enabled = EXCLUDED.signup_enabled`, value); err != nil {
			t.Fatal(err)
		}
	}
	store(nil)
	t.Cleanup(func() { store(nil) })

	db := database.NewPostgresPgxForTest(pool)
	check := func(app *bootstrap.Application, want bool) {
		t.Helper()
		w := httptest.NewRecorder()
		app.Engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/public/config", nil))
		if body := `"signupEnabled":` + strconv.FormatBool(want); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), body) {
			t.Fatalf("want signup %v: config code=%d body=%s", want, w.Code, w.Body.String())
		}
		w = httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/auth/resend-verification", strings.NewReader(`{"email":"signup-switch@example.test"}`))
		req.Header.Set("Content-Type", "application/json")
		app.Engine.ServeHTTP(w, req)
		if wantCode := map[bool]int{true: http.StatusAccepted, false: http.StatusNotFound}[want]; w.Code != wantCode {
			t.Fatalf("want signup %v: resend code=%d body=%s", want, w.Code, w.Body.String())
		}
	}

	// Nothing saved: the deployment default.
	for _, enabled := range []bool{true, false} {
		check(compose(t, testLogger(nil), func(o *bootstrap.Options) {
			o.DB = db
			o.Config.Signup.Enabled = enabled
		}), enabled)
	}

	// SIGNUP_ENABLED=false, an admin turns signup on, then off again.
	app := compose(t, testLogger(nil), func(o *bootstrap.Options) {
		o.DB = db
		o.Config.Signup.Enabled = false
	})
	on, off := true, false
	store(&on)
	check(app, true)
	store(&off)
	check(app, false)
}

// Account emails go through the background queue (closed on shutdown, after
// http) unless the mailer is the development log mailer, used as is.
func TestBootstrap_AccountMailerLifecycle(t *testing.T) {
	t.Parallel()
	logOnly := compose(t, testLogger(nil), func(o *bootstrap.Options) { o.SkipListen = false })
	if names := strings.Join(logOnly.LifecycleNames(), ","); strings.Contains(names, "account-jobs") {
		t.Fatalf("log mailer wrapped: %s", names)
	}
	smtp := compose(t, testLogger(nil), func(o *bootstrap.Options) {
		o.SkipListen = false
		o.Config.Notifications.SMTP.Host = "localhost"
		o.Config.Notifications.SMTP.Port = 2525
		o.Config.Notifications.SMTP.From = "no-reply@example.test"
	})
	names := smtp.LifecycleNames()
	mailerAt, httpAt := -1, -1
	for i, n := range names {
		switch n {
		case "account-jobs":
			mailerAt = i
		case "http":
			httpAt = i
		}
	}
	if mailerAt < 0 || httpAt < 0 || mailerAt > httpAt {
		t.Fatalf("lifecycles=%v, want account-jobs registered before http (stopped after it)", names)
	}
}

func TestMailerLifecycleStartsAndClosesTheMailer(t *testing.T) {
	t.Parallel()
	closer := &recordingCloser{}
	l := bootstrap.NewMailerLifecycle(closer)
	if err := l.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := l.Stop(context.Background()); err != nil || closer.started != 1 || closer.closed != 1 {
		t.Fatalf("err=%v started=%d closed=%d", err, closer.started, closer.closed)
	}
}

type recordingCloser struct{ started, closed int }

func (r *recordingCloser) Start() { r.started++ }

func (r *recordingCloser) Close(context.Context) error {
	r.closed++
	return nil
}

// fixedSignup keeps signup on, accepts every signup and recovery request and
// refuses tokens.
type fixedSignup struct{}

func (fixedSignup) Signup(context.Context, core.SignupInput) error   { return nil }
func (fixedSignup) VerifyEmail(context.Context, string) error        { return domain.ErrAccountTokenInvalid }
func (fixedSignup) ResendVerification(context.Context, string) error { return nil }
func (fixedSignup) Forgot(context.Context, string, string) error     { return nil }
func (fixedSignup) Reset(context.Context, string, string) error      { return domain.ErrAccountTokenInvalid }
func (fixedSignup) SignupEnabled(context.Context) bool               { return true }

func TestAccessLogNeverHoldsAccountTokensOrPasswords(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var buf bytes.Buffer
	cfg := appconfig.Defaults()
	cfg.Database.SSLMode = "disable"
	cfg.Runtime.Environment = "development"
	cfg.CORS.AllowedOrigins = []string{"http://localhost:3000"}
	cfg.Docs.SwaggerEnabled = false
	token, _ := domain.NewAccountToken(rand.Reader)
	const password = "Huellas-Felices-2026"
	r := bootstrap.NewEngine(bootstrap.HTTPDeps{
		Config: cfg, Gate: bootstrap.NewReadyGate(nil), Logger: slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Register: func(eng *gin.Engine) {
			controller.NewAccountController(fixedSignup{}, fixedSignup{}, fixedSignup{}, nil, nil, []byte("pepper"), eng).RunController()
		},
	})
	for _, tc := range []struct{ path, body string }{
		{"/v1/auth/signup", `{"name":"Ana","email":"ana@example.test","password":"` + password + `","accountType":"owner"}`},
		{"/v1/auth/verify-email", `{"token":"` + token + `"}`},
		{"/v1/auth/reset-password", `{"token":"` + token + `","password":"` + password + `"}`},
		{"/v1/auth/forgot-password", `{"email":"ana@example.test"}`},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code >= 500 {
			t.Fatalf("%s status=%d", tc.path, w.Code)
		}
	}
	logged := buf.String()
	if !strings.Contains(logged, "/v1/auth/verify-email") {
		t.Fatalf("no access log: %s", logged)
	}
	for _, secret := range []string{token, domain.AccountTokenHash(token), password, "ana@example.test"} {
		if strings.Contains(logged, secret) {
			t.Fatalf("log holds secret data %q: %s", secret, logged)
		}
	}
}

// End to end against the database: an administrator deactivating an account
// still pending its email makes the old verification link fail, and a login
// with the right password then gets the generic credentials error (not
// EMAIL_NOT_VERIFIED). Signup answers the same body for a new and an existing
// email.
func TestAccountFlow_AdminDeactivatedPendingAccount(t *testing.T) {
	dsn, err := testdb.RequireURL()
	if err != nil {
		t.Skip(err.Error())
	}
	pool := openProbePool(t, dsn)
	ctx := context.Background()
	var migrated bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.account_tokens') IS NOT NULL`).Scan(&migrated); err != nil || !migrated {
		t.Skip("public.account_tokens missing: run migrations first")
	}
	const (
		pendingEmail = "acct-e2e-pending@example.test"
		newEmail     = "acct-e2e-new@example.test"
		password     = "Huellas-Felices-2026"
	)
	cleanup := func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM public.users WHERE lower(email) IN ($1, $2)`, pendingEmail, newEmail)
	}
	cleanup()
	t.Cleanup(cleanup)

	db := database.NewPostgresPgxForTest(pool)
	app := compose(t, testLogger(nil), func(o *bootstrap.Options) {
		o.DB = db
		o.Config.Signup.Enabled = true
	})
	hash, err := secundary.NewValidationService().HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	token, _ := domain.NewAccountToken(rand.Reader)
	store := accounttokenstore.New(db, refreshstore.New(db))
	userID, err := store.CreateSelfRegistered(ctx, "Ana", pendingEmail, hash, domain.AccountOwner, "", "",
		domain.AccountTokenHash(token), time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	post := func(path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		app.Engine.ServeHTTP(w, req)
		return w
	}
	login := `{"email":"` + pendingEmail + `","password":"` + password + `"}`
	if w := post("/v1/auth/login", login); problemCode(t, w) != httpapi.CodeEmailNotVerified {
		t.Fatalf("pending login code=%d body=%s, want EMAIL_NOT_VERIFIED", w.Code, w.Body.String())
	}

	if err := app.UserUseCase.SetActive(ctx, userID, userID, false); err != nil {
		t.Fatalf("deactivate: %v", err)
	}
	w := post("/v1/auth/verify-email", `{"token":"`+token+`"}`)
	if w.Code != http.StatusNotFound || problemCode(t, w) != httpapi.CodeNotFound {
		t.Fatalf("verify after deactivation code=%d body=%s, want 404", w.Code, w.Body.String())
	}
	if w := post("/v1/auth/login", login); w.Code != http.StatusUnauthorized || problemCode(t, w) != httpapi.CodeUnauthorized {
		t.Fatalf("login after deactivation code=%d body=%s, want the generic 401", w.Code, w.Body.String())
	}
	var active bool
	if err := pool.QueryRow(ctx, `SELECT coalesce(active, true) FROM public.users WHERE id = $1::uuid`, userID).Scan(&active); err != nil || active {
		t.Fatalf("active=%v err=%v, want the account still inactive", active, err)
	}

	// Same 202 body for a new email and an email that has an account.
	signup := func(email string) *httptest.ResponseRecorder {
		return post("/v1/auth/signup", `{"name":"Bea","email":"`+email+`","password":"`+password+`","accountType":"owner"}`)
	}
	fresh, existing := signup(newEmail), signup(pendingEmail)
	if fresh.Code != http.StatusAccepted || existing.Code != http.StatusAccepted || fresh.Body.String() != existing.Body.String() {
		t.Fatalf("new=%d %s existing=%d %s", fresh.Code, fresh.Body.String(), existing.Code, existing.Body.String())
	}
	var created int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public.users WHERE lower(email) = $1`, newEmail).Scan(&created); err != nil || created != 1 {
		t.Fatalf("new accounts=%d err=%v", created, err)
	}
}

func problemCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var p httpapi.Problem
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatalf("body %s: %v", w.Body.String(), err)
	}
	return p.Code
}

// Signup stores the email lower-cased; login must still find the account
// with the address as the person typed it.
func TestAccountFlow_MixedCaseEmailLogsInAfterVerifying(t *testing.T) {
	dsn, err := testdb.RequireURL()
	if err != nil {
		t.Skip(err.Error())
	}
	pool := openProbePool(t, dsn)
	ctx := context.Background()
	var migrated bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.account_tokens') IS NOT NULL`).Scan(&migrated); err != nil || !migrated {
		t.Skip("public.account_tokens missing: run migrations first")
	}
	const (
		typed    = "Acct-E2E-Mixed@Example.test"
		password = "Huellas-Felices-2026"
	)
	cleanup := func() {
		// The logins below leave refresh sessions, whose foreign key does not cascade.
		_, _ = pool.Exec(context.Background(), `DELETE FROM public.refresh_sessions WHERE user_id IN
  (SELECT id FROM public.users WHERE lower(email) = lower($1))`, typed)
		_, _ = pool.Exec(context.Background(), `DELETE FROM public.users WHERE lower(email) = lower($1)`, typed)
	}
	cleanup()
	t.Cleanup(cleanup)
	db := database.NewPostgresPgxForTest(pool)
	app := compose(t, testLogger(nil), func(o *bootstrap.Options) {
		o.DB = db
		o.Config.Signup.Enabled = true
	})
	post := func(path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		app.Engine.ServeHTTP(w, req)
		return w
	}
	if w := post("/v1/auth/signup", `{"name":"Ana","email":"`+typed+`","password":"`+password+`","accountType":"owner"}`); w.Code != http.StatusAccepted {
		t.Fatalf("signup code=%d body=%s", w.Code, w.Body.String())
	}
	// The emailed link is not readable here (log mailer): issue a known one.
	store := accounttokenstore.New(db, refreshstore.New(db))
	state, err := store.StateOf(ctx, typed)
	if err != nil || !state.PendingEmail {
		t.Fatalf("state=%+v err=%v", state, err)
	}
	token, _ := domain.NewAccountToken(rand.Reader)
	now := time.Now()
	if err := store.IssueToken(ctx, state.UserID, domain.TokenVerifyEmail, domain.AccountTokenHash(token), now.Add(time.Hour), now); err != nil {
		t.Fatal(err)
	}
	if w := post("/v1/auth/verify-email", `{"token":"`+token+`"}`); w.Code != http.StatusNoContent {
		t.Fatalf("verify code=%d body=%s", w.Code, w.Body.String())
	}
	for _, email := range []string{typed, strings.ToLower(typed)} {
		if w := post("/v1/auth/login", `{"email":"`+email+`","password":"`+password+`"}`); w.Code != http.StatusOK {
			t.Fatalf("login as %q code=%d body=%s", email, w.Code, w.Body.String())
		}
	}
}

func TestProductionStartupWarnsAboutTheResendTestSenderAndSharedIPBuckets(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	compose(t, testLogger(&buf), func(o *bootstrap.Options) {
		o.Config.Runtime.Environment = "production"
		o.Config.Database.SSLMode = "require"
		o.Config.Database.Password = "real-production-password-value"
		o.Config.Public.BaseURL = "https://app.example.test"
		o.Config.Public.VisitorPepper = strings.Repeat("p", 40)
		o.Config.Auth.TrustedProxyCIDRs = nil
		o.Config.Notifications.Resend = appconfig.ResendConfig{APIKey: "re_test_key_not_real", From: appconfig.DefaultResendFrom}
	})
	out := buf.String()
	for _, want := range []string{"only the Resend account owner can receive mail until a domain is verified",
		"signup, verify-email, resend-verification, forgot-password and reset-password share one IP bucket"} {
		if !strings.Contains(out, want) {
			t.Fatalf("startup log lacks %q: %s", want, out)
		}
	}
	if strings.Contains(out, "re_test_key_not_real") {
		t.Fatal("startup log leaks the Resend key")
	}
}
