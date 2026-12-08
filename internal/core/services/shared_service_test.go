package services_test

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/core/services"
)

const accVetSuspended = "11111111-0000-4000-8000-0000000000a2"

// sharedAccess adds ListPatients to the in-memory access store: pets with an
// active access of the user, by name.
type sharedAccess struct{ *memPetAccess }

func (s sharedAccess) ListPatients(_ context.Context, userID string) ([]domain.Pet, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []domain.Pet{}
	for _, r := range s.rows {
		if r.UserID == userID && r.Status == domain.AccessActive {
			out = append(out, s.pets[r.PetID])
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// memShared mirrors the shared store: pets through an active access of the
// kind, comments limited per (walker, pet) since the day start.
type memShared struct {
	access    *memPetAccess
	comments  []domain.WalkerComment
	notices   []domain.NotificationDraft
	lastSince time.Time
	lastLimit int
}

func (m *memShared) SharedPet(ctx context.Context, userID, petID string, kind domain.AccountType) (domain.Pet, error) {
	if _, err := m.access.ActiveFor(ctx, userID, petID, kind); err != nil {
		return domain.Pet{}, err
	}
	m.access.mu.Lock()
	defer m.access.mu.Unlock()
	return m.access.pets[petID], nil
}

func (m *memShared) AddWalkerComment(ctx context.Context, c domain.WalkerComment, dayStart time.Time, perDay int, notify ports.CommentNotice) (domain.WalkerComment, error) {
	if c.WalkerID == nil {
		return domain.WalkerComment{}, errors.New("walker id required")
	}
	if _, err := m.access.ActiveFor(ctx, *c.WalkerID, c.PetID, domain.AccountWalker); err != nil {
		return domain.WalkerComment{}, err
	}
	count := 0
	for _, prev := range m.comments {
		if prev.PetID == c.PetID && *prev.WalkerID == *c.WalkerID && !prev.CreatedAt.Before(dayStart) {
			count++
		}
	}
	if count >= perDay {
		return domain.WalkerComment{}, domain.ErrCommentLimit
	}
	c.ID = fmt.Sprintf("c-%d", len(m.comments)+1)
	m.comments = append(m.comments, c)
	m.access.mu.Lock()
	pet := m.access.pets[c.PetID]
	m.access.mu.Unlock()
	if notify != nil {
		if d := notify(c, pet.OwnerID, pet.Name); d != nil {
			m.notices = append(m.notices, *d)
		}
	}
	return c, nil
}

func (m *memShared) ListWalkerComments(_ context.Context, petID string, since time.Time, limit int) ([]domain.WalkerComment, error) {
	m.lastSince, m.lastLimit = since, limit
	out := []domain.WalkerComment{}
	for i := len(m.comments) - 1; i >= 0 && len(out) < limit; i-- {
		if c := m.comments[i]; c.PetID == petID && !c.CreatedAt.Before(since) {
			out = append(out, c)
		}
	}
	return out, nil
}

type sharedPhotos map[string]domain.PetPhoto

func (p sharedPhotos) Get(_ context.Context, petID string) (domain.PetPhoto, error) {
	photo, ok := p[petID]
	if !ok {
		return domain.PetPhoto{}, domain.ErrNotFound
	}
	return photo, nil
}
func (p sharedPhotos) Put(context.Context, string, domain.PetPhoto) error { return nil }
func (p sharedPhotos) Delete(context.Context, string) error               { return nil }

type sharedFixture struct {
	svc    *services.SharedService
	access *memPetAccess
	shared *memShared
	now    time.Time
}

func newSharedFixture(t *testing.T) *sharedFixture {
	t.Helper()
	af := newAccessFixture(t)
	store := af.store
	store.profiles[accVetSuspended] = domain.Profile{UserID: accVetSuspended, AccountType: domain.AccountVet, ProfessionalName: "Dr. Suspendido"}
	store.pets[accPetA] = domain.Pet{ID: accPetA, OwnerID: accOwnerA, HasPhoto: true, PetDetails: domain.PetDetails{
		Name: "Luna", Species: domain.PetSpeciesDog, ChipNumber: accChip,
		Owner: domain.PetOwnerContact{FullName: "Ana Owner", Address: "Calle 1", Comuna: "Ñuñoa", Phone: "+56911111111"},
	}}
	shared := &memShared{access: store}
	santiago, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatalf("load zone: %v", err)
	}
	f := &sharedFixture{access: store, shared: shared, now: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)}
	photos := sharedPhotos{accPetA: {ContentType: "image/jpeg", Data: []byte{0xff, 0xd8}}}
	f.svc = services.NewSharedService(sharedAccess{store}, shared, accessPets{store: store}, photos, af.users, santiago).
		WithClock(func() time.Time { return f.now })
	return f
}

// give adds an access row of kind in status for the user on pet A.
func (f *sharedFixture) give(userID string, kind domain.AccountType, status domain.AccessStatus) {
	f.access.mu.Lock()
	defer f.access.mu.Unlock()
	f.access.insert(accPetA, userID, kind, status, f.now)
}

func isNotFound(err error) bool { return errors.Is(err, domain.ErrNotFound) }

func TestSharedPet_PendingRejectedRevokedAre404(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tc := range []struct {
		user string
		kind domain.AccountType
	}{{accVet, domain.AccountVet}, {accWalker, domain.AccountWalker}} {
		for _, status := range []domain.AccessStatus{domain.AccessPending, domain.AccessRejected, domain.AccessRevoked} {
			f := newSharedFixture(t)
			f.give(tc.user, tc.kind, status)
			if _, err := f.svc.GetPet(ctx, tc.user, accPetA); !isNotFound(err) {
				t.Fatalf("%s %s GetPet err=%v, want ErrNotFound", tc.kind, status, err)
			}
			if _, err := f.svc.GetPhoto(ctx, tc.user, accPetA); !isNotFound(err) {
				t.Fatalf("%s %s GetPhoto err=%v, want ErrNotFound", tc.kind, status, err)
			}
			if list, err := f.svc.ListMine(ctx, tc.user); err != nil || len(list) != 0 {
				t.Fatalf("%s %s ListMine = %v, %v; want empty", tc.kind, status, list, err)
			}
		}
		f := newSharedFixture(t)
		f.give(tc.user, tc.kind, domain.AccessActive)
		view, err := f.svc.GetPet(ctx, tc.user, accPetA)
		if err != nil || view.Pet.ID != accPetA || view.Kind != tc.kind {
			t.Fatalf("%s active GetPet = %+v, %v", tc.kind, view, err)
		}
		if photo, err := f.svc.GetPhoto(ctx, tc.user, accPetA); err != nil || photo.ContentType != "image/jpeg" {
			t.Fatalf("%s active GetPhoto = %+v, %v", tc.kind, photo, err)
		}
		list, err := f.svc.ListMine(ctx, tc.user)
		if err != nil || len(list) != 1 || list[0].Pet.ID != accPetA || list[0].Kind != tc.kind {
			t.Fatalf("%s active ListMine = %+v, %v", tc.kind, list, err)
		}
		if _, err := f.svc.GetPet(ctx, tc.user, accPetB); !isNotFound(err) {
			t.Fatalf("%s foreign pet err=%v, want ErrNotFound", tc.kind, err)
		}
		if _, err := f.svc.GetPet(ctx, tc.user, "not-a-uuid"); !isNotFound(err) {
			t.Fatalf("%s malformed id err=%v, want ErrNotFound", tc.kind, err)
		}
	}
}

func TestSharedPet_UnverifiedVetIs404(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newSharedFixture(t)
	f.give(accVetSuspended, domain.AccountVet, domain.AccessActive)

	if _, err := f.svc.GetPet(ctx, accVetSuspended, accPetA); !isNotFound(err) {
		t.Fatalf("GetPet err=%v, want ErrNotFound", err)
	}
	if _, err := f.svc.GetPhoto(ctx, accVetSuspended, accPetA); !isNotFound(err) {
		t.Fatalf("GetPhoto err=%v, want ErrNotFound", err)
	}
	if list, err := f.svc.ListMine(ctx, accVetSuspended); err != nil || len(list) != 0 {
		t.Fatalf("ListMine = %v, %v; want empty for a suspended vet", list, err)
	}
}

func TestSharedPet_OwnersHaveNoSharedViews(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newSharedFixture(t)
	if _, err := f.svc.ListMine(ctx, accOwnerA); !isNotFound(err) {
		t.Fatalf("owner ListMine err=%v, want ErrNotFound", err)
	}
	if _, err := f.svc.GetPet(ctx, accOwnerA, accPetA); !isNotFound(err) {
		t.Fatalf("owner GetPet of own pet err=%v, want ErrNotFound", err)
	}
	if _, err := f.svc.GetPhoto(ctx, accOwnerA, accPetA); !isNotFound(err) {
		t.Fatalf("owner GetPhoto err=%v, want ErrNotFound", err)
	}
}

func TestSharedPet_NoPhotoIs404(t *testing.T) {
	t.Parallel()
	f := newSharedFixture(t)
	f.give(accWalker, domain.AccountWalker, domain.AccessActive)
	f.access.mu.Lock()
	pet := f.access.pets[accPetA]
	pet.HasPhoto = false
	f.access.pets[accPetA] = pet
	f.access.mu.Unlock()
	if _, err := f.svc.GetPhoto(context.Background(), accWalker, accPetA); !isNotFound(err) {
		t.Fatalf("GetPhoto without photo err=%v, want ErrNotFound", err)
	}
}

func TestAddComment_DailyLimit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newSharedFixture(t)
	f.give(accWalker, domain.AccountWalker, domain.AccessActive)

	// 2026-12-08 02:30 UTC is 23:30 of December 7 in Santiago (UTC-3).
	f.now = time.Date(2026, 12, 8, 2, 30, 0, 0, time.UTC)
	for i := 0; i < domain.MaxWalkerCommentsPerDay; i++ {
		if err := f.svc.AddComment(ctx, accWalker, accPetA, fmt.Sprintf("paseo %d", i)); err != nil {
			t.Fatalf("comment %d: %v", i+1, err)
		}
	}
	if err := f.svc.AddComment(ctx, accWalker, accPetA, "uno más"); !errors.Is(err, domain.ErrCommentLimit) {
		t.Fatalf("comment 21 err=%v, want ErrCommentLimit", err)
	}
	// 03:30 UTC is 00:30 of December 8 in Santiago: a new day.
	f.now = time.Date(2026, 12, 8, 3, 30, 0, 0, time.UTC)
	if err := f.svc.AddComment(ctx, accWalker, accPetA, "nuevo día"); err != nil {
		t.Fatalf("first comment of the next Chile day: %v", err)
	}
	if got := len(f.shared.comments); got != domain.MaxWalkerCommentsPerDay+1 {
		t.Fatalf("stored comments=%d, want %d", got, domain.MaxWalkerCommentsPerDay+1)
	}
}

func TestAddComment_OnlyWalkerWithActiveAccess(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// A vet with an active access cannot comment.
	f := newSharedFixture(t)
	f.give(accVet, domain.AccountVet, domain.AccessActive)
	if err := f.svc.AddComment(ctx, accVet, accPetA, "hola"); !isNotFound(err) {
		t.Fatalf("vet err=%v, want ErrNotFound", err)
	}
	// The owner cannot comment on their own pet.
	if err := f.svc.AddComment(ctx, accOwnerA, accPetA, "hola"); !isNotFound(err) {
		t.Fatalf("owner err=%v, want ErrNotFound", err)
	}
	// A walker without access, or with a pending or revoked one, cannot comment.
	if err := f.svc.AddComment(ctx, accWalker, accPetA, "hola"); !isNotFound(err) {
		t.Fatalf("walker without access err=%v, want ErrNotFound", err)
	}
	f.give(accWalker, domain.AccountWalker, domain.AccessRevoked)
	if err := f.svc.AddComment(ctx, accWalker, accPetA, "hola"); !isNotFound(err) {
		t.Fatalf("revoked walker err=%v, want ErrNotFound", err)
	}
	if len(f.shared.comments) != 0 || len(f.shared.notices) != 0 {
		t.Fatalf("refused comments stored: %v / %v", f.shared.comments, f.shared.notices)
	}

	// A walker with an active access comments; the owner gets a bell notice.
	f.give(accWalker, domain.AccountWalker, domain.AccessActive)
	if err := f.svc.AddComment(ctx, accWalker, accPetA, "  Paseo tranquilo, tomó agua.  "); err != nil {
		t.Fatalf("active walker: %v", err)
	}
	if len(f.shared.comments) != 1 {
		t.Fatalf("comments = %v", f.shared.comments)
	}
	c := f.shared.comments[0]
	if c.Body != "Paseo tranquilo, tomó agua." || c.WalkerName != "Walter" || c.WalkerID == nil || *c.WalkerID != accWalker ||
		c.PetID != accPetA || !c.CreatedAt.Equal(f.now) {
		t.Fatalf("stored comment = %+v", c)
	}
	if len(f.shared.notices) != 1 {
		t.Fatalf("notices = %v", f.shared.notices)
	}
	n := f.shared.notices[0]
	want := domain.NotificationPayload{PetName: "Luna", WalkerName: "Walter", Comment: "Paseo tranquilo, tomó agua."}
	if n.UserID != accOwnerA || n.PetID != accPetA || n.Kind != domain.NotificationWalkerComment || n.Email || n.Payload != want {
		t.Fatalf("notice = %+v", n)
	}
}

func TestAddComment_BodyValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newSharedFixture(t)
	f.give(accWalker, domain.AccountWalker, domain.AccessActive)

	for name, tc := range map[string]struct {
		body string
		code string
	}{
		"empty":      {"", "required"},
		"blank":      {" \n\t ", "required"},
		"501 runes":  {strings.Repeat("ñ", domain.MaxWalkerCommentLength+1), "length"},
		"padded 501": {"  " + strings.Repeat("a", domain.MaxWalkerCommentLength+1) + "  ", "length"},
	} {
		err := f.svc.AddComment(ctx, accWalker, accPetA, tc.body)
		var invalid *domain.PetValidationError
		if !errors.As(err, &invalid) || len(invalid.Issues) != 1 || invalid.Issues[0] != (domain.PetFieldIssue{Field: "body", Code: tc.code}) {
			t.Fatalf("%s: err=%v, want body:%s", name, err, tc.code)
		}
	}
	// 500 two-byte characters fit: the limit counts characters, not bytes.
	if err := f.svc.AddComment(ctx, accWalker, accPetA, "  "+strings.Repeat("ñ", domain.MaxWalkerCommentLength)+"  "); err != nil {
		t.Fatalf("500 characters: %v", err)
	}
	if len(f.shared.comments) != 1 {
		t.Fatalf("comments = %d, want 1", len(f.shared.comments))
	}
}

func TestListComments_OwnerOnlyLast30Days(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newSharedFixture(t)
	f.give(accWalker, domain.AccountWalker, domain.AccessActive)
	if err := f.svc.AddComment(ctx, accWalker, accPetA, "primero"); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Hour)
	if err := f.svc.AddComment(ctx, accWalker, accPetA, "segundo"); err != nil {
		t.Fatal(err)
	}

	for _, who := range []string{accOwnerB, accWalker, accVet} {
		if _, err := f.svc.ListComments(ctx, who, accPetA); !isNotFound(err) {
			t.Fatalf("%s ListComments err=%v, want ErrNotFound", who, err)
		}
	}
	list, err := f.svc.ListComments(ctx, accOwnerA, accPetA)
	if err != nil || len(list) != 2 || list[0].Body != "segundo" || list[1].Body != "primero" {
		t.Fatalf("owner list = %+v, %v", list, err)
	}
	if !f.shared.lastSince.Equal(f.now.Add(-domain.WalkerCommentWindow)) || f.shared.lastLimit != domain.MaxWalkerCommentsListed {
		t.Fatalf("store asked since=%v limit=%d", f.shared.lastSince, f.shared.lastLimit)
	}
}
