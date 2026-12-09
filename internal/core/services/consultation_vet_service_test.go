package services_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/core/services"
)

// memConsultationStore is what the tests need of the package's in-memory store.
type memConsultationStore interface {
	ports.ConsultationPort
	ports.HistoryPort
	Calls() int
	ClearSigner(id string)
	AddDose(v domain.Vaccine, superseded bool)
}

type vetConsultationFixture struct {
	*sharedFixture
	svc   *services.ConsultationService
	store memConsultationStore
}

// newVetConsultationFixture shares pet A (owner A) with nobody yet; accVet
// and accVet2 are verified vets, accVetSuspended is not.
func newVetConsultationFixture(t *testing.T) *vetConsultationFixture {
	t.Helper()
	vf := newVetVaccineFixture(t)
	santiago, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatalf("load zone: %v", err)
	}
	store := services.NewMemConsultations()
	f := &vetConsultationFixture{sharedFixture: vf.sharedFixture, store: store}
	f.svc = services.NewConsultationService(store, accessPets{store: vf.access}, santiago).
		WithVetAccess(sharedAccess{vf.access}, vf.shared).
		WithClock(func() time.Time { return vf.now })
	return f
}

func (f *vetConsultationFixture) setStatus(userID string, status domain.AccessStatus) {
	(&vetVaccineFixture{sharedFixture: f.sharedFixture}).setStatus(userID, status)
}

func (f *vetConsultationFixture) setVerified(userID string, verified bool) {
	(&vetVaccineFixture{sharedFixture: f.sharedFixture}).setVerified(userID, verified)
}

func consultationOn(on string) domain.ConsultationInput {
	return domain.ConsultationInput{Kind: domain.ConsultationControl, OccurredOn: on}
}

func (f *vetConsultationFixture) vetCreate(t *testing.T, vetID string, in domain.ConsultationInput) domain.ConsultationView {
	t.Helper()
	c, err := f.svc.CreateAsVet(context.Background(), vetID, accPetA, in)
	if err != nil {
		t.Fatalf("vet create: %v", err)
	}
	return c
}

func (f *vetConsultationFixture) ownerCreate(t *testing.T, in domain.ConsultationInput) domain.ConsultationView {
	t.Helper()
	c, err := f.svc.Create(context.Background(), accOwnerA, accPetA, in)
	if err != nil {
		t.Fatalf("owner create: %v", err)
	}
	return c
}

func (f *vetConsultationFixture) ownerView(t *testing.T, id string) domain.ConsultationView {
	t.Helper()
	c, err := f.svc.Get(context.Background(), accOwnerA, accPetA, id)
	if err != nil {
		t.Fatalf("owner get: %v", err)
	}
	return c
}

var pdfDoc = []byte("%PDF-1.4 ficha")

func TestVetCreatesSignedConsultation(t *testing.T) {
	f := newVetConsultationFixture(t)
	ctx := context.Background()
	f.give(accVet, domain.AccountVet, domain.AccessActive)
	in := consultationOn("2026-12-01")
	in.DoctorName, in.Place, in.Diagnosis = "Impostor", "Otra", "Otitis"
	c := f.vetCreate(t, accVet, in)
	if c.OwnerID != accOwnerA || c.RecordedBy != accVet || c.RecordedByLabel != "Dra. Vera Soto, Clinica Sur" ||
		c.DoctorName != "Dra. Vera Soto" || c.Place != "Clinica Sur" || c.Diagnosis != "Otitis" || !c.SignedByViewer {
		t.Fatalf("signed=%+v", c)
	}
	// Validation applies to vets too, before the store.
	before := f.store.Calls()
	if _, err := f.svc.CreateAsVet(ctx, accVet, accPetA, consultationOn("2026-12-31")); err == nil {
		t.Fatal("future consultation accepted")
	}
	if f.store.Calls() != before {
		t.Fatal("invalid input reached the store")
	}

	// The owner sees it locked while the vet's access is active.
	v := f.ownerView(t, c.ID)
	if !v.Locked || v.Deletable || v.SignedByViewer {
		t.Fatalf("owner view locked=%v deletable=%v signedByViewer=%v", v.Locked, v.Deletable, v.SignedByViewer)
	}
	list, err := f.svc.List(ctx, accOwnerA, accPetA)
	if err != nil || len(list) != 1 || !list[0].Locked {
		t.Fatalf("owner list=%+v err=%v", list, err)
	}
}

func TestVetEditsOnlyItsSignedConsultations(t *testing.T) {
	f := newVetConsultationFixture(t)
	ctx := context.Background()
	f.give(accVet, domain.AccountVet, domain.AccessActive)
	f.give(accVet2, domain.AccountVet, domain.AccessActive)
	own := f.ownerCreate(t, consultationOn("2026-11-01"))
	mine := f.vetCreate(t, accVet, consultationOn("2026-11-02"))
	theirs := f.vetCreate(t, accVet2, consultationOn("2026-11-03"))
	ownAtt, err := f.svc.PutAttachment(ctx, accOwnerA, accPetA, own.ID, pdfDoc, "a.pdf", "")
	if err != nil {
		t.Fatal(err)
	}

	// Reads cover every consultation of the pet, with SignedByViewer.
	list, err := f.svc.ListAsVet(ctx, accVet, accPetA)
	if err != nil || len(list) != 3 {
		t.Fatalf("vet list=%+v err=%v", list, err)
	}
	for _, c := range list {
		if c.SignedByViewer != (c.ID == mine.ID) {
			t.Fatalf("%s signedByViewer=%v", c.ID, c.SignedByViewer)
		}
	}
	if got, err := f.svc.GetAsVet(ctx, accVet, accPetA, own.ID); err != nil || got.ID != own.ID || got.SignedByViewer {
		t.Fatalf("vet get owner consultation=%+v err=%v", got, err)
	}
	if got, err := f.svc.GetAttachmentAsVet(ctx, accVet, accPetA, own.ID, ownAtt.ID); err != nil || got.ID != ownAtt.ID {
		t.Fatalf("vet get owner attachment=%+v err=%v", got, err)
	}

	// Writes only on its own signed consultation; others are not found.
	for _, id := range []string{own.ID, theirs.ID} {
		edit := consultationOn("2026-11-05")
		edit.Version = 1
		if _, err := f.svc.UpdateAsVet(ctx, accVet, accPetA, id, edit); !isNotFound(err) {
			t.Fatalf("update %s err=%v", id, err)
		}
		if err := f.svc.DeleteAsVet(ctx, accVet, accPetA, id); !isNotFound(err) {
			t.Fatalf("delete %s err=%v", id, err)
		}
		if _, err := f.svc.PutAttachmentAsVet(ctx, accVet, accPetA, id, pdfDoc, "", ""); !isNotFound(err) {
			t.Fatalf("put attachment %s err=%v", id, err)
		}
		if err := f.svc.DeleteAttachmentAsVet(ctx, accVet, accPetA, id, ownAtt.ID); !isNotFound(err) {
			t.Fatalf("delete attachment %s err=%v", id, err)
		}
	}
	if got := f.ownerView(t, own.ID); got.Version != own.Version || got.AttachmentCount != 1 {
		t.Fatalf("owner consultation changed: %+v", got)
	}

	// Its own: the doctor, place and signature stay as signed.
	edit := consultationOn("2026-11-04")
	edit.DoctorName, edit.Place, edit.Diagnosis = "Otro", "Otro lugar", "Control sano"
	if _, err := f.svc.UpdateAsVet(ctx, accVet, accPetA, mine.ID, edit); err == nil {
		t.Fatal("update without version accepted")
	}
	edit.Version = mine.Version
	updated, err := f.svc.UpdateAsVet(ctx, accVet, accPetA, mine.ID, edit)
	if err != nil || updated.Diagnosis != "Control sano" || updated.DoctorName != mine.DoctorName || updated.Place != mine.Place ||
		updated.RecordedBy != accVet || updated.RecordedByLabel != mine.RecordedByLabel || !updated.SignedByViewer {
		t.Fatalf("vet update=%+v err=%v", updated, err)
	}
	att, err := f.svc.PutAttachmentAsVet(ctx, accVet, accPetA, mine.ID, pdfDoc, "orden.pdf", "application/pdf")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.DeleteAttachmentAsVet(ctx, accVet, accPetA, mine.ID, att.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.DeleteAsVet(ctx, accVet, accPetA, mine.ID); err != nil {
		t.Fatal(err)
	}
}

func TestOwnerAndSignedConsultationFollowSignerAccess(t *testing.T) {
	f := newVetConsultationFixture(t)
	ctx := context.Background()
	f.give(accVet, domain.AccountVet, domain.AccessActive)
	signed := f.vetCreate(t, accVet, consultationOn("2026-12-01"))
	att, err := f.svc.PutAttachmentAsVet(ctx, accVet, accPetA, signed.ID, pdfDoc, "", "")
	if err != nil {
		t.Fatal(err)
	}

	ownerWrites := func() map[string]error {
		edit := consultationOn("2026-11-30")
		edit.Version = signed.Version
		_, update := f.svc.Update(ctx, accOwnerA, accPetA, signed.ID, edit)
		_, put := f.svc.PutAttachment(ctx, accOwnerA, accPetA, signed.ID, pdfDoc, "", "")
		return map[string]error{
			"update":            update,
			"put attachment":    put,
			"delete attachment": f.svc.DeleteAttachment(ctx, accOwnerA, accPetA, signed.ID, att.ID),
		}
	}

	// Active vet: everything is locked for the owner, delete included.
	for op, err := range ownerWrites() {
		if !errors.Is(err, domain.ErrConsultationLocked) {
			t.Fatalf("active vet: owner %s err=%v, want locked", op, err)
		}
	}
	if err := f.svc.Delete(ctx, accOwnerA, accPetA, signed.ID); !errors.Is(err, domain.ErrConsultationLocked) {
		t.Fatalf("active vet: owner delete err=%v, want locked", err)
	}

	// Each way of losing the access unlocks deleting only.
	for _, lose := range []struct {
		name          string
		apply, revert func()
	}{
		{"revoked", func() { f.setStatus(accVet, domain.AccessRevoked) }, func() { f.setStatus(accVet, domain.AccessActive) }},
		{"rejected", func() { f.setStatus(accVet, domain.AccessRejected) }, func() { f.setStatus(accVet, domain.AccessActive) }},
		{"unverified", func() { f.setVerified(accVet, false) }, func() { f.setVerified(accVet, true) }},
	} {
		lose.apply()
		v := f.ownerView(t, signed.ID)
		if v.Locked || !v.Deletable {
			t.Fatalf("%s: owner view locked=%v deletable=%v", lose.name, v.Locked, v.Deletable)
		}
		for op, err := range ownerWrites() {
			if !errors.Is(err, domain.ErrConsultationLocked) {
				t.Fatalf("%s: owner %s err=%v, want locked", lose.name, op, err)
			}
		}
		// The vet lost its writes (and reads) too.
		edit := consultationOn("2026-11-30")
		edit.Version = signed.Version
		if _, err := f.svc.UpdateAsVet(ctx, accVet, accPetA, signed.ID, edit); !isNotFound(err) {
			t.Fatalf("%s: vet update err=%v", lose.name, err)
		}
		lose.revert()
	}

	f.setStatus(accVet, domain.AccessRevoked)
	if err := f.svc.Delete(ctx, accOwnerA, accPetA, signed.ID); err != nil {
		t.Fatalf("owner delete after revocation: %v", err)
	}
	if _, err := f.svc.Get(ctx, accOwnerA, accPetA, signed.ID); !isNotFound(err) {
		t.Fatalf("deleted consultation err=%v", err)
	}
}

func TestSignedConsultationOfDeletedVetIsDeletable(t *testing.T) {
	f := newVetConsultationFixture(t)
	f.give(accVet, domain.AccountVet, domain.AccessActive)
	signed := f.vetCreate(t, accVet, consultationOn("2026-12-01"))
	f.store.ClearSigner(signed.ID)
	v := f.ownerView(t, signed.ID)
	if !v.Signed() || v.Locked || !v.Deletable {
		t.Fatalf("view=%+v", v)
	}
	edit := consultationOn("2026-11-30")
	edit.Version = signed.Version
	if _, err := f.svc.Update(context.Background(), accOwnerA, accPetA, signed.ID, edit); !errors.Is(err, domain.ErrConsultationLocked) {
		t.Fatalf("owner update err=%v", err)
	}
	if err := f.svc.Delete(context.Background(), accOwnerA, accPetA, signed.ID); err != nil {
		t.Fatalf("owner delete: %v", err)
	}
}

func TestVetWithoutActiveAccessGetsNothing(t *testing.T) {
	ctx := context.Background()
	type actor struct {
		name  string
		user  string
		setup func(f *vetConsultationFixture)
	}
	actors := []actor{
		{"no access", accVet, func(*vetConsultationFixture) {}},
		{"pending", accVet, func(f *vetConsultationFixture) { f.give(accVet, domain.AccountVet, domain.AccessPending) }},
		{"rejected", accVet, func(f *vetConsultationFixture) { f.give(accVet, domain.AccountVet, domain.AccessRejected) }},
		{"revoked", accVet, func(f *vetConsultationFixture) { f.give(accVet, domain.AccountVet, domain.AccessRevoked) }},
		{"unverified", accVetSuspended, func(f *vetConsultationFixture) {
			f.give(accVetSuspended, domain.AccountVet, domain.AccessActive)
		}},
		{"walker", accWalker, func(f *vetConsultationFixture) { f.give(accWalker, domain.AccountWalker, domain.AccessActive) }},
		{"owner of another pet", accOwnerB, func(*vetConsultationFixture) {}},
	}
	for _, a := range actors {
		t.Run(a.name, func(t *testing.T) {
			f := newVetConsultationFixture(t)
			a.setup(f)
			own := f.ownerCreate(t, consultationOn("2026-11-01"))
			att, err := f.svc.PutAttachment(ctx, accOwnerA, accPetA, own.ID, pdfDoc, "", "")
			if err != nil {
				t.Fatal(err)
			}
			before := f.store.Calls()
			edit := consultationOn("2026-11-02")
			edit.Version = 1
			_, list := f.svc.ListAsVet(ctx, a.user, accPetA)
			_, get := f.svc.GetAsVet(ctx, a.user, accPetA, own.ID)
			_, create := f.svc.CreateAsVet(ctx, a.user, accPetA, consultationOn("2026-11-02"))
			_, update := f.svc.UpdateAsVet(ctx, a.user, accPetA, own.ID, edit)
			_, put := f.svc.PutAttachmentAsVet(ctx, a.user, accPetA, own.ID, pdfDoc, "", "")
			_, getAtt := f.svc.GetAttachmentAsVet(ctx, a.user, accPetA, own.ID, att.ID)
			for op, err := range map[string]error{
				"list": list, "get": get, "create": create, "update": update,
				"delete": f.svc.DeleteAsVet(ctx, a.user, accPetA, own.ID), "put attachment": put,
				"get attachment": getAtt, "delete attachment": f.svc.DeleteAttachmentAsVet(ctx, a.user, accPetA, own.ID, att.ID),
			} {
				if !isNotFound(err) {
					t.Fatalf("%s err=%v, want not found", op, err)
				}
			}
			if f.store.Calls() != before {
				t.Fatal("a denied request reached the store")
			}
		})
	}
}

func TestVetForeignPetAndLimit(t *testing.T) {
	f := newVetConsultationFixture(t)
	ctx := context.Background()
	f.give(accVet, domain.AccountVet, domain.AccessActive)
	// Pet B has no access row for the vet.
	if _, err := f.svc.ListAsVet(ctx, accVet, accPetB); !isNotFound(err) {
		t.Fatalf("pet B err=%v", err)
	}
	if _, err := f.svc.CreateAsVet(ctx, accVet, accPetB, consultationOn("2026-12-01")); !isNotFound(err) {
		t.Fatalf("pet B create err=%v", err)
	}
	if _, err := f.svc.ListAsVet(ctx, accVet, "not-a-uuid"); !isNotFound(err) {
		t.Fatalf("invalid pet err=%v", err)
	}
	// The limit counts the owner's and the vet's consultations alike.
	for i := 0; i < domain.MaxConsultationsPerPet-1; i++ {
		f.ownerCreate(t, consultationOn("2026-01-01"))
	}
	f.vetCreate(t, accVet, consultationOn("2026-12-01"))
	if _, err := f.svc.CreateAsVet(ctx, accVet, accPetA, consultationOn("2026-12-01")); !errors.Is(err, domain.ErrConsultationLimitReached) {
		t.Fatalf("vet 501st err=%v", err)
	}
	if _, err := f.svc.Create(ctx, accOwnerA, accPetA, consultationOn("2026-12-01")); !errors.Is(err, domain.ErrConsultationLimitReached) {
		t.Fatalf("owner 501st err=%v", err)
	}
}
