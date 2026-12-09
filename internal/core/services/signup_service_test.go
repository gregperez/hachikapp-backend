package services_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/core/services"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/ratelimit"
)

// memAccounts mirrors accounttokenstore: a self-registered account is an
// inactive user with signup state pending_email; a token works once, while
// unrevoked and unexpired, for its purpose only; verifying activates only a
// pending account and revokes its other verify links.
type memAccounts struct {
	mu       sync.Mutex
	accounts map[string]*memAccount // by lower-cased email
	tokens   []memAccountToken
	seq      int
	// Password recovery: sessions revoked by ResetPassword, an error it
	// fails with, and how many lookups each login check made.
	revokedSessions []string
	resetErr        error
	stateLookups    int
	pendingLookups  int
}

type memAccount struct {
	id, name, email, passwordHash string
	kind                          domain.AccountType
	professionalName, clinic      string
	active                        bool
	state                         domain.SignupState
	created                       time.Time
}

type memAccountToken struct {
	userID, hash string
	purpose      domain.AccountTokenPurpose
	expires      time.Time
	used         bool
	revoked      bool
}

func newMemAccounts() *memAccounts {
	return &memAccounts{accounts: map[string]*memAccount{}}
}

var _ ports.AccountTokenPort = (*memAccounts)(nil)

func (m *memAccounts) put(a memAccount) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.accounts[strings.ToLower(a.email)] = &a
}

func (m *memAccounts) byID(id string) *memAccount {
	for _, a := range m.accounts {
		if a.id == id {
			return a
		}
	}
	return nil
}

func (m *memAccounts) get(email string) (memAccount, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.accounts[strings.ToLower(email)]
	if !ok {
		return memAccount{}, false
	}
	return *a, true
}

// open returns the hashes of the usable tokens of userID for purpose.
func (m *memAccounts) open(userID string, purpose domain.AccountTokenPurpose, now time.Time) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, t := range m.tokens {
		if t.userID == userID && t.purpose == purpose && !t.used && !t.revoked && t.expires.After(now) {
			out = append(out, t.hash)
		}
	}
	return out
}

func (m *memAccounts) CreateSelfRegistered(_ context.Context, name, email, passwordHash string, kind domain.AccountType,
	professionalName, clinic, tokenHash string, expiresAt time.Time) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, taken := m.accounts[strings.ToLower(email)]; taken {
		return "", domain.ErrConflict
	}
	m.seq++
	id := fmt.Sprintf("ffffffff-0000-4000-8000-%012d", m.seq)
	m.accounts[strings.ToLower(email)] = &memAccount{
		id: id, name: name, email: email, passwordHash: passwordHash, kind: kind,
		professionalName: professionalName, clinic: clinic, state: domain.SignupPendingEmail,
		// The store stamps the creation time; the fake derives it from the link.
		created: expiresAt.Add(-domain.VerifyEmailTTL),
	}
	m.tokens = append(m.tokens, memAccountToken{userID: id, hash: tokenHash, purpose: domain.TokenVerifyEmail, expires: expiresAt})
	return id, nil
}

func (m *memAccounts) ReplacePendingSignup(_ context.Context, r ports.SignupReplacement) (ports.ReplacedSignup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := ports.ReplacedSignup{UserID: r.UserID}
	a := m.byID(r.UserID)
	if a == nil || a.state != domain.SignupPendingEmail || a.active {
		return out, nil
	}
	out.Replaced = true
	if a.created.Before(r.StaleBefore) {
		delete(m.accounts, strings.ToLower(a.email))
		m.seq++
		id := fmt.Sprintf("ffffffff-0000-4000-8000-%012d", m.seq)
		m.accounts[strings.ToLower(a.email)] = &memAccount{
			id: id, name: r.Name, email: a.email, passwordHash: r.PasswordHash, kind: r.AccountType,
			professionalName: r.ProfessionalName, clinic: r.Clinic, state: domain.SignupPendingEmail,
			created: r.Now,
		}
		for i := range m.tokens {
			if m.tokens[i].userID == a.id {
				m.tokens[i].revoked = true
			}
		}
		m.tokens = append(m.tokens, memAccountToken{userID: id, hash: r.TokenHash, purpose: domain.TokenVerifyEmail, expires: r.ExpiresAt})
		out.UserID, out.Recreated, out.TokenIssued = id, true, true
		return out, nil
	}
	a.name, a.passwordHash, a.kind = r.Name, r.PasswordHash, r.AccountType
	a.professionalName, a.clinic = r.ProfessionalName, r.Clinic
	if r.IssueToken {
		for i := range m.tokens {
			t := &m.tokens[i]
			if t.userID == a.id && t.purpose == domain.TokenVerifyEmail && !t.used {
				t.revoked = true
			}
		}
		m.tokens = append(m.tokens, memAccountToken{userID: a.id, hash: r.TokenHash, purpose: domain.TokenVerifyEmail, expires: r.ExpiresAt})
		out.TokenIssued = true
	}
	return out, nil
}

func (m *memAccounts) IssueToken(_ context.Context, userID string, purpose domain.AccountTokenPurpose, tokenHash string, expiresAt, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.byID(userID) == nil {
		return domain.ErrNotFound
	}
	m.revokeLocked(userID, purpose)
	m.tokens = append(m.tokens, memAccountToken{userID: userID, hash: tokenHash, purpose: purpose, expires: expiresAt})
	return nil
}

func (m *memAccounts) revokeLocked(userID string, purpose domain.AccountTokenPurpose) {
	for i := range m.tokens {
		if m.tokens[i].userID == userID && m.tokens[i].purpose == purpose && !m.tokens[i].used {
			m.tokens[i].revoked = true
		}
	}
}

func (m *memAccounts) validLocked(purpose domain.AccountTokenPurpose, hash string, now time.Time) int {
	for i, t := range m.tokens {
		if t.hash == hash && t.purpose == purpose && !t.used && !t.revoked && t.expires.After(now) {
			return i
		}
	}
	return -1
}

func (m *memAccounts) Consume(_ context.Context, purpose domain.AccountTokenPurpose, hash string, now time.Time) (domain.AccountToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.validLocked(purpose, hash, now)
	if i < 0 {
		return domain.AccountToken{}, domain.ErrAccountTokenInvalid
	}
	m.tokens[i].used = true
	return domain.AccountToken{UserID: m.tokens[i].userID, Purpose: purpose, ExpiresAt: m.tokens[i].expires}, nil
}

func (m *memAccounts) FindValid(_ context.Context, purpose domain.AccountTokenPurpose, hash string, now time.Time) (domain.AccountToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.validLocked(purpose, hash, now)
	if i < 0 {
		return domain.AccountToken{}, domain.ErrAccountTokenInvalid
	}
	return domain.AccountToken{UserID: m.tokens[i].userID, Purpose: purpose, ExpiresAt: m.tokens[i].expires}, nil
}

func (m *memAccounts) ResetPassword(_ context.Context, hash, passwordHash string, now time.Time) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.resetErr != nil {
		return "", m.resetErr
	}
	i := m.validLocked(domain.TokenResetPassword, hash, now)
	if i < 0 {
		return "", domain.ErrAccountTokenInvalid
	}
	a := m.byID(m.tokens[i].userID)
	if a == nil || !a.active {
		return "", domain.ErrAccountTokenInvalid
	}
	m.tokens[i].used = true
	a.passwordHash = passwordHash
	m.revokedSessions = append(m.revokedSessions, a.id)
	return a.id, nil
}

func (m *memAccounts) PendingPasswordHash(_ context.Context, email string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pendingLookups++
	a, ok := m.accounts[strings.ToLower(email)]
	if !ok || a.active || a.state != domain.SignupPendingEmail {
		return "", false, nil
	}
	return a.passwordHash, true, nil
}

func (m *memAccounts) ActivateVerified(_ context.Context, userID string, _ time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.byID(userID)
	if a == nil || a.state != domain.SignupPendingEmail {
		return false, nil
	}
	a.active, a.state = true, domain.SignupVerified
	return true, nil
}

func (m *memAccounts) VerifyEmail(_ context.Context, hash string, now time.Time) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.validLocked(domain.TokenVerifyEmail, hash, now)
	if i < 0 {
		return "", false, domain.ErrAccountTokenInvalid
	}
	a := m.byID(m.tokens[i].userID)
	if a == nil || a.state != domain.SignupPendingEmail {
		return "", false, domain.ErrAccountTokenInvalid
	}
	m.tokens[i].used = true
	a.active, a.state = true, domain.SignupVerified
	m.revokeLocked(a.id, domain.TokenVerifyEmail)
	return a.id, true, nil
}

func (m *memAccounts) ClearPendingSignup(_ context.Context, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a := m.byID(userID); a != nil && a.state == domain.SignupPendingEmail {
		a.state = ""
	}
	m.revokeLocked(userID, domain.TokenVerifyEmail)
	m.revokeLocked(userID, domain.TokenResetPassword)
	return nil
}

func (m *memAccounts) SetPassword(_ context.Context, userID, passwordHash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.byID(userID)
	if a == nil {
		return domain.ErrNotFound
	}
	a.passwordHash = passwordHash
	return nil
}

func (m *memAccounts) StateOf(_ context.Context, email string) (ports.AccountState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stateLookups++
	a, ok := m.accounts[strings.ToLower(email)]
	if !ok {
		return ports.AccountState{}, nil
	}
	return ports.AccountState{
		UserID: a.id, Exists: true, Active: a.active,
		PendingEmail: a.state == domain.SignupPendingEmail && !a.active, Type: a.kind,
	}, nil
}

const (
	signupBaseURL  = "https://app.example"
	signupPassword = "Huellas-Felices-2026"
	signupIP       = "203.0.113.7"
)

type signupFixture struct {
	svc     *services.SignupService
	store   *memAccounts
	mail    *memMailer
	audit   *memAudit
	limiter *ratelimit.Memory
	now     time.Time
}

func newSignupFixture(t *testing.T, enabled bool) *signupFixture {
	t.Helper()
	f := &signupFixture{store: newMemAccounts(), mail: &memMailer{}, audit: &memAudit{},
		now: time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)}
	limiter, err := ratelimit.NewMemory(ratelimit.Config{
		Scopes:     ratelimit.AccountScopes(),
		MaxEntries: 1000,
		Now:        func() time.Time { return f.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	f.limiter = limiter
	f.svc = services.NewSignupService(f.store, f.mail, passwordValidation{}, nil, limiter, f.audit,
		[]byte("test-pepper"), signupBaseURL, enabled, rand.Reader).
		WithClock(func() time.Time { return f.now })
	return f
}

func ownerSignup(email string) services.SignupInput {
	return services.SignupInput{Name: "Ana Pérez", Email: email, Password: signupPassword,
		AccountType: domain.AccountOwner, IP: signupIP}
}

// verifyTokenFrom extracts the token of the verification link in an email.
func verifyTokenFrom(t *testing.T, e domain.Email) string {
	t.Helper()
	const marker = signupBaseURL + "/verificar/"
	i := strings.Index(e.Text, marker)
	if i < 0 {
		t.Fatalf("no verification link in %q", e.Text)
	}
	return strings.Fields(e.Text[i+len(marker):])[0]
}

func (m *memMailer) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sent)
}

func (a *memAudit) entries() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.logs...)
}

func TestSignup_NewAccountIsPendingAndGetsOneVerifyEmail(t *testing.T) {
	t.Parallel()
	cases := []services.SignupInput{
		ownerSignup("  Ana@Example.TEST "),
		{Name: "Dra. Vera", Email: "ana@example.test", Password: signupPassword, AccountType: domain.AccountVet,
			ProfessionalName: " Dra. Vera Ruiz ", Clinic: " Clínica Sur ", IP: signupIP},
		{Name: "Pablo", Email: "ana@example.test", Password: signupPassword, AccountType: domain.AccountWalker, IP: signupIP},
	}
	for _, in := range cases {
		t.Run(string(in.AccountType), func(t *testing.T) {
			t.Parallel()
			f := newSignupFixture(t, true)
			ctx := context.Background()
			if err := f.svc.Signup(ctx, in); err != nil {
				t.Fatal(err)
			}
			acc, ok := f.store.get("ana@example.test")
			if !ok || acc.active || acc.state != domain.SignupPendingEmail || acc.kind != in.AccountType {
				t.Fatalf("account=%+v ok=%v", acc, ok)
			}
			if acc.email != "ana@example.test" || acc.passwordHash != "new:"+signupPassword {
				t.Fatalf("email=%q hash=%q", acc.email, acc.passwordHash)
			}
			if in.AccountType == domain.AccountVet && (acc.professionalName != "Dra. Vera Ruiz" || acc.clinic != "Clínica Sur") {
				t.Fatalf("vet data=%q/%q", acc.professionalName, acc.clinic)
			}
			if f.mail.count() != 1 {
				t.Fatalf("sent %d emails, want 1", f.mail.count())
			}
			mail := f.mail.last()
			if mail.To != "ana@example.test" {
				t.Fatalf("to=%q", mail.To)
			}
			token := verifyTokenFrom(t, mail)
			if !domain.ValidAccountTokenFormat(token) {
				t.Fatalf("token %q is not 32 random bytes", token)
			}
			if strings.Contains(mail.Subject, token) {
				t.Fatal("token in subject")
			}
			// Only the hash is stored.
			open := f.store.open(acc.id, domain.TokenVerifyEmail, f.now)
			if len(open) != 1 || open[0] != domain.AccountTokenHash(token) || open[0] == token {
				t.Fatalf("open tokens=%v", open)
			}
			for _, entry := range f.audit.entries() {
				if strings.Contains(entry, token) {
					t.Fatal("token in audit")
				}
			}
			if got := f.audit.entries(); len(got) != 1 || got[0] != "signup:"+acc.id+":"+acc.id {
				t.Fatalf("audit=%v", got)
			}
		})
	}
}

func TestSignup_ValidationErrors(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 121)
	cases := map[string]struct {
		mutate func(*services.SignupInput)
		want   error
	}{
		"vet without professional name": {func(in *services.SignupInput) {
			in.AccountType, in.Clinic = domain.AccountVet, "Clínica Sur"
		}, domain.ErrInvalidProfile},
		"vet without clinic": {func(in *services.SignupInput) {
			in.AccountType, in.ProfessionalName = domain.AccountVet, "Dra. Vera"
		}, domain.ErrInvalidProfile},
		"vet clinic too long": {func(in *services.SignupInput) {
			in.AccountType, in.ProfessionalName, in.Clinic = domain.AccountVet, "Dra. Vera", long
		}, domain.ErrInvalidProfile},
		"admin type":       {func(in *services.SignupInput) { in.AccountType = "admin" }, domain.ErrInvalidProfile},
		"empty type":       {func(in *services.SignupInput) { in.AccountType = "" }, domain.ErrInvalidProfile},
		"blank name":       {func(in *services.SignupInput) { in.Name = "  " }, domain.ErrInvalidProfile},
		"name too long":    {func(in *services.SignupInput) { in.Name = long }, domain.ErrInvalidProfile},
		"invalid email":    {func(in *services.SignupInput) { in.Email = "no-at-sign" }, domain.ErrInvalidProfile},
		"email with space": {func(in *services.SignupInput) { in.Email = "ana perez@example.test" }, domain.ErrInvalidProfile},
		"email with tab":   {func(in *services.SignupInput) { in.Email = "ana\t@example.test" }, domain.ErrInvalidProfile},
		"email with NUL":   {func(in *services.SignupInput) { in.Email = "ana\x00@example.test" }, domain.ErrInvalidProfile},
		"email with CRLF":  {func(in *services.SignupInput) { in.Email = "ana@example.test\r\nBcc: x@example.test" }, domain.ErrInvalidProfile},
		"email with NBSP":  {func(in *services.SignupInput) { in.Email = "ana\u00a0@example.test" }, domain.ErrInvalidProfile},
		"short password":   {func(in *services.SignupInput) { in.Password = "corta" }, domain.ErrWeakPassword},
		"password w/ name": {func(in *services.SignupInput) { in.Password = "ana-perez-mascotas-2026" }, domain.ErrWeakPassword},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newSignupFixture(t, true)
			in := ownerSignup("ana@example.test")
			tc.mutate(&in)
			if err := f.svc.Signup(context.Background(), in); !errors.Is(err, tc.want) {
				t.Fatalf("err=%v, want %v", err, tc.want)
			}
			if _, ok := f.store.get("ana@example.test"); ok || f.mail.count() != 0 {
				t.Fatalf("account created or email sent (%d)", f.mail.count())
			}
		})
	}
}

func TestSignup_ActiveEmailGetsAccountExistsNotice(t *testing.T) {
	t.Parallel()
	f := newSignupFixture(t, true)
	f.store.put(memAccount{id: "u-active", name: "Ana", email: "Ana@Example.test", kind: domain.AccountOwner, active: true})
	if err := f.svc.Signup(context.Background(), ownerSignup("ana@example.test")); err != nil {
		t.Fatal(err)
	}
	if acc, _ := f.store.get("ana@example.test"); acc.id != "u-active" || acc.passwordHash != "" {
		t.Fatalf("account changed: %+v", acc)
	}
	if f.mail.count() != 1 {
		t.Fatalf("sent %d emails, want 1", f.mail.count())
	}
	mail := f.mail.last()
	if mail.To != "ana@example.test" || !strings.Contains(mail.Text, signupBaseURL+"/olvide-contrasena") {
		t.Fatalf("email=%+v", mail)
	}
	if strings.Contains(mail.Text, "/verificar/") {
		t.Fatal("account exists notice carries a verification link")
	}
	if len(f.store.open("u-active", domain.TokenVerifyEmail, f.now)) != 0 {
		t.Fatal("token issued for an active account")
	}
}

func TestSignup_PendingEmailIsTakenOverByTheNewSignup(t *testing.T) {
	t.Parallel()
	f := newSignupFixture(t, true)
	ctx := context.Background()
	if err := f.svc.Signup(ctx, ownerSignup("ana@example.test")); err != nil {
		t.Fatal(err)
	}
	first := verifyTokenFrom(t, f.mail.last())
	acc, _ := f.store.get("ana@example.test")

	// Within the cooldown: the data is replaced, nothing is sent and the
	// open link now verifies the new data.
	vet := services.SignupInput{Name: "Dra. Vera", Email: "ana@example.test", Password: "Otra-Clave-Larga-2026",
		AccountType: domain.AccountVet, ProfessionalName: "Dra. Vera Ruiz", Clinic: "Clínica Sur", IP: signupIP}
	if err := f.svc.Signup(ctx, vet); err != nil {
		t.Fatal(err)
	}
	if f.mail.count() != 1 {
		t.Fatalf("sent %d emails within the cooldown, want 1", f.mail.count())
	}
	got, _ := f.store.get("ana@example.test")
	if got.id != acc.id || got.name != "Dra. Vera" || got.passwordHash != "new:Otra-Clave-Larga-2026" ||
		got.kind != domain.AccountVet || got.professionalName != "Dra. Vera Ruiz" || got.clinic != "Clínica Sur" {
		t.Fatalf("pending account not taken over: %+v", got)
	}
	if open := f.store.open(acc.id, domain.TokenVerifyEmail, f.now); len(open) != 1 || open[0] != domain.AccountTokenHash(first) {
		t.Fatalf("open tokens=%v, want the first link kept", open)
	}

	// After the cooldown: replaced again and a new link replaces the old one.
	f.now = f.now.Add(61 * time.Second)
	if err := f.svc.Signup(ctx, ownerSignup("ana@example.test")); err != nil {
		t.Fatal(err)
	}
	if f.mail.count() != 2 {
		t.Fatalf("sent %d emails, want 2", f.mail.count())
	}
	second := verifyTokenFrom(t, f.mail.last())
	open := f.store.open(acc.id, domain.TokenVerifyEmail, f.now)
	if second == first || len(open) != 1 || open[0] != domain.AccountTokenHash(second) {
		t.Fatalf("open tokens=%v", open)
	}
	if err := f.svc.VerifyEmail(ctx, first); !errors.Is(err, domain.ErrAccountTokenInvalid) {
		t.Fatalf("previous token err=%v", err)
	}
	if again, _ := f.store.get("ana@example.test"); again.id != acc.id || again.kind != domain.AccountOwner ||
		again.professionalName != "" || again.passwordHash != "new:"+signupPassword {
		t.Fatalf("pending account=%+v", again)
	}
}

func TestSignup_StalePendingAccountIsRecreated(t *testing.T) {
	t.Parallel()
	f := newSignupFixture(t, true)
	ctx := context.Background()
	f.store.put(memAccount{id: "u-old", name: "Old", email: "ana@example.test", passwordHash: "old", kind: domain.AccountWalker,
		state: domain.SignupPendingEmail, created: f.now.Add(-domain.PendingSignupMaxAge - time.Hour)})
	f.store.tokens = append(f.store.tokens, memAccountToken{userID: "u-old", hash: "old-link", purpose: domain.TokenVerifyEmail, expires: f.now.Add(time.Hour)})
	if err := f.svc.Signup(ctx, ownerSignup("ana@example.test")); err != nil {
		t.Fatal(err)
	}
	got, _ := f.store.get("ana@example.test")
	if got.id == "u-old" || got.kind != domain.AccountOwner || got.passwordHash != "new:"+signupPassword {
		t.Fatalf("stale account not recreated: %+v", got)
	}
	if f.mail.count() != 1 {
		t.Fatalf("sent %d emails, want the new link", f.mail.count())
	}
	if err := f.svc.VerifyEmail(ctx, verifyTokenFrom(t, f.mail.last())); err != nil {
		t.Fatal(err)
	}
	if len(f.store.open("u-old", domain.TokenVerifyEmail, f.now)) != 0 {
		t.Fatal("stale link still open")
	}
}

func TestSignup_ActiveAccountIsNeverTakenOver(t *testing.T) {
	t.Parallel()
	f := newSignupFixture(t, true)
	before := memAccount{id: "u-act", name: "Ana", email: "ana@example.test", passwordHash: "mine", kind: domain.AccountOwner,
		active: true, created: f.now.Add(-30 * 24 * time.Hour)}
	f.store.put(before)
	in := ownerSignup("ana@example.test")
	in.AccountType, in.ProfessionalName, in.Clinic = domain.AccountVet, "X", "Y"
	if err := f.svc.Signup(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.store.get("ana@example.test"); got != before {
		t.Fatalf("active account changed: %+v", got)
	}
	if f.mail.count() != 1 || strings.Contains(f.mail.last().Text, "/verificar/") {
		t.Fatal("active account did not get only the account-exists notice")
	}
}

func TestSignup_InactiveForeignAccountsGetNothing(t *testing.T) {
	t.Parallel()
	cases := map[string]memAccount{
		"invited walker not accepted": {id: "u-inv", email: "ana@example.test", kind: domain.AccountWalker},
		"admin deactivated":           {id: "u-off", email: "ana@example.test", kind: domain.AccountOwner},
		"deactivated after signup":    {id: "u-clr", email: "ana@example.test", kind: domain.AccountVet},
	}
	for name, acc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newSignupFixture(t, true)
			f.store.put(acc)
			if err := f.svc.Signup(context.Background(), ownerSignup("ana@example.test")); err != nil {
				t.Fatal(err)
			}
			if f.mail.count() != 0 {
				t.Fatalf("sent %d emails", f.mail.count())
			}
			if err := f.svc.ResendVerification(context.Background(), "ana@example.test"); err != nil {
				t.Fatal(err)
			}
			if f.mail.count() != 0 || len(f.store.open(acc.id, domain.TokenVerifyEmail, f.now)) != 0 {
				t.Fatal("resend reached an inactive foreign account")
			}
		})
	}
}

func TestSignup_PerEmailLimitIsSilent(t *testing.T) {
	t.Parallel()
	f := newSignupFixture(t, true)
	f.store.put(memAccount{id: "u-active", email: "ana@example.test", kind: domain.AccountOwner, active: true})
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		in := ownerSignup("Ana@Example.test")
		in.IP = fmt.Sprintf("198.51.100.%d", i)
		if err := f.svc.Signup(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	sent := f.mail.count()
	if sent != 3 {
		t.Fatalf("sent %d emails before the limit, want 3", sent)
	}
	in := ownerSignup("ana@example.test")
	in.IP = "198.51.100.200"
	if err := f.svc.Signup(ctx, in); err != nil {
		t.Fatalf("per-email limit err=%v, want nil", err)
	}
	if f.mail.count() != sent {
		t.Fatal("email sent over the per-email limit")
	}
}

func TestSignup_PerEmailLimitKeyIsNotTheEmail(t *testing.T) {
	t.Parallel()
	limiter := &recordingLimiter{}
	svc := services.NewSignupService(newMemAccounts(), &memMailer{}, passwordValidation{}, nil, limiter, &memAudit{},
		[]byte("test-pepper"), signupBaseURL, true, rand.Reader)
	if err := svc.Signup(context.Background(), ownerSignup("Ana@Example.test")); err != nil {
		t.Fatal(err)
	}
	if err := svc.ResendVerification(context.Background(), "ana@example.TEST"); err != nil {
		t.Fatal(err)
	}
	keys := map[ports.LoginLimitScope]string{}
	for _, c := range limiter.calls {
		if strings.Contains(strings.ToLower(c.key), "ana") || strings.Contains(c.key, signupIP) {
			t.Fatalf("raw value in limiter key %q", c.key)
		}
		keys[c.scope] = c.key
	}
	if keys[ports.SignupEmailLimit] == "" || keys[ports.SignupEmailLimit] != keys[ports.ResendEmailLimit] {
		t.Fatalf("per-email keys=%v, want the same hash of the lower-cased email", keys)
	}
}

func TestSignup_IPLimitIsTooManyRequests(t *testing.T) {
	t.Parallel()
	f := newSignupFixture(t, true)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		if err := f.svc.Signup(ctx, ownerSignup(fmt.Sprintf("u%d@example.test", i))); err != nil {
			t.Fatal(err)
		}
	}
	err := f.svc.Signup(ctx, ownerSignup("u9@example.test"))
	if !errors.Is(err, core.ErrTooManyRequests) {
		t.Fatalf("err=%v, want ErrTooManyRequests", err)
	}
	var limited *core.RateLimitedError
	if !errors.As(err, &limited) || limited.RetryAfter <= 0 {
		t.Fatalf("err=%#v, want a retry delay", err)
	}
	if _, ok := f.store.get("u9@example.test"); ok {
		t.Fatal("account created over the IP limit")
	}
}

func TestSignup_DisabledAnswersSignupDisabled(t *testing.T) {
	t.Parallel()
	f := newSignupFixture(t, false)
	ctx := context.Background()
	if err := f.svc.Signup(ctx, ownerSignup("ana@example.test")); !errors.Is(err, core.ErrSignupDisabled) {
		t.Fatalf("signup err=%v", err)
	}
	if err := f.svc.VerifyEmail(ctx, "x"); !errors.Is(err, core.ErrSignupDisabled) {
		t.Fatalf("verify err=%v", err)
	}
	if err := f.svc.ResendVerification(ctx, "ana@example.test"); !errors.Is(err, core.ErrSignupDisabled) {
		t.Fatalf("resend err=%v", err)
	}
	if _, ok := f.store.get("ana@example.test"); ok || f.mail.count() != 0 {
		t.Fatal("disabled signup did something")
	}
}

func TestVerifyEmail_ActivatesOnceAndAudits(t *testing.T) {
	t.Parallel()
	f := newSignupFixture(t, true)
	ctx := context.Background()
	if err := f.svc.Signup(ctx, ownerSignup("ana@example.test")); err != nil {
		t.Fatal(err)
	}
	token := verifyTokenFrom(t, f.mail.last())
	if err := f.svc.VerifyEmail(ctx, token); err != nil {
		t.Fatal(err)
	}
	acc, _ := f.store.get("ana@example.test")
	if !acc.active || acc.state != domain.SignupVerified {
		t.Fatalf("account=%+v", acc)
	}
	audit := f.audit.entries()
	if audit[len(audit)-1] != "email_verified:"+acc.id+":"+acc.id {
		t.Fatalf("audit=%v", audit)
	}
	if err := f.svc.VerifyEmail(ctx, token); !errors.Is(err, domain.ErrAccountTokenInvalid) {
		t.Fatalf("reuse err=%v", err)
	}
	if len(f.audit.entries()) != len(audit) {
		t.Fatal("failed verification audited as success")
	}
}

func TestVerifyEmail_RejectsExpiredWrongPurposeAndMalformed(t *testing.T) {
	t.Parallel()
	f := newSignupFixture(t, true)
	ctx := context.Background()
	if err := f.svc.Signup(ctx, ownerSignup("ana@example.test")); err != nil {
		t.Fatal(err)
	}
	token := verifyTokenFrom(t, f.mail.last())
	acc, _ := f.store.get("ana@example.test")

	// A reset token never verifies an email.
	reset, err := domain.NewAccountToken(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.IssueToken(ctx, acc.id, domain.TokenResetPassword, domain.AccountTokenHash(reset), f.now.Add(time.Hour), f.now); err != nil {
		t.Fatal(err)
	}
	for name, tok := range map[string]string{"wrong purpose": reset, "malformed": "not-a-token", "empty": ""} {
		if err := f.svc.VerifyEmail(ctx, tok); !errors.Is(err, domain.ErrAccountTokenInvalid) {
			t.Fatalf("%s err=%v", name, err)
		}
	}

	f.now = f.now.Add(domain.VerifyEmailTTL + time.Second)
	if err := f.svc.VerifyEmail(ctx, token); !errors.Is(err, domain.ErrAccountTokenInvalid) {
		t.Fatalf("expired err=%v", err)
	}
	if acc, _ := f.store.get("ana@example.test"); acc.active {
		t.Fatal("activated by an invalid token")
	}
}

func TestVerifyEmail_NeverActivatesAdminDeactivatedAccount(t *testing.T) {
	t.Parallel()
	f := newSignupFixture(t, true)
	ctx := context.Background()
	if err := f.svc.Signup(ctx, ownerSignup("ana@example.test")); err != nil {
		t.Fatal(err)
	}
	token := verifyTokenFrom(t, f.mail.last())
	acc, _ := f.store.get("ana@example.test")
	// The administrator deactivates the pending account (R5 hook); the store
	// keeps the old link usable to prove the service relies on the account state.
	f.store.mu.Lock()
	f.store.accounts["ana@example.test"].state = ""
	f.store.mu.Unlock()
	if err := f.svc.VerifyEmail(ctx, token); !errors.Is(err, domain.ErrAccountTokenInvalid) {
		t.Fatalf("err=%v", err)
	}
	if again, _ := f.store.get("ana@example.test"); again.active {
		t.Fatal("admin-deactivated account reactivated")
	}
	if got := f.audit.entries(); len(got) != 1 || !strings.HasPrefix(got[0], "signup:"+acc.id) {
		t.Fatalf("audit=%v", got)
	}
}

func TestResendVerification_AlwaysNil(t *testing.T) {
	t.Parallel()
	f := newSignupFixture(t, true)
	ctx := context.Background()
	f.store.put(memAccount{id: "u-active", email: "act@example.test", kind: domain.AccountOwner, active: true})

	for _, email := range []string{"nobody@example.test", "act@example.test", "", "not-an-email", "ana @example.test", "ana\x00@example.test"} {
		if err := f.svc.ResendVerification(ctx, email); err != nil {
			t.Fatalf("%q err=%v", email, err)
		}
	}
	if f.mail.count() != 0 {
		t.Fatalf("sent %d emails to accounts without a pending verification", f.mail.count())
	}

	if err := f.svc.Signup(ctx, ownerSignup("ana@example.test")); err != nil {
		t.Fatal(err)
	}
	first := verifyTokenFrom(t, f.mail.last())
	// Cooldown shared with signup: an immediate resend sends nothing.
	if err := f.svc.ResendVerification(ctx, " ANA@example.test "); err != nil || f.mail.count() != 1 {
		t.Fatalf("err=%v sent=%d within the cooldown", err, f.mail.count())
	}
	f.now = f.now.Add(61 * time.Second)
	if err := f.svc.ResendVerification(ctx, " ANA@example.test "); err != nil {
		t.Fatal(err)
	}
	if f.mail.count() != 2 || f.mail.last().To != "ana@example.test" {
		t.Fatalf("sent=%d last=%+v", f.mail.count(), f.mail.last())
	}
	second := verifyTokenFrom(t, f.mail.last())
	if err := f.svc.VerifyEmail(ctx, first); !errors.Is(err, domain.ErrAccountTokenInvalid) {
		t.Fatalf("previous token err=%v", err)
	}
	if err := f.svc.VerifyEmail(ctx, second); err != nil {
		t.Fatal(err)
	}

	// Per-email limit (3/hour) is silent too.
	g := newSignupFixture(t, true)
	if err := g.svc.Signup(ctx, ownerSignup("ana@example.test")); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		g.now = g.now.Add(2 * time.Minute)
		if err := g.svc.ResendVerification(ctx, "ana@example.test"); err != nil {
			t.Fatal(err)
		}
	}
	if g.mail.count() != 1+3 {
		t.Fatalf("sent %d emails, want 4 (signup + 3 resends)", g.mail.count())
	}
}

// signupFailure breaks one step that runs after the account state is known.
type signupFailure string

const (
	failMailer   signupFailure = "mailer"
	failStore    signupFailure = "store"
	failCooldown signupFailure = "cooldown limiter"
	failRandom   signupFailure = "token randomness"
)

// echoingMailer fails like an SMTP server that echoes the recipient, and
// keeps what it was asked to send.
type echoingMailer struct {
	mu       sync.Mutex
	attempts []domain.Email
}

func (m *echoingMailer) Send(_ context.Context, e domain.Email) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.attempts = append(m.attempts, e)
	return fmt.Errorf("550 mailbox unavailable <%s>", e.To)
}

// failingStore fails the writes of the signup flow.
type failingStore struct{ *memAccounts }

func (failingStore) CreateSelfRegistered(context.Context, string, string, string, domain.AccountType,
	string, string, string, time.Time) (string, error) {
	return "", errors.New("store down: insert ana@example.test")
}

func (failingStore) ReplacePendingSignup(context.Context, ports.SignupReplacement) (ports.ReplacedSignup, error) {
	return ports.ReplacedSignup{}, errors.New("store down: replace ana@example.test")
}

func (failingStore) IssueToken(context.Context, string, domain.AccountTokenPurpose, string, time.Time, time.Time) error {
	return errors.New("store down: issue token")
}

// cooldownFailingLimiter fails only the cooldown, which runs after the state is known.
type cooldownFailingLimiter struct{ ports.LoginLimiter }

func (l cooldownFailingLimiter) Allow(ctx context.Context, scope ports.LoginLimitScope, key string) (ports.LoginLimitResult, error) {
	if scope == ports.VerifyResendCooldown {
		return ports.LoginLimitResult{}, errors.New("limiter down")
	}
	return l.LoginLimiter.Allow(ctx, scope, key)
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("entropy down") }

func TestSignup_FailuresAfterTheStateAnswerNilAndLogNoSecrets(t *testing.T) {
	t.Parallel()
	const email = "ana@example.test"
	states := map[string]func(*memAccounts){
		"new": func(*memAccounts) {},
		"active": func(m *memAccounts) {
			m.put(memAccount{id: "u-act", email: email, kind: domain.AccountOwner, active: true})
		},
		"pending": func(m *memAccounts) {
			m.put(memAccount{id: "u-pen", email: email, kind: domain.AccountOwner, state: domain.SignupPendingEmail})
		},
		"inactive foreign": func(m *memAccounts) { m.put(memAccount{id: "u-off", email: email, kind: domain.AccountWalker}) },
	}
	for _, failure := range []signupFailure{failMailer, failStore, failCooldown, failRandom} {
		for stateName, seed := range states {
			t.Run(string(failure)+"/"+stateName, func(t *testing.T) {
				t.Parallel()
				now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
				mem := newMemAccounts()
				seed(mem)
				var store ports.AccountTokenPort = mem
				var mailer ports.Mailer = &memMailer{}
				echo := &echoingMailer{}
				var random io.Reader = rand.Reader
				limiter, err := ratelimit.NewMemory(ratelimit.Config{Scopes: ratelimit.AccountScopes(), MaxEntries: 100,
					Now: func() time.Time { return now }})
				if err != nil {
					t.Fatal(err)
				}
				var lim ports.LoginLimiter = limiter
				switch failure {
				case failMailer:
					mailer = echo
				case failStore:
					store = failingStore{mem}
				case failCooldown:
					lim = cooldownFailingLimiter{limiter}
				case failRandom:
					random = failingReader{}
				}
				var logs bytes.Buffer
				svc := services.NewSignupService(store, mailer, passwordValidation{}, nil, lim, &memAudit{},
					[]byte("test-pepper"), signupBaseURL, true, random).
					WithClock(func() time.Time { return now }).
					WithLogger(slog.New(slog.NewTextHandler(&logs, nil)))
				ctx := context.Background()
				if err := svc.Signup(ctx, ownerSignup(email)); err != nil {
					t.Fatalf("signup err=%v, want nil", err)
				}
				now = now.Add(61 * time.Second)
				if err := svc.ResendVerification(ctx, email); err != nil {
					t.Fatalf("resend err=%v, want nil", err)
				}
				out := logs.String()
				if strings.Contains(strings.ToLower(out), "ana") || strings.Contains(out, "@") {
					t.Fatalf("log leaks the email: %s", out)
				}
				echo.mu.Lock()
				defer echo.mu.Unlock()
				for _, e := range echo.attempts {
					if i := strings.Index(e.Text, "/verificar/"); i >= 0 {
						token := strings.Fields(e.Text[i+len("/verificar/"):])[0]
						if strings.Contains(out, token) {
							t.Fatalf("log leaks the token: %s", out)
						}
					}
				}
				if strings.Contains(out, "550") || strings.Contains(out, "mailbox") {
					t.Fatalf("log carries the mailer error text: %s", out)
				}
			})
		}
	}
}

func TestSignup_FailedVerificationEmailKeepsAccountAndResendWorks(t *testing.T) {
	t.Parallel()
	f := newSignupFixture(t, true)
	ctx := context.Background()
	f.mail.err = errors.New("smtp down")
	if err := f.svc.Signup(ctx, ownerSignup("ana@example.test")); err != nil {
		t.Fatalf("err=%v, want nil", err)
	}
	acc, ok := f.store.get("ana@example.test")
	if !ok || acc.state != domain.SignupPendingEmail {
		t.Fatalf("account=%+v ok=%v, want it kept pending", acc, ok)
	}
	f.mail.err = nil
	f.now = f.now.Add(61 * time.Second)
	if err := f.svc.ResendVerification(ctx, "ana@example.test"); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.VerifyEmail(ctx, verifyTokenFrom(t, f.mail.last())); err != nil {
		t.Fatal(err)
	}
}

func TestSignup_ErrorsBeforeTheStateAreReturned(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	stateErr := errors.New("db down")
	svc := services.NewSignupService(stateFailingStore{newMemAccounts(), stateErr}, &memMailer{}, passwordValidation{}, nil,
		&recordingLimiter{}, nil, []byte("test-pepper"), signupBaseURL, true, rand.Reader)
	if err := svc.Signup(ctx, ownerSignup("ana@example.test")); !errors.Is(err, stateErr) {
		t.Fatalf("signup err=%v", err)
	}
	if err := svc.ResendVerification(ctx, "ana@example.test"); !errors.Is(err, stateErr) {
		t.Fatalf("resend err=%v", err)
	}
}

func TestSignup_EmptyIPIsAnError(t *testing.T) {
	t.Parallel()
	f := newSignupFixture(t, true)
	in := ownerSignup("ana@example.test")
	in.IP = " "
	err := f.svc.Signup(context.Background(), in)
	if err == nil || errors.Is(err, core.ErrTooManyRequests) {
		t.Fatalf("err=%v, want a missing client IP error", err)
	}
	if _, ok := f.store.get("ana@example.test"); ok || f.mail.count() != 0 {
		t.Fatal("signup without a client IP did something")
	}
}

type stateFailingStore struct {
	*memAccounts
	err error
}

func (s stateFailingStore) StateOf(context.Context, string) (ports.AccountState, error) {
	return ports.AccountState{}, s.err
}

type limiterCall struct {
	scope ports.LoginLimitScope
	key   string
}

type recordingLimiter struct {
	mu    sync.Mutex
	calls []limiterCall
}

func (l *recordingLimiter) Allow(_ context.Context, scope ports.LoginLimitScope, key string) (ports.LoginLimitResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, limiterCall{scope, key})
	return ports.LoginLimitResult{Allowed: true}, nil
}

func (l *recordingLimiter) Reset(context.Context, ports.LoginLimitScope, string) error { return nil }

// conflictThenStateFails reports no account, refuses the creation as a
// concurrent duplicate and then fails the second state lookup.
type conflictThenStateFails struct {
	*memAccounts
	mu      sync.Mutex
	lookups int
}

func (s *conflictThenStateFails) StateOf(ctx context.Context, email string) (ports.AccountState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lookups++
	if s.lookups > 1 {
		return ports.AccountState{}, errors.New("db down for ana@example.test")
	}
	return ports.AccountState{}, nil
}

func (s *conflictThenStateFails) CreateSelfRegistered(context.Context, string, string, string, domain.AccountType,
	string, string, string, time.Time) (string, error) {
	return "", domain.ErrConflict
}

// The re-read after losing a concurrent creation happens once the email is
// known to have an account: its failure must look like any other answer.
func TestSignup_StateFailureAfterAConcurrentCreationAnswersNil(t *testing.T) {
	t.Parallel()
	store := &conflictThenStateFails{memAccounts: newMemAccounts()}
	var logs bytes.Buffer
	svc := services.NewSignupService(store, &memMailer{}, passwordValidation{}, nil, &recordingLimiter{}, nil,
		[]byte("test-pepper"), signupBaseURL, true, rand.Reader).
		WithLogger(slog.New(slog.NewTextHandler(&logs, nil)))
	if err := svc.Signup(context.Background(), ownerSignup("ana@example.test")); err != nil {
		t.Fatalf("err=%v, want nil", err)
	}
	out := logs.String()
	if !strings.Contains(out, "state_after_conflict") || strings.Contains(out, "@") || strings.Contains(out, "db down") {
		t.Fatalf("log=%s, want the step without the email or error text", out)
	}
}

// heldJobs keeps the background jobs until run is called.
type heldJobs struct {
	mu   sync.Mutex
	jobs []func(context.Context) error
}

func (h *heldJobs) Run(_ context.Context, job func(context.Context) error) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.jobs = append(h.jobs, job)
	return nil
}

func (h *heldJobs) run(t *testing.T) {
	t.Helper()
	h.mu.Lock()
	jobs := h.jobs
	h.jobs = nil
	h.mu.Unlock()
	for _, job := range jobs {
		if err := job(context.Background()); err != nil {
			t.Fatalf("job: %v", err)
		}
	}
}

// The answer does the same work for every email (limits, hash, one state
// lookup): creating, replacing, linking, auditing and emailing happen later.
func TestSignup_RequestPathOnlyLooksUpTheState(t *testing.T) {
	t.Parallel()
	for name, seed := range map[string]func(*memAccounts){
		"new":    func(*memAccounts) {},
		"active": func(m *memAccounts) { m.put(memAccount{id: "u-act", email: "ana@example.test", active: true}) },
		"pending": func(m *memAccounts) {
			m.put(memAccount{id: "u-pen", email: "ana@example.test", state: domain.SignupPendingEmail})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newSignupFixture(t, true)
			seed(f.store)
			jobs := &heldJobs{}
			f.svc.WithJobs(jobs)
			before, _ := f.store.get("ana@example.test")
			if err := f.svc.Signup(context.Background(), ownerSignup("ana@example.test")); err != nil {
				t.Fatal(err)
			}
			after, _ := f.store.get("ana@example.test")
			if after != before || len(f.store.tokens) != 0 || len(f.audit.entries()) != 0 || f.mail.count() != 0 {
				t.Fatalf("request path wrote: account %+v -> %+v, tokens=%d audit=%v mails=%d",
					before, after, len(f.store.tokens), f.audit.entries(), f.mail.count())
			}
			if len(jobs.jobs) != 1 {
				t.Fatalf("jobs=%d, want 1", len(jobs.jobs))
			}
			jobs.run(t)
			if f.mail.count() != 1 {
				t.Fatalf("job sent %d emails, want 1", f.mail.count())
			}
		})
	}
}

func TestResendVerification_RequestPathOnlyLooksUpTheState(t *testing.T) {
	t.Parallel()
	f := newSignupFixture(t, true)
	f.store.put(memAccount{id: "u-pen", email: "ana@example.test", state: domain.SignupPendingEmail})
	jobs := &heldJobs{}
	f.svc.WithJobs(jobs)
	if err := f.svc.ResendVerification(context.Background(), "ana@example.test"); err != nil {
		t.Fatal(err)
	}
	if len(f.store.tokens) != 0 || f.mail.count() != 0 || len(jobs.jobs) != 1 {
		t.Fatalf("tokens=%d mails=%d jobs=%d", len(f.store.tokens), f.mail.count(), len(jobs.jobs))
	}
	jobs.run(t)
	if len(f.store.open("u-pen", domain.TokenVerifyEmail, f.now)) != 1 || f.mail.count() != 1 {
		t.Fatal("job did not issue and send the link")
	}
}

// closedJobs refuses every job, like a queue during shutdown.
type closedJobs struct{}

func (closedJobs) Run(context.Context, func(context.Context) error) error {
	return errors.New("queue closed for ana@example.test")
}

func TestSignup_JobNotHandedOverIsLoggedAndAnsweredAsUsual(t *testing.T) {
	t.Parallel()
	f := newSignupFixture(t, true)
	var logs bytes.Buffer
	f.svc.WithJobs(closedJobs{}).WithLogger(slog.New(slog.NewTextHandler(&logs, nil)))
	if err := f.svc.Signup(context.Background(), ownerSignup("ana@example.test")); err != nil {
		t.Fatalf("err=%v, want nil", err)
	}
	if out := logs.String(); !strings.Contains(out, "enqueue") || strings.Contains(out, "@") {
		t.Fatalf("log=%s", out)
	}
}
