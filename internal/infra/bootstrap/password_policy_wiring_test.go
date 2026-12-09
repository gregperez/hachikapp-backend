package bootstrap_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	authBaseDomain "github.com/WilsonSayago/authBase/v4/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/services"
	"github.com/gregperez/hachikapp-backend/internal/infra/bootstrap"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/database"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/accounttokenstore"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/invitationstore"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/refreshstore"
	"github.com/gregperez/hachikapp-backend/internal/test/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

// pwPassword returns a password of n runes free of the fixture names and
// email parts below.
func pwPassword(n int) string {
	const pool = "Kq7#mZp2xY9!wLr4Vb8$nJc6Hd3@Fg5^Tz1&Qs0*"
	return pool[:n]
}

// passwordMinFixture stores the minimum in the settings row as an admin's
// PUT does, and puts it back to unset (the default) when the test ends.
func passwordMinFixture(t *testing.T) (*pgxpool.Pool, func(*int)) {
	t.Helper()
	dsn, err := testdb.RequireURL()
	if err != nil {
		t.Skip(err.Error())
	}
	pool := openProbePool(t, dsn)
	var migrated bool
	if err := pool.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = 'app_settings' AND column_name = 'password_min_length')`).Scan(&migrated); err != nil || !migrated {
		t.Skip("public.app_settings.password_min_length missing: run migrations first")
	}
	set := func(value *int) {
		t.Helper()
		if _, err := pool.Exec(context.Background(), `INSERT INTO public.app_settings (id, display_name, default_locale, password_min_length)
			VALUES (1, 'Base Console', 'es', $1)
			ON CONFLICT (id) DO UPDATE SET password_min_length = EXCLUDED.password_min_length`, value); err != nil {
			t.Fatal(err)
		}
	}
	set(nil)
	t.Cleanup(func() { set(nil) })
	return pool, set
}

// Against the database: every password the composed application creates or
// changes, and its public config, follow the stored minimum, and a change is
// seen by the next request without composing the application again.
func TestBootstrap_PasswordMinimumFollowsTheSetting(t *testing.T) {
	pool, setMin := passwordMinFixture(t)
	ctx := context.Background()
	const (
		ownerEmail   = "pwmin-e2e-owner@example.test"
		signupEmail  = "pwmin-e2e-signup@example.test"
		walkerEmail  = "pwmin-e2e-walker@example.test"
		createdEmail = "pwmin-e2e-created@example.test"
	)
	emails := []string{ownerEmail, signupEmail, walkerEmail, createdEmail}
	cleanup := func() {
		// Logins leave refresh sessions, whose foreign key does not cascade.
		_, _ = pool.Exec(context.Background(), `DELETE FROM public.refresh_sessions WHERE user_id IN
  (SELECT id FROM public.users WHERE lower(email) = ANY($1))`, emails)
		_, _ = pool.Exec(context.Background(), `DELETE FROM public.users WHERE lower(email) = ANY($1)`, emails)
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
	publicMin := func() int {
		t.Helper()
		w := httptest.NewRecorder()
		app.Engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/public/config", nil))
		var env struct {
			Data struct {
				PasswordMinLength *int `json:"passwordMinLength"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || w.Code != http.StatusOK || env.Data.PasswordMinLength == nil {
			t.Fatalf("config code=%d body=%s err=%v", w.Code, w.Body.String(), err)
		}
		return *env.Data.PasswordMinLength
	}
	newUser := func(email, password string) domain.User {
		return domain.WithPlainPassword(domain.User{
			UserGeneric: authBaseDomain.NewUserGeneric("", "Bea", email, nil, false, true),
		}, password)
	}
	userID := func(email string) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `SELECT id::text FROM public.users WHERE lower(email) = $1`, email).Scan(&id); err != nil {
			t.Fatalf("user %s: %v", email, err)
		}
		return id
	}

	// Nothing saved: 8. An owner gets a 9-rune password (refused under the
	// old fixed 15).
	if got := publicMin(); got != 8 {
		t.Fatalf("unset: passwordMinLength=%d, want 8", got)
	}
	short := pwPassword(9)
	if err := app.UserUseCase.Create(ctx, newUser(ownerEmail, short)); err != nil {
		t.Fatalf("create with 9 runes under the default: %v", err)
	}
	ownerID := userID(ownerEmail)

	// An admin raises the minimum to 20.
	setMin(intPtr(20))
	if got := publicMin(); got != 20 {
		t.Fatalf("saved 20: passwordMinLength=%d", got)
	}
	// The owner's shorter password keeps working.
	if w := post("/v1/auth/login", `{"email":"`+ownerEmail+`","password":"`+short+`"}`); w.Code != http.StatusOK {
		t.Fatalf("login with the old short password code=%d body=%s", w.Code, w.Body.String())
	}
	weak := pwPassword(19)
	// Signup.
	if w := post("/v1/auth/signup", `{"name":"Bea","email":"`+signupEmail+`","password":"`+weak+`","accountType":"owner"}`); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("signup with 19 runes code=%d body=%s, want 422", w.Code, w.Body.String())
	}
	// Reset password.
	accounts := accounttokenstore.New(db, refreshstore.New(db))
	resetToken, _ := domain.NewAccountToken(rand.Reader)
	now := time.Now()
	if err := accounts.IssueToken(ctx, ownerID, domain.TokenResetPassword, domain.AccountTokenHash(resetToken), now.Add(time.Hour), now); err != nil {
		t.Fatal(err)
	}
	if w := post("/v1/auth/reset-password", `{"token":"`+resetToken+`","password":"`+weak+`"}`); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("reset with 19 runes code=%d body=%s, want 422", w.Code, w.Body.String())
	}
	// Accept invitation.
	inviteToken, _ := domain.NewInvitationToken(rand.Reader)
	if _, err := invitationstore.New(db).CreateWalker(ctx, "Paula", walkerEmail, domain.InvitationTokenHash(inviteToken), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if w := post("/v1/invitations/accept", `{"token":"`+inviteToken+`","password":"`+weak+`"}`); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("accept with 19 runes code=%d body=%s, want 422", w.Code, w.Body.String())
	}
	// Admin creates a user; the owner changes their password.
	if err := app.UserUseCase.Create(ctx, newUser(createdEmail, weak)); !errors.Is(err, domain.ErrWeakPassword) {
		t.Fatalf("create with 19 runes: err=%v, want ErrWeakPassword", err)
	}
	if err := app.UserUseCase.ChangePassword(ctx, ownerID, short, weak); !errors.Is(err, domain.ErrWeakPassword) {
		t.Fatalf("change to 19 runes: err=%v, want ErrWeakPassword", err)
	}

	// Lowered to 12: the same 19-rune passwords now pass, same application.
	setMin(intPtr(12))
	if got := publicMin(); got != 12 {
		t.Fatalf("saved 12: passwordMinLength=%d", got)
	}
	if w := post("/v1/auth/signup", `{"name":"Bea","email":"`+signupEmail+`","password":"`+weak+`","accountType":"owner"}`); w.Code != http.StatusAccepted {
		t.Fatalf("signup with 19 runes code=%d body=%s, want 202", w.Code, w.Body.String())
	}
	if w := post("/v1/invitations/accept", `{"token":"`+inviteToken+`","password":"`+weak+`"}`); w.Code >= 300 {
		t.Fatalf("accept with 19 runes code=%d body=%s", w.Code, w.Body.String())
	}
	if w := post("/v1/auth/reset-password", `{"token":"`+resetToken+`","password":"`+weak+`"}`); w.Code >= 300 {
		t.Fatalf("reset with 19 runes code=%d body=%s", w.Code, w.Body.String())
	}
	if err := app.UserUseCase.Create(ctx, newUser(createdEmail, weak)); err != nil {
		t.Fatalf("create with 19 runes: %v", err)
	}
}

// The first-admin tool reads the same stored minimum.
func TestBootstrap_AdminPasswordPolicyReadsTheSetting(t *testing.T) {
	pool, setMin := passwordMinFixture(t)
	policy := bootstrap.NewPasswordPolicy(database.NewPostgresPgxForTest(pool))
	ctx := context.Background()
	if got := policy.MinLength(ctx); got != 8 {
		t.Fatalf("unset: MinLength=%d, want 8", got)
	}
	setMin(intPtr(20))
	if got := policy.MinLength(ctx); got != 20 {
		t.Fatalf("saved 20: MinLength=%d", got)
	}
	// Rejected before any lookup or write: no administrator is created.
	boot := services.NewAdminBootstrap(nil).WithPasswordPolicy(policy)
	if err := boot.Run(ctx, "Admin", "pwmin-admin@example.test", pwPassword(19)); !errors.Is(err, domain.ErrWeakPassword) {
		t.Fatalf("bootstrap with 19 runes: err=%v, want ErrWeakPassword", err)
	}
}

// With the settings unreadable (no database answers) the composed
// application still answers the public config, with the minimum of 8.
func TestBootstrap_PublicConfigPasswordMinimumWithoutDatabase(t *testing.T) {
	t.Parallel()
	// Nothing listens on port 1: every query fails at once.
	pool, err := pgxpool.New(context.Background(), "postgres://nobody@127.0.0.1:1/none?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	app := compose(t, testLogger(nil), func(o *bootstrap.Options) {
		o.DB = database.NewPostgresPgxForTest(pool)
		o.Config.Signup.Enabled = true
	})
	w := httptest.NewRecorder()
	app.Engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/public/config", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"passwordMinLength":8`) {
		t.Fatalf("config code=%d body=%s", w.Code, w.Body.String())
	}
}

func intPtr(v int) *int { return &v }
