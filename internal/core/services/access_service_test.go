package services_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	authBaseDomain "github.com/WilsonSayago/authBase/v4/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/core/services"
)

const (
	accVet     = "11111111-0000-4000-8000-0000000000a1"
	accOwnerA  = "aaaaaaaa-0000-4000-8000-0000000000a1"
	accOwnerB  = "bbbbbbbb-0000-4000-8000-0000000000b1"
	accWalker  = "cccccccc-0000-4000-8000-0000000000c1"
	accPetA    = "dddddddd-0000-4000-8000-0000000000d1"
	accPetB    = "dddddddd-0000-4000-8000-0000000000d2"
	accTagCode = "K7M2Q9XR4P"
	accChip    = "900123456789012"
)

// memPetAccess mirrors the accessstore semantics in memory: at most one open
// (pending or active) row per (pet, user); Decide/Revoke are owner scoped.
type memPetAccess struct {
	mu         sync.Mutex
	pets       map[string]domain.Pet
	profiles   map[string]domain.Profile
	rows       []domain.PetAccess
	rejections map[string]time.Time
	seq        int
	// notices are the drafts the store would have stored with each change.
	notices []domain.NotificationDraft
}

// notice records notify's draft like the store does, inside the change.
func (m *memPetAccess) notice(notify ports.AccessNotice, changed domain.PetAccess) {
	if notify == nil {
		return
	}
	if d := notify(changed, m.pets[changed.PetID].Name); d != nil {
		m.notices = append(m.notices, *d)
	}
}

func (m *memPetAccess) drafts() []domain.NotificationDraft {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]domain.NotificationDraft(nil), m.notices...)
}

func newMemPetAccess() *memPetAccess {
	return &memPetAccess{
		pets:       map[string]domain.Pet{},
		profiles:   map[string]domain.Profile{},
		rejections: map[string]time.Time{},
	}
}

func (m *memPetAccess) GetProfile(_ context.Context, userID string) (domain.Profile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.profiles[userID]; ok {
		return p, nil
	}
	return domain.Profile{UserID: userID, AccountType: domain.AccountOwner}, nil
}

func (m *memPetAccess) UpsertProfile(_ context.Context, p domain.Profile) (domain.Profile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.profiles[p.UserID] = p
	return p, nil
}

func (m *memPetAccess) open(petID, userID string) int {
	for i, r := range m.rows {
		if r.PetID == petID && r.UserID == userID && (r.Status == domain.AccessPending || r.Status == domain.AccessActive) {
			return i
		}
	}
	return -1
}

func (m *memPetAccess) insert(petID, userID string, kind domain.AccountType, status domain.AccessStatus, now time.Time) domain.PetAccess {
	m.seq++
	row := domain.PetAccess{
		ID: fmt.Sprintf("eeeeeeee-0000-4000-8000-%012d", m.seq), PetID: petID, UserID: userID,
		Kind: kind, Status: status, RequestedAt: now,
	}
	if status == domain.AccessActive {
		decided := now
		row.DecidedAt = &decided
	}
	m.rows = append(m.rows, row)
	return row
}

func (m *memPetAccess) CreateRequest(_ context.Context, petID, vetID string, now time.Time, notify ports.AccessNotice) (domain.PetAccess, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.pets[petID]; !ok {
		return domain.PetAccess{}, domain.ErrNotFound
	}
	if i := m.open(petID, vetID); i >= 0 {
		return m.rows[i], nil
	}
	row := m.insert(petID, vetID, domain.AccountVet, domain.AccessPending, now)
	m.notice(notify, row)
	return row, nil
}

func (m *memPetAccess) FindPetsByChip(_ context.Context, chip string) ([]domain.Pet, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []domain.Pet{}
	for _, p := range m.pets {
		if p.ChipNumber == chip {
			out = append(out, p)
		}
	}
	return out, nil
}

func (m *memPetAccess) Grant(_ context.Context, petID, userID string, kind domain.AccountType, now time.Time, notify ports.AccessNotice) (domain.PetAccess, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.pets[petID]; !ok {
		return domain.PetAccess{}, domain.ErrNotFound
	}
	if i := m.open(petID, userID); i >= 0 {
		if m.rows[i].Kind != kind || m.rows[i].Status == domain.AccessActive {
			return m.rows[i], nil
		}
		m.rows[i].Status = domain.AccessActive
		m.notice(notify, m.rows[i])
		return m.rows[i], nil
	}
	row := m.insert(petID, userID, kind, domain.AccessActive, now)
	m.notice(notify, row)
	return row, nil
}

func (m *memPetAccess) owned(ownerID, accessID string) int {
	for i, r := range m.rows {
		if r.ID == accessID && m.pets[r.PetID].OwnerID == ownerID {
			return i
		}
	}
	return -1
}

func (m *memPetAccess) Decide(_ context.Context, ownerID, accessID string, approve bool, now time.Time, notify ports.AccessNotice) (domain.PetAccess, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.owned(ownerID, accessID)
	if i < 0 || m.rows[i].Status != domain.AccessPending {
		return domain.PetAccess{}, domain.ErrNotFound
	}
	if p, ok := m.profiles[m.rows[i].UserID]; approve && m.rows[i].Kind == domain.AccountVet && (!ok || !p.IsVerifiedVet()) {
		return domain.PetAccess{}, domain.ErrVetSuspended
	}
	decided := now
	m.rows[i].DecidedAt = &decided
	if approve {
		m.rows[i].Status = domain.AccessActive
	} else {
		m.rows[i].Status = domain.AccessRejected
		m.rejections[m.rows[i].UserID+"/"+m.rows[i].PetID] = now
	}
	m.notice(notify, m.rows[i])
	return m.rows[i], nil
}

func (m *memPetAccess) Revoke(_ context.Context, ownerID, accessID string, now time.Time) (domain.PetAccess, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.owned(ownerID, accessID)
	if i < 0 || m.rows[i].Status != domain.AccessActive {
		return domain.PetAccess{}, domain.ErrNotFound
	}
	revoked := now
	m.rows[i].Status = domain.AccessRevoked
	m.rows[i].RevokedAt = &revoked
	return m.rows[i], nil
}

func (m *memPetAccess) ListForPet(_ context.Context, ownerID, petID string) ([]domain.PetAccess, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.pets[petID]; !ok || p.OwnerID != ownerID {
		return nil, domain.ErrNotFound
	}
	out := []domain.PetAccess{}
	for _, r := range m.rows {
		if r.PetID == petID && (r.Status == domain.AccessPending || r.Status == domain.AccessActive) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *memPetAccess) ActiveFor(_ context.Context, userID, petID string, kind domain.AccountType) (domain.PetAccess, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.rows {
		if r.UserID == userID && r.PetID == petID && r.Kind == kind && r.Status == domain.AccessActive {
			return r, nil
		}
	}
	return domain.PetAccess{}, domain.ErrNotFound
}

func (m *memPetAccess) ListPatients(context.Context, string) ([]domain.Pet, error) {
	return nil, errors.New("not used")
}

func (m *memPetAccess) LastRejection(_ context.Context, vetID, petID string) (time.Time, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	at, ok := m.rejections[vetID+"/"+petID]
	return at, ok, nil
}

func (m *memPetAccess) rowsFor(userID string) []domain.PetAccess {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []domain.PetAccess{}
	for _, r := range m.rows {
		if r.UserID == userID {
			out = append(out, r)
		}
	}
	return out
}

// accessPets resolves pets from the shared memPetAccess map, owner scoped.
type accessPets struct {
	ports.PetPort
	store *memPetAccess
}

func (p accessPets) GetForOwner(_ context.Context, ownerID, petID string) (domain.Pet, error) {
	p.store.mu.Lock()
	defer p.store.mu.Unlock()
	pet, ok := p.store.pets[petID]
	if !ok || pet.OwnerID != ownerID {
		return domain.Pet{}, domain.ErrNotFound
	}
	return pet, nil
}

// accessTags resolves tag codes; any other TagPort method panics.
type accessTags struct {
	ports.TagPort
	tags map[string]domain.PetTag
}

func (t accessTags) GetByCode(_ context.Context, code string) (domain.PetTag, error) {
	tag, ok := t.tags[code]
	if !ok {
		return domain.PetTag{}, domain.ErrNotFound
	}
	return tag, nil
}

type memAccessAudit struct {
	mu   sync.Mutex
	logs []string
}

func (a *memAccessAudit) AccessChange(_ context.Context, action, actorID, accessID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.logs = append(a.logs, action+":"+actorID+":"+accessID)
}

type fakeInviter struct {
	users   *memUsers
	access  *memPetAccess
	calls   []string
	created bool
}

func (f *fakeInviter) EnsureWalker(ctx context.Context, email, ownerName, petName string) (string, bool, error) {
	f.calls = append(f.calls, email+"|"+ownerName+"|"+petName)
	if u, _ := f.users.FindByEmail(ctx, email); u.GetId() != "" {
		return u.GetId(), false, nil
	}
	id := fmt.Sprintf("ffffffff-0000-4000-8000-%012d", len(f.calls))
	f.users.put(domain.User{UserGeneric: authBaseDomain.NewUserGeneric(id, "", email, nil, false, true)})
	_, _ = f.access.UpsertProfile(ctx, domain.Profile{UserID: id, AccountType: domain.AccountWalker})
	f.created = true
	return id, true, nil
}

type accessFixture struct {
	svc     *services.AccessService
	store   *memPetAccess
	users   *memUsers
	audit   *memAccessAudit
	inviter *fakeInviter
	now     time.Time
}

func newAccessFixture(t *testing.T) *accessFixture {
	t.Helper()
	store := newMemPetAccess()
	verified := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	store.profiles[accVet] = domain.Profile{
		UserID: accVet, AccountType: domain.AccountVet, ProfessionalName: "Dra. Vera Soto",
		Clinic: "Clinica Sur", VerifiedAt: &verified,
	}
	store.profiles[accWalker] = domain.Profile{UserID: accWalker, AccountType: domain.AccountWalker}
	store.pets[accPetA] = domain.Pet{ID: accPetA, OwnerID: accOwnerA, PetDetails: domain.PetDetails{Name: "Luna", ChipNumber: accChip}}
	store.pets[accPetB] = domain.Pet{ID: accPetB, OwnerID: accOwnerB, PetDetails: domain.PetDetails{Name: "Toby"}}

	users := newMemUsers()
	users.put(domain.User{UserGeneric: authBaseDomain.NewUserGeneric(accOwnerA, "Ana Owner", "ana@ex.com", nil, false, true)})
	users.put(domain.User{UserGeneric: authBaseDomain.NewUserGeneric(accOwnerB, "Beto Owner", "beto@ex.com", nil, false, true)})
	users.put(domain.User{UserGeneric: authBaseDomain.NewUserGeneric(accVet, "Vera", "vera@ex.com", nil, false, true)})
	users.put(domain.User{UserGeneric: authBaseDomain.NewUserGeneric(accWalker, "Walter", "walter@ex.com", nil, false, true)})

	tags := accessTags{tags: map[string]domain.PetTag{
		accTagCode:   {Code: accTagCode, Status: domain.TagStatusActive, PetID: accPetA, OwnerID: accOwnerA},
		"K7M2Q9XR4Q": {Code: "K7M2Q9XR4Q", Status: domain.TagStatusUnassigned},
	}}
	audit := &memAccessAudit{}
	inviter := &fakeInviter{users: users, access: store}
	f := &accessFixture{store: store, users: users, audit: audit, inviter: inviter, now: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)}
	f.svc = services.NewAccessService(store, accessPets{store: store}, tags, users, audit).
		WithWalkerInviter(inviter).
		WithClock(func() time.Time { return f.now })
	return f
}

func (f *accessFixture) addChipPet(id, owner string) {
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	f.store.pets[id] = domain.Pet{ID: id, OwnerID: owner, PetDetails: domain.PetDetails{Name: "Otro", ChipNumber: accChip}}
}

func (f *accessFixture) auditLogs() []string {
	f.audit.mu.Lock()
	defer f.audit.mu.Unlock()
	return append([]string(nil), f.audit.logs...)
}

func TestRequestByChip_SameResponseForZeroOneTwoMatches(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	ctx := context.Background()

	// Zero matches.
	errZero := f.svc.RequestByChip(ctx, accVet, "111222333444")
	// One match, written with separators as a vet would type it.
	errOne := f.svc.RequestByChip(ctx, accVet, "900 123-456.789012")
	// Two matches.
	f.addChipPet("dddddddd-0000-4000-8000-0000000000d3", accOwnerB)
	errTwo := f.svc.RequestByChip(ctx, accVet, accChip)

	for name, err := range map[string]error{"zero": errZero, "one": errOne, "two": errTwo} {
		if err != nil {
			t.Fatalf("%s matches: err=%v, want nil (identical acknowledgement)", name, err)
		}
	}
	if got := len(f.store.rowsFor(accVet)); got != 2 {
		t.Fatalf("vet rows=%d, want 2 (one per matching pet, no duplicate)", got)
	}
}

func TestRequestByChip_InvalidFormatRejected(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	for _, chip := range []string{"", "12345", "9001234567890123", "90012345678901a"} {
		err := f.svc.RequestByChip(context.Background(), accVet, chip)
		var invalid *domain.PetValidationError
		if !errors.As(err, &invalid) {
			t.Fatalf("chip %q: err=%v, want validation error", chip, err)
		}
	}
	if got := len(f.store.rowsFor(accVet)); got != 0 {
		t.Fatalf("rows=%d, want 0", got)
	}
}

func TestRequestByChip_TwoOwnersEachGetOwnRequest(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	ctx := context.Background()
	const otherPet = "dddddddd-0000-4000-8000-0000000000d3"
	f.addChipPet(otherPet, accOwnerB)

	if err := f.svc.RequestByChip(ctx, accVet, accChip); err != nil {
		t.Fatal(err)
	}
	listA, err := f.svc.ListForPet(ctx, accOwnerA, accPetA)
	if err != nil {
		t.Fatal(err)
	}
	listB, err := f.svc.ListForPet(ctx, accOwnerB, otherPet)
	if err != nil {
		t.Fatal(err)
	}
	if len(listA) != 1 || listA[0].Access.PetID != accPetA || listA[0].Access.Status != domain.AccessPending {
		t.Fatalf("owner A sees %+v", listA)
	}
	if len(listB) != 1 || listB[0].Access.PetID != otherPet {
		t.Fatalf("owner B sees %+v", listB)
	}
	if listA[0].Name != "Dra. Vera Soto" || listA[0].Clinic != "Clinica Sur" || !listA[0].Verified {
		t.Fatalf("owner must see the vet's name and clinic: %+v", listA[0])
	}
	// Owner A cannot see owner B's pet requests.
	if _, err := f.svc.ListForPet(ctx, accOwnerA, otherPet); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign pet list err=%v, want ErrNotFound", err)
	}
	// Re-requesting does not duplicate.
	if err := f.svc.RequestByChip(ctx, accVet, accChip); err != nil {
		t.Fatal(err)
	}
	if got := len(f.store.rowsFor(accVet)); got != 2 {
		t.Fatalf("rows=%d, want 2", got)
	}
	if logs := f.auditLogs(); len(logs) < 2 || !strings.HasPrefix(logs[0], "access_request:"+accVet+":") {
		t.Fatalf("audit=%v", logs)
	}
}

func TestRequest_RejectedBlocksThirtyDays(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	ctx := context.Background()

	if err := f.svc.RequestByTag(ctx, accVet, accTagCode); err != nil {
		t.Fatal(err)
	}
	rows := f.store.rowsFor(accVet)
	if len(rows) != 1 {
		t.Fatalf("rows=%d", len(rows))
	}
	if err := f.svc.Decide(ctx, accOwnerA, rows[0].ID, false); err != nil {
		t.Fatal(err)
	}

	f.now = f.now.Add(29 * 24 * time.Hour)
	if err := f.svc.RequestByTag(ctx, accVet, accTagCode); !errors.Is(err, domain.ErrAccessCooldown) {
		t.Fatalf("tag within 30 days err=%v, want ErrAccessCooldown", err)
	}
	// The chip route skips cooled-down pets silently and acknowledges as usual.
	if err := f.svc.RequestByChip(ctx, accVet, accChip); err != nil {
		t.Fatalf("chip within 30 days err=%v, want the generic acknowledgement (nil)", err)
	}
	if got := len(f.store.rowsFor(accVet)); got != 1 {
		t.Fatalf("cooldown created rows: %d", got)
	}

	f.now = f.now.Add(24*time.Hour + time.Second)
	if err := f.svc.RequestByTag(ctx, accVet, accTagCode); err != nil {
		t.Fatalf("after 30 days err=%v", err)
	}
	if got := len(f.store.rowsFor(accVet)); got != 2 {
		t.Fatalf("rows=%d, want a new pending row", got)
	}
}

func TestRequestByChip_CooldownOnOnePetStillRequestsTheOthers(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	ctx := context.Background()
	f.store.rejections[accVet+"/"+accPetA] = f.now.Add(-time.Hour)
	const otherPet = "dddddddd-0000-4000-8000-0000000000d3"
	f.addChipPet(otherPet, accOwnerB)

	if err := f.svc.RequestByChip(ctx, accVet, accChip); err != nil {
		t.Fatalf("err=%v, want generic acknowledgement", err)
	}
	rows := f.store.rowsFor(accVet)
	if len(rows) != 1 || rows[0].PetID != otherPet {
		t.Fatalf("rows=%+v, want only the pet outside cooldown", rows)
	}
}

func TestRequestByChip_OnlyMatchCoolingDownAnswersLikeNoMatch(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	ctx := context.Background()
	f.store.rejections[accVet+"/"+accPetA] = f.now.Add(-time.Hour)

	errNone := f.svc.RequestByChip(ctx, accVet, "111222333444")
	errCooling := f.svc.RequestByChip(ctx, accVet, accChip)
	if errNone != nil || errCooling != nil {
		t.Fatalf("no match err=%v, cooling-only match err=%v; both must be nil", errNone, errCooling)
	}
	if got := len(f.store.rowsFor(accVet)); got != 0 {
		t.Fatalf("rows=%d, want 0", got)
	}
	if logs := f.auditLogs(); len(logs) != 0 {
		t.Fatalf("audit=%v", logs)
	}
}

func TestDecide_SuspendedVetCannotBeApprovedButCanBeRejected(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	ctx := context.Background()
	if err := f.svc.RequestByTag(ctx, accVet, accTagCode); err != nil {
		t.Fatal(err)
	}
	id := f.store.rowsFor(accVet)[0].ID
	// An administrator withdraws the verification.
	f.store.profiles[accVet] = domain.Profile{UserID: accVet, AccountType: domain.AccountVet, ProfessionalName: "Dra. Vera Soto", Clinic: "Clinica Sur"}

	if err := f.svc.Decide(ctx, accOwnerA, id, true); !errors.Is(err, domain.ErrVetSuspended) {
		t.Fatalf("approve err=%v, want ErrVetSuspended", err)
	}
	if _, err := f.store.ActiveFor(ctx, accVet, accPetA, domain.AccountVet); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("suspended vet got access: %v", err)
	}
	if err := f.svc.Decide(ctx, accOwnerA, id, false); err != nil {
		t.Fatalf("reject err=%v", err)
	}
	logs := f.auditLogs()
	if logs[len(logs)-1] != "access_reject:"+accOwnerA+":"+id {
		t.Fatalf("audit=%v", logs)
	}
}

func TestRequest_UnverifiedVetRejected(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	ctx := context.Background()
	f.store.profiles[accVet] = domain.Profile{UserID: accVet, AccountType: domain.AccountVet, ProfessionalName: "X", Clinic: "Y"}

	for _, user := range []string{accVet, accOwnerA, accWalker} {
		if err := f.svc.RequestByChip(ctx, user, accChip); !errors.Is(err, domain.ErrVetNotVerified) {
			t.Fatalf("%s chip err=%v, want ErrVetNotVerified", user, err)
		}
		if err := f.svc.RequestByTag(ctx, user, accTagCode); !errors.Is(err, domain.ErrVetNotVerified) {
			t.Fatalf("%s tag err=%v, want ErrVetNotVerified", user, err)
		}
	}
	if got := len(f.store.rows); got != 0 {
		t.Fatalf("rows=%d", got)
	}
}

func TestRequestByTag_UnknownOrInactiveCodeIsNotFound(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	for _, code := range []string{"K7M2Q9XR4Z", "K7M2Q9XR4Q", "not a code"} {
		if err := f.svc.RequestByTag(context.Background(), accVet, code); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("code %q err=%v, want ErrNotFound", code, err)
		}
	}
}

func TestDecide_OnlyOwnerOfPet(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	ctx := context.Background()
	if err := f.svc.RequestByTag(ctx, accVet, accTagCode); err != nil {
		t.Fatal(err)
	}
	id := f.store.rowsFor(accVet)[0].ID

	for _, actor := range []string{accOwnerB, accVet, accWalker} {
		if err := f.svc.Decide(ctx, actor, id, true); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("%s decide err=%v, want ErrNotFound", actor, err)
		}
	}
	if err := f.svc.Decide(ctx, accOwnerA, "not-a-uuid", true); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("malformed id err=%v", err)
	}
	if err := f.svc.Decide(ctx, accOwnerA, id, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ActiveFor(ctx, accVet, accPetA, domain.AccountVet); err != nil {
		t.Fatalf("approved access not active: %v", err)
	}
	// A decided request cannot be decided again.
	if err := f.svc.Decide(ctx, accOwnerA, id, false); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("second decide err=%v", err)
	}
	logs := f.auditLogs()
	if logs[len(logs)-1] != "access_approve:"+accOwnerA+":"+id {
		t.Fatalf("audit=%v", logs)
	}
}

func TestRevoke_ImmediateEffect(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	ctx := context.Background()
	if err := f.svc.InviteWalker(ctx, accOwnerA, accPetA, "walter@ex.com"); err != nil {
		t.Fatal(err)
	}
	active, err := f.store.ActiveFor(ctx, accWalker, accPetA, domain.AccountWalker)
	if err != nil {
		t.Fatalf("invited walker not active: %v", err)
	}
	if err := f.svc.Revoke(ctx, accOwnerB, active.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign revoke err=%v", err)
	}
	if err := f.svc.Revoke(ctx, accOwnerA, active.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ActiveFor(ctx, accWalker, accPetA, domain.AccountWalker); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("revoked access still active: %v", err)
	}
	list, err := f.svc.ListForPet(ctx, accOwnerA, accPetA)
	if err != nil || len(list) != 0 {
		t.Fatalf("list after revoke=%+v err=%v", list, err)
	}
	logs := f.auditLogs()
	if logs[len(logs)-1] != "access_revoke:"+accOwnerA+":"+active.ID {
		t.Fatalf("audit=%v", logs)
	}
}

func TestInviteWalker_RepeatAfterRevokeCreatesNewRow(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	ctx := context.Background()
	if err := f.svc.InviteWalker(ctx, accOwnerA, accPetA, "walter@ex.com"); err != nil {
		t.Fatal(err)
	}
	first := f.store.rowsFor(accWalker)[0]
	if err := f.svc.Revoke(ctx, accOwnerA, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.InviteWalker(ctx, accOwnerA, accPetA, " walter@ex.com "); err != nil {
		t.Fatal(err)
	}
	rows := f.store.rowsFor(accWalker)
	if len(rows) != 2 || rows[1].ID == first.ID || rows[1].Status != domain.AccessActive || rows[0].Status != domain.AccessRevoked {
		t.Fatalf("rows=%+v, want the revoked row kept and a new active one", rows)
	}
	if len(f.inviter.calls) != 0 {
		t.Fatalf("existing walker must not go through the inviter: %v", f.inviter.calls)
	}
}

func TestInviteWalker_NewEmailDelegatesToInviter(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	ctx := context.Background()
	if err := f.svc.InviteWalker(ctx, accOwnerA, accPetA, "nuevo@ex.com"); err != nil {
		t.Fatal(err)
	}
	if len(f.inviter.calls) != 1 || f.inviter.calls[0] != "nuevo@ex.com|Ana Owner|Luna" {
		t.Fatalf("inviter calls=%v", f.inviter.calls)
	}
	created, _ := f.users.FindByEmail(ctx, "nuevo@ex.com")
	if _, err := f.store.ActiveFor(ctx, created.GetId(), accPetA, domain.AccountWalker); err != nil {
		t.Fatalf("new walker has no active access: %v", err)
	}
	logs := f.auditLogs()
	if len(logs) != 1 || !strings.HasPrefix(logs[0], "access_invite:"+accOwnerA+":") {
		t.Fatalf("audit=%v", logs)
	}
}

func TestInviteWalker_OtherAccountTypeRefused(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	ctx := context.Background()
	// The vet already has a pending request on the pet: a cross-kind grant must not happen.
	if err := f.svc.RequestByTag(ctx, accVet, accTagCode); err != nil {
		t.Fatal(err)
	}
	for _, email := range []string{"vera@ex.com", "ana@ex.com", "beto@ex.com"} {
		if err := f.svc.InviteWalker(ctx, accOwnerA, accPetA, email); !errors.Is(err, domain.ErrEmailOtherAccountType) {
			t.Fatalf("%s err=%v, want ErrEmailOtherAccountType", email, err)
		}
	}
	rows := f.store.rowsFor(accVet)
	if len(rows) != 1 || rows[0].Status != domain.AccessPending || rows[0].Kind != domain.AccountVet {
		t.Fatalf("vet row changed: %+v", rows)
	}
	if len(f.inviter.calls) != 0 {
		t.Fatalf("inviter called: %v", f.inviter.calls)
	}
}

func TestInviteWalker_InviterMustReturnAWalker(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	// An inviter that resolves to a non-walker account (e.g. a race) must not grant.
	f.svc.WithWalkerInviter(stubInviter{id: accVet})
	err := f.svc.InviteWalker(context.Background(), accOwnerA, accPetA, "otro@ex.com")
	if !errors.Is(err, domain.ErrEmailOtherAccountType) {
		t.Fatalf("err=%v", err)
	}
	if got := len(f.store.rowsFor(accVet)); got != 0 {
		t.Fatalf("rows=%d", got)
	}
}

type stubInviter struct{ id string }

func (s stubInviter) EnsureWalker(context.Context, string, string, string) (string, bool, error) {
	return s.id, false, nil
}

func TestInviteWalker_ForeignPetAndBadEmail(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	ctx := context.Background()
	if err := f.svc.InviteWalker(ctx, accOwnerB, accPetA, "walter@ex.com"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign pet err=%v", err)
	}
	var invalid *domain.PetValidationError
	for _, email := range []string{"", "no-at-sign", "Walter <walter@ex.com>"} {
		if err := f.svc.InviteWalker(ctx, accOwnerA, accPetA, email); !errors.As(err, &invalid) {
			t.Fatalf("email %q err=%v, want validation error", email, err)
		}
	}
}

func TestInviteWalker_NoInviterAnswersUnavailableForNewEmails(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	ctx := context.Background()
	f.svc.WithWalkerInviter(nil)
	if err := f.svc.InviteWalker(ctx, accOwnerA, accPetA, "nuevo@ex.com"); !errors.Is(err, domain.ErrInvitationsUnavailable) {
		t.Fatalf("err=%v, want ErrInvitationsUnavailable", err)
	}
	// Existing walkers still work without an inviter.
	if err := f.svc.InviteWalker(ctx, accOwnerA, accPetA, "walter@ex.com"); err != nil {
		t.Fatalf("existing walker err=%v", err)
	}
}

func TestListForPet_WalkerShowsAccountName(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	ctx := context.Background()
	if err := f.svc.InviteWalker(ctx, accOwnerA, accPetA, "walter@ex.com"); err != nil {
		t.Fatal(err)
	}
	list, err := f.svc.ListForPet(ctx, accOwnerA, accPetA)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != "Walter" || list[0].Access.Kind != domain.AccountWalker || list[0].Verified {
		t.Fatalf("list=%+v", list)
	}
}
