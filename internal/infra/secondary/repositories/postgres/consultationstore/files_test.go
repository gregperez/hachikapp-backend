package consultationstore_test

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

func pdf(name string) domain.ConsultationAttachment {
	return domain.ConsultationAttachment{ContentType: "application/pdf", Filename: name, Data: []byte("%PDF-1.4 " + name)}
}

func TestAttachmentRoundTripKeepsVersion(t *testing.T) {
	f := newFixture(t, "consult-files@example.test")
	ctx := context.Background()
	c := f.create(t, f.consultation("2026-10-01", ""))
	img := domain.ConsultationAttachment{ContentType: "image/jpeg", Filename: "ficha.jpg", Data: []byte{0xff, 0xd8, 0xff, 1}}
	a, err := f.store.PutAttachment(ctx, f.ownerID, f.petID, c.ID, img)
	if err != nil {
		t.Fatal(err)
	}
	if a.ID == "" || a.ConsultationID != c.ID || a.CreatedAt.IsZero() || a.ContentType != "image/jpeg" || a.Filename != "ficha.jpg" {
		t.Fatalf("put=%+v", a)
	}
	b, err := f.store.PutAttachment(ctx, f.ownerID, f.petID, c.ID, pdf("examen.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.store.GetAttachment(ctx, f.ownerID, f.petID, c.ID, a.ID)
	if err != nil || !bytes.Equal(got.Data, img.Data) || got.Filename != "ficha.jpg" || got.ContentType != "image/jpeg" ||
		got.ConsultationID != c.ID || got.ID != a.ID {
		t.Fatalf("get=%+v err=%v", got, err)
	}
	stored, err := f.store.Get(ctx, f.ownerID, f.petID, c.ID)
	if err != nil || stored.AttachmentCount != 2 || stored.Version != c.Version {
		t.Fatalf("after puts=%+v err=%v", stored, err)
	}
	if err := f.store.DeleteAttachment(ctx, f.ownerID, f.petID, c.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.store.DeleteAttachment(ctx, f.ownerID, f.petID, c.ID, a.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("delete twice err=%v", err)
	}
	if _, err := f.store.GetAttachment(ctx, f.ownerID, f.petID, c.ID, a.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("get deleted err=%v", err)
	}
	stored, err = f.store.Get(ctx, f.ownerID, f.petID, c.ID)
	if err != nil || stored.AttachmentCount != 1 || stored.Version != c.Version {
		t.Fatalf("after delete=%+v err=%v", stored, err)
	}
	if _, err := f.store.GetAttachment(ctx, f.ownerID, f.petID, c.ID, b.ID); err != nil {
		t.Fatalf("other attachment: %v", err)
	}
}

func TestAttachmentLimit10(t *testing.T) {
	f := newFixture(t, "consult-files-limit@example.test")
	ctx := context.Background()
	c := f.create(t, f.consultation("2026-10-01", ""))
	other := f.create(t, f.consultation("2026-10-02", ""))
	var first domain.ConsultationAttachment
	for i := 0; i < domain.MaxAttachmentsPerConsultation; i++ {
		a, err := f.store.PutAttachment(ctx, f.ownerID, f.petID, c.ID, pdf("a.pdf"))
		if err != nil {
			t.Fatalf("attachment %d: %v", i+1, err)
		}
		if i == 0 {
			first = a
		}
	}
	if _, err := f.store.PutAttachment(ctx, f.ownerID, f.petID, c.ID, pdf("b.pdf")); !errors.Is(err, domain.ErrAttachmentLimitReached) {
		t.Fatalf("11th attachment err=%v", err)
	}
	if n := f.fileCount(t, c.ID); n != domain.MaxAttachmentsPerConsultation {
		t.Fatalf("files=%d", n)
	}
	// The limit is per consultation, and deleting one frees a slot.
	if _, err := f.store.PutAttachment(ctx, f.ownerID, f.petID, other.ID, pdf("c.pdf")); err != nil {
		t.Fatalf("other consultation: %v", err)
	}
	if err := f.store.DeleteAttachment(ctx, f.ownerID, f.petID, c.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.PutAttachment(ctx, f.ownerID, f.petID, c.ID, pdf("d.pdf")); err != nil {
		t.Fatalf("after freeing a slot: %v", err)
	}
}

func TestConcurrentAttachmentsRespectLimit(t *testing.T) {
	f := newFixture(t, "consult-files-race@example.test")
	ctx := context.Background()
	c := f.create(t, f.consultation("2026-10-01", ""))
	for i := 0; i < domain.MaxAttachmentsPerConsultation-2; i++ {
		if _, err := f.store.PutAttachment(ctx, f.ownerID, f.petID, c.ID, pdf("a.pdf")); err != nil {
			t.Fatal(err)
		}
	}
	const workers = 5
	errs := make([]error, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, errs[i] = f.store.PutAttachment(ctx, f.ownerID, f.petID, c.ID, pdf("b.pdf"))
		}(i)
	}
	close(start)
	wg.Wait()
	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, domain.ErrAttachmentLimitReached):
			t.Fatalf("put err=%v", err)
		}
	}
	stored, err := f.store.Get(ctx, f.ownerID, f.petID, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ok != 2 || stored.AttachmentCount != domain.MaxAttachmentsPerConsultation || f.fileCount(t, c.ID) != domain.MaxAttachmentsPerConsultation {
		t.Fatalf("ok=%d count=%d files=%d", ok, stored.AttachmentCount, f.fileCount(t, c.ID))
	}
}
