package services

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

// memConsultations is the in-memory consultation and history store of the
// package tests. Like the real store it scopes every call by owner and pet
// and enforces the limits; Page merges its consultations with the doses
// added through AddDose.
type memConsultations struct {
	mu    sync.Mutex
	items []domain.Consultation
	files map[string][]domain.ConsultationAttachment
	doses []domain.VaccineView
	seq   int
	calls int
}

func newMemConsultations() *memConsultations {
	return &memConsultations{files: map[string][]domain.ConsultationAttachment{}}
}

// Calls counts the store calls, to prove a denied request never reached it.
func (m *memConsultations) Calls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

// AddDose adds a dose to the timeline; superseded doses carry that status.
func (m *memConsultations) AddDose(v domain.Vaccine, superseded bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var status domain.VaccineStatus
	if superseded {
		status = domain.StatusSuperseded
	}
	m.doses = append(m.doses, domain.NewVaccineView(v, status))
}

// ClearSigner mimics deleting the signing vet's account (ON DELETE SET NULL).
func (m *memConsultations) ClearSigner(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.items {
		if m.items[i].ID == id {
			m.items[i].RecordedBy = ""
		}
	}
}

func (m *memConsultations) find(ownerID, petID, id string) int {
	for i, c := range m.items {
		if c.ID == id && c.OwnerID == ownerID && c.PetID == petID {
			return i
		}
	}
	return -1
}

func (m *memConsultations) List(_ context.Context, ownerID, petID string) ([]domain.Consultation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	out := []domain.Consultation{}
	for _, c := range m.items {
		if c.OwnerID == ownerID && c.PetID == petID {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return domain.CompareHistory(domain.NewConsultationHistoryEntry(out[i]), domain.NewConsultationHistoryEntry(out[j])) < 0
	})
	return out, nil
}

func (m *memConsultations) Get(_ context.Context, ownerID, petID, id string) (domain.Consultation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	i := m.find(ownerID, petID, id)
	if i < 0 {
		return domain.Consultation{}, domain.ErrNotFound
	}
	return m.items[i], nil
}

func (m *memConsultations) Create(_ context.Context, c domain.Consultation) (domain.Consultation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	count := 0
	for _, prev := range m.items {
		if prev.PetID == c.PetID {
			count++
		}
	}
	if count >= domain.MaxConsultationsPerPet {
		return domain.Consultation{}, domain.ErrConsultationLimitReached
	}
	m.seq++
	c.ID = fmt.Sprintf("c0000000-0000-4000-8000-%012d", m.seq)
	c.Version, c.AttachmentCount = 1, 0
	c.CreatedAt = time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	c.UpdatedAt = c.CreatedAt
	m.items = append(m.items, c)
	return c, nil
}

func (m *memConsultations) Update(_ context.Context, c domain.Consultation, expected int64) (domain.Consultation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	i := m.find(c.OwnerID, c.PetID, c.ID)
	if i < 0 {
		return domain.Consultation{}, domain.ErrNotFound
	}
	stored := m.items[i]
	switch {
	case c.RecordedBy == "" && stored.Signed():
		return domain.Consultation{}, domain.ErrConsultationLocked
	case c.RecordedBy != "" && stored.RecordedBy != c.RecordedBy:
		return domain.Consultation{}, domain.ErrNotFound
	}
	if stored.Version != expected {
		return domain.Consultation{}, domain.ErrStaleVersion
	}
	c.RecordedBy, c.RecordedByLabel = stored.RecordedBy, stored.RecordedByLabel
	c.Version, c.AttachmentCount, c.CreatedAt, c.UpdatedAt = expected+1, stored.AttachmentCount, stored.CreatedAt, stored.UpdatedAt
	m.items[i] = c
	return c, nil
}

func (m *memConsultations) Delete(_ context.Context, ownerID, petID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	i := m.find(ownerID, petID, id)
	if i < 0 {
		return domain.ErrNotFound
	}
	m.items = append(m.items[:i], m.items[i+1:]...)
	delete(m.files, id)
	return nil
}

func (m *memConsultations) PutAttachment(_ context.Context, ownerID, petID, id string, a domain.ConsultationAttachment) (domain.ConsultationAttachment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	i := m.find(ownerID, petID, id)
	if i < 0 {
		return domain.ConsultationAttachment{}, domain.ErrNotFound
	}
	if m.items[i].AttachmentCount >= domain.MaxAttachmentsPerConsultation {
		return domain.ConsultationAttachment{}, domain.ErrAttachmentLimitReached
	}
	m.seq++
	a.ID = fmt.Sprintf("f0000000-0000-4000-8000-%012d", m.seq)
	a.ConsultationID = id
	m.files[id] = append(m.files[id], a)
	m.items[i].AttachmentCount++
	return a, nil
}

func (m *memConsultations) GetAttachment(_ context.Context, ownerID, petID, id, aid string) (domain.ConsultationAttachment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	if m.find(ownerID, petID, id) < 0 {
		return domain.ConsultationAttachment{}, domain.ErrNotFound
	}
	for _, a := range m.files[id] {
		if a.ID == aid {
			return a, nil
		}
	}
	return domain.ConsultationAttachment{}, domain.ErrNotFound
}

func (m *memConsultations) DeleteAttachment(_ context.Context, ownerID, petID, id, aid string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	i := m.find(ownerID, petID, id)
	if i < 0 {
		return domain.ErrNotFound
	}
	for j, a := range m.files[id] {
		if a.ID == aid {
			m.files[id] = append(m.files[id][:j], m.files[id][j+1:]...)
			m.items[i].AttachmentCount--
			return nil
		}
	}
	return domain.ErrNotFound
}

func (m *memConsultations) Page(_ context.Context, ownerID, petID string, cursor *domain.HistoryCursor, limit int) ([]domain.HistoryEntry, *domain.HistoryCursor, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	all := []domain.HistoryEntry{}
	for _, c := range m.items {
		if c.OwnerID == ownerID && c.PetID == petID {
			all = append(all, domain.NewConsultationHistoryEntry(c))
		}
	}
	for _, v := range m.doses {
		if v.OwnerID == ownerID && v.PetID == petID {
			all = append(all, domain.NewDoseHistoryEntry(v))
		}
	}
	sort.Slice(all, func(i, j int) bool { return domain.CompareHistory(all[i], all[j]) < 0 })
	out := []domain.HistoryEntry{}
	for _, e := range all {
		if cursor == nil || domain.CompareHistory(cursor.Entry(), e) < 0 {
			out = append(out, e)
		}
	}
	if len(out) <= limit {
		return out, nil, nil
	}
	out = out[:limit]
	next := out[limit-1].Cursor()
	return out, &next, nil
}

// santiagoNoon is 12:00 in Santiago (UTC-3 in December).
var santiagoNoon = time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)

func newTestConsultationService(t *testing.T) (*ConsultationService, *memConsultations, string) {
	t.Helper()
	pets := newMemPets()
	pet, err := pets.Create(context.Background(), ownerA, domain.PetDetails{Name: "Luna", Species: domain.PetSpeciesDog})
	if err != nil {
		t.Fatal(err)
	}
	store := newMemConsultations()
	santiago, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatal(err)
	}
	svc := NewConsultationService(store, pets, santiago).WithClock(func() time.Time { return santiagoNoon })
	return svc, store, pet.ID
}

func mustCreateConsultation(t *testing.T, svc *ConsultationService, petID string, in domain.ConsultationInput) domain.ConsultationView {
	t.Helper()
	c, err := svc.Create(context.Background(), ownerA, petID, in)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	return c
}

func fieldIssues(err error) map[string]string {
	var verr *domain.PetValidationError
	if !errors.As(err, &verr) {
		return nil
	}
	out := map[string]string{}
	for _, i := range verr.Issues {
		out[i.Field] = i.Code
	}
	return out
}

func control(on string) domain.ConsultationInput {
	return domain.ConsultationInput{Kind: domain.ConsultationControl, OccurredOn: on}
}

func TestConsultationCreateNormalizesAndScopes(t *testing.T) {
	svc, _, petID := newTestConsultationService(t)
	weight, temp := 12.345, 38.66
	c := mustCreateConsultation(t, svc, petID, domain.ConsultationInput{
		Kind: " Illness ", OccurredOn: "2026-12-01", OccurredTime: "09:05", DoctorName: "  Dra.   Soto ",
		Place: "Clínica  Norte", WeightKg: &weight, TemperatureC: &temp, Observations: "a\r\nb ",
		Diagnosis: " Gastritis", MedicalOrder: "Dieta",
	})
	if c.Kind != domain.ConsultationIllness || c.OwnerID != ownerA || c.PetID != petID || c.DoctorName != "Dra. Soto" ||
		c.Place != "Clínica Norte" || *c.WeightKg != 12.35 || *c.TemperatureC != 38.7 || c.Observations != "a\nb" ||
		c.Diagnosis != "Gastritis" || c.OccurredTime == nil || *c.OccurredTime != "09:05" ||
		!c.OccurredOn.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) || c.Signed() {
		t.Fatalf("created=%+v", c)
	}
	if c.Locked || !c.Deletable || c.SignedByViewer {
		t.Fatalf("owner flags locked=%v deletable=%v", c.Locked, c.Deletable)
	}
	// Only the date and the kind are required; no time means nil.
	bare := mustCreateConsultation(t, svc, petID, control("2020-02-29"))
	if bare.OccurredTime != nil || bare.WeightKg != nil || bare.DoctorName != "" {
		t.Fatalf("bare=%+v", bare)
	}

	ctx := context.Background()
	if _, err := svc.Get(ctx, ownerB, petID, c.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign get err=%v", err)
	}
	if _, err := svc.Create(ctx, ownerB, petID, control("2026-12-01")); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign create err=%v", err)
	}
	if _, err := svc.List(ctx, ownerB, petID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign list err=%v", err)
	}
	if _, err := svc.Get(ctx, ownerA, petID, "not-a-uuid"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("invalid id err=%v", err)
	}
	if _, err := svc.List(ctx, ownerA, "not-a-uuid"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("invalid pet err=%v", err)
	}
	if _, err := svc.List(ctx, "", petID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("anonymous err=%v", err)
	}
	list, err := svc.List(ctx, ownerA, petID)
	if err != nil || len(list) != 2 || list[0].ID != c.ID || !list[1].Deletable {
		t.Fatalf("list=%+v err=%v", list, err)
	}
}

func TestConsultationValidationIsPerField(t *testing.T) {
	svc, store, petID := newTestConsultationService(t)
	ctx := context.Background()
	heavy, cold := 150.01, 29.9
	cases := []struct {
		name string
		in   domain.ConsultationInput
		want map[string]string
	}{
		{"missing", domain.ConsultationInput{}, map[string]string{"kind": "required", "occurredOn": "required"}},
		{"vaccine is not a kind", domain.ConsultationInput{Kind: "vaccine", OccurredOn: "2026-12-01"}, map[string]string{"kind": "invalid"}},
		{"future date", control("2026-12-10"), map[string]string{"occurredOn": "future"}},
		{"bad date", control("2026-02-30"), map[string]string{"occurredOn": "invalid"}},
		{"year zero", control("0000-01-01"), map[string]string{"occurredOn": "too_old"}},
		{"before 1980", control("1979-12-31"), map[string]string{"occurredOn": "too_old"}},
		{"too old with other issues", domain.ConsultationInput{Kind: "x", OccurredOn: "1979-12-31", WeightKg: &heavy},
			map[string]string{"occurredOn": "too_old", "kind": "invalid", "weightKg": "range"}},
		{"bad time", domain.ConsultationInput{Kind: "control", OccurredOn: "2026-12-01", OccurredTime: "24:00"}, map[string]string{"occurredTime": "invalid"}},
		{"today later than now", domain.ConsultationInput{Kind: "control", OccurredOn: "2026-12-09", OccurredTime: "12:01"}, map[string]string{"occurredTime": "future"}},
		{"ranges", domain.ConsultationInput{Kind: "control", OccurredOn: "2026-12-01", WeightKg: &heavy, TemperatureC: &cold},
			map[string]string{"weightKg": "range", "temperatureC": "range"}},
		{"long diagnosis", domain.ConsultationInput{Kind: "control", OccurredOn: "2026-12-01", Diagnosis: strings.Repeat("a", 1001)},
			map[string]string{"diagnosis": "max"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := store.Calls()
			_, err := svc.Create(ctx, ownerA, petID, tc.in)
			got := fieldIssues(err)
			if got == nil {
				t.Fatalf("err=%v, want validation error", err)
			}
			for field, code := range tc.want {
				if got[field] != code {
					t.Fatalf("issues=%v, want %s=%s", got, field, code)
				}
			}
			if store.Calls() != before {
				t.Fatal("invalid input reached the store")
			}
		})
	}
	// Now in Santiago is 12:00: that minute is not in the future.
	mustCreateConsultation(t, svc, petID, domain.ConsultationInput{Kind: "control", OccurredOn: "2026-12-09", OccurredTime: "12:00"})
}

func TestConsultationUpdateAndDelete(t *testing.T) {
	svc, _, petID := newTestConsultationService(t)
	ctx := context.Background()
	c := mustCreateConsultation(t, svc, petID, control("2026-12-01"))

	edit := control("2026-11-30")
	edit.Kind, edit.Diagnosis = domain.ConsultationDental, "Sarro"
	if _, err := svc.Update(ctx, ownerA, petID, c.ID, edit); fieldIssues(err)["version"] != "required" {
		t.Fatalf("missing version err=%v", err)
	}
	edit.Version = c.Version + 1
	if _, err := svc.Update(ctx, ownerA, petID, c.ID, edit); !errors.Is(err, domain.ErrStaleVersion) {
		t.Fatalf("stale err=%v", err)
	}
	edit.Version = c.Version
	updated, err := svc.Update(ctx, ownerA, petID, c.ID, edit)
	if err != nil || updated.Kind != domain.ConsultationDental || updated.Diagnosis != "Sarro" || updated.Version != c.Version+1 || !updated.Deletable {
		t.Fatalf("updated=%+v err=%v", updated, err)
	}
	bad := control("2027-01-01")
	bad.Version = updated.Version
	if _, err := svc.Update(ctx, ownerA, petID, c.ID, bad); fieldIssues(err)["occurredOn"] != "future" {
		t.Fatalf("invalid update err=%v", err)
	}
	if _, err := svc.Update(ctx, ownerB, petID, c.ID, edit); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign update err=%v", err)
	}
	if err := svc.Delete(ctx, ownerB, petID, c.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign delete err=%v", err)
	}
	if err := svc.Delete(ctx, ownerA, petID, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Get(ctx, ownerA, petID, c.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("get deleted err=%v", err)
	}
}

func TestConsultationLimitIs409(t *testing.T) {
	svc, store, petID := newTestConsultationService(t)
	for i := 0; i < domain.MaxConsultationsPerPet; i++ {
		store.items = append(store.items, domain.Consultation{ID: fmt.Sprintf("x-%d", i), PetID: petID, OwnerID: ownerA})
	}
	if _, err := svc.Create(context.Background(), ownerA, petID, control("2026-12-01")); !errors.Is(err, domain.ErrConsultationLimitReached) {
		t.Fatalf("501st err=%v", err)
	}
}

func pngImage(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestConsultationAttachments(t *testing.T) {
	svc, _, petID := newTestConsultationService(t)
	ctx := context.Background()
	c := mustCreateConsultation(t, svc, petID, control("2026-12-01"))

	photo := jpegWithComment("GPS -33.45,-70.66")
	a, err := svc.PutAttachment(ctx, ownerA, petID, c.ID, photo, `../../ficha "uno".jpg`, "image/jpeg")
	if err != nil {
		t.Fatal(err)
	}
	if a.ContentType != "image/jpeg" || a.Filename != "ficha uno.jpg" || bytes.Contains(a.Data, []byte("GPS")) {
		t.Fatalf("jpeg attachment=%+v", a)
	}
	got, err := svc.GetAttachment(ctx, ownerA, petID, c.ID, a.ID)
	if err != nil || bytes.Contains(got.Data, []byte("GPS")) || got.ContentType != "image/jpeg" {
		t.Fatalf("stored attachment=%+v err=%v", got, err)
	}
	if p, err := svc.PutAttachment(ctx, ownerA, petID, c.ID, pngImage(t), "", ""); err != nil || p.ContentType != "image/png" || p.Filename != "adjunto.png" {
		t.Fatalf("png=%+v err=%v", p, err)
	}
	doc := []byte("%PDF-1.7 informe")
	if p, err := svc.PutAttachment(ctx, ownerA, petID, c.ID, doc, "examen.pdf", "application/pdf; charset=binary"); err != nil ||
		p.ContentType != "application/pdf" || !bytes.Equal(p.Data, doc) {
		t.Fatalf("pdf=%+v err=%v", p, err)
	}
	if p, err := svc.PutAttachment(ctx, ownerA, petID, c.ID, doc, "", "application/octet-stream"); err != nil || p.Filename != "adjunto.pdf" {
		t.Fatalf("undeclared pdf=%+v err=%v", p, err)
	}

	for name, tc := range map[string]struct {
		data     []byte
		declared string
		want     error
	}{
		"empty":                  {nil, "", domain.ErrInvalidConsultationAttachment},
		"text":                   {[]byte("hola"), "text/plain", domain.ErrInvalidConsultationAttachment},
		"gif":                    {[]byte("GIF89a......"), "image/gif", domain.ErrInvalidConsultationAttachment},
		"pdf declared as jpeg":   {doc, "image/jpeg", domain.ErrInvalidConsultationAttachment},
		"jpeg declared as pdf":   {photo, "application/pdf", domain.ErrInvalidConsultationAttachment},
		"png declared as jpeg":   {pngImage(t), "image/jpeg", domain.ErrInvalidConsultationAttachment},
		"broken jpeg":            {[]byte{0xff, 0xd8, 0xff, 0xe0, 1, 2}, "image/jpeg", domain.ErrInvalidConsultationAttachment},
		"image over 1 MiB":       {append(append([]byte{}, photo...), make([]byte, domain.MaxConsultationImageBytes)...), "image/jpeg", domain.ErrConsultationAttachmentTooLarge},
		"pdf over 5 MiB":         {append([]byte("%PDF-"), make([]byte, domain.MaxConsultationPDFBytes)...), "application/pdf", domain.ErrConsultationAttachmentTooLarge},
		"pdf at 5 MiB is stored": {append([]byte("%PDF-"), make([]byte, domain.MaxConsultationPDFBytes-5)...), "application/pdf", nil},
	} {
		_, err := svc.PutAttachment(ctx, ownerA, petID, c.ID, tc.data, "x", tc.declared)
		if (tc.want == nil && err != nil) || (tc.want != nil && !errors.Is(err, tc.want)) {
			t.Fatalf("%s: err=%v, want %v", name, err, tc.want)
		}
	}

	// 5 stored so far; up to 10, then 409.
	for i := 0; i < 5; i++ {
		if _, err := svc.PutAttachment(ctx, ownerA, petID, c.ID, doc, "", ""); err != nil {
			t.Fatalf("attachment %d: %v", 6+i, err)
		}
	}
	if _, err := svc.PutAttachment(ctx, ownerA, petID, c.ID, doc, "", ""); !errors.Is(err, domain.ErrAttachmentLimitReached) {
		t.Fatalf("11th err=%v", err)
	}

	// Scoping: another consultation's attachment, foreign owner, bad ids.
	other := mustCreateConsultation(t, svc, petID, control("2026-12-02"))
	if _, err := svc.GetAttachment(ctx, ownerA, petID, other.ID, a.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("attachment through other consultation err=%v", err)
	}
	if _, err := svc.GetAttachment(ctx, ownerB, petID, c.ID, a.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign get err=%v", err)
	}
	if _, err := svc.GetAttachment(ctx, ownerA, petID, c.ID, "nope"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("bad aid err=%v", err)
	}
	if _, err := svc.PutAttachment(ctx, ownerB, petID, c.ID, doc, "", ""); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign put err=%v", err)
	}
	if err := svc.DeleteAttachment(ctx, ownerA, petID, other.ID, a.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("delete through other consultation err=%v", err)
	}
	if err := svc.DeleteAttachment(ctx, ownerA, petID, c.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetAttachment(ctx, ownerA, petID, c.ID, a.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("deleted attachment err=%v", err)
	}
}
