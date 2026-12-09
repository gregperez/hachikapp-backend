package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	authBaseDomain "github.com/WilsonSayago/authBase/v4/core/domain"
	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/httpapi"
)

const (
	sharedConsBase   = "/v1/shared/pets/" + testPetID + "/consultations"
	sharedConsPath   = sharedConsBase + "/" + testConsultID
	sharedAttachBase = sharedConsPath + "/attachments"
	sharedAttachPath = sharedAttachBase + "/" + testAttachID
)

// stubVetConsultationUC serves testPetID to sharedVetID only, like the
// service: anyone else, or another pet, is not found.
type stubVetConsultationUC struct {
	input           domain.ConsultationInput
	data            []byte
	filename, ctype string
	id, aid         string
	deleted         string
	err             error
}

func (s *stubVetConsultationUC) allowed(vetID, petID string) error {
	if vetID != sharedVetID || petID != testPetID {
		return domain.ErrNotFound
	}
	return s.err
}

func vetConsultationView(petID string, mine bool) domain.ConsultationView {
	v := testConsultationView(petID, domain.ConsultationInput{Diagnosis: "Otitis"})
	v.RecordedBy, v.RecordedByLabel = sharedVetID, "Dra. Vera Soto, Clínica Sur"
	v.Locked, v.Deletable, v.SignedByViewer = true, false, mine
	return v
}

func (s *stubVetConsultationUC) ListAsVet(_ context.Context, vetID, petID string) ([]domain.ConsultationView, error) {
	if err := s.allowed(vetID, petID); err != nil {
		return nil, err
	}
	owners := testConsultationView(petID, domain.ConsultationInput{})
	owners.ID = "other"
	return []domain.ConsultationView{vetConsultationView(petID, true), owners}, nil
}

func (s *stubVetConsultationUC) GetAsVet(_ context.Context, vetID, petID, id string) (domain.ConsultationView, error) {
	s.id = id
	if err := s.allowed(vetID, petID); err != nil {
		return domain.ConsultationView{}, err
	}
	return vetConsultationView(petID, true), nil
}

func (s *stubVetConsultationUC) CreateAsVet(_ context.Context, vetID, petID string, in domain.ConsultationInput) (domain.ConsultationView, error) {
	if err := s.allowed(vetID, petID); err != nil {
		return domain.ConsultationView{}, err
	}
	s.input = in
	return vetConsultationView(petID, true), nil
}

func (s *stubVetConsultationUC) UpdateAsVet(_ context.Context, vetID, petID, id string, in domain.ConsultationInput) (domain.ConsultationView, error) {
	s.id = id
	if err := s.allowed(vetID, petID); err != nil {
		return domain.ConsultationView{}, err
	}
	s.input = in
	return vetConsultationView(petID, true), nil
}

func (s *stubVetConsultationUC) DeleteAsVet(_ context.Context, vetID, petID, id string) error {
	if err := s.allowed(vetID, petID); err != nil {
		return err
	}
	s.deleted = id
	return nil
}

func (s *stubVetConsultationUC) PutAttachmentAsVet(_ context.Context, vetID, petID, id string, data []byte, filename, contentType string) (domain.ConsultationAttachment, error) {
	if err := s.allowed(vetID, petID); err != nil {
		return domain.ConsultationAttachment{}, err
	}
	s.id, s.data, s.filename, s.ctype = id, data, filename, contentType
	return testAttachment(), nil
}

func (s *stubVetConsultationUC) GetAttachmentAsVet(_ context.Context, vetID, petID, id, aid string) (domain.ConsultationAttachment, error) {
	if err := s.allowed(vetID, petID); err != nil {
		return domain.ConsultationAttachment{}, err
	}
	s.id, s.aid = id, aid
	a := testAttachment()
	a.Data = []byte("%PDF-1.4")
	return a, nil
}

func (s *stubVetConsultationUC) DeleteAttachmentAsVet(_ context.Context, vetID, petID, id, aid string) error {
	if err := s.allowed(vetID, petID); err != nil {
		return err
	}
	s.id, s.aid = id, aid
	return nil
}

func vetUser(userID string) guardAuthz {
	auth := guardAuthz{}
	if userID != "" {
		auth.user = domain.User{UserGeneric: authBaseDomain.NewUserGeneric(userID, "Vera", "vera@example.com", nil, false, true)}
	}
	return auth
}

func sharedConsultationEngine(uc *stubVetConsultationUC, history *stubHistoryUC, userID string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(httpapi.LimitRequestBody(httpapi.DefaultMaxBodyBytes, httpapi.IsLargeUpload))
	NewSharedController(vetUser(userID), &stubSharedUC{}, engine).WithConsultations(uc).WithHistory(history).RunController()
	return engine
}

const vetConsultationJSON = `{"kind":"illness","occurredOn":"2026-12-01","occurredTime":"10:30","weightKg":12.5,` +
	`"temperatureC":38.6,"observations":"Decaído","diagnosis":"Otitis","medicalOrder":"Reposo","version":3}`

// ownerOnlyConsultationKeys never reach a vet: ids of the pet, the owner and
// the signer, the owner's flags and the audit timestamps.
var ownerOnlyConsultationKeys = []string{"petId", "ownerId", "recordedBy", "locked", "deletable", "createdAt", "updatedAt"}

func assertVetConsultation(t *testing.T, data map[string]any) {
	t.Helper()
	for _, key := range ownerOnlyConsultationKeys {
		if _, ok := data[key]; ok {
			t.Fatalf("vet consultation has %q: %v", key, data)
		}
	}
	allowed := map[string]bool{
		"id": true, "kind": true, "occurredOn": true, "occurredTime": true, "doctorName": true, "place": true,
		"weightKg": true, "temperatureC": true, "observations": true, "diagnosis": true, "medicalOrder": true,
		"attachmentCount": true, "attachments": true, "recordedByLabel": true, "signedByMe": true, "version": true,
	}
	for key := range data {
		if !allowed[key] {
			t.Fatalf("vet consultation has unexpected key %q", key)
		}
	}
	files, ok := data["attachments"].([]any)
	if !ok || len(files) != 1 {
		t.Fatalf("attachments=%v", data["attachments"])
	}
	for key := range files[0].(map[string]any) {
		if key != "id" && key != "filename" && key != "contentType" && key != "createdAt" {
			t.Fatalf("vet attachment has %q", key)
		}
	}
}

func TestSharedConsultationHTTP_VetCRUD(t *testing.T) {
	uc := &stubVetConsultationUC{}
	engine := sharedConsultationEngine(uc, &stubHistoryUC{}, sharedVetID)

	w := doVaccine(engine, http.MethodPost, sharedConsBase, []byte(vetConsultationJSON), nil)
	if w.Code != http.StatusCreated || w.Header().Get("Location") != sharedConsPath {
		t.Fatalf("create status=%d location=%q body=%s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	in := uc.input
	if in.Kind != domain.ConsultationIllness || in.OccurredOn != "2026-12-01" || in.OccurredTime != "10:30" || in.DoctorName != "" ||
		in.Place != "" || in.WeightKg == nil || *in.WeightKg != 12.5 || in.Diagnosis != "Otitis" || in.Version != 3 {
		t.Fatalf("input=%+v", in)
	}
	var created map[string]any
	decodeData(t, w, &created)
	assertVetConsultation(t, created)
	if created["signedByMe"] != true || created["recordedByLabel"] != "Dra. Vera Soto, Clínica Sur" || created["doctorName"] != "Dra. Pérez" {
		t.Fatalf("created=%v", created)
	}
	// The vet cannot write the doctor or the place: the server signs.
	for _, field := range []string{`"doctorName":"Dr. Falso"`, `"place":"Otra"`, `"recordedByLabel":"x"`} {
		body := `{"kind":"control","occurredOn":"2026-12-01",` + field + `}`
		if w := doVaccine(engine, http.MethodPost, sharedConsBase, []byte(body), nil); w.Code != http.StatusBadRequest {
			t.Fatalf("%s status=%d", field, w.Code)
		}
	}

	w = doVaccine(engine, http.MethodGet, sharedConsBase, nil, nil)
	var list []map[string]any
	decodeData(t, w, &list)
	if w.Code != http.StatusOK || len(list) != 2 || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("list status=%d body=%s", w.Code, w.Body.String())
	}
	for _, c := range list {
		assertVetConsultation(t, c)
	}
	if list[1]["signedByMe"] != false || list[1]["recordedByLabel"] != nil {
		t.Fatalf("owner's consultation=%v", list[1])
	}
	if w := doVaccine(engine, http.MethodGet, sharedConsPath, nil, nil); w.Code != http.StatusOK || uc.id != testConsultID {
		t.Fatalf("get status=%d", w.Code)
	}
	if w := doVaccine(engine, http.MethodPut, sharedConsPath, []byte(vetConsultationJSON), nil); w.Code != http.StatusOK || uc.input.Version != 3 {
		t.Fatalf("update status=%d body=%s", w.Code, w.Body.String())
	}
	if w := doVaccine(engine, http.MethodDelete, sharedConsPath, nil, nil); w.Code != http.StatusNoContent || uc.deleted != testConsultID {
		t.Fatalf("delete status=%d", w.Code)
	}

	w = upload(t, engine, sharedAttachBase, "examen.pdf", "application/pdf", pdfOfSize(2<<20))
	if w.Code != http.StatusCreated || w.Header().Get("Location") != sharedAttachPath || len(uc.data) != 2<<20 || uc.ctype != "application/pdf" || uc.filename != "examen.pdf" {
		t.Fatalf("upload status=%d location=%q body=%s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	if w := upload(t, engine, sharedAttachBase, "big.pdf", "application/pdf", pdfOfSize(domain.MaxConsultationPDFBytes+1)); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("big upload status=%d", w.Code)
	}
	w = doVaccine(engine, http.MethodGet, sharedAttachPath, nil, nil)
	if w.Code != http.StatusOK || uc.aid != testAttachID || w.Header().Get("X-Content-Type-Options") != "nosniff" ||
		w.Header().Get("Cache-Control") != "private, no-store" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("download status=%d headers=%v", w.Code, w.Header())
	}
	if w := doVaccine(engine, http.MethodDelete, sharedAttachPath, nil, nil); w.Code != http.StatusNoContent {
		t.Fatalf("delete attachment status=%d", w.Code)
	}

	uc.err = domain.ErrConsultationLimitReached
	if w := doVaccine(engine, http.MethodPost, sharedConsBase, []byte(vetConsultationJSON), nil); w.Code != http.StatusConflict ||
		decodeProblem(t, w).Detail != "The pet already has 500 consultations" {
		t.Fatalf("limit status=%d body=%s", w.Code, w.Body.String())
	}
	uc.err = &domain.PetValidationError{Issues: []domain.PetFieldIssue{{Field: "kind", Code: "required"}}}
	if w := doVaccine(engine, http.MethodPost, sharedConsBase, []byte(vetConsultationJSON), nil); w.Code != http.StatusUnprocessableEntity ||
		decodeProblem(t, w).Errors[0].Field != "kind" {
		t.Fatalf("validation status=%d body=%s", w.Code, w.Body.String())
	}
	uc.err = domain.ErrAttachmentLimitReached
	if w := upload(t, engine, sharedAttachBase, "x.pdf", "application/pdf", pdfOfSize(64)); w.Code != http.StatusConflict {
		t.Fatalf("attachment limit status=%d", w.Code)
	}
}

// Walkers, owners and vets without access get 404 problem+json; anonymous
// callers 401.
func TestSharedConsultationHTTP_OthersAre404(t *testing.T) {
	routes := []struct {
		method, path string
		body         []byte
	}{
		{http.MethodGet, sharedConsBase, nil}, {http.MethodPost, sharedConsBase, []byte(vetConsultationJSON)},
		{http.MethodGet, sharedConsPath, nil}, {http.MethodPut, sharedConsPath, []byte(vetConsultationJSON)},
		{http.MethodDelete, sharedConsPath, nil}, {http.MethodGet, sharedAttachPath, nil}, {http.MethodDelete, sharedAttachPath, nil},
		{http.MethodGet, sharedHistBase, nil},
	}
	for _, user := range []string{sharedWalkerID, accessOwnerID} {
		engine := sharedConsultationEngine(&stubVetConsultationUC{}, &stubHistoryUC{}, user)
		for _, r := range routes {
			if w := doVaccine(engine, r.method, r.path, r.body, nil); !isProblem404(w) {
				t.Fatalf("%s %s %s status=%d", user, r.method, r.path, w.Code)
			}
		}
		if w := upload(t, engine, sharedAttachBase, "x.pdf", "application/pdf", pdfOfSize(64)); !isProblem404(w) {
			t.Fatalf("%s upload status=%d", user, w.Code)
		}
	}
	engine := sharedConsultationEngine(&stubVetConsultationUC{err: domain.ErrNotFound}, &stubHistoryUC{err: domain.ErrNotFound}, sharedVetID)
	for _, path := range []string{sharedConsBase, sharedHistBase} {
		if w := doVaccine(engine, http.MethodGet, path, nil, nil); !isProblem404(w) {
			t.Fatalf("no access %s status=%d", path, w.Code)
		}
	}
	unauth := sharedConsultationEngine(&stubVetConsultationUC{}, &stubHistoryUC{}, "")
	for _, r := range routes {
		if w := doVaccine(unauth, r.method, r.path, r.body, nil); w.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s %s status=%d", r.method, r.path, w.Code)
		}
	}
	if w := upload(t, unauth, sharedAttachBase, "x.pdf", "application/pdf", pdfOfSize(64)); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated upload status=%d", w.Code)
	}
}

// Without WithConsultations / WithHistory the vet's routes do not exist.
func TestSharedConsultationHTTP_OnlyWhenWired(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	NewSharedController(vetUser(sharedVetID), &stubSharedUC{}, engine).RunController()
	for _, path := range []string{sharedConsBase, sharedHistBase} {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusNotFound || strings.Contains(w.Header().Get("Content-Type"), "json") {
			t.Fatalf("GET %s status=%d", path, w.Code)
		}
	}
}

// The vet's timeline uses the whitelist DTOs: consultations without owner
// keys and doses with the fields of the vet's vaccine and deworming sections.
func TestSharedHistoryHTTP_WhitelistDTOs(t *testing.T) {
	history := &stubHistoryUC{next: "bmV4dA"}
	engine := sharedConsultationEngine(&stubVetConsultationUC{}, history, sharedVetID)
	w := doVaccine(engine, http.MethodGet, sharedHistBase+"?limit=3&cursor=YWJj", nil, nil)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if history.vetID != sharedVetID || history.ownerID != "" || history.limit != 3 || history.cursor != "YWJj" {
		t.Fatalf("history=%+v", history)
	}
	var page struct {
		Limit      int              `json:"limit"`
		HasNext    bool             `json:"hasNext"`
		NextCursor string           `json:"nextCursor"`
		Data       []map[string]any `json:"data"`
	}
	decodeData(t, w, &page)
	if page.Limit != 3 || !page.HasNext || page.NextCursor != "bmV4dA" || len(page.Data) != 3 {
		t.Fatalf("page=%+v", page)
	}
	assertVetConsultation(t, page.Data[0]["consultation"].(map[string]any))
	vetDoseKeys := map[string]bool{}
	raw, _ := json.Marshal(sharedVetDoseSample())
	var sample map[string]any
	_ = json.Unmarshal(raw, &sample)
	for k := range sample {
		vetDoseKeys[k] = true
	}
	for _, e := range page.Data[1:] {
		dose := e["dose"].(map[string]any)
		for k := range dose {
			if !vetDoseKeys[k] {
				t.Fatalf("vet dose has %q: %v", k, dose)
			}
		}
		if _, ok := dose["signedByMe"]; !ok || e["consultation"] != nil {
			t.Fatalf("dose entry=%v", e)
		}
	}
	if page.Data[1]["source"] != "vaccine" || page.Data[2]["source"] != "deworming" || page.Data[1]["occurredTime"] != nil {
		t.Fatalf("sources=%v", page.Data)
	}
	if strings.Contains(w.Body.String(), "petId") || strings.Contains(w.Body.String(), accessOwnerID) {
		t.Fatalf("owner data reached the vet: %s", w.Body.String())
	}
	// Limit and cursor are checked for vets too.
	for _, q := range []string{"?limit=0", "?limit=51", "?limit=x"} {
		if w := doVaccine(engine, http.MethodGet, sharedHistBase+q, nil, nil); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s status=%d", q, w.Code)
		}
	}
}

// Owner and vet routes of consultations and history coexist with the pet,
// dose and shared routes without gin conflicts.
func TestConsultationHTTP_RoutesCoexist(t *testing.T) {
	gin.SetMode(gin.TestMode)
	auth := vetUser(sharedVetID)
	engine := gin.New()
	NewPetController(auth, &stubPetUC{pet: sharedTestPet()}, engine, nil).RunController()
	NewVaccineController(auth, &stubVaccineUC{}, engine).RunController()
	NewVaccineControllerFor(domain.DoseDeworming, auth, &stubVaccineUC{}, engine).RunController()
	NewConsultationController(auth, &stubConsultationUC{}, engine).RunController()
	NewHistoryController(auth, &stubHistoryUC{}, engine).RunController()
	NewSharedController(auth, &stubSharedUC{}, engine).WithVaccines(&stubVetVaccineUC{}).WithDewormings(&stubVetVaccineUC{}).
		WithConsultations(&stubVetConsultationUC{}).WithHistory(&stubHistoryUC{}).RunController()
	for _, path := range []string{vaccBase, dewBase, consBase, consPath, histBase, sharedVaccBase, sharedDewBase, sharedConsBase, sharedConsPath, sharedHistBase, "/v1/shared/pets/" + testPetID} {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		// A handler answered: 200, or the stub's 404 problem for a caller
		// it does not serve (gin's own 404 is plain text).
		if w.Code != http.StatusOK && !isProblem404(w) {
			t.Fatalf("GET %s status=%d body=%s", path, w.Code, w.Body.String())
		}
	}
}
