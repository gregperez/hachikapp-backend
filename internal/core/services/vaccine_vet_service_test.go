package services_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/services"
)

const accVet2 = "11111111-0000-4000-8000-0000000000a3"

type vetVaccineFixture struct {
	*sharedFixture
	vaccines *services.VaccineService
}

// newVetVaccineFixture shares pet A (owner A) with nobody yet; accVet and
// accVet2 are verified vets, accVetSuspended is not.
func newVetVaccineFixture(t *testing.T) *vetVaccineFixture {
	t.Helper()
	sf := newSharedFixture(t)
	verified := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	sf.access.mu.Lock()
	sf.access.profiles[accVet2] = domain.Profile{UserID: accVet2, AccountType: domain.AccountVet,
		ProfessionalName: "Dr. Otro", Clinic: "Clínica Norte", VerifiedAt: &verified}
	sf.access.mu.Unlock()
	santiago, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatalf("load zone: %v", err)
	}
	f := &vetVaccineFixture{sharedFixture: sf}
	f.vaccines = services.NewVaccineService(services.NewMemVaccines(), accessPets{store: sf.access}, santiago).
		WithVetAccess(sharedAccess{sf.access}, sf.shared).
		WithClock(func() time.Time { return sf.now })
	return f
}

// setStatus changes the user's access rows on pet A to status.
func (f *vetVaccineFixture) setStatus(userID string, status domain.AccessStatus) {
	f.access.mu.Lock()
	defer f.access.mu.Unlock()
	for i := range f.access.rows {
		if f.access.rows[i].UserID == userID && f.access.rows[i].PetID == accPetA {
			f.access.rows[i].Status = status
		}
	}
}

func (f *vetVaccineFixture) setVerified(userID string, verified bool) {
	f.access.mu.Lock()
	defer f.access.mu.Unlock()
	p := f.access.profiles[userID]
	p.VerifiedAt = nil
	if verified {
		at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		p.VerifiedAt = &at
	}
	f.access.profiles[userID] = p
}

func (f *vetVaccineFixture) ownerList(t *testing.T) map[string]domain.VaccineView {
	t.Helper()
	views, err := f.vaccines.List(context.Background(), accOwnerA, accPetA)
	if err != nil {
		t.Fatalf("owner list: %v", err)
	}
	out := map[string]domain.VaccineView{}
	for _, v := range views {
		out[v.ID] = v
	}
	return out
}

func (f *vetVaccineFixture) vetCreate(t *testing.T, vetID string, in domain.VaccineInput) domain.VaccineView {
	t.Helper()
	v, err := f.vaccines.CreateAsVet(context.Background(), vetID, accPetA, in)
	if err != nil {
		t.Fatalf("vet create: %v", err)
	}
	return v
}

func (f *vetVaccineFixture) ownerCreate(t *testing.T, in domain.VaccineInput) domain.VaccineView {
	t.Helper()
	v, err := f.vaccines.Create(context.Background(), accOwnerA, accPetA, in)
	if err != nil {
		t.Fatalf("owner create: %v", err)
	}
	return v
}

func yearlyDose(name, applied string) domain.VaccineInput {
	return domain.VaccineInput{Name: name, AppliedOn: applied, PeriodKind: domain.PeriodYearly}
}

func TestOwnerUpdate_SignedDoseIs409AndUnchanged(t *testing.T) {
	f := newVetVaccineFixture(t)
	ctx := context.Background()
	f.give(accVet, domain.AccountVet, domain.AccessActive)
	signed := f.vetCreate(t, accVet, yearlyDose("Antirrábica", "2026-05-02"))
	before := f.ownerList(t)[signed.ID]
	if !before.Locked || before.SignedByViewer {
		t.Fatalf("owner view of signed dose: locked=%v signedByViewer=%v", before.Locked, before.SignedByViewer)
	}

	edit := yearlyDose("Otra", "2026-05-01")
	edit.Version = signed.Version
	if _, err := f.vaccines.Update(ctx, accOwnerA, accPetA, signed.ID, edit); !errors.Is(err, domain.ErrVaccineLocked) {
		t.Fatalf("owner update err=%v, want locked", err)
	}
	jpeg := services.JPEGWithComment("x")
	for name, err := range map[string]error{
		"photo":              f.vaccines.PutPhoto(ctx, accOwnerA, accPetA, signed.ID, jpeg, "a.jpg"),
		"certificate":        f.vaccines.PutCertificate(ctx, accOwnerA, accPetA, signed.ID, []byte("%PDF-1.4 x"), "c.pdf"),
		"delete photo":       f.vaccines.DeleteFile(ctx, accOwnerA, accPetA, signed.ID, domain.VaccineFilePhoto),
		"delete certificate": f.vaccines.DeleteFile(ctx, accOwnerA, accPetA, signed.ID, domain.VaccineFileCertificate),
	} {
		if !errors.Is(err, domain.ErrVaccineLocked) {
			t.Errorf("owner %s err=%v, want locked", name, err)
		}
	}
	after := f.ownerList(t)[signed.ID]
	if after.Name != "Antirrábica" || after.Version != before.Version || after.HasPhoto || after.HasCertificate ||
		after.RecordedByLabel != "Dra. Vera Soto, Clinica Sur" {
		t.Fatalf("signed dose changed: %+v", after.Vaccine)
	}
	// A locked dose's files stay readable by the owner.
	if err := f.vaccines.PutPhotoAsVet(ctx, accVet, accPetA, signed.ID, jpeg, "a.jpg"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.vaccines.GetFile(ctx, accOwnerA, accPetA, signed.ID, domain.VaccineFilePhoto); err != nil {
		t.Fatalf("owner get file of signed dose: %v", err)
	}
}

func TestOwnerDelete_SignedDoseIs409(t *testing.T) {
	f := newVetVaccineFixture(t)
	f.give(accVet, domain.AccountVet, domain.AccessActive)
	signed := f.vetCreate(t, accVet, yearlyDose("Antirrábica", "2026-05-02"))
	if err := f.vaccines.Delete(context.Background(), accOwnerA, accPetA, signed.ID); !errors.Is(err, domain.ErrVaccineLocked) {
		t.Fatalf("owner delete err=%v, want locked", err)
	}
	if _, ok := f.ownerList(t)[signed.ID]; !ok {
		t.Fatal("signed dose was deleted")
	}
}

func TestOwnerEditsOwnDoseStillWorks(t *testing.T) {
	f := newVetVaccineFixture(t)
	ctx := context.Background()
	f.give(accVet, domain.AccountVet, domain.AccessActive)
	f.vetCreate(t, accVet, yearlyDose("Antirrábica", "2026-05-02"))
	own := f.ownerCreate(t, domain.VaccineInput{Name: "Óctuple", AppliedOn: "2026-04-01", PeriodKind: domain.PeriodYearly, VetName: "Dr. Casa"})
	if own.Locked || own.RecordedBy != "" || own.RecordedByLabel != "" {
		t.Fatalf("owner dose looks signed: %+v", own)
	}
	edit := domain.VaccineInput{Name: "Óctuple", AppliedOn: "2026-04-02", PeriodKind: domain.PeriodYearly, Place: "Casa", Version: own.Version}
	updated, err := f.vaccines.Update(ctx, accOwnerA, accPetA, own.ID, edit)
	if err != nil || updated.Place != "Casa" || updated.Locked {
		t.Fatalf("owner update: %+v err=%v", updated, err)
	}
	if err := f.vaccines.PutPhoto(ctx, accOwnerA, accPetA, own.ID, services.JPEGWithComment("x"), "a.jpg"); err != nil {
		t.Fatalf("owner photo: %v", err)
	}
	if err := f.vaccines.DeleteFile(ctx, accOwnerA, accPetA, own.ID, domain.VaccineFilePhoto); err != nil {
		t.Fatalf("owner delete photo: %v", err)
	}
	if err := f.vaccines.Delete(ctx, accOwnerA, accPetA, own.ID); err != nil {
		t.Fatalf("owner delete: %v", err)
	}
}

func TestVetCreate_SignsWithProfileNotRequestBody(t *testing.T) {
	f := newVetVaccineFixture(t)
	ctx := context.Background()
	f.give(accVet, domain.AccountVet, domain.AccessActive)
	in := yearlyDose("Antirrábica", "2026-05-02")
	in.VetName, in.Place = "Dr. Falso", "Clínica Inventada"
	v := f.vetCreate(t, accVet, in)
	if v.VetName != "Dra. Vera Soto" || v.Place != "Clinica Sur" || v.RecordedByLabel != "Dra. Vera Soto, Clinica Sur" {
		t.Fatalf("signature from body: vet=%q place=%q label=%q", v.VetName, v.Place, v.RecordedByLabel)
	}
	if v.RecordedBy != accVet || v.OwnerID != accOwnerA || !v.Locked || !v.SignedByViewer {
		t.Fatalf("signed dose=%+v", v)
	}
	owner := f.ownerList(t)[v.ID]
	if !owner.Locked || owner.RecordedByLabel != "Dra. Vera Soto, Clinica Sur" {
		t.Fatalf("owner view=%+v", owner)
	}

	// Validation still applies to the vet's input.
	if _, err := f.vaccines.CreateAsVet(ctx, accVet, accPetA, domain.VaccineInput{AppliedOn: "2026-05-02", PeriodKind: domain.PeriodYearly}); err == nil {
		t.Fatal("vet create without a name succeeded")
	}

	// Nobody else signs: walkers, suspended vets, owners, vets without an
	// active access and malformed ids are all not found.
	f.give(accWalker, domain.AccountWalker, domain.AccessActive)
	f.give(accVetSuspended, domain.AccountVet, domain.AccessActive)
	f.give(accVet2, domain.AccountVet, domain.AccessPending)
	for name, call := range map[string]func() error{
		"walker":         func() error { _, err := f.vaccines.CreateAsVet(ctx, accWalker, accPetA, in); return err },
		"suspended vet":  func() error { _, err := f.vaccines.CreateAsVet(ctx, accVetSuspended, accPetA, in); return err },
		"owner":          func() error { _, err := f.vaccines.CreateAsVet(ctx, accOwnerA, accPetA, in); return err },
		"pending vet":    func() error { _, err := f.vaccines.CreateAsVet(ctx, accVet2, accPetA, in); return err },
		"foreign pet":    func() error { _, err := f.vaccines.CreateAsVet(ctx, accVet, accPetB, in); return err },
		"malformed pet":  func() error { _, err := f.vaccines.CreateAsVet(ctx, accVet, "nope", in); return err },
		"walker list":    func() error { _, err := f.vaccines.ListAsVet(ctx, accWalker, accPetA); return err },
		"suspended list": func() error { _, err := f.vaccines.ListAsVet(ctx, accVetSuspended, accPetA); return err },
	} {
		if err := call(); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s: err=%v, want not found", name, err)
		}
	}
	if got := len(f.ownerList(t)); got != 1 {
		t.Fatalf("owner sees %d doses, want 1", got)
	}
}

func TestVetUpdate_OnlyOwnDoseAndOnlyWithActiveAccess(t *testing.T) {
	f := newVetVaccineFixture(t)
	ctx := context.Background()
	f.give(accVet, domain.AccountVet, domain.AccessActive)
	f.give(accVet2, domain.AccountVet, domain.AccessActive)
	mine := f.vetCreate(t, accVet, yearlyDose("Antirrábica", "2026-05-02"))
	theirs := f.vetCreate(t, accVet2, yearlyDose("Óctuple", "2026-05-02"))
	own := f.ownerCreate(t, yearlyDose("Tos", "2026-05-02"))
	if err := f.vaccines.PutPhoto(ctx, accOwnerA, accPetA, own.ID, services.JPEGWithComment("x"), "a.jpg"); err != nil {
		t.Fatal(err)
	}

	// The vet sees every dose and their files, and which are its own.
	views, err := f.vaccines.ListAsVet(ctx, accVet, accPetA)
	if err != nil || len(views) != 3 {
		t.Fatalf("vet list=%d err=%v", len(views), err)
	}
	for _, v := range views {
		if v.SignedByViewer != (v.ID == mine.ID) {
			t.Errorf("dose %s signedByViewer=%v", v.Name, v.SignedByViewer)
		}
	}
	if _, err := f.vaccines.GetFileAsVet(ctx, accVet, accPetA, own.ID, domain.VaccineFilePhoto); err != nil {
		t.Fatalf("vet get owner's photo: %v", err)
	}

	jpeg := services.JPEGWithComment("x")
	edit := func(v domain.VaccineView) domain.VaccineInput {
		in := yearlyDose(v.Name, "2026-05-03")
		in.Version = v.Version
		return in
	}
	notMine := func(name string, id string, in domain.VaccineInput) {
		t.Helper()
		_, uerr := f.vaccines.UpdateAsVet(ctx, accVet, accPetA, id, in)
		for op, err := range map[string]error{
			"update":       uerr,
			"delete":       f.vaccines.DeleteAsVet(ctx, accVet, accPetA, id),
			"photo":        f.vaccines.PutPhotoAsVet(ctx, accVet, accPetA, id, jpeg, "a.jpg"),
			"certificate":  f.vaccines.PutCertificateAsVet(ctx, accVet, accPetA, id, []byte("%PDF-1.4 x"), "c.pdf"),
			"delete photo": f.vaccines.DeleteFileAsVet(ctx, accVet, accPetA, id, domain.VaccineFilePhoto),
		} {
			if !errors.Is(err, domain.ErrNotFound) {
				t.Errorf("%s %s: err=%v, want not found", name, op, err)
			}
		}
	}
	notMine("other vet's dose", theirs.ID, edit(theirs))
	notMine("owner's dose", own.ID, edit(own))
	notMine("malformed id", "nope", edit(own))

	// Its own dose it may change.
	updated, err := f.vaccines.UpdateAsVet(ctx, accVet, accPetA, mine.ID, edit(mine))
	if err != nil {
		t.Fatalf("vet update own dose: %v", err)
	}
	if updated.AppliedOn.Format("2006-01-02") != "2026-05-03" || updated.RecordedByLabel != "Dra. Vera Soto, Clinica Sur" ||
		updated.Place != "Clinica Sur" || updated.RecordedBy != accVet || updated.OwnerID != accOwnerA || !updated.SignedByViewer {
		t.Fatalf("updated=%+v", updated.Vaccine)
	}
	if _, err := f.vaccines.UpdateAsVet(ctx, accVet, accPetA, mine.ID, yearlyDose("Antirrábica", "2026-05-03")); err == nil {
		t.Fatal("vet update without version succeeded")
	}
	if err := f.vaccines.PutCertificateAsVet(ctx, accVet, accPetA, mine.ID, []byte("%PDF-1.4 x"), "c.pdf"); err != nil {
		t.Fatalf("vet certificate: %v", err)
	}
	if err := f.vaccines.DeleteFileAsVet(ctx, accVet, accPetA, mine.ID, domain.VaccineFileCertificate); err != nil {
		t.Fatalf("vet delete certificate: %v", err)
	}

	// Without verification or without an active access, its own dose is gone too.
	current := edit(updated)
	for _, tc := range []struct {
		name          string
		break_, mend_ func()
	}{
		{"suspended", func() { f.setVerified(accVet, false) }, func() { f.setVerified(accVet, true) }},
		{"revoked", func() { f.setStatus(accVet, domain.AccessRevoked) }, func() { f.setStatus(accVet, domain.AccessActive) }},
	} {
		tc.break_()
		_, uerr := f.vaccines.UpdateAsVet(ctx, accVet, accPetA, mine.ID, current)
		_, lerr := f.vaccines.ListAsVet(ctx, accVet, accPetA)
		_, ferr := f.vaccines.GetFileAsVet(ctx, accVet, accPetA, own.ID, domain.VaccineFilePhoto)
		for op, err := range map[string]error{
			"update": uerr, "list": lerr, "get file": ferr,
			"delete": f.vaccines.DeleteAsVet(ctx, accVet, accPetA, mine.ID),
			"photo":  f.vaccines.PutPhotoAsVet(ctx, accVet, accPetA, mine.ID, jpeg, "a.jpg"),
		} {
			if !errors.Is(err, domain.ErrNotFound) {
				t.Errorf("%s %s: err=%v, want not found", tc.name, op, err)
			}
		}
		if got := f.ownerList(t)[mine.ID]; got.Version != updated.Version || got.HasPhoto {
			t.Fatalf("%s: dose changed: %+v", tc.name, got.Vaccine)
		}
		tc.mend_()
	}

	// Deleting its own dose works like an owner delete.
	if err := f.vaccines.DeleteAsVet(ctx, accVet, accPetA, mine.ID); err != nil {
		t.Fatalf("vet delete own dose: %v", err)
	}
	if _, ok := f.ownerList(t)[mine.ID]; ok {
		t.Fatal("dose still listed after vet delete")
	}
}

// The signature is a copy taken when signing (spec 5): a later edit by the
// same vet keeps it, even after the vet's profile changed clinic, and the
// request body never sets it.
func TestVetUpdate_KeepsSignatureFromSigningTime(t *testing.T) {
	f := newVetVaccineFixture(t)
	ctx := context.Background()
	f.give(accVet, domain.AccountVet, domain.AccessActive)
	signed := f.vetCreate(t, accVet, yearlyDose("Antirrábica", "2026-05-02"))

	f.access.mu.Lock()
	p := f.access.profiles[accVet]
	p.ProfessionalName, p.Clinic = "Dra. Vera Soto Ruiz", "Clínica Nueva"
	f.access.profiles[accVet] = p
	f.access.mu.Unlock()

	in := domain.VaccineInput{Name: "Antirrábica", AppliedOn: "2026-05-03", PeriodKind: domain.PeriodMonths,
		PeriodValue: intPtr(6), VetName: "Dr. Falso", Place: "Otra", Version: signed.Version}
	updated, err := f.vaccines.UpdateAsVet(ctx, accVet, accPetA, signed.ID, in)
	if err != nil {
		t.Fatalf("vet update: %v", err)
	}
	if updated.VetName != "Dra. Vera Soto" || updated.Place != "Clinica Sur" || updated.RecordedByLabel != "Dra. Vera Soto, Clinica Sur" {
		t.Fatalf("signature changed: vet=%q place=%q label=%q", updated.VetName, updated.Place, updated.RecordedByLabel)
	}
	if updated.AppliedOn.Format("2006-01-02") != "2026-05-03" || updated.PeriodKind != domain.PeriodMonths ||
		updated.NextDueOn.Format("2006-01-02") != "2026-11-03" || updated.Version != signed.Version+1 {
		t.Fatalf("editable fields not applied: %+v", updated.Vaccine)
	}
	if got := f.ownerList(t)[signed.ID]; got.RecordedByLabel != "Dra. Vera Soto, Clinica Sur" || got.Place != "Clinica Sur" {
		t.Fatalf("owner view=%+v", got.Vaccine)
	}
	// A new dose signed after the change carries the new profile.
	fresh := f.vetCreate(t, accVet, yearlyDose("Óctuple", "2026-05-04"))
	if fresh.RecordedByLabel != "Dra. Vera Soto Ruiz, Clínica Nueva" || fresh.Place != "Clínica Nueva" {
		t.Fatalf("new dose signature=%q place=%q", fresh.RecordedByLabel, fresh.Place)
	}
}

func TestVetDose_JoinsSeriesAndRemindersGoToOwner(t *testing.T) {
	f := newVetVaccineFixture(t)
	f.give(accVet, domain.AccountVet, domain.AccessActive)
	own := f.ownerCreate(t, yearlyDose("Antirrábica", "2026-01-10"))
	in := domain.VaccineInput{Name: "  antirrábica ", AppliedOn: "2026-05-02", PeriodKind: domain.PeriodMonths,
		PeriodValue: intPtr(6), NextDueOn: "2026-12-20"}
	signed := f.vetCreate(t, accVet, in)

	// The signed dose belongs to the owner's pet record and leads the series;
	// the store schedules reminders by the dose's pet owner (see the
	// vaccinestore signed tests), so they go to the owner.
	if signed.OwnerID != accOwnerA || signed.SeriesKey != own.SeriesKey {
		t.Fatalf("signed owner=%s series=%q, want %s %q", signed.OwnerID, signed.SeriesKey, accOwnerA, own.SeriesKey)
	}
	if !signed.NextDueManual || signed.NextDueOn.Format("2006-01-02") != "2026-12-20" || signed.Status != domain.StatusDueSoon {
		t.Fatalf("vet period/next due: manual=%v due=%v status=%s", signed.NextDueManual, signed.NextDueOn, signed.Status)
	}
	list := f.ownerList(t)
	if list[own.ID].Status != domain.StatusSuperseded || list[signed.ID].Status != domain.StatusDueSoon {
		t.Fatalf("statuses: own=%s signed=%s", list[own.ID].Status, list[signed.ID].Status)
	}
}

func TestOwnerCanRegisterNewerDoseInSameSeriesAfterRevocation(t *testing.T) {
	f := newVetVaccineFixture(t)
	ctx := context.Background()
	f.give(accVet, domain.AccountVet, domain.AccessActive)
	signed := f.vetCreate(t, accVet, yearlyDose("Antirrábica", "2026-05-02"))
	f.setStatus(accVet, domain.AccessRevoked)

	fix := yearlyDose("Antirrábica", "2026-05-03")
	fix.Version = signed.Version
	if _, err := f.vaccines.Update(ctx, accOwnerA, accPetA, signed.ID, fix); !errors.Is(err, domain.ErrVaccineLocked) {
		t.Fatalf("owner update after revocation err=%v, want locked", err)
	}
	if _, err := f.vaccines.UpdateAsVet(ctx, accVet, accPetA, signed.ID, fix); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("revoked vet update err=%v, want not found", err)
	}
	newer := f.ownerCreate(t, yearlyDose("antirrábica", "2026-06-01"))
	list := f.ownerList(t)
	if list[newer.ID].Status != domain.StatusUpToDate || list[newer.ID].Locked {
		t.Fatalf("newer owner dose=%+v", list[newer.ID])
	}
	if s := list[signed.ID]; s.Status != domain.StatusSuperseded || !s.Locked {
		t.Fatalf("signed dose after newer one: status=%s locked=%v", s.Status, s.Locked)
	}
}

func intPtr(v int) *int { return &v }

func TestVetDewormings_SignedAndLockedForOwner(t *testing.T) {
	f := newVetVaccineFixture(t)
	ctx := context.Background()
	dewormings := f.vaccines.ForKind(domain.DoseDeworming)
	f.give(accVet, domain.AccountVet, domain.AccessActive)
	in := domain.VaccineInput{Name: "Antiparasitario interno", AppliedOn: "2026-05-02", PeriodKind: domain.PeriodMonths, PeriodValue: intPtr(3)}
	signed, err := dewormings.CreateAsVet(ctx, accVet, accPetA, in)
	if err != nil {
		t.Fatal(err)
	}
	if signed.Kind != domain.DoseDeworming || signed.RecordedBy != accVet || !signed.Locked || !signed.SignedByViewer ||
		signed.RecordedByLabel != "Dra. Vera Soto, Clinica Sur" {
		t.Fatalf("signed deworming=%+v", signed)
	}

	// The owner sees it among the dewormings only, locked.
	owner, err := dewormings.List(ctx, accOwnerA, accPetA)
	if err != nil || len(owner) != 1 || owner[0].ID != signed.ID || !owner[0].Locked {
		t.Fatalf("owner dewormings=%+v err=%v", owner, err)
	}
	if got := f.ownerList(t); len(got) != 0 {
		t.Fatalf("owner vaccines=%v", got)
	}
	edit := in
	edit.Version = signed.Version
	if _, err := dewormings.Update(ctx, accOwnerA, accPetA, signed.ID, edit); !errors.Is(err, domain.ErrVaccineLocked) {
		t.Fatalf("owner update err=%v, want locked", err)
	}
	if err := dewormings.Delete(ctx, accOwnerA, accPetA, signed.ID); !errors.Is(err, domain.ErrVaccineLocked) {
		t.Fatalf("owner delete err=%v, want locked", err)
	}
	if err := dewormings.PutPhoto(ctx, accOwnerA, accPetA, signed.ID, services.JPEGWithComment("x"), "a.jpg"); !errors.Is(err, domain.ErrVaccineLocked) {
		t.Fatalf("owner photo err=%v, want locked", err)
	}

	// The vet edits its own deworming, adds a photo, never a certificate.
	edit.Name = "Antiparasitario externo"
	updated, err := dewormings.UpdateAsVet(ctx, accVet, accPetA, signed.ID, edit)
	if err != nil || updated.Name != "Antiparasitario externo" || updated.Kind != domain.DoseDeworming {
		t.Fatalf("vet update=%+v err=%v", updated, err)
	}
	if err := dewormings.PutPhotoAsVet(ctx, accVet, accPetA, signed.ID, services.JPEGWithComment("x"), "a.jpg"); err != nil {
		t.Fatalf("vet photo: %v", err)
	}
	if _, err := dewormings.GetFileAsVet(ctx, accVet, accPetA, signed.ID, domain.VaccineFilePhoto); err != nil {
		t.Fatalf("vet get photo: %v", err)
	}
	if err := dewormings.PutCertificateAsVet(ctx, accVet, accPetA, signed.ID, []byte("%PDF-1.4 x"), "c.pdf"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("vet certificate err=%v, want not found", err)
	}
	if _, err := dewormings.GetFileAsVet(ctx, accVet, accPetA, signed.ID, domain.VaccineFileCertificate); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("vet get certificate err=%v, want not found", err)
	}
	if err := dewormings.DeleteFileAsVet(ctx, accVet, accPetA, signed.ID, domain.VaccineFileCertificate); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("vet delete certificate err=%v, want not found", err)
	}

	// Single is rejected for the vet too.
	single := domain.VaccineInput{Name: "Otro", AppliedOn: "2026-05-02", PeriodKind: domain.PeriodSingle}
	var verr *domain.PetValidationError
	if _, err := dewormings.CreateAsVet(ctx, accVet, accPetA, single); !errors.As(err, &verr) || verr.Issues[0].Field != "periodKind" {
		t.Fatalf("vet single err=%v", err)
	}

	// The vet's vaccine routes do not reach the deworming, and vice versa.
	if views, err := f.vaccines.ListAsVet(ctx, accVet, accPetA); err != nil || len(views) != 0 {
		t.Fatalf("vet vaccines=%v err=%v", views, err)
	}
	if err := f.vaccines.DeleteAsVet(ctx, accVet, accPetA, signed.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("vaccine delete of deworming err=%v, want not found", err)
	}
	vaccine := f.vetCreate(t, accVet, yearlyDose("Antirrábica", "2026-05-02"))
	if err := dewormings.DeleteAsVet(ctx, accVet, accPetA, vaccine.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("deworming delete of vaccine err=%v, want not found", err)
	}
	if _, err := dewormings.GetFileAsVet(ctx, accVet, accPetA, vaccine.ID, domain.VaccineFilePhoto); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("deworming file of vaccine err=%v, want not found", err)
	}

	if err := dewormings.DeleteAsVet(ctx, accVet, accPetA, signed.ID); err != nil {
		t.Fatalf("vet delete: %v", err)
	}
}

func TestVetDewormings_DeniedWithoutActiveVerifiedAccess(t *testing.T) {
	f := newVetVaccineFixture(t)
	ctx := context.Background()
	dewormings := f.vaccines.ForKind(domain.DoseDeworming)
	in := domain.VaccineInput{Name: "Collar", AppliedOn: "2026-05-02", PeriodKind: domain.PeriodMonths, PeriodValue: intPtr(6)}
	f.give(accVet, domain.AccountVet, domain.AccessActive)
	mine, err := dewormings.CreateAsVet(ctx, accVet, accPetA, in)
	if err != nil {
		t.Fatal(err)
	}

	f.give(accWalker, domain.AccountWalker, domain.AccessActive)
	f.give(accVetSuspended, domain.AccountVet, domain.AccessActive)
	f.give(accVet2, domain.AccountVet, domain.AccessPending)
	for name, call := range map[string]func() error{
		"walker":         func() error { _, err := dewormings.CreateAsVet(ctx, accWalker, accPetA, in); return err },
		"unverified vet": func() error { _, err := dewormings.CreateAsVet(ctx, accVetSuspended, accPetA, in); return err },
		"owner":          func() error { _, err := dewormings.CreateAsVet(ctx, accOwnerA, accPetA, in); return err },
		"pending vet":    func() error { _, err := dewormings.CreateAsVet(ctx, accVet2, accPetA, in); return err },
		"foreign pet":    func() error { _, err := dewormings.CreateAsVet(ctx, accVet, accPetB, in); return err },
		"walker list":    func() error { _, err := dewormings.ListAsVet(ctx, accWalker, accPetA); return err },
		"unverified list": func() error {
			_, err := dewormings.ListAsVet(ctx, accVetSuspended, accPetA)
			return err
		},
	} {
		if err := call(); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s: err=%v, want not found", name, err)
		}
	}

	// Losing the verification or the access closes the vet's own dose too.
	f.setVerified(accVet, false)
	if err := dewormings.DeleteAsVet(ctx, accVet, accPetA, mine.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unverified vet delete err=%v, want not found", err)
	}
	f.setVerified(accVet, true)
	f.setStatus(accVet, domain.AccessRevoked)
	if _, err := dewormings.ListAsVet(ctx, accVet, accPetA); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("revoked vet list err=%v, want not found", err)
	}
	if got, err := dewormings.List(ctx, accOwnerA, accPetA); err != nil || len(got) != 1 || !got[0].Locked {
		t.Fatalf("owner dewormings=%+v err=%v", got, err)
	}
}
