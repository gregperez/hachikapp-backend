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

const sharedVaccBase = "/v1/shared/pets/" + testPetID + "/vaccines"

// stubVetVaccineUC serves testPetID to sharedVetID only, like the service:
// anyone else, or another pet, is not found.
type stubVetVaccineUC struct {
	input    domain.VaccineInput
	data     []byte
	filename string
	kind     domain.VaccineFileKind
	deleted  string
	err      error
}

func (s *stubVetVaccineUC) allowed(vetID, petID string) error {
	if vetID != sharedVetID || petID != testPetID {
		return domain.ErrNotFound
	}
	return s.err
}

func (s *stubVetVaccineUC) view(petID string, in domain.VaccineInput, mine bool) domain.VaccineView {
	v := domain.NewVaccineView(domain.Vaccine{
		ID: testVaccineID, PetID: petID, OwnerID: accessOwnerID, Name: in.Name,
		AppliedOn: time.Date(2026, 3, 14, 0, 0, 0, 0, time.UTC), PeriodKind: domain.PeriodSingle,
		VetName: "Dra. Vera Soto", Place: "Clínica Sur", RecordedBy: sharedVetID, RecordedByLabel: "Dra. Vera Soto, Clínica Sur",
		Version: 1,
	}, domain.StatusSingle)
	v.SignedByViewer = mine
	return v
}

func (s *stubVetVaccineUC) ListAsVet(_ context.Context, vetID, petID string) ([]domain.VaccineView, error) {
	if err := s.allowed(vetID, petID); err != nil {
		return nil, err
	}
	other := s.view(petID, domain.VaccineInput{Name: "Óctuple"}, false)
	other.ID, other.RecordedBy, other.RecordedByLabel, other.Locked = "other", "", "", false
	return []domain.VaccineView{s.view(petID, domain.VaccineInput{Name: "Antirrábica"}, true), other}, nil
}

func (s *stubVetVaccineUC) CreateAsVet(_ context.Context, vetID, petID string, in domain.VaccineInput) (domain.VaccineView, error) {
	if err := s.allowed(vetID, petID); err != nil {
		return domain.VaccineView{}, err
	}
	s.input = in
	return s.view(petID, in, true), nil
}

func (s *stubVetVaccineUC) UpdateAsVet(_ context.Context, vetID, petID, _ string, in domain.VaccineInput) (domain.VaccineView, error) {
	if err := s.allowed(vetID, petID); err != nil {
		return domain.VaccineView{}, err
	}
	s.input = in
	return s.view(petID, in, true), nil
}

func (s *stubVetVaccineUC) DeleteAsVet(_ context.Context, vetID, petID, id string) error {
	if err := s.allowed(vetID, petID); err != nil {
		return err
	}
	s.deleted = id
	return nil
}

func (s *stubVetVaccineUC) PutPhotoAsVet(_ context.Context, vetID, petID, _ string, data []byte, filename string) error {
	if err := s.allowed(vetID, petID); err != nil {
		return err
	}
	s.data, s.filename, s.kind = data, filename, domain.VaccineFilePhoto
	return nil
}

func (s *stubVetVaccineUC) PutCertificateAsVet(_ context.Context, vetID, petID, _ string, data []byte, filename string) error {
	if err := s.allowed(vetID, petID); err != nil {
		return err
	}
	s.data, s.filename, s.kind = data, filename, domain.VaccineFileCertificate
	return nil
}

func (s *stubVetVaccineUC) GetFileAsVet(_ context.Context, vetID, petID, _ string, kind domain.VaccineFileKind) (domain.VaccineFile, error) {
	if err := s.allowed(vetID, petID); err != nil {
		return domain.VaccineFile{}, err
	}
	return domain.VaccineFile{Kind: kind, ContentType: "application/pdf", Filename: "cert.pdf", Data: []byte("%PDF-1.4")}, nil
}

func (s *stubVetVaccineUC) DeleteFileAsVet(_ context.Context, vetID, petID, _ string, kind domain.VaccineFileKind) error {
	if err := s.allowed(vetID, petID); err != nil {
		return err
	}
	s.kind = kind
	return nil
}

func sharedVaccineEngine(uc *stubVetVaccineUC, userID string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	auth := guardAuthz{}
	if userID != "" {
		auth.user = domain.User{UserGeneric: authBaseDomain.NewUserGeneric(userID, "Vera", "vera@example.com", nil, false, true)}
	}
	engine := gin.New()
	engine.Use(httpapi.LimitRequestBody(httpapi.DefaultMaxBodyBytes, httpapi.IsVaccineCertificateUpload))
	NewSharedController(auth, &stubSharedUC{}, engine).WithVaccines(uc).RunController()
	return engine
}

const vetVaccineJSON = `{"name":"Antirrábica","appliedOn":"2026-03-14","periodKind":"months","periodValue":6,"nextDueOn":"2026-09-01","version":1}`

func TestSharedVaccineHTTP_VetCRUD(t *testing.T) {
	uc := &stubVetVaccineUC{}
	engine := sharedVaccineEngine(uc, sharedVetID)

	w := doVaccine(engine, http.MethodPost, sharedVaccBase, []byte(vetVaccineJSON), nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Location"); got != sharedVaccBase+"/"+testVaccineID {
		t.Fatalf("location=%q", got)
	}
	if uc.input.Name != "Antirrábica" || uc.input.PeriodKind != domain.PeriodMonths || uc.input.PeriodValue == nil ||
		*uc.input.PeriodValue != 6 || uc.input.NextDueOn != "2026-09-01" || uc.input.VetName != "" || uc.input.Place != "" {
		t.Fatalf("input=%+v", uc.input)
	}
	var env struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Data["locked"] != true || env.Data["signedByMe"] != true || env.Data["recordedByLabel"] != "Dra. Vera Soto, Clínica Sur" ||
		env.Data["vetName"] != "Dra. Vera Soto" || env.Data["place"] != "Clínica Sur" {
		t.Fatalf("create data=%v", env.Data)
	}
	// The vet routes answer with the shared whitelist DTO, not the owner's.
	for _, key := range []string{"petId", "createdAt", "updatedAt", "ownerId", "recordedBy"} {
		if _, ok := env.Data[key]; ok {
			t.Fatalf("vet response has owner key %q: %v", key, env.Data)
		}
	}

	w = doVaccine(engine, http.MethodPut, sharedVaccBase+"/"+testVaccineID, []byte(vetVaccineJSON), nil)
	if w.Code != http.StatusOK || uc.input.Version != 1 {
		t.Fatalf("update status=%d input=%+v", w.Code, uc.input)
	}

	w = doVaccine(engine, http.MethodGet, sharedVaccBase, nil, nil)
	var list struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != http.StatusOK || len(list.Data) != 2 {
		t.Fatalf("list status=%d body=%s", w.Code, w.Body.String())
	}
	if w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("list cache-control=%q", w.Header().Get("Cache-Control"))
	}
	if list.Data[0]["signedByMe"] != true || list.Data[1]["signedByMe"] != false || list.Data[1]["locked"] != false {
		t.Fatalf("list=%v", list.Data)
	}

	w = doVaccine(engine, http.MethodDelete, sharedVaccBase+"/"+testVaccineID, nil, nil)
	if w.Code != http.StatusNoContent || uc.deleted != testVaccineID {
		t.Fatalf("delete status=%d deleted=%q", w.Code, uc.deleted)
	}
}

// The vet cannot write its own name or clinic: those fields are unknown to
// the vet's request.
func TestSharedVaccineHTTP_VetCannotSendSignatureFields(t *testing.T) {
	engine := sharedVaccineEngine(&stubVetVaccineUC{}, sharedVetID)
	for _, field := range []string{`"vetName":"Dr. Falso"`, `"place":"Otra"`, `"recordedByLabel":"x"`, `"recordedBy":"x"`} {
		body := `{"name":"Antirrábica","appliedOn":"2026-03-14","periodKind":"yearly",` + field + `}`
		for _, method := range []string{http.MethodPost, http.MethodPut} {
			path := sharedVaccBase
			if method == http.MethodPut {
				path += "/" + testVaccineID
			}
			if w := doVaccine(engine, method, path, []byte(body), nil); w.Code != http.StatusBadRequest {
				t.Fatalf("%s with %s status=%d", method, field, w.Code)
			}
		}
	}
}

func TestSharedVaccineHTTP_FilesSameLimitsAsOwner(t *testing.T) {
	uc := &stubVetVaccineUC{}
	engine := sharedVaccineEngine(uc, sharedVetID)
	v := sharedVaccBase + "/" + testVaccineID

	size := 5*1024*1024 - 100*1024
	w := doVaccine(engine, http.MethodPut, v+"/certificate", pdfOfSize(size), map[string]string{"X-Filename": "carn%C3%A9.pdf"})
	if w.Code != http.StatusNoContent || len(uc.data) != size || uc.filename != "carné.pdf" || uc.kind != domain.VaccineFileCertificate {
		t.Fatalf("certificate status=%d len=%d name=%q kind=%s", w.Code, len(uc.data), uc.filename, uc.kind)
	}
	if w := doVaccine(engine, http.MethodPut, v+"/certificate", pdfOfSize(5*1024*1024+1), nil); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("big certificate status=%d", w.Code)
	}
	if w := doVaccine(engine, http.MethodPut, v+"/photo", make([]byte, domain.MaxPetPhotoBytes+1), nil); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("big photo status=%d", w.Code)
	}
	if w := doVaccine(engine, http.MethodPut, v+"/photo", []byte("x"), nil); w.Code != http.StatusNoContent || uc.kind != domain.VaccineFilePhoto {
		t.Fatalf("photo status=%d kind=%s", w.Code, uc.kind)
	}
	w = doVaccine(engine, http.MethodGet, v+"/certificate", nil, nil)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "private, no-store" ||
		w.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("get certificate status=%d headers=%v", w.Code, w.Header())
	}
	if w := doVaccine(engine, http.MethodDelete, v+"/photo", nil, nil); w.Code != http.StatusNoContent || uc.kind != domain.VaccineFilePhoto {
		t.Fatalf("delete photo status=%d", w.Code)
	}
	if w := doVaccine(engine, http.MethodDelete, v+"/certificate", nil, nil); w.Code != http.StatusNoContent || uc.kind != domain.VaccineFileCertificate {
		t.Fatalf("delete certificate status=%d", w.Code)
	}
	uc.err = &domain.PetValidationError{Issues: []domain.PetFieldIssue{{Field: "appliedOn", Code: "future"}}}
	if w := doVaccine(engine, http.MethodPost, sharedVaccBase, []byte(vetVaccineJSON), nil); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("validation status=%d", w.Code)
	}
	uc.err = domain.ErrStaleVersion
	if w := doVaccine(engine, http.MethodPut, v, []byte(vetVaccineJSON), nil); w.Code != http.StatusConflict {
		t.Fatalf("stale status=%d", w.Code)
	}
}

// Walkers, owners and strangers, other pets and doses the vet did not sign
// are all 404 problem+json, never 403.
func TestSharedVaccineHTTP_OthersAre404(t *testing.T) {
	v := sharedVaccBase + "/" + testVaccineID
	routes := []struct {
		method, path string
		body         []byte
	}{
		{http.MethodGet, sharedVaccBase, nil}, {http.MethodPost, sharedVaccBase, []byte(vetVaccineJSON)},
		{http.MethodPut, v, []byte(vetVaccineJSON)}, {http.MethodDelete, v, nil},
		{http.MethodPut, v + "/photo", []byte("x")}, {http.MethodGet, v + "/photo", nil}, {http.MethodDelete, v + "/photo", nil},
		{http.MethodPut, v + "/certificate", []byte("x")}, {http.MethodGet, v + "/certificate", nil}, {http.MethodDelete, v + "/certificate", nil},
	}
	for _, user := range []string{sharedWalkerID, accessOwnerID} {
		engine := sharedVaccineEngine(&stubVetVaccineUC{}, user)
		for _, r := range routes {
			if w := doVaccine(engine, r.method, r.path, r.body, nil); !isProblem404(w) {
				t.Fatalf("%s %s %s status=%d", user, r.method, r.path, w.Code)
			}
		}
	}
	engine := sharedVaccineEngine(&stubVetVaccineUC{}, sharedVetID)
	other := "/v1/shared/pets/" + accessOwnerID + "/vaccines"
	if w := doVaccine(engine, http.MethodGet, other, nil, nil); !isProblem404(w) {
		t.Fatalf("other pet status=%d", w.Code)
	}
	engine = sharedVaccineEngine(&stubVetVaccineUC{err: domain.ErrNotFound}, sharedVetID)
	if w := doVaccine(engine, http.MethodPut, v, []byte(vetVaccineJSON), nil); !isProblem404(w) {
		t.Fatalf("not own dose status=%d", w.Code)
	}

	unauth := sharedVaccineEngine(&stubVetVaccineUC{}, "")
	for _, r := range routes {
		if w := doVaccine(unauth, r.method, r.path, r.body, nil); w.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s %s status=%d", r.method, r.path, w.Code)
		}
	}
}

// The vet's vaccine routes sit next to the shared pet routes and the owner's
// pet and vaccine routes without gin conflicts.
func TestSharedVaccineHTTP_RoutesCoexist(t *testing.T) {
	gin.SetMode(gin.TestMode)
	auth := guardAuthz{user: domain.User{UserGeneric: authBaseDomain.NewUserGeneric(sharedVetID, "Vera", "vera@example.com", nil, false, true)}}
	engine := gin.New()
	NewPetController(auth, &stubPetUC{pet: sharedTestPet()}, engine, nil).RunController()
	NewVaccineController(auth, &stubVaccineUC{}, engine).RunController()
	NewSharedController(auth, &stubSharedUC{}, engine).WithVaccines(&stubVetVaccineUC{}).RunController()
	for _, path := range []string{"/v1/shared/pets/" + testPetID, "/v1/shared/pets/" + testPetID + "/photo", sharedVaccBase} {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, bytes.NewReader(nil)))
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", path, w.Code, w.Body.String())
		}
	}
}
