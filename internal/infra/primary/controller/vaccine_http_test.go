package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	authBaseDomain "github.com/WilsonSayago/authBase/v4/core/domain"
	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/httpapi"
)

const (
	testVaccineID = "7b0c1d2e-3f40-4a51-8b62-9c73d84e95fa"
	vaccBase      = "/v1/pets/" + testPetID + "/vaccines"
)

type stubVaccineUC struct {
	owner    string
	petID    string
	input    domain.VaccineInput
	data     []byte
	filename string
	kind     domain.VaccineFileKind
	err      error
	calErr   error
	file     domain.VaccineFile
}

func (s *stubVaccineUC) view(owner, petID string, in domain.VaccineInput) domain.VaccineView {
	s.owner, s.petID, s.input = owner, petID, in
	due := time.Date(2027, 3, 14, 0, 0, 0, 0, time.UTC)
	return domain.VaccineView{
		Vaccine: domain.Vaccine{
			ID: testVaccineID, PetID: petID, OwnerID: owner, Name: in.Name, SeriesKey: "antirrabica",
			AppliedOn: time.Date(2026, 3, 14, 0, 0, 0, 0, time.UTC), PeriodKind: domain.PeriodYearly,
			NextDueOn: &due, HasCertificate: true, Version: 2,
			CreatedAt: time.Date(2026, 3, 14, 12, 0, 0, 0, time.FixedZone("x", -3*3600)),
			UpdatedAt: time.Date(2026, 3, 15, 12, 0, 0, 0, time.UTC),
		},
		Status: domain.StatusUpToDate,
	}
}

func (s *stubVaccineUC) List(_ context.Context, owner, petID string) ([]domain.VaccineView, error) {
	if s.err != nil {
		return nil, s.err
	}
	return []domain.VaccineView{s.view(owner, petID, domain.VaccineInput{Name: "Antirrábica"})}, nil
}

func (s *stubVaccineUC) Create(_ context.Context, owner, petID string, in domain.VaccineInput) (domain.VaccineView, error) {
	if s.err != nil {
		return domain.VaccineView{}, s.err
	}
	return s.view(owner, petID, in), nil
}

func (s *stubVaccineUC) Update(_ context.Context, owner, petID, _ string, in domain.VaccineInput) (domain.VaccineView, error) {
	if s.err != nil {
		return domain.VaccineView{}, s.err
	}
	return s.view(owner, petID, in), nil
}

func (s *stubVaccineUC) Delete(_ context.Context, owner, _, _ string) error {
	s.owner = owner
	return s.err
}

func (s *stubVaccineUC) PutPhoto(_ context.Context, _, _, _ string, data []byte, filename string) error {
	s.data, s.filename, s.kind = data, filename, domain.VaccineFilePhoto
	return s.err
}

func (s *stubVaccineUC) PutCertificate(_ context.Context, _, _, _ string, data []byte, filename string) error {
	s.data, s.filename, s.kind = data, filename, domain.VaccineFileCertificate
	return s.err
}

func (s *stubVaccineUC) GetFile(_ context.Context, _, _, _ string, kind domain.VaccineFileKind) (domain.VaccineFile, error) {
	if s.err != nil {
		return domain.VaccineFile{}, s.err
	}
	f := s.file
	f.Kind = kind
	return f, nil
}

func (s *stubVaccineUC) DeleteFile(_ context.Context, _, _, _ string, kind domain.VaccineFileKind) error {
	s.kind = kind
	return s.err
}

func (s *stubVaccineUC) Calendar(_ context.Context, _, _, _ string) ([]byte, error) {
	if s.calErr != nil {
		return nil, s.calErr
	}
	return []byte("BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n"), s.err
}

func vaccineEngine(uc *stubVaccineUC, authenticated bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	auth := guardAuthz{}
	if authenticated {
		auth.user = domain.User{UserGeneric: authBaseDomain.NewUserGeneric("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "Ada", "ada@example.com", nil, true, false)}
	}
	engine := gin.New()
	engine.Use(httpapi.LimitRequestBody(httpapi.DefaultMaxBodyBytes, httpapi.IsVaccineCertificateUpload))
	NewVaccineController(auth, uc, engine).RunController()
	return engine
}

func doVaccine(engine *gin.Engine, method, path string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	engine.ServeHTTP(w, req)
	return w
}

const validVaccineJSON = `{"name":"Antirrábica","appliedOn":"2026-03-14","periodKind":"yearly","vetName":"Dra. Pérez","version":2}`

func TestVaccineCRUD(t *testing.T) {
	uc := &stubVaccineUC{}
	engine := vaccineEngine(uc, true)

	w := doVaccine(engine, http.MethodPost, vaccBase, []byte(validVaccineJSON), nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", w.Code, w.Body.String())
	}
	if uc.owner != "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee" || uc.petID != testPetID || uc.input.AppliedOn != "2026-03-14" || uc.input.PeriodKind != domain.PeriodYearly {
		t.Fatalf("uc=%+v", uc)
	}
	if got := w.Header().Get("Location"); got != vaccBase+"/"+testVaccineID {
		t.Fatalf("location=%q", got)
	}
	var env struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	d := env.Data
	if d["appliedOn"] != "2026-03-14" || d["nextDueOn"] != "2027-03-14" || d["status"] != "up_to_date" ||
		d["createdAt"] != "2026-03-14T15:00:00Z" || d["updatedAt"] != "2026-03-15T12:00:00Z" ||
		d["hasCertificate"] != true || d["hasPhoto"] != false || d["nextDueManual"] != false ||
		d["petId"] != testPetID || d["version"] != float64(2) {
		t.Fatalf("data=%v", d)
	}
	if _, ok := d["periodValue"]; ok {
		t.Fatalf("periodValue should be omitted: %v", d)
	}

	w = doVaccine(engine, http.MethodPut, vaccBase+"/"+testVaccineID, []byte(validVaccineJSON), nil)
	if w.Code != http.StatusOK || uc.input.Version != 2 || uc.input.VetName != "Dra. Pérez" {
		t.Fatalf("update status=%d in=%+v", w.Code, uc.input)
	}

	w = doVaccine(engine, http.MethodGet, vaccBase, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list status=%d", w.Code)
	}
	var list struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list.Data) != 1 || list.Data[0]["status"] != "up_to_date" {
		t.Fatalf("list=%s err=%v", w.Body.String(), err)
	}

	w = doVaccine(engine, http.MethodDelete, vaccBase+"/"+testVaccineID, nil, nil)
	if w.Code != http.StatusNoContent {
		t.Fatalf("delete status=%d", w.Code)
	}
}

func TestVaccineValidation422(t *testing.T) {
	uc := &stubVaccineUC{err: &domain.PetValidationError{Issues: []domain.PetFieldIssue{{Field: "name", Code: "required"}, {Field: "appliedOn", Code: "future"}}}}
	w := doVaccine(vaccineEngine(uc, true), http.MethodPost, vaccBase, []byte(`{"name":""}`), nil)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status=%d", w.Code)
	}
	p := decodeProblem(t, w)
	if len(p.Errors) != 2 || p.Errors[0].Field != "name" || p.Errors[1].Code != "future" {
		t.Fatalf("errors=%+v", p.Errors)
	}
	w = doVaccine(vaccineEngine(&stubVaccineUC{}, true), http.MethodPost, vaccBase, []byte(`{"name":"x","bogus":1}`), nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status=%d", w.Code)
	}
}

func TestVaccineStaleVersion409(t *testing.T) {
	w := doVaccine(vaccineEngine(&stubVaccineUC{err: domain.ErrStaleVersion}, true), http.MethodPut, vaccBase+"/"+testVaccineID, []byte(validVaccineJSON), nil)
	if w.Code != http.StatusConflict || decodeProblem(t, w).Detail != "The vaccine was updated by someone else" {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestVaccineLimit409(t *testing.T) {
	w := doVaccine(vaccineEngine(&stubVaccineUC{err: domain.ErrVaccineLimitReached}, true), http.MethodPost, vaccBase, []byte(validVaccineJSON), nil)
	if w.Code != http.StatusConflict || decodeProblem(t, w).Detail != "The pet already has 200 vaccine records" {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestForeignPet404(t *testing.T) {
	engine := vaccineEngine(&stubVaccineUC{err: domain.ErrNotFound}, true)
	for _, r := range [][2]string{{http.MethodGet, vaccBase}, {http.MethodDelete, vaccBase + "/" + testVaccineID}, {http.MethodGet, vaccBase + "/" + testVaccineID + "/certificate"}} {
		if w := doVaccine(engine, r[0], r[1], nil, nil); w.Code != http.StatusNotFound {
			t.Fatalf("%s %s status=%d", r[0], r[1], w.Code)
		}
	}
}

func pdfOfSize(n int) []byte {
	return append([]byte("%PDF-1.4\n"), make([]byte, n-9)...)
}

func TestCertificateAcceptsPDFUpTo5MiB(t *testing.T) {
	uc := &stubVaccineUC{}
	size := 5*1024*1024 - 100*1024 // 4.9 MiB
	w := doVaccine(vaccineEngine(uc, true), http.MethodPut, vaccBase+"/"+testVaccineID+"/certificate", pdfOfSize(size),
		map[string]string{"X-Filename": "carn%C3%A9%20vacuna.pdf", "Content-Type": "text/html"})
	if w.Code != http.StatusNoContent {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if len(uc.data) != size || uc.filename != "carné vacuna.pdf" || uc.kind != domain.VaccineFileCertificate {
		t.Fatalf("len=%d filename=%q kind=%s", len(uc.data), uc.filename, uc.kind)
	}
}

func TestCertificateTooLarge413(t *testing.T) {
	engine := vaccineEngine(&stubVaccineUC{}, true)
	w := doVaccine(engine, http.MethodPut, vaccBase+"/"+testVaccineID+"/certificate", pdfOfSize(5*1024*1024+1), nil)
	if w.Code != http.StatusRequestEntityTooLarge || decodeProblem(t, w).Detail != "The file is too large" {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	// Exactly 5 MiB is allowed.
	w = doVaccine(engine, http.MethodPut, vaccBase+"/"+testVaccineID+"/certificate", pdfOfSize(5*1024*1024), nil)
	if w.Code != http.StatusNoContent {
		t.Fatalf("5 MiB status=%d", w.Code)
	}
	// The domain error maps to 413 as well.
	w = doVaccine(vaccineEngine(&stubVaccineUC{err: domain.ErrVaccineFileTooLarge}, true), http.MethodPut, vaccBase+"/"+testVaccineID+"/certificate", pdfOfSize(20), nil)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("domain status=%d", w.Code)
	}
}

func TestOtherRoutesStillLimited1MiB(t *testing.T) {
	engine := vaccineEngine(&stubVaccineUC{}, true)
	big := []byte(`{"name":"` + strings.Repeat("a", 2<<20) + `"}`)
	if w := doVaccine(engine, http.MethodPost, vaccBase, big, nil); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("json status=%d", w.Code)
	}
	if w := doVaccine(engine, http.MethodPut, vaccBase+"/"+testVaccineID+"/photo", make([]byte, 2<<20), nil); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("photo status=%d", w.Code)
	}
	// Photo handler enforces 1 MiB even without the global middleware.
	gin.SetMode(gin.TestMode)
	bare := gin.New()
	NewVaccineController(guardAuthz{user: domain.User{UserGeneric: authBaseDomain.NewUserGeneric("a", "Ada", "a@example.com", nil, true, false)}}, &stubVaccineUC{}, bare).RunController()
	if w := doVaccine(bare, http.MethodPut, vaccBase+"/"+testVaccineID+"/photo", make([]byte, domain.MaxPetPhotoBytes+1), nil); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("bare photo status=%d", w.Code)
	}
}

func TestPhotoRejectsPDF422(t *testing.T) {
	uc := &stubVaccineUC{err: domain.ErrInvalidVaccineFile}
	w := doVaccine(vaccineEngine(uc, true), http.MethodPut, vaccBase+"/"+testVaccineID+"/photo", pdfOfSize(64), nil)
	if w.Code != http.StatusUnprocessableEntity || decodeProblem(t, w).Detail != "The file must be a PDF, JPEG or PNG" {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if uc.kind != domain.VaccineFilePhoto {
		t.Fatalf("kind=%s", uc.kind)
	}
}

func TestUploadFilenameFallbackOnBadEscape(t *testing.T) {
	uc := &stubVaccineUC{}
	w := doVaccine(vaccineEngine(uc, true), http.MethodPut, vaccBase+"/"+testVaccineID+"/photo", []byte("x"), map[string]string{"X-Filename": "%zz.png"})
	if w.Code != http.StatusNoContent || uc.filename != "" {
		t.Fatalf("status=%d filename=%q", w.Code, uc.filename)
	}
}

func TestFileDownloadHeaders(t *testing.T) {
	uc := &stubVaccineUC{file: domain.VaccineFile{ContentType: "application/pdf", Filename: "carné vacuna.pdf", Data: []byte("%PDF-1.4")}}
	w := doVaccine(vaccineEngine(uc, true), http.MethodGet, vaccBase+"/"+testVaccineID+"/certificate", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d", w.Code)
	}
	h := w.Header()
	if h.Get("Content-Type") != "application/pdf" ||
		h.Get("Content-Disposition") != `attachment; filename="carn vacuna.pdf"; filename*=UTF-8''carn%C3%A9%20vacuna.pdf` ||
		h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("headers=%v", h)
	}
	if w.Body.String() != "%PDF-1.4" {
		t.Fatalf("body=%q", w.Body.String())
	}
	// Quotes and newlines in a stored name can never break the header.
	uc.file.Filename = "a\"b\r\nX: y.png"
	w = doVaccine(vaccineEngine(uc, true), http.MethodGet, vaccBase+"/"+testVaccineID+"/photo", nil, nil)
	if cd := w.Header().Get("Content-Disposition"); strings.ContainsAny(cd, "\r\n") || strings.Count(cd, `"`) != 2 {
		t.Fatalf("content-disposition=%q", cd)
	}
}

func TestCalendarICS(t *testing.T) {
	w := doVaccine(vaccineEngine(&stubVaccineUC{}, true), http.MethodGet, vaccBase+"/"+testVaccineID+"/calendar.ics", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d", w.Code)
	}
	h := w.Header()
	if h.Get("Content-Type") != "text/calendar; charset=utf-8" ||
		h.Get("Content-Disposition") != `attachment; filename="vacuna-`+testVaccineID+`.ics"` ||
		h.Get("Cache-Control") != "private, no-store" || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("headers=%v", h)
	}
	w = doVaccine(vaccineEngine(&stubVaccineUC{calErr: domain.ErrNotFound}, true), http.MethodGet, vaccBase+"/"+testVaccineID+"/calendar.ics", nil, nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("no due date status=%d", w.Code)
	}
}

func TestVaccineRoutesRequireAuth(t *testing.T) {
	engine := vaccineEngine(&stubVaccineUC{}, false)
	v := vaccBase + "/" + testVaccineID
	for _, r := range [][2]string{
		{http.MethodGet, vaccBase}, {http.MethodPost, vaccBase}, {http.MethodPut, v}, {http.MethodDelete, v},
		{http.MethodPut, v + "/photo"}, {http.MethodGet, v + "/photo"}, {http.MethodDelete, v + "/photo"},
		{http.MethodPut, v + "/certificate"}, {http.MethodGet, v + "/certificate"}, {http.MethodDelete, v + "/certificate"},
		{http.MethodGet, v + "/calendar.ics"},
	} {
		if w := doVaccine(engine, r[0], r[1], nil, nil); w.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s status=%d", r[0], r[1], w.Code)
		}
	}
}

// A dose signed by a vet is locked for its owner: every write answers 409
// problem+json with the vaccine-locked code.
func TestVaccineLocked409(t *testing.T) {
	engine := vaccineEngine(&stubVaccineUC{err: domain.ErrVaccineLocked}, true)
	v := vaccBase + "/" + testVaccineID
	for _, r := range []struct {
		method, path string
		body         []byte
	}{
		{http.MethodPut, v, []byte(validVaccineJSON)},
		{http.MethodDelete, v, nil},
		{http.MethodPut, v + "/photo", []byte("x")},
		{http.MethodDelete, v + "/photo", nil},
		{http.MethodPut, v + "/certificate", pdfOfSize(64)},
		{http.MethodDelete, v + "/certificate", nil},
	} {
		w := doVaccine(engine, r.method, r.path, r.body, nil)
		if w.Code != http.StatusConflict || !strings.Contains(w.Header().Get("Content-Type"), httpapi.ContentTypeProblemJSON) {
			t.Fatalf("%s %s status=%d body=%s", r.method, r.path, w.Code, w.Body.String())
		}
		p := decodeProblem(t, w)
		if p.Code != httpapi.CodeVaccineLocked || p.Type != httpapi.TypeVaccineLocked || p.Title != "Vaccine locked" {
			t.Fatalf("%s %s problem=%+v", r.method, r.path, p)
		}
	}
}

func TestVaccineResponseShowsSignature(t *testing.T) {
	view := domain.NewVaccineView(domain.Vaccine{
		ID: testVaccineID, PetID: testPetID, Name: "Antirrábica", AppliedOn: time.Date(2026, 3, 14, 0, 0, 0, 0, time.UTC),
		PeriodKind: domain.PeriodSingle, RecordedBy: "vet-id", RecordedByLabel: "Dra. Vera Soto, Clínica Sur",
	}, domain.StatusSingle)
	view.SignedByViewer = true // vet-only; the owner DTO has no such key
	raw, err := json.Marshal(toVaccineResponse(view))
	if err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	if d["locked"] != true || d["recordedByLabel"] != "Dra. Vera Soto, Clínica Sur" {
		t.Fatalf("signed dose json=%s", raw)
	}
	for _, key := range []string{"signedByMe", "recordedBy", "ownerId"} {
		if _, ok := d[key]; ok {
			t.Fatalf("unexpected key %s in %s", key, raw)
		}
	}
	raw, _ = json.Marshal(toVaccineResponse(domain.NewVaccineView(domain.Vaccine{ID: testVaccineID}, domain.StatusSingle)))
	if !strings.Contains(string(raw), `"locked":false`) || strings.Contains(string(raw), "recordedByLabel") {
		t.Fatalf("owner dose json=%s", raw)
	}
}
