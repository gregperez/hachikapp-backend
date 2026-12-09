package services_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	authBaseDomain "github.com/WilsonSayago/authBase/v4/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/services"
)

// memInvitations mirrors invitationstore: an invited account is an inactive
// walker with no password (a self-registered walker pending its email is not
// invited and is never renewed); a token is valid while unused, unrevoked and
// unexpired; renewing expires the open tokens; accepting uses the token,
// expires the others and activates; revoking marks unaccepted tokens for good.
type memInvitations struct {
	mu        sync.Mutex
	users     *memUsers
	profiles  *memPetAccess
	rows      []memInvitation
	passwords map[string]string
	seq       int
}

type memInvitation struct {
	userID, hash string
	expires      time.Time
	used         *time.Time
	revoked      bool
}

func (m *memInvitations) CreateWalker(ctx context.Context, name, email, hash string, expires time.Time) (string, error) {
	if u, _ := m.users.FindByEmail(ctx, email); u.GetId() != "" {
		return "", domain.ErrConflict
	}
	m.mu.Lock()
	m.seq++
	id := fmt.Sprintf("eeeeeeee-0000-4000-8000-%012d", m.seq)
	m.rows = append(m.rows, memInvitation{userID: id, hash: hash, expires: expires})
	m.mu.Unlock()
	m.users.put(domain.User{UserGeneric: authBaseDomain.NewUserGeneric(id, name, email, nil, false, false)})
	_, _ = m.profiles.UpsertProfile(ctx, domain.Profile{UserID: id, AccountType: domain.AccountWalker})
	return id, nil
}

func (m *memInvitations) RenewPending(ctx context.Context, userID, hash string, expires, now time.Time) (bool, error) {
	u, err := m.users.FindById(ctx, userID)
	if err != nil {
		return false, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if u.GetActive() {
		return false, nil
	}
	if p, _ := m.profiles.GetProfile(ctx, userID); p.SignupState == domain.SignupPendingEmail {
		return false, nil
	}
	invited := false
	for _, r := range m.rows {
		if r.userID == userID {
			invited = true
			if r.used != nil || r.revoked {
				return false, domain.ErrInvitedAccountDisabled
			}
		}
	}
	if _, hasPassword := m.passwords[userID]; hasPassword {
		return false, domain.ErrInvitedAccountDisabled
	}
	if !invited {
		return false, nil
	}
	m.expireOpen(userID, now)
	m.rows = append(m.rows, memInvitation{userID: userID, hash: hash, expires: expires})
	return true, nil
}

func (m *memInvitations) RevokeOpen(_ context.Context, userID string, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.rows {
		if m.rows[i].userID == userID && m.rows[i].used == nil {
			m.rows[i].revoked = true
		}
	}
	return nil
}

func (m *memInvitations) expireOpen(userID string, now time.Time) {
	for i := range m.rows {
		if m.rows[i].userID == userID && m.rows[i].used == nil && m.rows[i].expires.After(now) {
			m.rows[i].expires = now
		}
	}
}

func (m *memInvitations) valid(hash string, now time.Time) int {
	for i, r := range m.rows {
		if r.hash == hash && r.used == nil && !r.revoked && r.expires.After(now) {
			return i
		}
	}
	return -1
}

func (m *memInvitations) FindValid(ctx context.Context, hash string, now time.Time) (domain.Invitation, error) {
	m.mu.Lock()
	i := m.valid(hash, now)
	m.mu.Unlock()
	if i < 0 {
		return domain.Invitation{}, domain.ErrInvitationInvalid
	}
	u, err := m.users.FindById(ctx, m.rows[i].userID)
	if err != nil {
		return domain.Invitation{}, err
	}
	return domain.Invitation{UserID: u.GetId(), Name: u.GetName(), Email: u.GetEmail()}, nil
}

func (m *memInvitations) Accept(ctx context.Context, hash, passwordHash string, now time.Time) (string, error) {
	m.mu.Lock()
	i := m.valid(hash, now)
	if i < 0 {
		m.mu.Unlock()
		return "", domain.ErrInvitationInvalid
	}
	id := m.rows[i].userID
	_, hasPassword := m.passwords[id]
	if u, _ := m.users.FindById(ctx, id); u.GetActive() || hasPassword {
		m.mu.Unlock()
		return "", domain.ErrInvitationInvalid
	}
	used := now
	m.rows[i].used = &used
	m.expireOpen(id, now)
	if m.passwords == nil {
		m.passwords = map[string]string{}
	}
	m.passwords[id] = passwordHash
	m.mu.Unlock()
	return id, m.users.SetActive(ctx, id, true)
}

type memMailer struct {
	mu   sync.Mutex
	sent []domain.Email
	err  error
}

func (m *memMailer) Send(_ context.Context, e domain.Email) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.sent = append(m.sent, e)
	return nil
}

func (m *memMailer) last() domain.Email {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.sent) == 0 {
		return domain.Email{}
	}
	return m.sent[len(m.sent)-1]
}

// tokenFrom extracts the token of the invitation link in an email.
func tokenFrom(t *testing.T, e domain.Email) string {
	t.Helper()
	const marker = "https://app.example/invitacion/"
	i := strings.Index(e.Text, marker)
	if i < 0 {
		t.Fatalf("no invitation link in %q", e.Text)
	}
	return strings.Fields(e.Text[i+len(marker):])[0]
}

type invitationFixture struct {
	svc    *services.InvitationService
	access *services.AccessService
	store  *memInvitations
	users  *memUsers
	prof   *memPetAccess
	mail   *memMailer
	now    time.Time
}

func newInvitationFixture(t *testing.T) *invitationFixture {
	t.Helper()
	af := newAccessFixture(t)
	f := &invitationFixture{users: af.users, prof: af.store, mail: &memMailer{}, now: af.now}
	f.store = &memInvitations{users: af.users, profiles: af.store}
	f.svc = services.NewInvitationService(f.store, af.users, af.store, f.mail, passwordValidation{}, nil,
		"https://app.example", rand.Reader).WithClock(func() time.Time { return f.now })
	f.access = af.svc.WithWalkerInviter(f.svc).WithInvitationRenewer(f.svc)
	af.svc.WithClock(func() time.Time { return f.now })
	return f
}

const strongPassword = "Paseos-Largos-2026"

func TestInvite_NewEmailCreatesInactiveWalkerAndSendsLink(t *testing.T) {
	t.Parallel()
	f := newInvitationFixture(t)
	ctx := context.Background()
	if err := f.access.InviteWalker(ctx, accOwnerA, accPetA, "paula@ex.com"); err != nil {
		t.Fatal(err)
	}
	u, _ := f.users.FindByEmail(ctx, "paula@ex.com")
	if u.GetId() == "" || u.GetActive() {
		t.Fatalf("invited user=%+v, want an inactive account", u)
	}
	if p, _ := f.prof.GetProfile(ctx, u.GetId()); p.AccountType != domain.AccountWalker {
		t.Fatalf("profile=%+v", p)
	}
	mail := f.mail.last()
	if mail.To != "paula@ex.com" || !strings.Contains(mail.Text, "Ana") || !strings.Contains(mail.Text, "Luna") {
		t.Fatalf("email=%+v", mail)
	}
	token := tokenFrom(t, mail)
	if !domain.ValidInvitationTokenFormat(token) {
		t.Fatalf("token %q is not 32 random bytes", token)
	}
	if !strings.Contains(mail.HTML, "https://app.example/invitacion/"+token) {
		t.Fatal("html part lacks the link")
	}
	// Only the hash is stored, with a 7-day expiry.
	row := f.store.rows[0]
	if row.hash == token || row.hash != domain.InvitationTokenHash(token) || !row.expires.Equal(f.now.Add(7*24*time.Hour)) {
		t.Fatalf("stored row=%+v", row)
	}
	if _, err := f.prof.ActiveFor(ctx, u.GetId(), accPetA, domain.AccountWalker); err != nil {
		t.Fatalf("access not granted: %v", err)
	}
}

func TestInvite_AcceptSetsPasswordAndActivates(t *testing.T) {
	t.Parallel()
	f := newInvitationFixture(t)
	ctx := context.Background()
	if err := f.access.InviteWalker(ctx, accOwnerA, accPetA, "paula@ex.com"); err != nil {
		t.Fatal(err)
	}
	token := tokenFrom(t, f.mail.last())
	// A password outside the policy leaves the token usable.
	for _, weak := range []string{"corto", "paula-paseos-123"} {
		if err := f.svc.Accept(ctx, token, weak); !errors.Is(err, domain.ErrWeakPassword) {
			t.Fatalf("weak %q err=%v", weak, err)
		}
	}
	if err := f.svc.Accept(ctx, token, strongPassword); err != nil {
		t.Fatal(err)
	}
	u, _ := f.users.FindByEmail(ctx, "paula@ex.com")
	if !u.GetActive() || f.store.passwords[u.GetId()] != "new:"+strongPassword {
		t.Fatalf("user=%+v password=%q", u, f.store.passwords[u.GetId()])
	}
}

func TestInvite_ReusedTokenFails(t *testing.T) {
	t.Parallel()
	f := newInvitationFixture(t)
	ctx := context.Background()
	if err := f.access.InviteWalker(ctx, accOwnerA, accPetA, "paula@ex.com"); err != nil {
		t.Fatal(err)
	}
	token := tokenFrom(t, f.mail.last())
	if err := f.svc.Accept(ctx, token, strongPassword); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Accept(ctx, token, "Otra-Clave-Segura-9"); !errors.Is(err, domain.ErrInvitationInvalid) {
		t.Fatalf("replay err=%v, want ErrInvitationInvalid", err)
	}
	u, _ := f.users.FindByEmail(ctx, "paula@ex.com")
	if f.store.passwords[u.GetId()] != "new:"+strongPassword {
		t.Fatal("replay changed the password")
	}
}

func TestInvite_ExpiredTokenFails(t *testing.T) {
	t.Parallel()
	f := newInvitationFixture(t)
	ctx := context.Background()
	if err := f.access.InviteWalker(ctx, accOwnerA, accPetA, "paula@ex.com"); err != nil {
		t.Fatal(err)
	}
	token := tokenFrom(t, f.mail.last())
	f.now = f.now.Add(7 * 24 * time.Hour)
	if err := f.svc.Accept(ctx, token, strongPassword); !errors.Is(err, domain.ErrInvitationInvalid) {
		t.Fatalf("expired err=%v, want ErrInvitationInvalid", err)
	}
	// Unknown and malformed tokens answer the same.
	other, _ := domain.NewInvitationToken(rand.Reader)
	for _, tok := range []string{other, "", "nope", strings.Repeat("A", 43)} {
		if err := f.svc.Accept(ctx, tok, strongPassword); !errors.Is(err, domain.ErrInvitationInvalid) {
			t.Fatalf("token %q err=%v", tok, err)
		}
	}
	u, _ := f.users.FindByEmail(ctx, "paula@ex.com")
	if u.GetActive() {
		t.Fatal("expired invitation activated the account")
	}
}

func TestInvite_EmailOfOwnerAccountIs409AndCreatesNothing(t *testing.T) {
	t.Parallel()
	f := newInvitationFixture(t)
	ctx := context.Background()
	for _, email := range []string{"beto@ex.com", "vera@ex.com", "ana@ex.com"} {
		if err := f.access.InviteWalker(ctx, accOwnerA, accPetA, email); !errors.Is(err, domain.ErrEmailOtherAccountType) {
			t.Fatalf("%s err=%v, want ErrEmailOtherAccountType", email, err)
		}
		// The inviter alone refuses too.
		if _, _, err := f.svc.EnsureWalker(ctx, email, "Ana", "Luna"); !errors.Is(err, domain.ErrEmailOtherAccountType) {
			t.Fatalf("EnsureWalker %s err=%v", email, err)
		}
	}
	if len(f.store.rows) != 0 || len(f.mail.sent) != 0 {
		t.Fatalf("rows=%v mails=%d, want nothing created or sent", f.store.rows, len(f.mail.sent))
	}
	if rows := f.prof.rowsFor(accOwnerB); len(rows) != 0 {
		t.Fatalf("access rows=%v", rows)
	}
}

func TestInvite_ReinvitingPendingWalkerRenewsTheLink(t *testing.T) {
	t.Parallel()
	f := newInvitationFixture(t)
	ctx := context.Background()
	if err := f.access.InviteWalker(ctx, accOwnerA, accPetA, "paula@ex.com"); err != nil {
		t.Fatal(err)
	}
	first := tokenFrom(t, f.mail.last())
	if err := f.access.InviteWalker(ctx, accOwnerB, accPetB, "paula@ex.com"); err != nil {
		t.Fatal(err)
	}
	second := tokenFrom(t, f.mail.last())
	if first == second || len(f.mail.sent) != 2 || !strings.Contains(f.mail.last().Text, "Toby") {
		t.Fatalf("mails=%+v", f.mail.sent)
	}
	if err := f.svc.Accept(ctx, first, strongPassword); !errors.Is(err, domain.ErrInvitationInvalid) {
		t.Fatalf("old link err=%v, want ErrInvitationInvalid", err)
	}
	if err := f.svc.Accept(ctx, second, strongPassword); err != nil {
		t.Fatal(err)
	}
	// Once accepted, inviting again sends no new link: the walker just gets the access.
	if err := f.access.InviteWalker(ctx, accOwnerB, accPetB, "paula@ex.com"); err != nil {
		t.Fatal(err)
	}
	u, _ := f.users.FindByEmail(ctx, "paula@ex.com")
	id, created, err := f.svc.EnsureWalker(ctx, "paula@ex.com", "Ana", "Luna")
	if err != nil || created || id != u.GetId() {
		t.Fatalf("EnsureWalker existing = %q %v %v", id, created, err)
	}
	if len(f.mail.sent) != 2 {
		t.Fatalf("an accepted walker got another link: %d mails", len(f.mail.sent))
	}
}

func TestInvite_MailFailureIsReportedAndRetryRenews(t *testing.T) {
	t.Parallel()
	f := newInvitationFixture(t)
	ctx := context.Background()
	f.mail.err = errors.New("smtp down")
	if err := f.access.InviteWalker(ctx, accOwnerA, accPetA, "paula@ex.com"); err == nil {
		t.Fatal("mail failure was not reported")
	}
	f.mail.err = nil
	if err := f.access.InviteWalker(ctx, accOwnerA, accPetA, "paula@ex.com"); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Accept(ctx, tokenFrom(t, f.mail.last()), strongPassword); err != nil {
		t.Fatal(err)
	}
}

func TestRenderInvitationEmail(t *testing.T) {
	t.Parallel()
	e := services.RenderInvitationEmail("p@ex.com", "Ana María Soto", "Luna <b>", "https://app.example/invitacion/abc")
	if e.To != "p@ex.com" || !strings.Contains(e.Subject, "Luna") {
		t.Fatalf("email=%+v", e)
	}
	if !strings.Contains(e.Text, "Ana te invitó") || !strings.Contains(e.Text, "https://app.example/invitacion/abc") {
		t.Fatalf("text=%q", e.Text)
	}
	if bytes.Contains([]byte(e.HTML), []byte("<b>")) {
		t.Fatal("pet name not escaped in HTML")
	}
}

func TestInvite_AdminDeactivatingPendingWalkerRevokesTheInvitation(t *testing.T) {
	t.Parallel()
	f := newInvitationFixture(t)
	ctx := context.Background()
	admin := services.NewUserService(f.users, passwordValidation{}, nil).WithInvitations(f.store)
	if err := f.access.InviteWalker(ctx, accOwnerA, accPetA, "paula@ex.com"); err != nil {
		t.Fatal(err)
	}
	token := tokenFrom(t, f.mail.last())
	u, _ := f.users.FindByEmail(ctx, "paula@ex.com")
	// The pending walker is already inactive: deactivating still revokes.
	if err := admin.SetActive(ctx, accOwnerB, u.GetId(), false); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Accept(ctx, token, strongPassword); !errors.Is(err, domain.ErrInvitationInvalid) {
		t.Fatalf("revoked token err=%v, want ErrInvitationInvalid", err)
	}
	mails := len(f.mail.sent)
	for _, owner := range []struct{ id, pet string }{{accOwnerA, accPetA}, {accOwnerB, accPetB}} {
		if err := f.access.InviteWalker(ctx, owner.id, owner.pet, "paula@ex.com"); !errors.Is(err, domain.ErrInvitedAccountDisabled) {
			t.Fatalf("re-invite err=%v, want ErrInvitedAccountDisabled", err)
		}
	}
	if _, _, err := f.svc.EnsureWalker(ctx, "paula@ex.com", "Ana", "Luna"); !errors.Is(err, domain.ErrInvitedAccountDisabled) {
		t.Fatalf("EnsureWalker err=%v", err)
	}
	if len(f.mail.sent) != mails {
		t.Fatal("a deactivated walker got a new link")
	}
	if rows := f.prof.rowsFor(u.GetId()); len(rows) != 1 {
		t.Fatalf("access rows=%+v, want only the first grant", rows)
	}
	if got, _ := f.users.FindById(ctx, u.GetId()); got.GetActive() {
		t.Fatal("account reactivated")
	}
}

func TestInvite_AcceptedWalkerDeactivatedCannotBeReinvited(t *testing.T) {
	t.Parallel()
	f := newInvitationFixture(t)
	ctx := context.Background()
	admin := services.NewUserService(f.users, passwordValidation{}, nil).WithInvitations(f.store)
	if err := f.access.InviteWalker(ctx, accOwnerA, accPetA, "paula@ex.com"); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Accept(ctx, tokenFrom(t, f.mail.last()), strongPassword); err != nil {
		t.Fatal(err)
	}
	u, _ := f.users.FindByEmail(ctx, "paula@ex.com")
	if err := admin.SetActive(ctx, accOwnerB, u.GetId(), false); err != nil {
		t.Fatal(err)
	}
	if err := f.access.InviteWalker(ctx, accOwnerB, accPetB, "paula@ex.com"); !errors.Is(err, domain.ErrInvitedAccountDisabled) {
		t.Fatalf("re-invite err=%v, want ErrInvitedAccountDisabled", err)
	}
	if len(f.mail.sent) != 1 {
		t.Fatalf("mails=%d", len(f.mail.sent))
	}
}

func TestInvite_EmailMatchesExistingAccountIgnoringCase(t *testing.T) {
	t.Parallel()
	f := newInvitationFixture(t)
	ctx := context.Background()
	before := len(f.users.byID)
	// ana@ex.com is an owner: a differently cased invite must reach that
	// account (409) instead of creating a second, walker, account.
	for _, email := range []string{"Ana@EX.COM", "  ana@Ex.com "} {
		if err := f.access.InviteWalker(ctx, accOwnerA, accPetA, email); !errors.Is(err, domain.ErrEmailOtherAccountType) {
			t.Fatalf("%q err=%v, want ErrEmailOtherAccountType", email, err)
		}
	}
	if _, _, err := f.svc.EnsureWalker(ctx, "Beto@Ex.Com", "Ana", "Luna"); !errors.Is(err, domain.ErrEmailOtherAccountType) {
		t.Fatalf("EnsureWalker err=%v", err)
	}
	if len(f.users.byID) != before || len(f.store.rows) != 0 || len(f.mail.sent) != 0 {
		t.Fatalf("users %d->%d rows=%v mails=%d, want nothing created", before, len(f.users.byID), f.store.rows, len(f.mail.sent))
	}

	// A new walker is stored lowercased, and a re-invite in another case
	// reuses it.
	if err := f.access.InviteWalker(ctx, accOwnerA, accPetA, "Paula@Ex.com"); err != nil {
		t.Fatal(err)
	}
	if err := f.access.InviteWalker(ctx, accOwnerA, accPetA, "PAULA@ex.COM"); err != nil {
		t.Fatal(err)
	}
	if len(f.users.byID) != before+1 {
		t.Fatalf("users %d->%d, want exactly one new walker", before, len(f.users.byID))
	}
	if u, _ := f.users.FindByEmail(ctx, "paula@ex.com"); u.GetId() == "" {
		t.Fatal("new walker email was not stored lowercased")
	}
}

// acceptingRevoker simulates an invitation accepted concurrently, just before
// the revoke: the account turns active under SetActive.
type acceptingRevoker struct {
	users *memUsers
}

func (r acceptingRevoker) RevokeOpen(ctx context.Context, userID string, _ time.Time) error {
	return r.users.SetActive(ctx, userID, true)
}

func TestInvite_DeactivationWinsOverConcurrentAccept(t *testing.T) {
	t.Parallel()
	f := newInvitationFixture(t)
	ctx := context.Background()
	if err := f.access.InviteWalker(ctx, accOwnerA, accPetA, "paula@ex.com"); err != nil {
		t.Fatal(err)
	}
	u, _ := f.users.FindByEmail(ctx, "paula@ex.com")
	admin := services.NewUserService(f.users, passwordValidation{}, nil).WithInvitations(acceptingRevoker{users: f.users})
	if err := admin.SetActive(ctx, accOwnerB, u.GetId(), false); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.users.FindById(ctx, u.GetId()); got.GetActive() {
		t.Fatal("an accept racing the deactivation left the account active")
	}
}

// selfRegisteredWalker seeds a walker who created the account at signup: it
// has a usable password and was never invited.
func (f *invitationFixture) selfRegisteredWalker(email string, active bool, state domain.SignupState) string {
	id := "dddddddd-0000-4000-8000-" + fmt.Sprintf("%012d", len(f.users.byID)+1)
	f.users.put(domain.User{UserGeneric: authBaseDomain.NewUserGeneric(id, "Paula", email, nil, false, active)})
	_, _ = f.prof.UpsertProfile(context.Background(), domain.Profile{UserID: id, AccountType: domain.AccountWalker, SignupState: state})
	f.store.mu.Lock()
	if f.store.passwords == nil {
		f.store.passwords = map[string]string{}
	}
	f.store.passwords[id] = "h:self-registered"
	f.store.mu.Unlock()
	return id
}

func TestInvite_SelfRegisteredWalkerGetsTheAccessWithoutInvitation(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		active bool
		state  domain.SignupState
	}{
		"active":        {true, domain.SignupVerified},
		"pending email": {false, domain.SignupPendingEmail},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newInvitationFixture(t)
			ctx := context.Background()
			id := f.selfRegisteredWalker("paula@ex.com", c.active, c.state)
			users := len(f.users.byID)
			if err := f.access.InviteWalker(ctx, accOwnerA, accPetA, "Paula@Ex.com"); err != nil {
				t.Fatalf("invite err=%v", err)
			}
			if len(f.users.byID) != users {
				t.Fatal("a second account was created")
			}
			if len(f.mail.sent) != 0 || len(f.store.rows) != 0 {
				t.Fatalf("mails=%d invitations=%d, want no invitation link", len(f.mail.sent), len(f.store.rows))
			}
			if _, err := f.prof.ActiveFor(ctx, id, accPetA, domain.AccountWalker); err != nil {
				t.Fatalf("access not granted: %v", err)
			}
			if got, _ := f.users.FindById(ctx, id); got.GetActive() != c.active {
				t.Fatal("the invitation changed the account's active state")
			}
			if gotID, created, err := f.svc.EnsureWalker(ctx, "paula@ex.com", "Ana", "Luna"); err != nil || created || gotID != id {
				t.Fatalf("EnsureWalker = %q %v err=%v", gotID, created, err)
			}
			if len(f.mail.sent) != 0 {
				t.Fatal("EnsureWalker sent an invitation link")
			}
		})
	}
}

func TestInvite_DeactivatedSelfRegisteredWalkerKeepsTodaysAnswer(t *testing.T) {
	t.Parallel()
	f := newInvitationFixture(t)
	ctx := context.Background()
	// An administrator deactivated it: the signup state was cleared.
	id := f.selfRegisteredWalker("paula@ex.com", false, "")
	if err := f.access.InviteWalker(ctx, accOwnerA, accPetA, "paula@ex.com"); !errors.Is(err, domain.ErrInvitedAccountDisabled) {
		t.Fatalf("err=%v, want ErrInvitedAccountDisabled", err)
	}
	if len(f.mail.sent) != 0 || len(f.prof.rowsFor(id)) != 0 {
		t.Fatal("a deactivated walker got a link or an access")
	}
}
