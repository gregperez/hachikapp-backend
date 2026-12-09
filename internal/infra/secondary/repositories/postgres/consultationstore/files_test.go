package consultationstore_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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

// assertAttachments checks that c lists exactly want (by id, in upload
// order) with their metadata and without file data.
func assertAttachments(t *testing.T, label string, c domain.Consultation, want ...domain.ConsultationAttachment) {
	t.Helper()
	if c.Attachments == nil || len(c.Attachments) != len(want) || c.AttachmentCount != len(want) {
		t.Fatalf("%s: attachments=%+v count=%d, want %d", label, c.Attachments, c.AttachmentCount, len(want))
	}
	for i, w := range want {
		got := c.Attachments[i]
		if got.ID != w.ID || got.ConsultationID != c.ID || got.Filename != w.Filename || got.ContentType != w.ContentType ||
			!got.CreatedAt.Equal(w.CreatedAt) || got.Data != nil {
			t.Fatalf("%s: attachment %d=%+v, want %+v without data", label, i, got, w)
		}
	}
}

// Every read of a consultation lists its attachments (metadata only), so a
// client can download or delete them by id.
func TestConsultationReadsListAttachments(t *testing.T) {
	f := newFixture(t, "consult-files-list@example.test")
	ctx := context.Background()
	with := f.create(t, f.consultation("2026-10-01", "09:00"))
	without := f.create(t, f.consultation("2026-10-02", ""))
	assertAttachments(t, "created", without)
	a, err := f.store.PutAttachment(ctx, f.ownerID, f.petID, with.ID, pdf("b-examen.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	img := domain.ConsultationAttachment{ContentType: "image/png", Filename: "a-ficha.png", Data: []byte{0x89, 'P', 'N', 'G'}}
	b, err := f.store.PutAttachment(ctx, f.ownerID, f.petID, with.ID, img)
	if err != nil {
		t.Fatal(err)
	}

	got, err := f.store.Get(ctx, f.ownerID, f.petID, with.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertAttachments(t, "get", got, a, b)

	list, err := f.store.List(ctx, f.ownerID, f.petID)
	if err != nil || len(list) != 2 {
		t.Fatalf("list=%+v err=%v", list, err)
	}
	assertAttachments(t, "list newest", list[0])
	assertAttachments(t, "list oldest", list[1], a, b)

	in := got
	in.Diagnosis = "Otitis"
	updated, err := f.store.Update(ctx, in, got.Version)
	if err != nil {
		t.Fatal(err)
	}
	assertAttachments(t, "update", updated, a, b)

	entries, next := f.page(t, nil, 1)
	if len(entries) != 1 || next == nil || entries[0].ID != without.ID {
		t.Fatalf("page 1=%+v", entries)
	}
	assertAttachments(t, "history page 1", entries[0].Consultation.Consultation)
	entries, next = f.page(t, next, 1)
	if len(entries) != 1 || next != nil || entries[0].ID != with.ID {
		t.Fatalf("page 2=%+v next=%v", entries, next)
	}
	assertAttachments(t, "history page 2", entries[0].Consultation.Consultation, a, b)

	if err := f.store.DeleteAttachment(ctx, f.ownerID, f.petID, with.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	got, err = f.store.Get(ctx, f.ownerID, f.petID, with.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertAttachments(t, "after delete", got, b)
}

// Attachments on many consultations keep the timeline's pages whole and in
// order, each consultation with its own files.
func TestHistoryPagesCarryEachConsultationsAttachments(t *testing.T) {
	f := newFixture(t, "consult-files-history@example.test")
	ctx := context.Background()
	total := f.seedTimeline(t)
	list, err := f.store.List(ctx, f.ownerID, f.petID)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]domain.ConsultationAttachment{}
	for i, c := range list {
		for j := 0; j < i%3; j++ {
			a, err := f.store.PutAttachment(ctx, f.ownerID, f.petID, c.ID, pdf(fmt.Sprintf("%d-%d.pdf", i, j)))
			if err != nil {
				t.Fatal(err)
			}
			files[c.ID] = append(files[c.ID], a)
		}
	}
	for _, limit := range []int{1, 2, 4, 50} {
		entries := f.walk(t, limit, nil)
		if len(entries) != total {
			t.Fatalf("limit %d: %d entries, want %d", limit, len(entries), total)
		}
		assertTimeline(t, entries)
		for _, e := range entries {
			if e.Consultation != nil {
				assertAttachments(t, fmt.Sprintf("limit %d %s", limit, e.ID), e.Consultation.Consultation, files[e.ID]...)
			}
		}
	}
}
