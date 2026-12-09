package controller

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	authBaseDomain "github.com/WilsonSayago/authBase/v4/core/domain"
	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/core/services"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/httpapi"
)

const (
	dewBase       = "/v1/pets/" + testPetID + "/dewormings"
	sharedDewBase = "/v1/shared/pets/" + testPetID + "/dewormings"
)

// dewormingEngine serves the owner's deworming routes over uc, behind the
// global body limit like the real engine.
func dewormingEngine(uc core.VaccineUseCase, authenticated bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	auth := guardAuthz{}
	if authenticated {
		auth.user = domain.User{UserGeneric: authBaseDomain.NewUserGeneric(accessOwnerID, "Ada", "ada@example.com", nil, true, false)}
	}
	engine := gin.New()
	engine.Use(httpapi.LimitRequestBody(httpapi.DefaultMaxBodyBytes, httpapi.IsVaccineCertificateUpload))
	NewVaccineControllerFor(domain.DoseDeworming, auth, uc, engine).RunController()
	return engine
}

func TestDewormingHTTP_CRUD(t *testing.T) {
	uc := &stubVaccineUC{}
	engine := dewormingEngine(uc, true)
	for _, body := range []string{
		`{"name":"Antiparasitario interno","appliedOn":"2026-12-01","periodKind":"months","periodValue":3}`,
		`{"name":"Pipeta","appliedOn":"2026-12-01","periodKind":"weeks","periodValue":4}`,
		`{"name":"Collar","appliedOn":"2026-12-01","periodKind":"yearly"}`,
	} {
		w := doVaccine(engine, http.MethodPost, dewBase, []byte(body), nil)
		if w.Code != http.StatusCreated {
			t.Fatalf("create %s status=%d body=%s", body, w.Code, w.Body.String())
		}
		if got := w.Header().Get("Location"); got != dewBase+"/"+testVaccineID {
			t.Fatalf("location=%q", got)
		}
	}
	if uc.owner != accessOwnerID || uc.petID != testPetID || uc.input.PeriodKind != domain.PeriodYearly {
		t.Fatalf("uc=%+v", uc)
	}
	v := dewBase + "/" + testVaccineID
	if w := doVaccine(engine, http.MethodPut, v, []byte(`{"name":"Collar","appliedOn":"2026-12-01","periodKind":"yearly","version":2}`), nil); w.Code != http.StatusOK || uc.input.Version != 2 {
		t.Fatalf("update status=%d input=%+v", w.Code, uc.input)
	}
	w := doVaccine(engine, http.MethodGet, dewBase, nil, nil)
	var list struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != http.StatusOK || len(list.Data) != 1 {
		t.Fatalf("list status=%d body=%s", w.Code, w.Body.String())
	}
	if w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("list cache-control=%q", w.Header().Get("Cache-Control"))
	}
	if w := doVaccine(engine, http.MethodPut, v+"/photo", []byte("x"), map[string]string{"X-Filename": "pipeta.png"}); w.Code != http.StatusNoContent ||
		uc.kind != domain.VaccineFilePhoto || uc.filename != "pipeta.png" {
		t.Fatalf("put photo status=%d kind=%s", w.Code, uc.kind)
	}
	uc.file = domain.VaccineFile{ContentType: "image/png", Filename: "pipeta.png", Data: []byte("png")}
	if w := doVaccine(engine, http.MethodGet, v+"/photo", nil, nil); w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("get photo status=%d headers=%v", w.Code, w.Header())
	}
	if w := doVaccine(engine, http.MethodDelete, v+"/photo", nil, nil); w.Code != http.StatusNoContent {
		t.Fatalf("delete photo status=%d", w.Code)
	}
	w = doVaccine(engine, http.MethodGet, v+"/calendar.ics", nil, nil)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/calendar; charset=utf-8" ||
		w.Header().Get("Content-Disposition") != `attachment; filename="desparasitante-`+testVaccineID+`.ics"` {
		t.Fatalf("calendar status=%d headers=%v", w.Code, w.Header())
	}
	if w := doVaccine(engine, http.MethodDelete, v, nil, nil); w.Code != http.StatusNoContent {
		t.Fatalf("delete status=%d", w.Code)
	}
}

// Dewormings have no certificate: its routes do not exist, so even a stub
// that would accept the call is never reached.
func TestDewormingHTTP_NoCertificateRoutes(t *testing.T) {
	uc := &stubVaccineUC{}
	engine := dewormingEngine(uc, true)
	v := dewBase + "/" + testVaccineID + "/certificate"
	for _, r := range []struct {
		method string
		body   []byte
	}{{http.MethodPut, pdfOfSize(64)}, {http.MethodPut, pdfOfSize(2 << 20)}, {http.MethodGet, nil}, {http.MethodDelete, nil}} {
		if w := doVaccine(engine, r.method, v, r.body, nil); w.Code != http.StatusNotFound {
			t.Fatalf("%s certificate status=%d", r.method, w.Code)
		}
	}
	if uc.kind != "" || uc.data != nil {
		t.Fatalf("use case reached: %+v", uc)
	}
}

func TestDewormingHTTP_ErrorMessages(t *testing.T) {
	cases := []struct {
		err    error
		method string
		path   string
		status int
		detail string
	}{
		{domain.ErrDewormingLimitReached, http.MethodPost, dewBase, http.StatusConflict, "The pet already has 200 deworming records"},
		{domain.ErrStaleVersion, http.MethodPut, dewBase + "/" + testVaccineID, http.StatusConflict, "The deworming was updated by someone else"},
		{&domain.PetValidationError{Issues: []domain.PetFieldIssue{{Field: "periodKind", Code: "invalid"}}}, http.MethodPost, dewBase,
			http.StatusUnprocessableEntity, "Deworming contains invalid fields"},
		{domain.ErrInvalidVaccineFile, http.MethodPut, dewBase + "/" + testVaccineID + "/photo", http.StatusUnprocessableEntity, "The photo must be a JPEG or PNG"},
	}
	body := []byte(`{"name":"Pipeta","appliedOn":"2026-12-01","periodKind":"single","version":1}`)
	for _, tc := range cases {
		w := doVaccine(dewormingEngine(&stubVaccineUC{err: tc.err}, true), tc.method, tc.path, body, nil)
		if w.Code != tc.status || decodeProblem(t, w).Detail != tc.detail {
			t.Fatalf("%v: status=%d body=%s", tc.err, w.Code, w.Body.String())
		}
	}
	// The vaccine limit keeps its own message.
	w := doVaccine(vaccineEngine(&stubVaccineUC{err: domain.ErrVaccineLimitReached}, true), http.MethodPost, vaccBase, []byte(validVaccineJSON), nil)
	if decodeProblem(t, w).Detail != "The pet already has 200 vaccine records" {
		t.Fatalf("vaccine limit body=%s", w.Body.String())
	}
}

func TestDewormingHTTP_PhotoLimit1MiB(t *testing.T) {
	v := dewBase + "/" + testVaccineID + "/photo"
	if w := doVaccine(dewormingEngine(&stubVaccineUC{}, true), http.MethodPut, v, make([]byte, domain.MaxPetPhotoBytes+1), nil); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("photo status=%d", w.Code)
	}
	// The handler enforces 1 MiB even without the global middleware.
	gin.SetMode(gin.TestMode)
	bare := gin.New()
	NewVaccineControllerFor(domain.DoseDeworming, guardAuthz{user: domain.User{UserGeneric: authBaseDomain.NewUserGeneric(accessOwnerID, "Ada", "a@example.com", nil, true, false)}}, &stubVaccineUC{}, bare).RunController()
	w := doVaccine(bare, http.MethodPut, v, make([]byte, domain.MaxPetPhotoBytes+1), nil)
	if w.Code != http.StatusRequestEntityTooLarge || decodeProblem(t, w).Detail != "The file is too large" {
		t.Fatalf("bare photo status=%d body=%s", w.Code, w.Body.String())
	}
	if w := doVaccine(bare, http.MethodPut, v, make([]byte, domain.MaxPetPhotoBytes), nil); w.Code != http.StatusNoContent {
		t.Fatalf("1 MiB photo status=%d", w.Code)
	}
}

// A deworming signed by a vet is locked for its owner like a vaccine.
func TestDewormingHTTP_SignedIsLockedForOwner(t *testing.T) {
	engine := dewormingEngine(&stubVaccineUC{err: domain.ErrVaccineLocked}, true)
	v := dewBase + "/" + testVaccineID
	for _, r := range []struct {
		method, path string
		body         []byte
	}{
		{http.MethodPut, v, []byte(`{"name":"Pipeta","appliedOn":"2026-12-01","periodKind":"weeks","periodValue":4,"version":1}`)},
		{http.MethodDelete, v, nil}, {http.MethodPut, v + "/photo", []byte("x")}, {http.MethodDelete, v + "/photo", nil},
	} {
		w := doVaccine(engine, r.method, r.path, r.body, nil)
		if w.Code != http.StatusConflict || decodeProblem(t, w).Code != httpapi.CodeVaccineLocked {
			t.Fatalf("%s %s status=%d body=%s", r.method, r.path, w.Code, w.Body.String())
		}
	}
}

func TestDewormingHTTP_RequireAuth(t *testing.T) {
	engine := dewormingEngine(&stubVaccineUC{}, false)
	v := dewBase + "/" + testVaccineID
	for _, r := range [][2]string{
		{http.MethodGet, dewBase}, {http.MethodPost, dewBase}, {http.MethodPut, v}, {http.MethodDelete, v},
		{http.MethodPut, v + "/photo"}, {http.MethodGet, v + "/photo"}, {http.MethodDelete, v + "/photo"},
		{http.MethodGet, v + "/calendar.ics"},
	} {
		if w := doVaccine(engine, r[0], r[1], nil, nil); w.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s status=%d", r[0], r[1], w.Code)
		}
	}
}

// memDoses is an in-memory ports.VaccinePort that scopes every call by owner,
// pet and dose kind, like the PostgreSQL store.
type memDoses struct {
	doses map[string]domain.Vaccine
	files map[string]domain.VaccineFile
	next  int
}

func newMemDoses() *memDoses {
	return &memDoses{doses: map[string]domain.Vaccine{}, files: map[string]domain.VaccineFile{}}
}

func (m *memDoses) find(ownerID, petID string, kind domain.DoseKind, id string) (domain.Vaccine, error) {
	v, ok := m.doses[id]
	if !ok || v.OwnerID != ownerID || v.PetID != petID || v.Kind.OrDefault() != kind.OrDefault() {
		return domain.Vaccine{}, domain.ErrNotFound
	}
	return v, nil
}

func (m *memDoses) List(_ context.Context, ownerID, petID string, kind domain.DoseKind) ([]domain.Vaccine, error) {
	var out []domain.Vaccine
	for _, v := range m.doses {
		if v.OwnerID == ownerID && v.PetID == petID && v.Kind.OrDefault() == kind.OrDefault() {
			out = append(out, v)
		}
	}
	return out, nil
}

func (m *memDoses) Get(_ context.Context, ownerID, petID string, kind domain.DoseKind, id string) (domain.Vaccine, error) {
	return m.find(ownerID, petID, kind, id)
}

func (m *memDoses) Create(_ context.Context, v domain.Vaccine, _ *time.Location, now time.Time) (domain.Vaccine, error) {
	m.next++
	v.ID = fmt.Sprintf("00000000-0000-4000-8000-%012d", m.next)
	v.Version, v.CreatedAt, v.UpdatedAt = 1, now, now
	m.doses[v.ID] = v
	return v, nil
}

func (m *memDoses) Update(_ context.Context, v domain.Vaccine, expected int64, _ *time.Location, now time.Time) (domain.Vaccine, error) {
	old, err := m.find(v.OwnerID, v.PetID, v.Kind, v.ID)
	if err != nil {
		return domain.Vaccine{}, err
	}
	if old.Version != expected {
		return domain.Vaccine{}, domain.ErrStaleVersion
	}
	v.Version, v.CreatedAt, v.UpdatedAt, v.HasPhoto = old.Version+1, old.CreatedAt, now, old.HasPhoto
	m.doses[v.ID] = v
	return v, nil
}

func (m *memDoses) Delete(_ context.Context, ownerID, petID string, kind domain.DoseKind, id string, _ *time.Location, _ time.Time) error {
	if _, err := m.find(ownerID, petID, kind, id); err != nil {
		return err
	}
	delete(m.doses, id)
	return nil
}

func (m *memDoses) PutFile(_ context.Context, ownerID, petID string, kind domain.DoseKind, id string, f domain.VaccineFile) error {
	v, err := m.find(ownerID, petID, kind, id)
	if err != nil {
		return err
	}
	m.files[id+string(f.Kind)] = f
	v.HasPhoto = v.HasPhoto || f.Kind == domain.VaccineFilePhoto
	m.doses[id] = v
	return nil
}

func (m *memDoses) GetFile(_ context.Context, ownerID, petID string, doseKind domain.DoseKind, id string, kind domain.VaccineFileKind) (domain.VaccineFile, error) {
	if _, err := m.find(ownerID, petID, doseKind, id); err != nil {
		return domain.VaccineFile{}, err
	}
	f, ok := m.files[id+string(kind)]
	if !ok {
		return domain.VaccineFile{}, domain.ErrNotFound
	}
	return f, nil
}

func (m *memDoses) DeleteFile(_ context.Context, ownerID, petID string, doseKind domain.DoseKind, id string, kind domain.VaccineFileKind) error {
	if _, err := m.GetFile(context.Background(), ownerID, petID, doseKind, id, kind); err != nil {
		return err
	}
	delete(m.files, id+string(kind))
	return nil
}

// ownerPets knows testPetID ("Luna") of accessOwnerID only.
type ownerPets struct{ ports.PetPort }

func (ownerPets) GetForOwner(_ context.Context, ownerID, petID string) (domain.Pet, error) {
	if ownerID != accessOwnerID || petID != testPetID {
		return domain.Pet{}, domain.ErrNotFound
	}
	return domain.Pet{ID: testPetID, OwnerID: accessOwnerID, PetDetails: domain.PetDetails{Name: "Luna"}}, nil
}

// realDoseEngine wires the owner's vaccine and deworming routes the way the
// bootstrap does: one service and its ForKind copy over the same store.
func realDoseEngine(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	loc, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatal(err)
	}
	vaccines := services.NewVaccineService(newMemDoses(), ownerPets{}, loc).
		WithClock(func() time.Time { return time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC) })
	auth := guardAuthz{user: domain.User{UserGeneric: authBaseDomain.NewUserGeneric(accessOwnerID, "Ada", "ada@example.com", nil, true, false)}}
	engine := gin.New()
	engine.Use(httpapi.LimitRequestBody(httpapi.DefaultMaxBodyBytes, httpapi.IsVaccineCertificateUpload))
	NewVaccineController(auth, vaccines, engine).RunController()
	NewVaccineControllerFor(domain.DoseDeworming, auth, vaccines.ForKind(domain.DoseDeworming), engine).RunController()
	return engine
}

func createDose(t *testing.T, engine *gin.Engine, base, body string) string {
	t.Helper()
	w := doVaccine(engine, http.MethodPost, base, []byte(body), nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create %s status=%d body=%s", body, w.Code, w.Body.String())
	}
	var env struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	return env.Data.ID
}

// Against the real service: the deworming routes keep dewormings apart from
// vaccines, reject single doses and serve their own calendar event.
func TestDewormingHTTP_RealServiceKeepsKindsApart(t *testing.T) {
	engine := realDoseEngine(t)
	if w := doVaccine(engine, http.MethodPost, dewBase, []byte(`{"name":"Pipeta","appliedOn":"2026-12-01","periodKind":"single"}`), nil); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("single status=%d body=%s", w.Code, w.Body.String())
	} else if p := decodeProblem(t, w); len(p.Errors) != 1 || p.Errors[0].Field != "periodKind" || p.Errors[0].Code != "invalid" {
		t.Fatalf("single errors=%+v", p.Errors)
	}
	dew := createDose(t, engine, dewBase, `{"name":"Interno, cada 3; perro","appliedOn":"2026-12-01","periodKind":"months","periodValue":3}`)
	vac := createDose(t, engine, vaccBase, `{"name":"Antirrábica","appliedOn":"2026-12-01","periodKind":"yearly"}`)

	count := func(base string) []map[string]any {
		t.Helper()
		w := doVaccine(engine, http.MethodGet, base, nil, nil)
		var list struct {
			Data []map[string]any `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != http.StatusOK {
			t.Fatalf("list %s status=%d body=%s", base, w.Code, w.Body.String())
		}
		return list.Data
	}
	if got := count(vaccBase); len(got) != 1 || got[0]["id"] != vac {
		t.Fatalf("vaccines=%v", got)
	}
	if got := count(dewBase); len(got) != 1 || got[0]["id"] != dew || got[0]["nextDueOn"] != "2027-03-01" || got[0]["hasCertificate"] != false {
		t.Fatalf("dewormings=%v", got)
	}
	// A deworming id is unknown on the vaccine routes, and the other way round.
	for _, r := range [][2]string{
		{http.MethodPut, vaccBase + "/" + dew}, {http.MethodDelete, vaccBase + "/" + dew}, {http.MethodGet, vaccBase + "/" + dew + "/calendar.ics"},
		{http.MethodPut, vaccBase + "/" + dew + "/photo"}, {http.MethodPut, dewBase + "/" + vac}, {http.MethodDelete, dewBase + "/" + vac},
	} {
		body := []byte(`{"name":"X","appliedOn":"2026-12-01","periodKind":"yearly","version":1}`)
		if strings.HasSuffix(r[1], "/photo") {
			body = jpegWithExif(t)
		}
		if w := doVaccine(engine, r[0], r[1], body, nil); w.Code != http.StatusNotFound {
			t.Fatalf("%s %s status=%d body=%s", r[0], r[1], w.Code, w.Body.String())
		}
	}

	w := doVaccine(engine, http.MethodGet, dewBase+"/"+dew+"/calendar.ics", nil, nil)
	ics := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("calendar status=%d body=%s", w.Code, ics)
	}
	for _, want := range []string{
		"UID:deworming-" + dew + "@hachikapp\r\n", "PRODID:-//Hachikapp//Desparasitantes//ES\r\n",
		`SUMMARY:Desparasitar a Luna: Interno\, cada 3\; perro` + "\r\n", "DTSTART;VALUE=DATE:20270301\r\n",
	} {
		if !strings.Contains(strings.ReplaceAll(ics, "\r\n ", ""), want) {
			t.Errorf("missing %q in\n%s", want, ics)
		}
	}
	if strings.Contains(strings.ReplaceAll(ics, "\r\n", ""), "\n") {
		t.Fatalf("bare LF in\n%s", ics)
	}
	vacICS := doVaccine(engine, http.MethodGet, vaccBase+"/"+vac+"/calendar.ics", nil, nil).Body.String()
	if !strings.Contains(vacICS, "UID:vaccine-"+vac+"@hachikapp\r\n") || strings.Contains(vacICS, "deworming-") {
		t.Fatalf("vaccine calendar:\n%s", vacICS)
	}
}

// The photo of a deworming is re-encoded without its EXIF metadata.
func TestDewormingHTTP_RealServicePhotoDropsExif(t *testing.T) {
	engine := realDoseEngine(t)
	dew := createDose(t, engine, dewBase, `{"name":"Pipeta","appliedOn":"2026-12-01","periodKind":"weeks","periodValue":4}`)
	raw := jpegWithExif(t)
	if w := doVaccine(engine, http.MethodPut, dewBase+"/"+dew+"/photo", raw, map[string]string{"X-Filename": "pipeta.jpg"}); w.Code != http.StatusNoContent {
		t.Fatalf("put photo status=%d body=%s", w.Code, w.Body.String())
	}
	w := doVaccine(engine, http.MethodGet, dewBase+"/"+dew+"/photo", nil, nil)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("get photo status=%d headers=%v", w.Code, w.Header())
	}
	if bytes.Contains(w.Body.Bytes(), []byte("Exif")) || bytes.Contains(w.Body.Bytes(), []byte("GPS-33.4489")) {
		t.Fatal("served photo still carries EXIF metadata")
	}
	if _, err := jpeg.Decode(bytes.NewReader(w.Body.Bytes())); err != nil {
		t.Fatalf("served photo is not a JPEG: %v", err)
	}
	if w := doVaccine(engine, http.MethodPut, dewBase+"/"+dew+"/photo", pdfOfSize(64), nil); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("pdf photo status=%d", w.Code)
	}
}

// jpegWithExif is a small JPEG carrying an APP1 Exif segment with a location
// string, as phone cameras write it.
func jpegWithExif(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 8))
	for x := 0; x < 16; x++ {
		for y := 0; y < 8; y++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 16), G: 120, B: 80, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	tiff := new(bytes.Buffer)
	tiff.WriteString("MM")
	_ = binary.Write(tiff, binary.BigEndian, uint16(42))
	_ = binary.Write(tiff, binary.BigEndian, uint32(8))
	_ = binary.Write(tiff, binary.BigEndian, uint16(1))
	_ = binary.Write(tiff, binary.BigEndian, []uint16{0x0112, 3})
	_ = binary.Write(tiff, binary.BigEndian, uint32(1))
	_ = binary.Write(tiff, binary.BigEndian, []uint16{1, 0})
	_ = binary.Write(tiff, binary.BigEndian, uint32(0))
	tiff.WriteString("GPS-33.4489,-70.6693")
	payload := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	segment := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(segment[2:], uint16(len(payload)+2))
	jpegBytes := buf.Bytes()
	out := append([]byte{}, jpegBytes[:2]...)
	out = append(out, segment...)
	out = append(out, payload...)
	out = append(out, jpegBytes[2:]...)
	if !bytes.Contains(out, []byte("GPS-33.4489")) {
		t.Fatal("fixture must carry metadata")
	}
	return out
}

// sharedDewormingEngine serves the vet routes of both kinds, each over its
// own use case, like the bootstrap.
func sharedDewormingEngine(vaccines, dewormings *stubVetVaccineUC, userID string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	auth := guardAuthz{}
	if userID != "" {
		auth.user = domain.User{UserGeneric: authBaseDomain.NewUserGeneric(userID, "Vera", "vera@example.com", nil, false, true)}
	}
	engine := gin.New()
	engine.Use(httpapi.LimitRequestBody(httpapi.DefaultMaxBodyBytes, httpapi.IsVaccineCertificateUpload))
	NewSharedController(auth, &stubSharedUC{}, engine).WithVaccines(vaccines).WithDewormings(dewormings).RunController()
	return engine
}

const vetDewormingJSON = `{"name":"Antiparasitario interno","appliedOn":"2026-12-01","periodKind":"months","periodValue":3,"version":1}`

func TestSharedDewormingHTTP_VetCRUD(t *testing.T) {
	vaccines, dewormings := &stubVetVaccineUC{}, &stubVetVaccineUC{}
	engine := sharedDewormingEngine(vaccines, dewormings, sharedVetID)

	w := doVaccine(engine, http.MethodPost, sharedDewBase, []byte(vetDewormingJSON), nil)
	if w.Code != http.StatusCreated || w.Header().Get("Location") != sharedDewBase+"/"+testVaccineID {
		t.Fatalf("create status=%d location=%q body=%s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	if dewormings.input.Name != "Antiparasitario interno" || dewormings.input.PeriodKind != domain.PeriodMonths || vaccines.input.Name != "" {
		t.Fatalf("deworming input=%+v vaccine input=%+v", dewormings.input, vaccines.input)
	}
	var env struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Data["locked"] != true || env.Data["signedByMe"] != true || env.Data["recordedByLabel"] != "Dra. Vera Soto, Clínica Sur" {
		t.Fatalf("create data=%v", env.Data)
	}
	for _, key := range []string{"petId", "createdAt", "updatedAt", "ownerId", "recordedBy"} {
		if _, ok := env.Data[key]; ok {
			t.Fatalf("vet response has owner key %q: %v", key, env.Data)
		}
	}
	v := sharedDewBase + "/" + testVaccineID
	if w := doVaccine(engine, http.MethodPut, v, []byte(vetDewormingJSON), nil); w.Code != http.StatusOK || dewormings.input.Version != 1 {
		t.Fatalf("update status=%d", w.Code)
	}
	w = doVaccine(engine, http.MethodGet, sharedDewBase, nil, nil)
	var list struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != http.StatusOK || len(list.Data) != 2 || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("list status=%d body=%s", w.Code, w.Body.String())
	}
	if w := doVaccine(engine, http.MethodPut, v+"/photo", []byte("x"), nil); w.Code != http.StatusNoContent || dewormings.kind != domain.VaccineFilePhoto {
		t.Fatalf("photo status=%d", w.Code)
	}
	if w := doVaccine(engine, http.MethodPut, v+"/photo", make([]byte, domain.MaxPetPhotoBytes+1), nil); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("big photo status=%d", w.Code)
	}
	if w := doVaccine(engine, http.MethodGet, v+"/photo", nil, nil); w.Code != http.StatusOK {
		t.Fatalf("get photo status=%d", w.Code)
	}
	if w := doVaccine(engine, http.MethodDelete, v+"/photo", nil, nil); w.Code != http.StatusNoContent {
		t.Fatalf("delete photo status=%d", w.Code)
	}
	if w := doVaccine(engine, http.MethodDelete, v, nil, nil); w.Code != http.StatusNoContent || dewormings.deleted != testVaccineID || vaccines.deleted != "" {
		t.Fatalf("delete status=%d", w.Code)
	}
	// No certificate routes for dewormings, for vets either.
	for _, method := range []string{http.MethodPut, http.MethodGet, http.MethodDelete} {
		if w := doVaccine(engine, method, v+"/certificate", pdfOfSize(64), nil); w.Code != http.StatusNotFound {
			t.Fatalf("%s certificate status=%d", method, w.Code)
		}
	}
	// The vet cannot write the signature fields.
	if w := doVaccine(engine, http.MethodPost, sharedDewBase, []byte(`{"name":"X","appliedOn":"2026-12-01","periodKind":"yearly","vetName":"Dr. Falso"}`), nil); w.Code != http.StatusBadRequest {
		t.Fatalf("vetName status=%d", w.Code)
	}
	dewormings.err = domain.ErrDewormingLimitReached
	if w := doVaccine(engine, http.MethodPost, sharedDewBase, []byte(vetDewormingJSON), nil); w.Code != http.StatusConflict ||
		decodeProblem(t, w).Detail != "The pet already has 200 deworming records" {
		t.Fatalf("limit status=%d body=%s", w.Code, w.Body.String())
	}
}

// Walkers, owners and vets without access get 404 problem+json; anonymous
// callers 401.
func TestSharedDewormingHTTP_OthersAre404(t *testing.T) {
	v := sharedDewBase + "/" + testVaccineID
	routes := []struct {
		method, path string
		body         []byte
	}{
		{http.MethodGet, sharedDewBase, nil}, {http.MethodPost, sharedDewBase, []byte(vetDewormingJSON)},
		{http.MethodPut, v, []byte(vetDewormingJSON)}, {http.MethodDelete, v, nil},
		{http.MethodPut, v + "/photo", []byte("x")}, {http.MethodGet, v + "/photo", nil}, {http.MethodDelete, v + "/photo", nil},
	}
	for _, user := range []string{sharedWalkerID, accessOwnerID} {
		engine := sharedDewormingEngine(&stubVetVaccineUC{}, &stubVetVaccineUC{}, user)
		for _, r := range routes {
			if w := doVaccine(engine, r.method, r.path, r.body, nil); !isProblem404(w) {
				t.Fatalf("%s %s %s status=%d", user, r.method, r.path, w.Code)
			}
		}
	}
	engine := sharedDewormingEngine(&stubVetVaccineUC{}, &stubVetVaccineUC{err: domain.ErrNotFound}, sharedVetID)
	if w := doVaccine(engine, http.MethodGet, sharedDewBase, nil, nil); !isProblem404(w) {
		t.Fatalf("no access status=%d", w.Code)
	}
	unauth := sharedDewormingEngine(&stubVetVaccineUC{}, &stubVetVaccineUC{}, "")
	for _, r := range routes {
		if w := doVaccine(unauth, r.method, r.path, r.body, nil); w.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s %s status=%d", r.method, r.path, w.Code)
		}
	}
}

// Without WithDewormings the vet's deworming routes do not exist.
func TestSharedDewormingHTTP_OnlyWithDewormings(t *testing.T) {
	gin.SetMode(gin.TestMode)
	auth := guardAuthz{user: domain.User{UserGeneric: authBaseDomain.NewUserGeneric(sharedVetID, "Vera", "vera@example.com", nil, false, true)}}
	engine := gin.New()
	NewSharedController(auth, &stubSharedUC{}, engine).WithVaccines(&stubVetVaccineUC{}).RunController()
	if w := doVaccine(engine, http.MethodGet, sharedDewBase, nil, nil); w.Code != http.StatusNotFound {
		t.Fatalf("status=%d", w.Code)
	}
	if w := doVaccine(engine, http.MethodGet, sharedVaccBase, nil, nil); w.Code != http.StatusOK {
		t.Fatalf("vaccines status=%d", w.Code)
	}
}

// Owner and vet routes of both kinds coexist without gin conflicts.
func TestDewormingHTTP_RoutesCoexist(t *testing.T) {
	gin.SetMode(gin.TestMode)
	auth := guardAuthz{user: domain.User{UserGeneric: authBaseDomain.NewUserGeneric(sharedVetID, "Vera", "vera@example.com", nil, false, true)}}
	engine := gin.New()
	NewPetController(auth, &stubPetUC{pet: sharedTestPet()}, engine, nil).RunController()
	NewVaccineController(auth, &stubVaccineUC{}, engine).RunController()
	NewVaccineControllerFor(domain.DoseDeworming, auth, &stubVaccineUC{}, engine).RunController()
	NewSharedController(auth, &stubSharedUC{}, engine).WithVaccines(&stubVetVaccineUC{}).WithDewormings(&stubVetVaccineUC{}).RunController()
	for _, path := range []string{vaccBase, dewBase, sharedVaccBase, sharedDewBase, "/v1/shared/pets/" + testPetID} {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", path, w.Code, w.Body.String())
		}
	}
}
