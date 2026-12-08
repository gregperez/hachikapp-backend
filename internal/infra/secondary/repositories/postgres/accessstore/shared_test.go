package accessstore_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

// walker creates a user with a walker profile and an active access to petID.
func (f fixture) walkerWithAccess(t *testing.T, email, petID string) string {
	t.Helper()
	id := f.user(t, email)
	if _, err := f.store.UpsertProfile(context.Background(), domain.Profile{UserID: id, AccountType: domain.AccountWalker}); err != nil {
		t.Fatalf("upsert walker profile: %v", err)
	}
	if _, err := f.store.Grant(context.Background(), petID, id, domain.AccountWalker, now, nil); err != nil {
		t.Fatalf("grant walker: %v", err)
	}
	return id
}

func commentNotice(stored domain.WalkerComment, ownerID, petName string) *domain.NotificationDraft {
	return &domain.NotificationDraft{UserID: ownerID, PetID: stored.PetID, Kind: domain.NotificationWalkerComment,
		Payload: domain.NotificationPayload{PetName: petName, WalkerName: stored.WalkerName, Comment: stored.Body}}
}

func comment(walkerID, petID, body string, at time.Time) domain.WalkerComment {
	id := walkerID
	return domain.WalkerComment{PetID: petID, WalkerID: &id, WalkerName: "Walter", Body: body, CreatedAt: at}
}

func TestAccessStore_SharedPetNeedsActiveAccessOfKind(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner := f.user(t, "shared-pet-owner@example.test")
	vet := f.vet(t, "shared-pet-vet@example.test", true)
	petID := f.pet(t, owner, "Luna", "900123456789012")

	if _, err := f.store.SharedPet(ctx, vet, petID, domain.AccountVet); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("no access err=%v", err)
	}
	req, err := f.store.CreateRequest(ctx, petID, vet, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SharedPet(ctx, vet, petID, domain.AccountVet); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("pending err=%v", err)
	}
	if _, err := f.store.Decide(ctx, owner, req.ID, true, now, nil); err != nil {
		t.Fatal(err)
	}
	pet, err := f.store.SharedPet(ctx, vet, petID, domain.AccountVet)
	if err != nil || pet.ID != petID || pet.Name != "Luna" || pet.ChipNumber != "900123456789012" || pet.OwnerID != owner {
		t.Fatalf("active = %+v, %v", pet, err)
	}
	if _, err := f.store.SharedPet(ctx, vet, petID, domain.AccountWalker); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("other kind err=%v", err)
	}
	if _, err := f.store.SharedPet(ctx, vet, "not-a-uuid", domain.AccountVet); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("malformed id err=%v", err)
	}
	if _, err := f.store.Revoke(ctx, owner, req.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SharedPet(ctx, vet, petID, domain.AccountVet); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("revoked err=%v", err)
	}
}

func TestAccessStore_AddWalkerCommentLimitAndNotice(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner := f.user(t, "comment-owner@example.test")
	petID := f.pet(t, owner, "Luna", "")
	walker := f.walkerWithAccess(t, "comment-walker@example.test", petID)
	stranger := f.user(t, "comment-stranger@example.test")
	dayStart := now.Add(-time.Hour)

	// Yesterday's comments do not count toward today's limit.
	if _, err := f.store.AddWalkerComment(ctx, comment(walker, petID, "ayer", dayStart.Add(-time.Minute)), dayStart.Add(-24*time.Hour), 2, nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		stored, err := f.store.AddWalkerComment(ctx, comment(walker, petID, fmt.Sprintf(" hoy %d ", i), now), dayStart, 2, commentNotice)
		if err != nil || stored.ID == "" || stored.Body != fmt.Sprintf(" hoy %d ", i) || !stored.CreatedAt.Equal(now) {
			t.Fatalf("comment %d = %+v, %v", i, stored, err)
		}
	}
	if _, err := f.store.AddWalkerComment(ctx, comment(walker, petID, "tercero", now), dayStart, 2, commentNotice); !errors.Is(err, domain.ErrCommentLimit) {
		t.Fatalf("over limit err=%v, want ErrCommentLimit", err)
	}
	if _, err := f.store.AddWalkerComment(ctx, comment(stranger, petID, "hola", now), dayStart, 2, commentNotice); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("no access err=%v, want ErrNotFound", err)
	}

	// Only the two accepted comments of today notified the owner, bell only.
	var notices, deliveries int
	if err := f.pool.QueryRow(ctx, `SELECT count(*), count(d.id) FROM public.notifications n
LEFT JOIN public.notification_deliveries d ON d.notification_id = n.id
WHERE n.user_id = $1::uuid AND n.kind = 'walker_comment' AND n.payload->>'petName' = 'Luna'
  AND n.payload->>'walkerName' = 'Walter' AND n.payload->>'comment' LIKE ' hoy %'`, owner).Scan(&notices, &deliveries); err != nil {
		t.Fatal(err)
	}
	if notices != 2 || deliveries != 0 {
		t.Fatalf("owner notices=%d deliveries=%d, want 2 and 0", notices, deliveries)
	}

	list, err := f.store.ListWalkerComments(ctx, petID, dayStart, 50)
	if err != nil || len(list) != 2 {
		t.Fatalf("list since today = %+v, %v", list, err)
	}
	all, err := f.store.ListWalkerComments(ctx, petID, dayStart.Add(-48*time.Hour), 50)
	if err != nil || len(all) != 3 || all[2].Body != "ayer" || all[0].WalkerName != "Walter" || all[0].WalkerID == nil || *all[0].WalkerID != walker {
		t.Fatalf("list all = %+v, %v", all, err)
	}
	if !all[0].CreatedAt.After(all[2].CreatedAt) {
		t.Fatalf("not newest first: %+v", all)
	}
	if limited, err := f.store.ListWalkerComments(ctx, petID, dayStart.Add(-48*time.Hour), 1); err != nil || len(limited) != 1 {
		t.Fatalf("limit 1 = %+v, %v", limited, err)
	}
}

func TestAccessStore_AddWalkerCommentRevokedAndNoticeRollback(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner := f.user(t, "comment-rb-owner@example.test")
	petID := f.pet(t, owner, "Toby", "")
	walker := f.walkerWithAccess(t, "comment-rb-walker@example.test", petID)

	// A notice that violates the notifications constraints rolls the comment back.
	bad := func(stored domain.WalkerComment, ownerID, petName string) *domain.NotificationDraft {
		return &domain.NotificationDraft{UserID: ownerID, PetID: stored.PetID, Kind: domain.NotificationTagScanned}
	}
	if _, err := f.store.AddWalkerComment(ctx, comment(walker, petID, "hola", now), now.Add(-time.Hour), 20, ports.CommentNotice(bad)); err == nil {
		t.Fatal("expected the notice to fail")
	}
	if list, _ := f.store.ListWalkerComments(ctx, petID, now.Add(-time.Hour), 50); len(list) != 0 {
		t.Fatalf("comment kept after failed notice: %+v", list)
	}

	accesses, err := f.store.ListForPet(ctx, owner, petID)
	if err != nil || len(accesses) != 1 {
		t.Fatalf("accesses = %+v, %v", accesses, err)
	}
	if _, err := f.store.Revoke(ctx, owner, accesses[0].ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.AddWalkerComment(ctx, comment(walker, petID, "hola", now), now.Add(-time.Hour), 20, nil); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("revoked err=%v, want ErrNotFound", err)
	}
}

func TestAccessStore_AddWalkerCommentLimitHoldsUnderConcurrency(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner := f.user(t, "comment-cc-owner@example.test")
	petID := f.pet(t, owner, "Kira", "")
	walker := f.walkerWithAccess(t, "comment-cc-walker@example.test", petID)

	const limit = 3
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := f.store.AddWalkerComment(ctx, comment(walker, petID, fmt.Sprintf("c%d", i), now), now.Add(-time.Hour), limit, nil)
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	ok, limited := 0, 0
	for err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, domain.ErrCommentLimit):
			limited++
		default:
			t.Fatalf("unexpected err: %v", err)
		}
	}
	if ok != limit || limited != 10-limit {
		t.Fatalf("ok=%d limited=%d, want %d and %d", ok, limited, limit, 10-limit)
	}
}
