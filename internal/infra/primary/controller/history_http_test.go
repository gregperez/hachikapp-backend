package controller

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	sharedout "github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/outputs/shared"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/httpapi"
)

const (
	histBase       = "/v1/pets/" + testPetID + "/history"
	sharedHistBase = "/v1/shared/pets/" + testPetID + "/history"
)

// stubHistoryUC records the page asked for and answers a consultation, a
// vaccine and a deworming. Page serves accessOwnerID's testPetID only and
// PageAsVet sharedVetID's.
type stubHistoryUC struct {
	ownerID, vetID string
	cursor         string
	limit          int
	next           string
	err            error
}

func historyEntries(petID string) []domain.HistoryEntry {
	c := testConsultationView(petID, domain.ConsultationInput{})
	due := time.Date(2027, 11, 20, 0, 0, 0, 0, time.UTC)
	vaccine := domain.NewVaccineView(domain.Vaccine{
		ID: testVaccineID, PetID: petID, OwnerID: accessOwnerID, Name: "Antirrábica", SeriesKey: "antirrabica",
		AppliedOn: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC), PeriodKind: domain.PeriodYearly, NextDueOn: &due,
		VetName: "Dra. Pérez", Place: "Clínica Norte", Version: 1,
		CreatedAt: time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC),
	}, domain.StatusUpToDate)
	three := 3
	deworming := domain.NewVaccineView(domain.Vaccine{
		ID: "8c1d2e3f-4a5b-4c6d-8e7f-90a1b2c3d4e6", PetID: petID, OwnerID: accessOwnerID, Kind: domain.DoseDeworming,
		Name: "Drontal", SeriesKey: "drontal", AppliedOn: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
		PeriodKind: domain.PeriodMonths, PeriodValue: &three, Version: 1,
	}, domain.StatusSuperseded)
	return []domain.HistoryEntry{
		{Source: domain.HistoryConsultation, ID: c.ID, OccurredOn: c.OccurredOn, OccurredTime: c.OccurredTime, Consultation: &c},
		domain.NewDoseHistoryEntry(vaccine),
		domain.NewDoseHistoryEntry(deworming),
	}
}

func (s *stubHistoryUC) Page(_ context.Context, ownerID, petID, cursor string, limit int) ([]domain.HistoryEntry, string, error) {
	s.ownerID, s.cursor, s.limit = ownerID, cursor, limit
	if ownerID != accessOwnerID || petID != testPetID {
		return nil, "", domain.ErrNotFound
	}
	if s.err != nil {
		return nil, "", s.err
	}
	return historyEntries(petID), s.next, nil
}

func (s *stubHistoryUC) PageAsVet(_ context.Context, vetID, petID, cursor string, limit int) ([]domain.HistoryEntry, string, error) {
	s.vetID, s.cursor, s.limit = vetID, cursor, limit
	if vetID != sharedVetID || petID != testPetID {
		return nil, "", domain.ErrNotFound
	}
	if s.err != nil {
		return nil, "", s.err
	}
	entries := historyEntries(petID)
	entries[0].Consultation.SignedByViewer = true
	entries[0].Consultation.RecordedBy, entries[0].Consultation.RecordedByLabel = sharedVetID, "Dra. Vera Soto, Clínica Sur"
	return entries, s.next, nil
}

// sharedVetDoseSample lists every key of the vet's dose DTO.
func sharedVetDoseSample() map[string]any {
	keys := map[string]any{}
	typ := reflect.TypeOf(sharedout.VaccineResponse{})
	for i := 0; i < typ.NumField(); i++ {
		keys[strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]] = true
	}
	return keys
}

func historyEngine(uc *stubHistoryUC, authenticated bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	auth := guardAuthz{}
	if authenticated {
		auth.user = ownerUser()
	}
	engine := gin.New()
	engine.Use(httpapi.LimitRequestBody(httpapi.DefaultMaxBodyBytes, httpapi.IsLargeUpload))
	NewHistoryController(auth, uc, engine).RunController()
	return engine
}

func TestHistoryHTTP_Page(t *testing.T) {
	uc := &stubHistoryUC{next: "bmV4dA"}
	engine := historyEngine(uc, true)
	w := doVaccine(engine, http.MethodGet, histBase, nil, nil)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("status=%d headers=%v body=%s", w.Code, w.Header(), w.Body.String())
	}
	if uc.ownerID != accessOwnerID || uc.limit != domain.DefaultHistoryPageLimit || uc.cursor != "" {
		t.Fatalf("uc=%+v", uc)
	}
	var page struct {
		Limit      int              `json:"limit"`
		HasNext    bool             `json:"hasNext"`
		NextCursor string           `json:"nextCursor"`
		Data       []map[string]any `json:"data"`
	}
	decodeData(t, w, &page)
	if page.Limit != 20 || !page.HasNext || page.NextCursor != "bmV4dA" || len(page.Data) != 3 {
		t.Fatalf("page=%+v", page)
	}
	c := page.Data[0]
	consultation, _ := c["consultation"].(map[string]any)
	if c["source"] != "consultation" || c["id"] != testConsultID || c["occurredOn"] != "2026-12-01" || c["occurredTime"] != "10:30" ||
		c["dose"] != nil || consultation["deletable"] != true || consultation["locked"] != false || consultation["petId"] != testPetID {
		t.Fatalf("consultation entry=%v", c)
	}
	if files, _ := consultation["attachments"].([]any); len(files) != 1 {
		t.Fatalf("consultation attachments=%v", consultation["attachments"])
	}
	v := page.Data[1]
	dose, _ := v["dose"].(map[string]any)
	if v["source"] != "vaccine" || v["id"] != testVaccineID || v["occurredOn"] != "2026-11-20" || v["occurredTime"] != nil ||
		v["consultation"] != nil || dose["name"] != "Antirrábica" || dose["status"] != "up_to_date" || dose["petId"] != testPetID ||
		dose["nextDueOn"] != "2027-11-20" {
		t.Fatalf("vaccine entry=%v", v)
	}
	d := page.Data[2]
	if dd, _ := d["dose"].(map[string]any); d["source"] != "deworming" || dd["status"] != "superseded" || dd["periodKind"] != "months" {
		t.Fatalf("deworming entry=%v", d)
	}

	// The last page has no cursor.
	uc.next = ""
	w = doVaccine(engine, http.MethodGet, histBase+"?limit=50&cursor=YWJj", nil, nil)
	decodeData(t, w, &page)
	if w.Code != http.StatusOK || uc.limit != 50 || uc.cursor != "YWJj" || page.HasNext || strings.Contains(w.Body.String(), "nextCursor") {
		t.Fatalf("last page status=%d uc=%+v body=%s", w.Code, uc, w.Body.String())
	}
	if w := doVaccine(engine, http.MethodGet, histBase+"?limit=1", nil, nil); w.Code != http.StatusOK || uc.limit != 1 {
		t.Fatalf("limit 1 status=%d", w.Code)
	}
}

func TestHistoryHTTP_InvalidQuery(t *testing.T) {
	for _, q := range []string{"?limit=0", "?limit=51", "?limit=-1", "?limit=abc", "?limit=", "?limit=1.5", "?limit=10&limit=x"} {
		uc := &stubHistoryUC{}
		w := doVaccine(historyEngine(uc, true), http.MethodGet, histBase+q, nil, nil)
		p := decodeProblem(t, w)
		if w.Code != http.StatusUnprocessableEntity || len(p.Errors) != 1 || p.Errors[0].Field != "limit" || uc.ownerID != "" {
			t.Fatalf("%s status=%d body=%s reached=%v", q, w.Code, w.Body.String(), uc.ownerID != "")
		}
	}
	w := doVaccine(historyEngine(&stubHistoryUC{err: domain.ErrInvalidHistoryCursor}, true), http.MethodGet, histBase+"?cursor=bad", nil, nil)
	if p := decodeProblem(t, w); w.Code != http.StatusUnprocessableEntity || len(p.Errors) != 1 || p.Errors[0].Field != "cursor" || p.Errors[0].Code != "invalid" {
		t.Fatalf("cursor status=%d body=%s", w.Code, w.Body.String())
	}
	limitErr := &domain.PetValidationError{Issues: []domain.PetFieldIssue{{Field: "limit", Code: "range"}}}
	w = doVaccine(historyEngine(&stubHistoryUC{err: limitErr}, true), http.MethodGet, histBase, nil, nil)
	if p := decodeProblem(t, w); w.Code != http.StatusUnprocessableEntity || p.Errors[0].Field != "limit" {
		t.Fatalf("service limit status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestHistoryHTTP_ForeignPetAndAuth(t *testing.T) {
	engine := historyEngine(&stubHistoryUC{}, true)
	if w := doVaccine(engine, http.MethodGet, "/v1/pets/3a2b1c0d-0000-4000-8000-000000000009/history", nil, nil); !isProblem404(w) {
		t.Fatalf("foreign pet status=%d", w.Code)
	}
	if w := doVaccine(historyEngine(&stubHistoryUC{}, false), http.MethodGet, histBase, nil, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status=%d", w.Code)
	}
}
