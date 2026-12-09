package services_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	authBaseDomain "github.com/WilsonSayago/authBase/v4/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/core/services"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/ratelimit"
)

// recoveryUsers is the user store seen by password recovery, backed by the
// same accounts as memAccounts so token and user state agree. staleActive
// makes it report the account active whatever the store says (a deactivation
// that lands between the service's check and the store's reset).
type recoveryUsers struct {
	accounts    *memAccounts
	staleActive bool
}

var _ ports.PasswordResetUsers = (*recoveryUsers)(nil)

func (u *recoveryUsers) FindFullById(_ context.Context, id string) (domain.User, error) {
	u.accounts.mu.Lock()
	defer u.accounts.mu.Unlock()
	a := u.accounts.byID(id)
	if a == nil {
		return domain.User{}, domain.ErrNotFound
	}
	return domain.User{UserGeneric: authBaseDomain.NewUserGeneric(a.id, a.name, a.email, nil, false, a.active || u.staleActive)}, nil
}

func (f *recoveryFixture) sessionsRevoked(id string) bool {
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	for _, r := range f.store.revokedSessions {
		if r == id {
			return true
		}
	}
	return false
}

// recoveryHasher hashes as "h:" + password and checks exactly that. It
// records the hashes it was asked to check.
type recoveryHasher struct {
	mu      sync.Mutex
	hashed  int
	checked []string
}

func (h *recoveryHasher) HashPassword(p string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hashed++
	return "h:" + p, nil
}

func (h *recoveryHasher) CheckPassword(hash, p string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.checked = append(h.checked, hash)
	return hash == "h:"+p
}

const (
	recoveryEmail    = "ana@example.test"
	recoveryUserID   = "u-0001"
	recoveryPassword = "Paseos-Largos-Al-Sol"
)

type recoveryFixture struct {
	svc    *services.PasswordRecoveryService
	store  *memAccounts
	users  *recoveryUsers
	hasher *recoveryHasher
	mail   *memMailer
	audit  *memAudit
	logs   *bytes.Buffer
	now    time.Time
}

func newRecoveryFixture(t *testing.T) *recoveryFixture {
	t.Helper()
	f := &recoveryFixture{store: newMemAccounts(), mail: &memMailer{}, audit: &memAudit{}, logs: &bytes.Buffer{},
		now: time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)}
	f.users = &recoveryUsers{accounts: f.store}
	f.hasher = &recoveryHasher{}
	limiter, err := ratelimit.NewMemory(ratelimit.Config{
		Scopes:     ratelimit.AccountScopes(),
		MaxEntries: 1000,
		Now:        func() time.Time { return f.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = f.build(f.store, f.mail, limiter, rand.Reader)
	return f
}

func (f *recoveryFixture) build(store ports.AccountTokenPort, mailer ports.Mailer, limiter ports.LoginLimiter, random io.Reader) *services.PasswordRecoveryService {
	return services.NewPasswordRecoveryService(store, f.users, mailer, f.hasher, nil, limiter, f.audit,
		[]byte("test-pepper"), signupBaseURL, random).
		WithClock(func() time.Time { return f.now }).
		WithLogger(slog.New(slog.NewTextHandler(f.logs, nil)))
}

// activeAccount seeds an active account of recoveryEmail with password "old".
func (f *recoveryFixture) activeAccount() {
	f.store.put(memAccount{id: recoveryUserID, name: "Ana Pérez", email: recoveryEmail, passwordHash: "h:old",
		kind: domain.AccountOwner, active: true, state: domain.SignupVerified})
}

func (f *recoveryFixture) account() memAccount {
	a, _ := f.store.get(recoveryEmail)
	return a
}

// resetTokenFrom extracts the token of the reset link in an email.
func resetTokenFrom(t *testing.T, e domain.Email) string {
	t.Helper()
	const marker = signupBaseURL + "/restablecer/"
	i := strings.Index(e.Text, marker)
	if i < 0 {
		t.Fatalf("no reset link in %q", e.Text)
	}
	return strings.Fields(e.Text[i+len(marker):])[0]
}

func (f *recoveryFixture) forgot(t *testing.T) string {
	t.Helper()
	before := f.mail.count()
	if err := f.svc.Forgot(context.Background(), recoveryEmail, signupIP); err != nil {
		t.Fatal(err)
	}
	if f.mail.count() != before+1 {
		t.Fatalf("sent %d emails, want %d", f.mail.count(), before+1)
	}
	return resetTokenFrom(t, f.mail.last())
}

func TestRecovery_ForgotEmailsTheActiveAccountOnce(t *testing.T) {
	t.Parallel()
	f := newRecoveryFixture(t)
	f.activeAccount()
	if err := f.svc.Forgot(context.Background(), "  Ana@Example.TEST ", signupIP); err != nil {
		t.Fatal(err)
	}
	if f.mail.count() != 1 {
		t.Fatalf("sent %d emails, want 1", f.mail.count())
	}
	msg := f.mail.last()
	if msg.To != recoveryEmail || !strings.Contains(msg.Subject, "Restablece") {
		t.Fatalf("email to=%q subject=%q", msg.To, msg.Subject)
	}
	token := resetTokenFrom(t, msg)
	if open := f.store.open(recoveryUserID, domain.TokenResetPassword, f.now); len(open) != 1 || open[0] != domain.AccountTokenHash(token) {
		t.Fatalf("open reset tokens=%v, want the emailed one", open)
	}
	if got := f.audit.entries(); len(got) != 1 || got[0] != "password_reset_requested:"+recoveryUserID+":"+recoveryUserID {
		t.Fatalf("audit=%v", got)
	}
	if !domain.KnownAuditAction("password_reset_requested") ||
		domain.CategoryForAuditAction("password_reset_requested") != domain.AuditCategorySecurity {
		t.Fatal("password_reset_requested is not a security audit action")
	}
}

func TestRecovery_ForgotSendsNothingToOtherAccounts(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*memAccounts){
		"unknown": func(*memAccounts) {},
		"pending": func(m *memAccounts) {
			m.put(memAccount{id: "u-pen", email: recoveryEmail, passwordHash: "h:old", kind: domain.AccountOwner,
				state: domain.SignupPendingEmail})
		},
		"deactivated": func(m *memAccounts) {
			m.put(memAccount{id: "u-off", email: recoveryEmail, passwordHash: "h:old", kind: domain.AccountOwner})
		},
		"invited": func(m *memAccounts) {
			m.put(memAccount{id: "u-inv", email: recoveryEmail, passwordHash: "!invited", kind: domain.AccountWalker})
		},
	}
	for name, seed := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRecoveryFixture(t)
			seed(f.store)
			if err := f.svc.Forgot(context.Background(), recoveryEmail, signupIP); err != nil {
				t.Fatalf("err=%v, want nil", err)
			}
			if f.mail.count() != 0 {
				t.Fatalf("sent %d emails, want none", f.mail.count())
			}
			f.store.mu.Lock()
			tokens := len(f.store.tokens)
			f.store.mu.Unlock()
			if tokens != 0 || len(f.audit.entries()) != 0 {
				t.Fatalf("tokens=%d audit=%v, want nothing", tokens, f.audit.entries())
			}
		})
	}
}

func TestRecovery_ResetChangesPasswordRevokesSessionsAndNotifies(t *testing.T) {
	t.Parallel()
	f := newRecoveryFixture(t)
	f.activeAccount()
	token := f.forgot(t)
	if err := f.svc.Reset(context.Background(), token, recoveryPassword); err != nil {
		t.Fatal(err)
	}
	if got := f.account().passwordHash; got != "h:"+recoveryPassword {
		t.Fatalf("password hash=%q", got)
	}
	if !f.sessionsRevoked(recoveryUserID) {
		t.Fatal("refresh sessions not revoked")
	}
	notice := f.mail.last()
	if f.mail.count() != 2 || notice.To != recoveryEmail || !strings.Contains(notice.Subject, "contraseña") ||
		!strings.Contains(notice.Subject, "cambió") {
		t.Fatalf("emails=%d last to=%q subject=%q", f.mail.count(), notice.To, notice.Subject)
	}
	if strings.Contains(notice.Text, token) {
		t.Fatal("password changed notice carries the token")
	}
	got := f.audit.entries()
	if len(got) != 2 || got[1] != "password_reset:"+recoveryUserID+":"+recoveryUserID {
		t.Fatalf("audit=%v", got)
	}
	if domain.CategoryForAuditAction("password_reset") != domain.AuditCategorySecurity {
		t.Fatal("password_reset is not a security audit action")
	}
	// Single use.
	if err := f.svc.Reset(context.Background(), token, "Otra-Clave-Mas-Larga-1"); !errors.Is(err, domain.ErrAccountTokenInvalid) {
		t.Fatalf("reused token err=%v", err)
	}
	if got := f.account().passwordHash; got != "h:"+recoveryPassword {
		t.Fatalf("reused token changed the password to %q", got)
	}
}

func TestRecovery_ResetRejectsUnusableTokens(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("expired", func(t *testing.T) {
		t.Parallel()
		f := newRecoveryFixture(t)
		f.activeAccount()
		token := f.forgot(t)
		f.now = f.now.Add(time.Hour)
		if err := f.svc.Reset(ctx, token, recoveryPassword); !errors.Is(err, domain.ErrAccountTokenInvalid) {
			t.Fatalf("err=%v", err)
		}
		if f.account().passwordHash != "h:old" {
			t.Fatal("password changed")
		}
	})
	t.Run("verify purpose", func(t *testing.T) {
		t.Parallel()
		f := newRecoveryFixture(t)
		f.activeAccount()
		token, err := domain.NewAccountToken(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.store.IssueToken(ctx, recoveryUserID, domain.TokenVerifyEmail, domain.AccountTokenHash(token),
			f.now.Add(domain.VerifyEmailTTL), f.now); err != nil {
			t.Fatal(err)
		}
		if err := f.svc.Reset(ctx, token, recoveryPassword); !errors.Is(err, domain.ErrAccountTokenInvalid) {
			t.Fatalf("err=%v", err)
		}
		if f.account().passwordHash != "h:old" || len(f.store.open(recoveryUserID, domain.TokenVerifyEmail, f.now)) != 1 {
			t.Fatal("a verify token changed the password or was used")
		}
	})
	for name, token := range map[string]string{"malformed": "not a token", "unknown": strings.Repeat("A", 43)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRecoveryFixture(t)
			f.activeAccount()
			if err := f.svc.Reset(ctx, token, recoveryPassword); !errors.Is(err, domain.ErrAccountTokenInvalid) {
				t.Fatalf("err=%v", err)
			}
		})
	}
}

func TestRecovery_ResetWeakPasswordKeepsTheToken(t *testing.T) {
	t.Parallel()
	f := newRecoveryFixture(t)
	f.activeAccount()
	ctx := context.Background()
	token := f.forgot(t)
	for _, weak := range []string{"corta", "ana@example.test-es-mi-clave"} {
		if err := f.svc.Reset(ctx, token, weak); !errors.Is(err, domain.ErrWeakPassword) {
			t.Fatalf("Reset(%q) err=%v, want ErrWeakPassword", weak, err)
		}
	}
	if len(f.store.open(recoveryUserID, domain.TokenResetPassword, f.now)) != 1 {
		t.Fatal("a weak password used the token")
	}
	if f.account().passwordHash != "h:old" || f.sessionsRevoked(recoveryUserID) {
		t.Fatal("a weak password changed the account")
	}
	if err := f.svc.Reset(ctx, token, recoveryPassword); err != nil {
		t.Fatalf("token unusable after a weak attempt: %v", err)
	}
}

func TestRecovery_ResetFailsForAnAccountDeactivatedAfterTheRequest(t *testing.T) {
	t.Parallel()
	f := newRecoveryFixture(t)
	f.activeAccount()
	token := f.forgot(t)
	f.store.mu.Lock()
	f.store.byID(recoveryUserID).active = false
	f.store.mu.Unlock()
	if err := f.svc.Reset(context.Background(), token, recoveryPassword); !errors.Is(err, domain.ErrAccountTokenInvalid) {
		t.Fatalf("err=%v, want ErrAccountTokenInvalid", err)
	}
	if f.account().passwordHash != "h:old" || f.sessionsRevoked(recoveryUserID) || f.mail.count() != 1 {
		t.Fatal("a deactivated account was reset")
	}
}

func TestRecovery_SecondForgotRevokesTheFirstLink(t *testing.T) {
	t.Parallel()
	f := newRecoveryFixture(t)
	f.activeAccount()
	ctx := context.Background()
	first := f.forgot(t)
	second := f.forgot(t)
	if err := f.svc.Reset(ctx, first, recoveryPassword); !errors.Is(err, domain.ErrAccountTokenInvalid) {
		t.Fatalf("first link err=%v", err)
	}
	if err := f.svc.Reset(ctx, second, recoveryPassword); err != nil {
		t.Fatalf("second link err=%v", err)
	}
}

func TestRecovery_ForgotPerEmailLimitIsSilent(t *testing.T) {
	t.Parallel()
	f := newRecoveryFixture(t)
	f.activeAccount()
	ctx := context.Background()
	ips := []string{"203.0.113.1", "203.0.113.2", "203.0.113.3", "203.0.113.4"}
	for _, ip := range ips {
		if err := f.svc.Forgot(ctx, recoveryEmail, ip); err != nil {
			t.Fatalf("ip %s err=%v, want nil", ip, err)
		}
	}
	if f.mail.count() != 3 {
		t.Fatalf("sent %d emails, want 3 (per-email limit)", f.mail.count())
	}
}

func TestRecovery_ForgotPerIPLimitIs429(t *testing.T) {
	t.Parallel()
	f := newRecoveryFixture(t)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		if err := f.svc.Forgot(ctx, strings.Repeat("x", i+1)+"@example.test", signupIP); err != nil {
			t.Fatalf("attempt %d err=%v", i+1, err)
		}
	}
	err := f.svc.Forgot(ctx, "otro@example.test", signupIP)
	var limited *core.RateLimitedError
	if !errors.Is(err, core.ErrTooManyRequests) || !errors.As(err, &limited) || limited.RetryAfter <= 0 {
		t.Fatalf("err=%v, want a RateLimitedError", err)
	}
}

func TestRecovery_ForgotWithoutClientIPIsAnError(t *testing.T) {
	t.Parallel()
	f := newRecoveryFixture(t)
	f.activeAccount()
	err := f.svc.Forgot(context.Background(), recoveryEmail, " ")
	if err == nil || errors.Is(err, core.ErrTooManyRequests) || f.mail.count() != 0 {
		t.Fatalf("err=%v sent=%d, want a missing client IP error and nothing sent", err, f.mail.count())
	}
}

func TestRecovery_ForgotFailuresAfterTheStateAnswerNilAndLogNoSecrets(t *testing.T) {
	t.Parallel()
	for _, failure := range []signupFailure{failMailer, failStore, failRandom} {
		t.Run(string(failure), func(t *testing.T) {
			t.Parallel()
			f := newRecoveryFixture(t)
			f.activeAccount()
			limiter, err := ratelimit.NewMemory(ratelimit.Config{Scopes: ratelimit.AccountScopes(), MaxEntries: 100,
				Now: func() time.Time { return f.now }})
			if err != nil {
				t.Fatal(err)
			}
			var store ports.AccountTokenPort = f.store
			var mailer ports.Mailer = f.mail
			var random io.Reader = rand.Reader
			echo := &echoingMailer{}
			switch failure {
			case failMailer:
				mailer = echo
			case failStore:
				store = failingStore{f.store}
			case failRandom:
				random = failingReader{}
			}
			svc := f.build(store, mailer, limiter, random)
			if err := svc.Forgot(context.Background(), recoveryEmail, signupIP); err != nil {
				t.Fatalf("err=%v, want nil", err)
			}
			out := f.logs.String()
			if !strings.Contains(out, "forgot_password") {
				t.Fatalf("failure not logged: %q", out)
			}
			if strings.Contains(strings.ToLower(out), "ana") || strings.Contains(out, "@") ||
				strings.Contains(out, "550") || strings.Contains(out, "mailbox") {
				t.Fatalf("log leaks the email or the error text: %s", out)
			}
			echo.mu.Lock()
			defer echo.mu.Unlock()
			for _, e := range echo.attempts {
				if i := strings.Index(e.Text, "/restablecer/"); i >= 0 {
					if token := strings.Fields(e.Text[i+len("/restablecer/"):])[0]; strings.Contains(out, token) {
						t.Fatalf("log leaks the token: %s", out)
					}
				}
			}
		})
	}
}

func TestRecovery_ForgotErrorsBeforeTheStateAreReturned(t *testing.T) {
	t.Parallel()
	f := newRecoveryFixture(t)
	stateErr := errors.New("db down")
	svc := f.build(stateFailingStore{f.store, stateErr}, f.mail, &recordingLimiter{}, rand.Reader)
	if err := svc.Forgot(context.Background(), recoveryEmail, signupIP); !errors.Is(err, stateErr) {
		t.Fatalf("err=%v", err)
	}
}

func TestRecovery_ResetSucceedsWhenTheNoticeCannotBeSent(t *testing.T) {
	t.Parallel()
	f := newRecoveryFixture(t)
	f.activeAccount()
	token := f.forgot(t)
	f.mail.err = errors.New("550 mailbox unavailable <ana@example.test>")
	if err := f.svc.Reset(context.Background(), token, recoveryPassword); err != nil {
		t.Fatalf("err=%v, want nil", err)
	}
	if f.account().passwordHash != "h:"+recoveryPassword {
		t.Fatal("password not changed")
	}
	if out := f.logs.String(); !strings.Contains(out, "password_reset") || strings.Contains(out, "@") {
		t.Fatalf("log=%q, want the failure logged without the email", out)
	}
}

func TestRecovery_ResetStoreFailureIsReturned(t *testing.T) {
	t.Parallel()
	f := newRecoveryFixture(t)
	f.activeAccount()
	token := f.forgot(t)
	f.store.mu.Lock()
	f.store.resetErr = errors.New("db down")
	f.store.mu.Unlock()
	if err := f.svc.Reset(context.Background(), token, recoveryPassword); err == nil {
		t.Fatal("err=nil, want the store failure")
	}
	if f.mail.count() != 1 || len(f.audit.entries()) != 1 {
		t.Fatal("a failed reset was notified or audited")
	}
}

func TestRecovery_ResetRefusedByTheStoreForADeactivatedAccount(t *testing.T) {
	t.Parallel()
	f := newRecoveryFixture(t)
	f.activeAccount()
	token := f.forgot(t)
	// The deactivation lands after the service read the account as active.
	f.users.staleActive = true
	f.store.mu.Lock()
	f.store.byID(recoveryUserID).active = false
	f.store.mu.Unlock()
	if err := f.svc.Reset(context.Background(), token, recoveryPassword); !errors.Is(err, domain.ErrAccountTokenInvalid) {
		t.Fatalf("err=%v, want ErrAccountTokenInvalid", err)
	}
	if f.account().passwordHash != "h:old" || f.sessionsRevoked(recoveryUserID) || f.mail.count() != 1 ||
		len(f.store.open(recoveryUserID, domain.TokenResetPassword, f.now)) != 1 {
		t.Fatal("a refused reset changed the account, used the token or sent a notice")
	}
}

func TestLogin_PendingEmailWithTheRightPasswordIsNotVerified(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newRecoveryFixture(t)
	f.store.put(memAccount{id: "u-pen", name: "Ana", email: recoveryEmail, passwordHash: "h:" + recoveryPassword,
		kind: domain.AccountOwner, state: domain.SignupPendingEmail})
	cases := []struct {
		email, password string
		want            bool
	}{
		{recoveryEmail, recoveryPassword, true},
		{"ANA@Example.Test", recoveryPassword, true},
		{recoveryEmail, "Otra-Clave-Equivocada", false},
	}
	for _, c := range cases {
		got, err := f.svc.EmailNotVerified(ctx, c.email, c.password)
		if err != nil || got != c.want {
			t.Fatalf("EmailNotVerified(%q, %q) = %v, %v; want %v", c.email, c.password, got, err, c.want)
		}
	}
}

func TestLogin_EveryFailedLoginCostsOnePasswordCheckAndOneLookup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newRecoveryFixture(t)
	hashedAtStart := f.hasher.hashed
	f.store.put(memAccount{id: "u-pen", name: "Ana", email: recoveryEmail, passwordHash: "h:" + recoveryPassword,
		kind: domain.AccountOwner, state: domain.SignupPendingEmail})
	f.store.put(memAccount{id: "u-act", name: "Caro", email: "caro@example.test", passwordHash: "h:" + recoveryPassword,
		kind: domain.AccountOwner, active: true})
	f.store.put(memAccount{id: "u-off", name: "Beto", email: "beto@example.test", passwordHash: "h:" + recoveryPassword,
		kind: domain.AccountOwner})
	cases := []struct{ name, email, password string }{
		{"pending right", recoveryEmail, recoveryPassword},
		{"pending wrong", recoveryEmail, "Otra-Clave-Equivocada"},
		{"active", "caro@example.test", recoveryPassword},
		{"deactivated", "beto@example.test", recoveryPassword},
		{"unknown", "nadie@example.test", recoveryPassword},
	}
	var dummy string
	for _, c := range cases {
		f.hasher.mu.Lock()
		f.hasher.checked = nil
		f.hasher.mu.Unlock()
		f.store.mu.Lock()
		f.store.stateLookups, f.store.pendingLookups = 0, 0
		f.store.mu.Unlock()
		if _, err := f.svc.EmailNotVerified(ctx, c.email, c.password); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		f.hasher.mu.Lock()
		checked := append([]string(nil), f.hasher.checked...)
		f.hasher.mu.Unlock()
		f.store.mu.Lock()
		state, pending := f.store.stateLookups, f.store.pendingLookups
		f.store.mu.Unlock()
		if len(checked) != 1 || state != 0 || pending != 1 {
			t.Fatalf("%s: %d password checks, %d state and %d credential lookups; want 1, 0, 1",
				c.name, len(checked), state, pending)
		}
		if strings.HasPrefix(c.name, "pending") {
			if checked[0] != "h:"+recoveryPassword {
				t.Fatalf("%s: checked %q, want the account's hash", c.name, checked[0])
			}
			continue
		}
		// Any other account is checked against the dummy hash, never its own.
		if checked[0] == "h:"+recoveryPassword || checked[0] == "" || (dummy != "" && checked[0] != dummy) {
			t.Fatalf("%s: checked %q, want the one dummy hash", c.name, checked[0])
		}
		dummy = checked[0]
	}
	f.hasher.mu.Lock()
	defer f.hasher.mu.Unlock()
	if f.hasher.hashed != hashedAtStart {
		t.Fatalf("the dummy hash was computed per login (%d hashes), want once at construction", f.hasher.hashed-hashedAtStart)
	}
}

type pendingFailingStore struct {
	*memAccounts
	err error
}

func (s pendingFailingStore) PendingPasswordHash(context.Context, string) (string, bool, error) {
	return "", false, s.err
}

func TestLogin_PendingEmailLookupErrorIsReturned(t *testing.T) {
	t.Parallel()
	f := newRecoveryFixture(t)
	lookupErr := errors.New("db down")
	svc := f.build(pendingFailingStore{f.store, lookupErr}, f.mail, &recordingLimiter{}, rand.Reader)
	if _, err := svc.EmailNotVerified(context.Background(), recoveryEmail, recoveryPassword); !errors.Is(err, lookupErr) {
		t.Fatalf("err=%v", err)
	}
}

// For an active account the answer does only the limits and the state
// lookup, like for any other email; the link, its audit and the email happen
// in the background job.
func TestRecovery_ForgotRequestPathWritesNothing(t *testing.T) {
	t.Parallel()
	f := newRecoveryFixture(t)
	f.activeAccount()
	jobs := &heldJobs{}
	f.svc.WithJobs(jobs)
	if err := f.svc.Forgot(context.Background(), recoveryEmail, signupIP); err != nil {
		t.Fatal(err)
	}
	if len(f.store.tokens) != 0 || len(f.audit.entries()) != 0 || f.mail.count() != 0 || len(jobs.jobs) != 1 {
		t.Fatalf("request path wrote: tokens=%d audit=%v mails=%d jobs=%d",
			len(f.store.tokens), f.audit.entries(), f.mail.count(), len(jobs.jobs))
	}
	jobs.run(t)
	if len(f.store.open(recoveryUserID, domain.TokenResetPassword, f.now)) != 1 || f.mail.count() != 1 ||
		len(f.audit.entries()) != 1 {
		t.Fatalf("job: tokens=%d mails=%d audit=%v", len(f.store.tokens), f.mail.count(), f.audit.entries())
	}
	// Other emails enqueue nothing.
	if err := f.svc.Forgot(context.Background(), "nadie@example.test", signupIP); err != nil || len(jobs.jobs) != 0 {
		t.Fatalf("unknown email: err=%v jobs=%d", err, len(jobs.jobs))
	}
}

func TestRecovery_PasswordChangedNoticeIsSentInTheBackground(t *testing.T) {
	t.Parallel()
	f := newRecoveryFixture(t)
	f.activeAccount()
	if err := f.svc.Forgot(context.Background(), recoveryEmail, signupIP); err != nil {
		t.Fatal(err)
	}
	token := resetTokenFrom(t, f.mail.last())
	jobs := &heldJobs{}
	f.svc.WithJobs(jobs)
	if err := f.svc.Reset(context.Background(), token, "Una-Clave-Nueva-Larga"); err != nil {
		t.Fatal(err)
	}
	if f.mail.count() != 1 || len(jobs.jobs) != 1 {
		t.Fatalf("mails=%d jobs=%d, want the notice queued", f.mail.count(), len(jobs.jobs))
	}
	jobs.run(t)
	if f.mail.count() != 2 {
		t.Fatalf("mails=%d after the job", f.mail.count())
	}
}
