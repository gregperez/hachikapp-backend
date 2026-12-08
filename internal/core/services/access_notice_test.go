package services_test

import (
	"context"
	"testing"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

func TestRequest_NotifiesOwnerWithVetAndClinic(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	ctx := context.Background()
	if err := f.svc.RequestByTag(ctx, accVet, accTagCode); err != nil {
		t.Fatal(err)
	}
	// The duplicate request opens nothing and notifies nobody.
	if err := f.svc.RequestByTag(ctx, accVet, accTagCode); err != nil {
		t.Fatal(err)
	}
	got := f.store.drafts()
	if len(got) != 1 {
		t.Fatalf("drafts = %+v", got)
	}
	want := domain.NotificationDraft{
		UserID: accOwnerA, PetID: accPetA, Kind: domain.NotificationAccessRequested, Email: true,
		Payload: domain.NotificationPayload{PetName: "Luna", VetName: "Dra. Vera Soto", Clinic: "Clinica Sur"},
	}
	if got[0] != want {
		t.Fatalf("draft = %+v, want %+v", got[0], want)
	}
}

func TestRequestByChip_EachOwnerNotified(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	const otherPet = "dddddddd-0000-4000-8000-0000000000d9"
	f.addChipPet(otherPet, accOwnerB)
	if err := f.svc.RequestByChip(context.Background(), accVet, accChip); err != nil {
		t.Fatal(err)
	}
	byOwner := map[string]domain.NotificationDraft{}
	for _, d := range f.store.drafts() {
		byOwner[d.UserID] = d
	}
	if len(byOwner) != 2 || byOwner[accOwnerA].PetID != accPetA || byOwner[accOwnerB].PetID != otherPet {
		t.Fatalf("drafts = %+v", f.store.drafts())
	}
	for _, d := range byOwner {
		if d.Kind != domain.NotificationAccessRequested || !d.Email || d.Payload.Clinic != "Clinica Sur" {
			t.Fatalf("draft = %+v", d)
		}
	}
}

func TestDecide_NotifiesVet(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, approve := range []bool{true, false} {
		f := newAccessFixture(t)
		if err := f.svc.RequestByTag(ctx, accVet, accTagCode); err != nil {
			t.Fatal(err)
		}
		id := f.store.rowsFor(accVet)[0].ID
		if err := f.svc.Decide(ctx, accOwnerA, id, approve); err != nil {
			t.Fatal(err)
		}
		got := f.store.drafts()
		if len(got) != 2 {
			t.Fatalf("approve=%v drafts = %+v", approve, got)
		}
		want := domain.NotificationDraft{
			UserID: accVet, PetID: accPetA, Kind: domain.NotificationAccessDecided, Email: true,
			Payload: domain.NotificationPayload{Decision: domain.AccessDecisionRejected},
		}
		if approve {
			want.Payload = domain.NotificationPayload{PetName: "Luna", Decision: domain.AccessDecisionApproved}
		}
		if got[1] != want {
			t.Fatalf("approve=%v draft = %+v, want %+v", approve, got[1], want)
		}
	}
}

func TestInviteWalker_ExistingWalkerGetsBellOnly(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	ctx := context.Background()
	if err := f.svc.InviteWalker(ctx, accOwnerA, accPetA, "walter@ex.com"); err != nil {
		t.Fatal(err)
	}
	// Inviting again while active grants nothing new and notifies nobody.
	if err := f.svc.InviteWalker(ctx, accOwnerA, accPetA, "walter@ex.com"); err != nil {
		t.Fatal(err)
	}
	got := f.store.drafts()
	want := domain.NotificationDraft{
		UserID: accWalker, PetID: accPetA, Kind: domain.NotificationAccessDecided,
		Payload: domain.NotificationPayload{PetName: "Luna", Decision: domain.AccessDecisionInvited},
	}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("drafts = %+v, want [%+v]", got, want)
	}
}

func TestInviteWalker_NewAccountGetsNoBell(t *testing.T) {
	t.Parallel()
	f := newAccessFixture(t)
	if err := f.svc.InviteWalker(context.Background(), accOwnerA, accPetA, "nuevo@ex.com"); err != nil {
		t.Fatal(err)
	}
	if got := f.store.drafts(); len(got) != 0 {
		t.Fatalf("drafts = %+v, the invitation email is the notice", got)
	}
}
