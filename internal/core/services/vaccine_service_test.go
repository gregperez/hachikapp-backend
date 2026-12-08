package services

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"strings"
	"testing"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

type memVaccines struct {
	doses []domain.Vaccine // store order: newest first
	files map[string]domain.VaccineFile
	calls int
	seq   int
}

func newMemVaccines() *memVaccines {
	return &memVaccines{files: map[string]domain.VaccineFile{}}
}

func (m *memVaccines) List(_ context.Context, ownerID, petID string) ([]domain.Vaccine, error) {
	m.calls++
	out := []domain.Vaccine{}
	for _, v := range m.doses {
		if v.OwnerID == ownerID && v.PetID == petID {
			out = append(out, v)
		}
	}
	return out, nil
}

func (m *memVaccines) find(ownerID, petID, id string) int {
	for i, v := range m.doses {
		if v.ID == id && v.OwnerID == ownerID && v.PetID == petID {
			return i
		}
	}
	return -1
}

func (m *memVaccines) Get(_ context.Context, ownerID, petID, id string) (domain.Vaccine, error) {
	m.calls++
	i := m.find(ownerID, petID, id)
	if i < 0 {
		return domain.Vaccine{}, domain.ErrNotFound
	}
	return m.doses[i], nil
}

func (m *memVaccines) Create(_ context.Context, v domain.Vaccine, _ *time.Location, now time.Time) (domain.Vaccine, error) {
	m.calls++
	if v.PeriodKind != domain.PeriodSingle && v.NextDueOn == nil {
		return domain.Vaccine{}, errors.New("next_due_on required for non-single doses")
	}
	m.seq++
	v.ID = "11111111-0000-4000-8000-" + strings.Repeat("0", 11) + string(rune('0'+m.seq))
	v.Version, v.CreatedAt, v.UpdatedAt = 1, now, now
	m.doses = append([]domain.Vaccine{v}, m.doses...)
	return v, nil
}

func (m *memVaccines) Update(_ context.Context, v domain.Vaccine, expected int64, _ *time.Location, now time.Time) (domain.Vaccine, error) {
	m.calls++
	i := m.find(v.OwnerID, v.PetID, v.ID)
	if i < 0 {
		return domain.Vaccine{}, domain.ErrNotFound
	}
	// Like the store: the signer never changes.
	switch stored := m.doses[i]; {
	case v.RecordedBy == "" && stored.Signed():
		return domain.Vaccine{}, domain.ErrVaccineLocked
	case v.RecordedBy != "" && stored.RecordedBy != v.RecordedBy:
		return domain.Vaccine{}, domain.ErrNotFound
	}
	if m.doses[i].Version != expected {
		return domain.Vaccine{}, domain.ErrStaleVersion
	}
	v.Version, v.UpdatedAt, v.CreatedAt = expected+1, now, m.doses[i].CreatedAt
	v.HasPhoto, v.HasCertificate = m.doses[i].HasPhoto, m.doses[i].HasCertificate
	m.doses[i] = v
	return v, nil
}

func (m *memVaccines) Delete(_ context.Context, ownerID, petID, id string, _ *time.Location, _ time.Time) error {
	m.calls++
	i := m.find(ownerID, petID, id)
	if i < 0 {
		return domain.ErrNotFound
	}
	m.doses = append(m.doses[:i], m.doses[i+1:]...)
	return nil
}

func (m *memVaccines) PutFile(_ context.Context, ownerID, petID, id string, f domain.VaccineFile) error {
	m.calls++
	if m.find(ownerID, petID, id) < 0 {
		return domain.ErrNotFound
	}
	m.files[id+"/"+string(f.Kind)] = f
	return nil
}

func (m *memVaccines) GetFile(_ context.Context, ownerID, petID, id string, kind domain.VaccineFileKind) (domain.VaccineFile, error) {
	m.calls++
	f, ok := m.files[id+"/"+string(kind)]
	if !ok || m.find(ownerID, petID, id) < 0 {
		return domain.VaccineFile{}, domain.ErrNotFound
	}
	return f, nil
}

func (m *memVaccines) DeleteFile(_ context.Context, ownerID, petID, id string, kind domain.VaccineFileKind) error {
	m.calls++
	if _, ok := m.files[id+"/"+string(kind)]; !ok || m.find(ownerID, petID, id) < 0 {
		return domain.ErrNotFound
	}
	delete(m.files, id+"/"+string(kind))
	return nil
}

func newTestVaccineService(t *testing.T) (*VaccineService, *memVaccines, string) {
	t.Helper()
	pets := newMemPets()
	pet, err := pets.Create(context.Background(), ownerA, domain.PetDetails{Name: "Luna", Species: domain.PetSpeciesDog})
	if err != nil {
		t.Fatal(err)
	}
	store := newMemVaccines()
	santiago, err := time.LoadLocation("America/Santiago")
	if err != nil {
		santiago = time.UTC
	}
	svc := NewVaccineService(store, pets, santiago)
	svc.now = func() time.Time { return time.Date(2026, 10, 26, 15, 0, 0, 0, time.UTC) }
	return svc, store, pet.ID
}

func yearly(name, applied string) domain.VaccineInput {
	return domain.VaccineInput{Name: name, AppliedOn: applied, PeriodKind: domain.PeriodYearly}
}

func mustCreate(t *testing.T, svc *VaccineService, petID string, in domain.VaccineInput) domain.VaccineView {
	t.Helper()
	v, err := svc.Create(context.Background(), ownerA, petID, in)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestCreateComputesNextDue(t *testing.T) {
	svc, _, petID := newTestVaccineService(t)
	v := mustCreate(t, svc, petID, yearly("  Rabia  ", "2026-03-31"))
	if v.NextDueManual || v.NextDueOn == nil || v.NextDueOn.Format("2006-01-02") != "2027-03-31" {
		t.Fatalf("next due=%v manual=%v", v.NextDueOn, v.NextDueManual)
	}
	if v.Name != "Rabia" || v.SeriesKey != "rabia" || v.Status != domain.StatusUpToDate {
		t.Fatalf("view=%+v", v)
	}
	if v.OwnerID != ownerA || v.PetID != petID {
		t.Fatalf("ownership not set: %+v", v.Vaccine)
	}
}

func TestComputeNextDueAlwaysSetForNonSingle(t *testing.T) {
	two, today := 2, time.Date(2026, 10, 26, 0, 0, 0, 0, time.UTC)
	for _, in := range []domain.VaccineInput{
		{Name: "a", AppliedOn: "2026-01-31", PeriodKind: domain.PeriodWeeks, PeriodValue: &two},
		{Name: "a", AppliedOn: "2026-01-31", PeriodKind: domain.PeriodMonths, PeriodValue: &two},
		yearly("a", "2026-01-31"),
	} {
		if err := domain.ValidateVaccineInput(in, today); err != nil {
			t.Fatal(err)
		}
		applied, _ := time.Parse("2006-01-02", in.AppliedOn)
		if domain.ComputeNextDue(applied, in.PeriodKind, in.PeriodValue) == nil {
			t.Fatalf("%s: ComputeNextDue returned nil", in.PeriodKind)
		}
	}
}

func TestCreateSingleHasNoNextDue(t *testing.T) {
	svc, _, petID := newTestVaccineService(t)
	v := mustCreate(t, svc, petID, domain.VaccineInput{Name: "X", AppliedOn: "2026-03-01", PeriodKind: domain.PeriodSingle, NextDueOn: "2027-01-01"})
	if v.NextDueOn != nil || v.NextDueManual || v.Status != domain.StatusSingle {
		t.Fatalf("view=%+v", v)
	}
}

func TestCreateManualNextDue(t *testing.T) {
	svc, _, petID := newTestVaccineService(t)
	in := yearly("Rabia", "2026-03-31")
	in.NextDueOn = "2027-01-15"
	v := mustCreate(t, svc, petID, in)
	if !v.NextDueManual || v.NextDueOn == nil || v.NextDueOn.Format("2006-01-02") != "2027-01-15" {
		t.Fatalf("next due=%v manual=%v", v.NextDueOn, v.NextDueManual)
	}
}

func TestValidationErrorsReturned(t *testing.T) {
	svc, store, petID := newTestVaccineService(t)
	_, err := svc.Create(context.Background(), ownerA, petID, domain.VaccineInput{AppliedOn: "2999-01-01", PeriodKind: domain.PeriodYearly})
	var verr *domain.PetValidationError
	if !errors.As(err, &verr) {
		t.Fatalf("expected PetValidationError, got %v", err)
	}
	if store.calls != 0 {
		t.Fatalf("store called %d times", store.calls)
	}
}

func TestUpdateRequiresVersionAndChecksIt(t *testing.T) {
	svc, _, petID := newTestVaccineService(t)
	ctx := context.Background()
	v := mustCreate(t, svc, petID, yearly("Rabia", "2026-03-31"))
	in := yearly("Rabia", "2026-04-30")
	_, err := svc.Update(ctx, ownerA, petID, v.ID, in)
	var verr *domain.PetValidationError
	if !errors.As(err, &verr) || verr.Issues[0].Field != "version" || verr.Issues[0].Code != "required" {
		t.Fatalf("expected version required, got %v", err)
	}
	in.Version = 7
	if _, err := svc.Update(ctx, ownerA, petID, v.ID, in); !errors.Is(err, domain.ErrStaleVersion) {
		t.Fatalf("expected stale, got %v", err)
	}
	in.Version = v.Version
	got, err := svc.Update(ctx, ownerA, petID, v.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 2 || got.NextDueOn.Format("2006-01-02") != "2027-04-30" {
		t.Fatalf("got %+v", got)
	}
}

func TestForeignPetNotFound(t *testing.T) {
	svc, store, petID := newTestVaccineService(t)
	ctx := context.Background()
	if _, err := svc.Create(ctx, ownerB, petID, yearly("Rabia", "2026-03-31")); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("create: %v", err)
	}
	if _, err := svc.List(ctx, ownerB, petID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("list: %v", err)
	}
	if _, err := svc.List(ctx, ownerA, "not-a-uuid"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("bad pet id: %v", err)
	}
	if _, err := svc.Calendar(ctx, ownerA, petID, "nope"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("bad dose id: %v", err)
	}
	if _, err := svc.List(ctx, "", petID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("empty owner: %v", err)
	}
	if store.calls != 0 {
		t.Fatalf("store called %d times", store.calls)
	}
}

func TestPhotoSanitized(t *testing.T) {
	svc, store, petID := newTestVaccineService(t)
	ctx := context.Background()
	v := mustCreate(t, svc, petID, yearly("Rabia", "2026-03-31"))
	if err := svc.PutPhoto(ctx, ownerA, petID, v.ID, jpegWithComment("GPS -33.4489"), "../etc/IMG.jpg"); err != nil {
		t.Fatal(err)
	}
	f := store.files[v.ID+"/photo"]
	if f.Kind != domain.VaccineFilePhoto || f.ContentType != "image/jpeg" || f.Filename != "IMG.jpg" {
		t.Fatalf("file=%+v", f)
	}
	if bytes.Contains(f.Data, []byte("GPS -33.4489")) {
		t.Fatal("metadata kept")
	}
	if _, err := jpeg.Decode(bytes.NewReader(f.Data)); err != nil {
		t.Fatal(err)
	}
	if err := svc.PutPhoto(ctx, ownerA, petID, v.ID, pngBytes, ""); err != nil {
		t.Fatal(err)
	}
	f = store.files[v.ID+"/photo"]
	if f.ContentType != "image/png" || f.Filename != "foto.png" {
		t.Fatalf("png file=%+v", f)
	}
	if err := svc.PutPhoto(ctx, ownerA, petID, v.ID, []byte("<html>"), "x.jpg"); !errors.Is(err, domain.ErrInvalidVaccineFile) {
		t.Fatalf("expected ErrInvalidVaccineFile, got %v", err)
	}
}

func TestCertificateDetectedAndNamed(t *testing.T) {
	svc, store, petID := newTestVaccineService(t)
	ctx := context.Background()
	v := mustCreate(t, svc, petID, yearly("Rabia", "2026-03-31"))
	if err := svc.PutCertificate(ctx, ownerA, petID, v.ID, []byte("%PDF-1.4 hi"), `C:\docs\cert"x.pdf`); err != nil {
		t.Fatal(err)
	}
	f := store.files[v.ID+"/certificate"]
	if f.Kind != domain.VaccineFileCertificate || f.ContentType != "application/pdf" || f.Filename != "certx.pdf" {
		t.Fatalf("file=%+v", f)
	}
	if err := svc.PutCertificate(ctx, ownerA, petID, v.ID, pngBytes, " "); err != nil {
		t.Fatal(err)
	}
	if f := store.files[v.ID+"/certificate"]; f.ContentType != "image/png" || f.Filename != "certificado.png" {
		t.Fatalf("png file=%+v", f)
	}
	if err := svc.PutCertificate(ctx, ownerA, petID, v.ID, []byte("<html>"), "a.pdf"); !errors.Is(err, domain.ErrInvalidVaccineFile) {
		t.Fatalf("html: %v", err)
	}
	big := append([]byte("%PDF-"), make([]byte, domain.MaxVaccineCertificateBytes)...)
	if err := svc.PutCertificate(ctx, ownerA, petID, v.ID, big, "a.pdf"); !errors.Is(err, domain.ErrVaccineFileTooLarge) {
		t.Fatalf("big: %v", err)
	}
}

func TestCertificateImageIsStrippedOfMetadata(t *testing.T) {
	svc, store, petID := newTestVaccineService(t)
	ctx := context.Background()
	v := mustCreate(t, svc, petID, yearly("Rabia", "2026-03-31"))
	raw := jpegWithComment("GPS-33.4489,-70.6693")
	if err := svc.PutCertificate(ctx, ownerA, petID, v.ID, raw, "cert.jpg"); err != nil {
		t.Fatal(err)
	}
	f := store.files[v.ID+"/certificate"]
	if f.ContentType != "image/jpeg" || bytes.Contains(f.Data, []byte("GPS-33.4489")) {
		t.Fatalf("stored certificate keeps metadata: type=%q", f.ContentType)
	}
	if _, err := jpeg.Decode(bytes.NewReader(f.Data)); err != nil {
		t.Fatalf("stored certificate must decode: %v", err)
	}
}

func TestFilesGetAndDelete(t *testing.T) {
	svc, _, petID := newTestVaccineService(t)
	ctx := context.Background()
	v := mustCreate(t, svc, petID, yearly("Rabia", "2026-03-31"))
	if _, err := svc.GetFile(ctx, ownerA, petID, v.ID, domain.VaccineFileCertificate); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if _, err := svc.GetFile(ctx, ownerA, petID, v.ID, "bogus"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("bogus kind: %v", err)
	}
	if err := svc.PutCertificate(ctx, ownerA, petID, v.ID, []byte("%PDF-1"), "a.pdf"); err != nil {
		t.Fatal(err)
	}
	if f, err := svc.GetFile(ctx, ownerA, petID, v.ID, domain.VaccineFileCertificate); err != nil || f.Filename != "a.pdf" {
		t.Fatalf("get: %+v %v", f, err)
	}
	if err := svc.DeleteFile(ctx, ownerA, petID, v.ID, domain.VaccineFileCertificate); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, ownerA, petID, v.ID); err != nil {
		t.Fatal(err)
	}
}

func TestStatusComputedOnList(t *testing.T) {
	svc, _, petID := newTestVaccineService(t)
	mustCreate(t, svc, petID, yearly("Rabia", "2025-10-01"))
	mustCreate(t, svc, petID, yearly("rabia ", "2026-10-01"))
	mustCreate(t, svc, petID, domain.VaccineInput{Name: "Otra", AppliedOn: "2026-09-01", PeriodKind: domain.PeriodSingle})
	views, err := svc.List(context.Background(), ownerA, petID)
	if err != nil {
		t.Fatal(err)
	}
	got := []domain.VaccineStatus{}
	for _, v := range views {
		got = append(got, v.Status)
	}
	want := []domain.VaccineStatus{domain.StatusUpToDate, domain.StatusSingle, domain.StatusSuperseded}
	// store order is newest first: rabia 2026, otra, rabia 2025 (insertion order here)
	if len(got) != 3 {
		t.Fatalf("got %v", got)
	}
	seen := map[domain.VaccineStatus]int{}
	for _, s := range got {
		seen[s]++
	}
	for _, s := range want {
		if seen[s] != 1 {
			t.Fatalf("statuses %v, want one each of %v", got, want)
		}
	}
	for _, v := range views {
		if v.AppliedOn.Year() == 2025 && v.Status != domain.StatusSuperseded {
			t.Fatalf("old dose status=%s", v.Status)
		}
	}
}

func TestCalendarUsesPetName(t *testing.T) {
	svc, _, petID := newTestVaccineService(t)
	ctx := context.Background()
	v := mustCreate(t, svc, petID, yearly("Rabia", "2026-03-31"))
	ics, err := svc.Calendar(ctx, ownerA, petID, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ics), "Luna") || !strings.Contains(string(ics), "BEGIN:VCALENDAR") {
		t.Fatalf("ics=%s", ics)
	}
	s := mustCreate(t, svc, petID, domain.VaccineInput{Name: "X", AppliedOn: "2026-03-01", PeriodKind: domain.PeriodSingle})
	if _, err := svc.Calendar(ctx, ownerA, petID, s.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("single: %v", err)
	}
}
