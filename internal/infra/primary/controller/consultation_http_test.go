package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"time"

	authBaseDomain "github.com/WilsonSayago/authBase/v4/core/domain"
	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/services"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/httpapi"
)

const (
	testConsultID = "5d1e2f30-4a5b-4c6d-8e7f-90a1b2c3d4e5"
	testAttachID  = "6e2f3a41-5b6c-4d7e-8f90-a1b2c3d4e5f6"
	consBase      = "/v1/pets/" + testPetID + "/consultations"
	consPath      = consBase + "/" + testConsultID
	attachBase    = consPath + "/attachments"
	attachPath    = attachBase + "/" + testAttachID
)

// stubConsultationUC records the owner's calls and answers one consultation
// with one attachment.
type stubConsultationUC struct {
	owner, petID, id, aid string
	input                 domain.ConsultationInput
	data                  []byte
	filename, ctype       string
	deleted               string
	err                   error
	file                  domain.ConsultationAttachment
}

func testAttachment() domain.ConsultationAttachment {
	return domain.ConsultationAttachment{
		ID: testAttachID, ConsultationID: testConsultID, ContentType: "application/pdf", Filename: "examen.pdf",
		CreatedAt: time.Date(2026, 12, 2, 13, 0, 0, 0, time.UTC),
	}
}

func testConsultationView(petID string, in domain.ConsultationInput) domain.ConsultationView {
	at := "10:30"
	weight, temp := 12.5, 38.6
	return domain.ConsultationView{
		Consultation: domain.Consultation{
			ID: testConsultID, PetID: petID, OwnerID: accessOwnerID, Kind: domain.ConsultationIllness,
			OccurredOn: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), OccurredTime: &at,
			DoctorName: "Dra. Pérez", Place: "Clínica Norte", WeightKg: &weight, TemperatureC: &temp,
			Observations: "Decaído", Diagnosis: in.Diagnosis, MedicalOrder: "Reposo",
			AttachmentCount: 1, Attachments: []domain.ConsultationAttachment{testAttachment()},
			Version: 3, CreatedAt: time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2026, 12, 2, 14, 0, 0, 0, time.UTC),
		},
		Deletable: true,
	}
}

func (s *stubConsultationUC) record(owner, petID, id string) error {
	s.owner, s.petID, s.id = owner, petID, id
	return s.err
}

func (s *stubConsultationUC) List(_ context.Context, owner, petID string) ([]domain.ConsultationView, error) {
	if err := s.record(owner, petID, ""); err != nil {
		return nil, err
	}
	return []domain.ConsultationView{testConsultationView(petID, domain.ConsultationInput{})}, nil
}

func (s *stubConsultationUC) Get(_ context.Context, owner, petID, id string) (domain.ConsultationView, error) {
	if err := s.record(owner, petID, id); err != nil {
		return domain.ConsultationView{}, err
	}
	return testConsultationView(petID, domain.ConsultationInput{}), nil
}

func (s *stubConsultationUC) Create(_ context.Context, owner, petID string, in domain.ConsultationInput) (domain.ConsultationView, error) {
	s.input = in
	if err := s.record(owner, petID, ""); err != nil {
		return domain.ConsultationView{}, err
	}
	return testConsultationView(petID, in), nil
}

func (s *stubConsultationUC) Update(_ context.Context, owner, petID, id string, in domain.ConsultationInput) (domain.ConsultationView, error) {
	s.input = in
	if err := s.record(owner, petID, id); err != nil {
		return domain.ConsultationView{}, err
	}
	return testConsultationView(petID, in), nil
}

func (s *stubConsultationUC) Delete(_ context.Context, owner, petID, id string) error {
	if err := s.record(owner, petID, id); err != nil {
		return err
	}
	s.deleted = id
	return nil
}

func (s *stubConsultationUC) PutAttachment(_ context.Context, owner, petID, id string, data []byte, filename, contentType string) (domain.ConsultationAttachment, error) {
	s.data, s.filename, s.ctype = data, filename, contentType
	if err := s.record(owner, petID, id); err != nil {
		return domain.ConsultationAttachment{}, err
	}
	return testAttachment(), nil
}

func (s *stubConsultationUC) GetAttachment(_ context.Context, owner, petID, id, aid string) (domain.ConsultationAttachment, error) {
	s.aid = aid
	if err := s.record(owner, petID, id); err != nil {
		return domain.ConsultationAttachment{}, err
	}
	return s.file, nil
}

func (s *stubConsultationUC) DeleteAttachment(_ context.Context, owner, petID, id, aid string) error {
	s.aid = aid
	return s.record(owner, petID, id)
}

func ownerUser() domain.User {
	return domain.User{UserGeneric: authBaseDomain.NewUserGeneric(accessOwnerID, "Ada", "ada@example.com", nil, true, false)}
}

// consultationEngine serves the owner's consultation routes over uc, behind
// the global body limit like the real engine.
func consultationEngine(uc *stubConsultationUC, authenticated bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	auth := guardAuthz{}
	if authenticated {
		auth.user = ownerUser()
	}
	engine := gin.New()
	engine.Use(httpapi.LimitRequestBody(httpapi.DefaultMaxBodyBytes, httpapi.IsLargeUpload))
	NewConsultationController(auth, uc, engine).RunController()
	return engine
}

// multipartFile builds a multipart/form-data body with one part named field.
// An empty contentType leaves the part without a Content-Type header.
func multipartFile(t *testing.T, field, filename, contentType string, data []byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, field, filename))
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	part, err := mw.CreatePart(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), mw.FormDataContentType()
}

func upload(t *testing.T, engine *gin.Engine, path, filename, contentType string, data []byte) *httptest.ResponseRecorder {
	t.Helper()
	body, ctype := multipartFile(t, "file", filename, contentType, data)
	return doVaccine(engine, http.MethodPost, path, body, map[string]string{"Content-Type": ctype})
}

const validConsultationJSON = `{"kind":"illness","occurredOn":"2026-12-01","occurredTime":"10:30","doctorName":"Dra. Pérez",` +
	`"place":"Clínica Norte","weightKg":12.5,"temperatureC":38.6,"observations":"Decaído","diagnosis":"Otitis",` +
	`"medicalOrder":"Reposo","version":3}`

func decodeData(t *testing.T, w *httptest.ResponseRecorder, dst any) {
	t.Helper()
	env := struct {
		Data any `json:"data"`
	}{Data: dst}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode %s: %v", w.Body.String(), err)
	}
}

func TestConsultationHTTP_CRUD(t *testing.T) {
	uc := &stubConsultationUC{}
	engine := consultationEngine(uc, true)

	w := doVaccine(engine, http.MethodPost, consBase, []byte(validConsultationJSON), nil)
	if w.Code != http.StatusCreated || w.Header().Get("Location") != consPath {
		t.Fatalf("create status=%d location=%q body=%s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	in := uc.input
	if uc.owner != accessOwnerID || uc.petID != testPetID || in.Kind != domain.ConsultationIllness || in.OccurredOn != "2026-12-01" ||
		in.OccurredTime != "10:30" || in.DoctorName != "Dra. Pérez" || in.Place != "Clínica Norte" || in.WeightKg == nil ||
		*in.WeightKg != 12.5 || in.TemperatureC == nil || *in.TemperatureC != 38.6 || in.Observations != "Decaído" ||
		in.Diagnosis != "Otitis" || in.MedicalOrder != "Reposo" || in.Version != 3 {
		t.Fatalf("input=%+v", in)
	}
	var created map[string]any
	decodeData(t, w, &created)
	want := map[string]any{
		"id": testConsultID, "petId": testPetID, "kind": "illness", "occurredOn": "2026-12-01", "occurredTime": "10:30",
		"doctorName": "Dra. Pérez", "place": "Clínica Norte", "weightKg": 12.5, "temperatureC": 38.6,
		"observations": "Decaído", "diagnosis": "Otitis", "medicalOrder": "Reposo", "attachmentCount": float64(1),
		"locked": false, "deletable": true, "version": float64(3),
		"createdAt": "2026-12-01T14:00:00Z", "updatedAt": "2026-12-02T14:00:00Z",
	}
	for k, v := range want {
		if created[k] != v {
			t.Errorf("%s=%v want %v", k, created[k], v)
		}
	}
	files, _ := created["attachments"].([]any)
	if len(files) != 1 {
		t.Fatalf("attachments=%v", created["attachments"])
	}
	if f := files[0].(map[string]any); f["id"] != testAttachID || f["filename"] != "examen.pdf" ||
		f["contentType"] != "application/pdf" || f["createdAt"] != "2026-12-02T13:00:00Z" || len(f) != 4 {
		t.Fatalf("attachment=%v", f)
	}

	w = doVaccine(engine, http.MethodGet, consBase, nil, nil)
	var list []map[string]any
	decodeData(t, w, &list)
	if w.Code != http.StatusOK || len(list) != 1 || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("list status=%d headers=%v body=%s", w.Code, w.Header(), w.Body.String())
	}
	w = doVaccine(engine, http.MethodGet, consPath, nil, nil)
	if w.Code != http.StatusOK || uc.id != testConsultID || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("get status=%d id=%s", w.Code, uc.id)
	}
	if w := doVaccine(engine, http.MethodPut, consPath, []byte(validConsultationJSON), nil); w.Code != http.StatusOK || uc.id != testConsultID || uc.input.Version != 3 {
		t.Fatalf("update status=%d body=%s", w.Code, w.Body.String())
	}
	if w := doVaccine(engine, http.MethodDelete, consPath, nil, nil); w.Code != http.StatusNoContent || uc.deleted != testConsultID {
		t.Fatalf("delete status=%d", w.Code)
	}
	// Unknown fields and malformed bodies are 400 before the use case.
	for _, body := range []string{`{"kind":"control","occurredOn":"2026-12-01","recordedBy":"x"}`, `{`, ``} {
		if w := doVaccine(engine, http.MethodPost, consBase, []byte(body), nil); w.Code != http.StatusBadRequest {
			t.Fatalf("body %q status=%d", body, w.Code)
		}
	}
}

// An untimed consultation has no occurredTime key, and an empty attachment
// list is [] (never null).
func TestConsultationHTTP_UntimedWithoutAttachments(t *testing.T) {
	v := testConsultationView(testPetID, domain.ConsultationInput{})
	v.OccurredTime, v.Attachments, v.AttachmentCount, v.WeightKg = nil, nil, 0, nil
	out := consultationResponseJSON(t, v)
	if strings.Contains(out, "occurredTime") || strings.Contains(out, "weightKg") || !strings.Contains(out, `"attachments":[]`) {
		t.Fatalf("response=%s", out)
	}
}

func consultationResponseJSON(t *testing.T, v domain.ConsultationView) string {
	t.Helper()
	raw, err := json.Marshal(toConsultationResponse(v))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestConsultationHTTP_Attachments(t *testing.T) {
	uc := &stubConsultationUC{}
	engine := consultationEngine(uc, true)

	w := upload(t, engine, attachBase, "examen.pdf", "application/pdf", []byte("%PDF-1.4 data"))
	if w.Code != http.StatusCreated || w.Header().Get("Location") != attachPath {
		t.Fatalf("upload status=%d location=%q body=%s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	if string(uc.data) != "%PDF-1.4 data" || uc.filename != "examen.pdf" || uc.ctype != "application/pdf" || uc.id != testConsultID {
		t.Fatalf("uc=%+v", uc)
	}
	var att map[string]any
	decodeData(t, w, &att)
	if att["id"] != testAttachID || att["filename"] != "examen.pdf" || att["contentType"] != "application/pdf" {
		t.Fatalf("attachment=%v", att)
	}
	// The part's declared type goes through as is, including none.
	if w := upload(t, engine, attachBase, "ficha.jpg", "", []byte{0xff, 0xd8}); w.Code != http.StatusCreated || uc.ctype != "" {
		t.Fatalf("undeclared status=%d ctype=%q", w.Code, uc.ctype)
	}
	if w := upload(t, engine, attachBase, "ficha.jpg", "image/jpg", []byte{0xff, 0xd8}); w.Code != http.StatusCreated || uc.ctype != "image/jpg" {
		t.Fatalf("image/jpg status=%d ctype=%q", w.Code, uc.ctype)
	}

	uc.file = domain.ConsultationAttachment{ID: testAttachID, ContentType: "application/pdf", Filename: "exámen \"final\".pdf", Data: []byte("%PDF-1.4")}
	w = doVaccine(engine, http.MethodGet, attachPath, nil, nil)
	if w.Code != http.StatusOK || w.Body.String() != "%PDF-1.4" || uc.aid != testAttachID || uc.id != testConsultID {
		t.Fatalf("download status=%d body=%s", w.Code, w.Body.String())
	}
	for header, want := range map[string]string{
		"Content-Type":           "application/pdf",
		"Content-Disposition":    `attachment; filename="exmen final.pdf"; filename*=UTF-8''ex%C3%A1men%20%22final%22.pdf`,
		"X-Content-Type-Options": "nosniff",
		"Cache-Control":          "private, no-store",
	} {
		if got := w.Header().Get(header); got != want {
			t.Errorf("%s=%q want %q", header, got, want)
		}
	}
	if w := doVaccine(engine, http.MethodDelete, attachPath, nil, nil); w.Code != http.StatusNoContent || uc.aid != testAttachID {
		t.Fatalf("delete status=%d", w.Code)
	}
}

func TestConsultationHTTP_UploadShape(t *testing.T) {
	uc := &stubConsultationUC{}
	engine := consultationEngine(uc, true)
	// Not multipart: 400.
	if w := doVaccine(engine, http.MethodPost, attachBase, []byte("%PDF-1.4"), map[string]string{"Content-Type": "application/pdf"}); w.Code != http.StatusBadRequest {
		t.Fatalf("raw body status=%d", w.Code)
	}
	// Multipart without a file part: 422 on file.
	body, ctype := multipartFile(t, "other", "x.pdf", "application/pdf", []byte("%PDF-1.4"))
	w := doVaccine(engine, http.MethodPost, attachBase, body, map[string]string{"Content-Type": ctype})
	if p := decodeProblem(t, w); w.Code != http.StatusUnprocessableEntity || len(p.Errors) != 1 || p.Errors[0].Field != "file" || p.Errors[0].Code != "required" {
		t.Fatalf("no file status=%d body=%s", w.Code, w.Body.String())
	}
	// Two files: 400.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, name := range []string{"a.pdf", "b.pdf"} {
		part, _ := mw.CreateFormFile("file", name)
		_, _ = part.Write([]byte("%PDF-1.4"))
	}
	_ = mw.Close()
	if w := doVaccine(engine, http.MethodPost, attachBase, buf.Bytes(), map[string]string{"Content-Type": mw.FormDataContentType()}); w.Code != http.StatusBadRequest {
		t.Fatalf("two files status=%d body=%s", w.Code, w.Body.String())
	}
	if uc.data != nil {
		t.Fatalf("use case reached: %+v", uc)
	}
}

// Attachment uploads may exceed the global 1 MiB limit up to the 5 MiB PDF
// limit; beyond that the handler answers 413, with or without the global
// middleware. Other consultation routes keep the 1 MiB limit.
func TestConsultationHTTP_UploadLimits(t *testing.T) {
	uc := &stubConsultationUC{}
	engine := consultationEngine(uc, true)
	if w := upload(t, engine, attachBase, "big.pdf", "application/pdf", pdfOfSize(domain.MaxConsultationPDFBytes)); w.Code != http.StatusCreated ||
		len(uc.data) != domain.MaxConsultationPDFBytes {
		t.Fatalf("5 MiB status=%d len=%d body=%s", w.Code, len(uc.data), w.Body.String())
	}
	uc.data = nil
	w := upload(t, engine, attachBase, "big.pdf", "application/pdf", pdfOfSize(domain.MaxConsultationPDFBytes+1))
	if w.Code != http.StatusRequestEntityTooLarge || decodeProblem(t, w).Detail != "The file is too large" || uc.data != nil {
		t.Fatalf("5 MiB + 1 status=%d body=%s", w.Code, w.Body.String())
	}
	if w := doVaccine(engine, http.MethodPost, consBase, append([]byte(`{"kind":"control","occurredOn":"2026-12-01","observations":"`), make([]byte, 2<<20)...), nil); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("big json status=%d", w.Code)
	}

	gin.SetMode(gin.TestMode)
	bare := gin.New()
	NewConsultationController(guardAuthz{user: ownerUser()}, uc, bare).RunController()
	if w := upload(t, bare, attachBase, "big.pdf", "application/pdf", pdfOfSize(domain.MaxConsultationPDFBytes+1)); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("bare status=%d", w.Code)
	}
}

func TestConsultationHTTP_ErrorMessages(t *testing.T) {
	fieldErr := &domain.PetValidationError{Issues: []domain.PetFieldIssue{{Field: "occurredOn", Code: "future"}, {Field: "weightKg", Code: "range"}}}
	pdf := []byte("%PDF-1.4")
	cases := []struct {
		err    error
		method string
		path   string
		status int
		code   string
		detail string
	}{
		{fieldErr, http.MethodPost, consBase, http.StatusUnprocessableEntity, httpapi.CodeValidation, "Consultation contains invalid fields"},
		{domain.ErrConsultationLimitReached, http.MethodPost, consBase, http.StatusConflict, httpapi.CodeConflict, "The pet already has 500 consultations"},
		{domain.ErrStaleVersion, http.MethodPut, consPath, http.StatusConflict, httpapi.CodeConflict, "The consultation was updated by someone else"},
		{domain.ErrConsultationLocked, http.MethodPut, consPath, http.StatusConflict, httpapi.CodeConsultationLocked, "The consultation was signed by a vet and cannot be changed"},
		{domain.ErrConsultationLocked, http.MethodDelete, consPath, http.StatusConflict, httpapi.CodeConsultationLocked, "The consultation was signed by a vet and cannot be changed"},
		{domain.ErrConsultationLocked, http.MethodPost, attachBase, http.StatusConflict, httpapi.CodeConsultationLocked, "The consultation was signed by a vet and cannot be changed"},
		{domain.ErrConsultationLocked, http.MethodDelete, attachPath, http.StatusConflict, httpapi.CodeConsultationLocked, "The consultation was signed by a vet and cannot be changed"},
		{domain.ErrAttachmentLimitReached, http.MethodPost, attachBase, http.StatusConflict, httpapi.CodeConflict, "The consultation already has 10 attachments"},
		{domain.ErrInvalidConsultationAttachment, http.MethodPost, attachBase, http.StatusUnprocessableEntity, httpapi.CodeValidation, "The file must be a JPEG, PNG or PDF"},
		{domain.ErrConsultationAttachmentTooLarge, http.MethodPost, attachBase, http.StatusRequestEntityTooLarge, httpapi.CodePayloadTooLarge, "The file is too large"},
		{domain.ErrNotFound, http.MethodGet, consPath, http.StatusNotFound, httpapi.CodeNotFound, ""},
		{domain.ErrNotFound, http.MethodGet, attachPath, http.StatusNotFound, httpapi.CodeNotFound, ""},
		{domain.ErrNotFound, http.MethodGet, consBase, http.StatusNotFound, httpapi.CodeNotFound, ""},
	}
	for _, tc := range cases {
		engine := consultationEngine(&stubConsultationUC{err: tc.err}, true)
		var w *httptest.ResponseRecorder
		switch {
		case tc.path == attachBase:
			w = upload(t, engine, tc.path, "x.pdf", "application/pdf", pdf)
		default:
			w = doVaccine(engine, tc.method, tc.path, []byte(validConsultationJSON), nil)
		}
		p := decodeProblem(t, w)
		if w.Code != tc.status || p.Code != tc.code || (tc.detail != "" && p.Detail != tc.detail) {
			t.Fatalf("%v %s %s: status=%d body=%s", tc.err, tc.method, tc.path, w.Code, w.Body.String())
		}
		if tc.err == fieldErr && (len(p.Errors) != 2 || p.Errors[0].Field != "occurredOn" || p.Errors[0].Code != "future") {
			t.Fatalf("field errors=%+v", p.Errors)
		}
		if tc.err == domain.ErrInvalidConsultationAttachment && (len(p.Errors) != 1 || p.Errors[0].Field != "file" || p.Errors[0].Code != "format") {
			t.Fatalf("file errors=%+v", p.Errors)
		}
	}
}

func TestConsultationHTTP_RequireAuth(t *testing.T) {
	engine := consultationEngine(&stubConsultationUC{}, false)
	for _, r := range [][2]string{
		{http.MethodGet, consBase}, {http.MethodPost, consBase}, {http.MethodGet, consPath}, {http.MethodPut, consPath},
		{http.MethodDelete, consPath}, {http.MethodPost, attachBase}, {http.MethodGet, attachPath}, {http.MethodDelete, attachPath},
	} {
		if w := doVaccine(engine, r[0], r[1], nil, nil); w.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s status=%d", r[0], r[1], w.Code)
		}
	}
}

// memConsultations is an in-memory ports.ConsultationPort scoped by owner and
// pet like the PostgreSQL store, listing attachments on every read.
type memConsultations struct {
	items map[string]domain.Consultation
	files map[string][]domain.ConsultationAttachment
	next  int
}

func newMemConsultations() *memConsultations {
	return &memConsultations{items: map[string]domain.Consultation{}, files: map[string][]domain.ConsultationAttachment{}}
}

func (m *memConsultations) id() string {
	m.next++
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", m.next)
}

func (m *memConsultations) find(ownerID, petID, id string) (domain.Consultation, error) {
	c, ok := m.items[id]
	if !ok || c.OwnerID != ownerID || c.PetID != petID {
		return domain.Consultation{}, domain.ErrNotFound
	}
	c.Attachments = []domain.ConsultationAttachment{}
	for _, a := range m.files[id] {
		a.Data = nil
		c.Attachments = append(c.Attachments, a)
	}
	c.AttachmentCount = len(c.Attachments)
	return c, nil
}

func (m *memConsultations) List(_ context.Context, ownerID, petID string) ([]domain.Consultation, error) {
	out := []domain.Consultation{}
	for id := range m.items {
		if c, err := m.find(ownerID, petID, id); err == nil {
			out = append(out, c)
		}
	}
	return out, nil
}

func (m *memConsultations) Get(_ context.Context, ownerID, petID, id string) (domain.Consultation, error) {
	return m.find(ownerID, petID, id)
}

func (m *memConsultations) Create(_ context.Context, c domain.Consultation) (domain.Consultation, error) {
	c.ID, c.Version = m.id(), 1
	m.items[c.ID] = c
	return m.find(c.OwnerID, c.PetID, c.ID)
}

func (m *memConsultations) Update(_ context.Context, c domain.Consultation, expected int64) (domain.Consultation, error) {
	old, err := m.find(c.OwnerID, c.PetID, c.ID)
	if err != nil {
		return domain.Consultation{}, err
	}
	if old.Signed() && c.RecordedBy == "" {
		return domain.Consultation{}, domain.ErrConsultationLocked
	}
	if old.Version != expected {
		return domain.Consultation{}, domain.ErrStaleVersion
	}
	c.Version, c.RecordedBy, c.RecordedByLabel = old.Version+1, old.RecordedBy, old.RecordedByLabel
	m.items[c.ID] = c
	return m.find(c.OwnerID, c.PetID, c.ID)
}

func (m *memConsultations) Delete(_ context.Context, ownerID, petID, id string) error {
	if _, err := m.find(ownerID, petID, id); err != nil {
		return err
	}
	delete(m.items, id)
	delete(m.files, id)
	return nil
}

func (m *memConsultations) PutAttachment(_ context.Context, ownerID, petID, id string, a domain.ConsultationAttachment) (domain.ConsultationAttachment, error) {
	if _, err := m.find(ownerID, petID, id); err != nil {
		return domain.ConsultationAttachment{}, err
	}
	if len(m.files[id]) >= domain.MaxAttachmentsPerConsultation {
		return domain.ConsultationAttachment{}, domain.ErrAttachmentLimitReached
	}
	a.ID, a.ConsultationID, a.CreatedAt = m.id(), id, time.Date(2026, 12, 9, 12, 0, m.next, 0, time.UTC)
	m.files[id] = append(m.files[id], a)
	return a, nil
}

func (m *memConsultations) GetAttachment(_ context.Context, ownerID, petID, id, aid string) (domain.ConsultationAttachment, error) {
	if _, err := m.find(ownerID, petID, id); err != nil {
		return domain.ConsultationAttachment{}, err
	}
	for _, a := range m.files[id] {
		if a.ID == aid {
			return a, nil
		}
	}
	return domain.ConsultationAttachment{}, domain.ErrNotFound
}

func (m *memConsultations) DeleteAttachment(_ context.Context, ownerID, petID, id, aid string) error {
	if _, err := m.find(ownerID, petID, id); err != nil {
		return err
	}
	for i, a := range m.files[id] {
		if a.ID == aid {
			m.files[id] = append(m.files[id][:i], m.files[id][i+1:]...)
			return nil
		}
	}
	return domain.ErrNotFound
}

// realConsultationEngine serves the owner's routes over the real service
// and an in-memory store, with the clock at 2026-12-09 12:00 in Santiago.
func realConsultationEngine(t *testing.T) (*gin.Engine, *memConsultations) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	loc, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatal(err)
	}
	store := newMemConsultations()
	uc := services.NewConsultationService(store, ownerPets{}, loc).
		WithClock(func() time.Time { return time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC) })
	engine := gin.New()
	engine.Use(httpapi.LimitRequestBody(httpapi.DefaultMaxBodyBytes, httpapi.IsLargeUpload))
	NewConsultationController(guardAuthz{user: ownerUser()}, uc, engine).RunController()
	return engine, store
}

func createConsultation(t *testing.T, engine *gin.Engine, body string) string {
	t.Helper()
	w := doVaccine(engine, http.MethodPost, consBase, []byte(body), nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create %s status=%d body=%s", body, w.Code, w.Body.String())
	}
	var c struct {
		ID string `json:"id"`
	}
	decodeData(t, w, &c)
	return c.ID
}

// Against the real service: field validation, attachments detected from
// their bytes (EXIF dropped, declared type checked) and listed on the
// consultation, and foreign ids answered 404.
func TestConsultationHTTP_RealService(t *testing.T) {
	engine, _ := realConsultationEngine(t)

	w := doVaccine(engine, http.MethodPost, consBase, []byte(`{"occurredOn":"2026-12-10","occurredTime":"25:00","weightKg":200}`), nil)
	p := decodeProblem(t, w)
	got := map[string]string{}
	for _, e := range p.Errors {
		got[e.Field] = e.Code
	}
	if w.Code != http.StatusUnprocessableEntity || got["kind"] != "required" || got["occurredOn"] != "future" ||
		got["occurredTime"] != "invalid" || got["weightKg"] != "range" {
		t.Fatalf("validation status=%d errors=%+v", w.Code, p.Errors)
	}
	id := createConsultation(t, engine, `{"kind":"exams","occurredOn":"1998-05-02"}`)
	other := createConsultation(t, engine, `{"kind":"control","occurredOn":"2026-12-09","occurredTime":"08:15"}`)
	base := consBase + "/" + id + "/attachments"

	w = upload(t, engine, base, "ficha.jpg", "image/jpeg", jpegWithExif(t))
	if w.Code != http.StatusCreated {
		t.Fatalf("jpeg status=%d body=%s", w.Code, w.Body.String())
	}
	var img struct {
		ID, Filename, ContentType string
	}
	decodeData(t, w, &img)
	w = upload(t, engine, base, "../../examen.pdf", "", pdfOfSize(64))
	if w.Code != http.StatusCreated {
		t.Fatalf("pdf status=%d body=%s", w.Code, w.Body.String())
	}
	var pdf struct{ ID, Filename string }
	decodeData(t, w, &pdf)
	if pdf.Filename != "examen.pdf" {
		t.Fatalf("pdf filename=%q", pdf.Filename)
	}
	for _, bad := range []struct{ name, ctype string }{{"x.pdf", "image/png"}, {"x.pdf", "image/jpg"}, {"x.txt", "text/plain"}} {
		if w := upload(t, engine, base, bad.name, bad.ctype, pdfOfSize(64)); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("declared %s status=%d body=%s", bad.ctype, w.Code, w.Body.String())
		}
	}
	if w := upload(t, engine, base, "big.jpg", "image/jpeg", append(jpegWithExif(t), make([]byte, domain.MaxConsultationImageBytes)...)); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("big image status=%d body=%s", w.Code, w.Body.String())
	}

	w = doVaccine(engine, http.MethodGet, base+"/"+img.ID, nil, nil)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/jpeg" ||
		!strings.HasPrefix(w.Header().Get("Content-Disposition"), `attachment; filename="ficha.jpg"`) {
		t.Fatalf("download status=%d headers=%v", w.Code, w.Header())
	}
	if bytes.Contains(w.Body.Bytes(), []byte("Exif")) || bytes.Contains(w.Body.Bytes(), []byte("GPS-33.4489")) {
		t.Fatal("served attachment still carries EXIF metadata")
	}
	if _, err := jpeg.Decode(bytes.NewReader(w.Body.Bytes())); err != nil {
		t.Fatalf("served attachment is not a JPEG: %v", err)
	}

	w = doVaccine(engine, http.MethodGet, consBase+"/"+id, nil, nil)
	var detail struct {
		AttachmentCount int `json:"attachmentCount"`
		Attachments     []struct {
			ID, Filename, ContentType string
		} `json:"attachments"`
		Deletable bool `json:"deletable"`
		Locked    bool `json:"locked"`
	}
	decodeData(t, w, &detail)
	if detail.AttachmentCount != 2 || len(detail.Attachments) != 2 || detail.Attachments[0].ID != img.ID ||
		detail.Attachments[0].ContentType != "image/jpeg" || detail.Attachments[1].ID != pdf.ID ||
		detail.Attachments[1].ContentType != "application/pdf" || !detail.Deletable || detail.Locked {
		t.Fatalf("detail=%+v", detail)
	}

	// An attachment through another consultation, another pet or an unknown id is 404.
	otherPet := "/v1/pets/3a2b1c0d-0000-4000-8000-000000000009/consultations/" + id
	for _, path := range []string{
		consBase + "/" + other + "/attachments/" + img.ID, otherPet + "/attachments/" + img.ID, otherPet,
		base + "/" + testAttachID, consBase + "/" + testConsultID, base + "/not-a-uuid",
	} {
		for _, method := range []string{http.MethodGet, http.MethodDelete} {
			if w := doVaccine(engine, method, path, nil, nil); !isProblem404(w) {
				t.Fatalf("%s %s status=%d body=%s", method, path, w.Code, w.Body.String())
			}
		}
	}
	if w := upload(t, engine, otherPet+"/attachments", "x.pdf", "application/pdf", pdfOfSize(64)); !isProblem404(w) {
		t.Fatalf("upload on other pet status=%d", w.Code)
	}

	if w := doVaccine(engine, http.MethodDelete, base+"/"+img.ID, nil, nil); w.Code != http.StatusNoContent {
		t.Fatalf("delete attachment status=%d", w.Code)
	}
	if w := doVaccine(engine, http.MethodPut, consBase+"/"+id, []byte(`{"kind":"exams","occurredOn":"1998-05-02","version":7}`), nil); w.Code != http.StatusConflict {
		t.Fatalf("stale status=%d body=%s", w.Code, w.Body.String())
	}
	if w := doVaccine(engine, http.MethodPut, consBase+"/"+id, []byte(`{"kind":"exams","occurredOn":"1998-05-02"}`), nil); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing version status=%d body=%s", w.Code, w.Body.String())
	}
}
