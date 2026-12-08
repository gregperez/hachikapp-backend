package controller

import (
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
)

const (
	sharedVetID    = "11111111-bbbb-cccc-dddd-eeeeeeeeeeee"
	sharedWalkerID = "22222222-bbbb-cccc-dddd-eeeeeeeeeeee"
)

// stubSharedUC shares testPetID with sharedVetID (vet) and sharedWalkerID
// (walker); accessOwnerID owns it. Anything else is not found.
type stubSharedUC struct {
	commentErr error
	comments   []string
}

func sharedTestPet() domain.Pet {
	weight := 12.5
	return domain.Pet{ID: testPetID, OwnerID: accessOwnerID, HasPhoto: true, PhotoUpdatedAt: time.UnixMilli(1733650000000),
		PetDetails: domain.PetDetails{
			Name: "Luna", Species: domain.PetSpeciesDog, ChipNumber: "900123456789012", WeightKg: &weight,
			Health: domain.PetHealth{Surgeries: []string{"esterilización"}},
			Owner: domain.PetOwnerContact{FullName: "Ana Pérez", Address: "Calle Falsa 123", Comuna: "Ñuñoa",
				Phone: "+56 9 1234 5678", PhoneAlt: "+56 9 8765 4321"},
			SecondOwner: domain.PetSecondOwner{FullName: "Pedro", Phone: "+56 9 5555 0000"},
		}}
}

func sharedKind(userID string) (domain.AccountType, bool) {
	switch userID {
	case sharedVetID:
		return domain.AccountVet, true
	case sharedWalkerID:
		return domain.AccountWalker, true
	}
	return "", false
}

func (s *stubSharedUC) ListMine(_ context.Context, userID string) ([]domain.SharedPetView, error) {
	kind, ok := sharedKind(userID)
	if !ok {
		return nil, domain.ErrNotFound
	}
	return []domain.SharedPetView{{Pet: sharedTestPet(), Kind: kind}}, nil
}

func (s *stubSharedUC) GetPet(_ context.Context, userID, petID string) (domain.SharedPetView, error) {
	kind, ok := sharedKind(userID)
	if !ok || petID != testPetID {
		return domain.SharedPetView{}, domain.ErrNotFound
	}
	return domain.SharedPetView{Pet: sharedTestPet(), Kind: kind}, nil
}

func (s *stubSharedUC) GetPhoto(_ context.Context, userID, petID string) (domain.PetPhoto, error) {
	if _, ok := sharedKind(userID); !ok || petID != testPetID {
		return domain.PetPhoto{}, domain.ErrNotFound
	}
	return domain.PetPhoto{ContentType: "image/png", Data: []byte("\x89PNG")}, nil
}

func (s *stubSharedUC) AddComment(_ context.Context, walkerID, petID, body string) error {
	if walkerID != sharedWalkerID || petID != testPetID {
		return domain.ErrNotFound
	}
	if _, err := domain.NormalizeWalkerComment(body); err != nil {
		return err
	}
	if s.commentErr != nil {
		return s.commentErr
	}
	s.comments = append(s.comments, body)
	return nil
}

func (s *stubSharedUC) ListComments(_ context.Context, ownerID, petID string) ([]domain.WalkerComment, error) {
	if ownerID != accessOwnerID || petID != testPetID {
		return nil, domain.ErrNotFound
	}
	return []domain.WalkerComment{
		{ID: "c2", PetID: petID, WalkerName: "Walter", Body: "segundo", CreatedAt: time.Date(2026, 12, 8, 15, 0, 0, 0, time.FixedZone("x", -3*3600))},
		{ID: "c1", PetID: petID, WalkerName: "Walter", Body: "primero", CreatedAt: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)},
	}, nil
}

func sharedEngine(uc *stubSharedUC, userID string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	auth := guardAuthz{}
	if userID != "" {
		auth.user = domain.User{UserGeneric: authBaseDomain.NewUserGeneric(userID, "Ada", "ada@example.com", nil, false, true)}
	}
	engine := gin.New()
	NewSharedController(auth, uc, engine).RunController()
	return engine
}

func isProblem404(w *httptest.ResponseRecorder) bool {
	return w.Code == http.StatusNotFound && strings.Contains(w.Header().Get("Content-Type"), "application/problem+json")
}

func TestSharedHTTP_ViewsUseWhitelistDTOs(t *testing.T) {
	uc := &stubSharedUC{}
	for _, tc := range []struct {
		user      string
		forbidden []string
		required  []string
	}{
		{sharedVetID, []string{"address", "comuna", "phone", "phoneAlt", "secondOwner", "Calle Falsa", "Ñuñoa", "1234 5678"},
			[]string{`"chipNumber":"900123456789012"`, `"surgeries":["esterilización"]`, `"weightKg":12.5`, `"fullName":"Ana Pérez"`, `"kind":"vet"`}},
		{sharedWalkerID, []string{"chipNumber", "address", "comuna", "surgeries", "weightKg", "publicVisibility", "birthDate", "900123456789012", "Calle Falsa"},
			[]string{`"phone":"+56 9 1234 5678"`, `"phoneAlt":"+56 9 8765 4321"`, `"secondOwner":{`, `"kind":"walker"`}},
	} {
		w := doAccess(sharedEngine(uc, tc.user), http.MethodGet, "/v1/shared/pets/"+testPetID, "")
		body := w.Body.String()
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("%s status=%d cache=%q body=%s", tc.user, w.Code, w.Header().Get("Cache-Control"), body)
		}
		for _, s := range tc.forbidden {
			if strings.Contains(body, s) {
				t.Fatalf("%s view contains %q: %s", tc.user, s, body)
			}
		}
		for _, s := range tc.required {
			if !strings.Contains(body, s) {
				t.Fatalf("%s view misses %s: %s", tc.user, s, body)
			}
		}
		if !strings.Contains(body, `"photoUrl":"/v1/shared/pets/`+testPetID+`/photo?v=1733650000000"`) {
			t.Fatalf("%s photo url: %s", tc.user, body)
		}
	}

	w := doAccess(sharedEngine(uc, sharedWalkerID), http.MethodGet, "/v1/shared/pets", "")
	var list struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != http.StatusOK || len(list.Data) != 1 {
		t.Fatalf("walker list status=%d body=%s err=%v", w.Code, w.Body.String(), err)
	}
	if _, has := list.Data[0]["chipNumber"]; has || list.Data[0]["name"] != "Luna" || list.Data[0]["kind"] != "walker" {
		t.Fatalf("walker list row = %v", list.Data[0])
	}
	w = doAccess(sharedEngine(uc, sharedVetID), http.MethodGet, "/v1/shared/pets", "")
	if !strings.Contains(w.Body.String(), `"chipNumber":"900123456789012"`) {
		t.Fatalf("vet list = %s", w.Body.String())
	}
}

func TestSharedHTTP_NoAccessIs404(t *testing.T) {
	uc := &stubSharedUC{}
	other := "3b2b1c0d-9e8f-4a7b-8c6d-5e4f3a2b1c0d"
	for _, tc := range []struct{ user, method, path, body string }{
		{accessOwnerID, http.MethodGet, "/v1/shared/pets", ""},
		{accessOwnerID, http.MethodGet, "/v1/shared/pets/" + testPetID, ""},
		{accessOwnerID, http.MethodGet, "/v1/shared/pets/" + testPetID + "/photo", ""},
		{sharedWalkerID, http.MethodGet, "/v1/shared/pets/" + other, ""},
		{sharedWalkerID, http.MethodGet, "/v1/shared/pets/" + other + "/photo", ""},
		{sharedWalkerID, http.MethodPost, "/v1/shared/pets/" + other + "/comments", `{"body":"hola"}`},
		{sharedVetID, http.MethodPost, "/v1/shared/pets/" + testPetID + "/comments", `{"body":"hola"}`},
		{accessStrangerID, http.MethodGet, "/v1/pets/" + testPetID + "/comments", ""},
		{sharedWalkerID, http.MethodGet, "/v1/pets/" + testPetID + "/comments", ""},
	} {
		w := doAccess(sharedEngine(uc, tc.user), tc.method, tc.path, tc.body)
		if !isProblem404(w) {
			t.Fatalf("%s %s %s status=%d ct=%s body=%s", tc.user, tc.method, tc.path, w.Code, w.Header().Get("Content-Type"), w.Body.String())
		}
	}
	if len(uc.comments) != 0 {
		t.Fatalf("comments stored: %v", uc.comments)
	}
}

func TestSharedHTTP_PhotoIsNotCached(t *testing.T) {
	w := doAccess(sharedEngine(&stubSharedUC{}, sharedWalkerID), http.MethodGet, "/v1/shared/pets/"+testPetID+"/photo", "")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" || w.Body.String() != "\x89PNG" ||
		w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("photo status=%d headers=%v body=%q", w.Code, w.Header(), w.Body.String())
	}
}

func TestSharedHTTP_CommentOutcomes(t *testing.T) {
	path := "/v1/shared/pets/" + testPetID + "/comments"
	uc := &stubSharedUC{}
	engine := sharedEngine(uc, sharedWalkerID)

	if w := doAccess(engine, http.MethodPost, path, `{"body":"Paseo tranquilo"}`); w.Code != http.StatusNoContent {
		t.Fatalf("ok status=%d body=%s", w.Code, w.Body.String())
	}
	if len(uc.comments) != 1 || uc.comments[0] != "Paseo tranquilo" {
		t.Fatalf("comments = %v", uc.comments)
	}
	for name, body := range map[string]string{
		"blank":    `{"body":"   "}`,
		"missing":  `{}`,
		"too long": `{"body":"` + strings.Repeat("ñ", domain.MaxWalkerCommentLength+1) + `"}`,
	} {
		w := doAccess(engine, http.MethodPost, path, body)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"field":"body"`) {
			t.Fatalf("%s status=%d body=%s", name, w.Code, w.Body.String())
		}
	}
	uc.commentErr = domain.ErrCommentLimit
	w := doAccess(engine, http.MethodPost, path, `{"body":"uno más"}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Header().Get("Content-Type"), "application/problem+json") {
		t.Fatalf("limit status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestSharedHTTP_OwnerListsComments(t *testing.T) {
	w := doAccess(sharedEngine(&stubSharedUC{}, accessOwnerID), http.MethodGet, "/v1/pets/"+testPetID+"/comments", "")
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var out struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Data) != 2 {
		t.Fatalf("data = %v", out.Data)
	}
	want := map[string]any{"id": "c2", "walkerName": "Walter", "body": "segundo", "createdAt": "2026-12-08T18:00:00Z"}
	if len(out.Data[0]) != len(want) {
		t.Fatalf("comment keys = %v", out.Data[0])
	}
	for k, v := range want {
		if out.Data[0][k] != v {
			t.Fatalf("comment[%s] = %v, want %v", k, out.Data[0][k], v)
		}
	}
}

func TestSharedHTTP_RequiresAuthentication(t *testing.T) {
	engine := sharedEngine(&stubSharedUC{}, "")
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/v1/shared/pets"},
		{http.MethodGet, "/v1/shared/pets/" + testPetID},
		{http.MethodGet, "/v1/shared/pets/" + testPetID + "/photo"},
		{http.MethodPost, "/v1/shared/pets/" + testPetID + "/comments"},
		{http.MethodGet, "/v1/pets/" + testPetID + "/comments"},
	} {
		if w := doAccess(engine, tc.method, tc.path, ""); w.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s status=%d", tc.method, tc.path, w.Code)
		}
	}
}

// The owner's comments route lives under /v1/pets/:id next to the pet and
// access routes; registering them together must not conflict.
func TestSharedHTTP_RoutesCoexistWithPetAndAccessRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	auth := guardAuthz{user: domain.User{UserGeneric: authBaseDomain.NewUserGeneric(accessOwnerID, "Ada", "ada@example.com", nil, false, true)}}
	engine := gin.New()
	NewPetController(auth, &stubPetUC{pet: sharedTestPet()}, engine, nil).RunController()
	NewAccessController(auth, &stubAccessUC{}, nil, engine).RunController()
	NewSharedController(auth, &stubSharedUC{}, engine).RunController()
	if w := doAccess(engine, http.MethodGet, "/v1/pets/"+testPetID+"/comments", ""); w.Code != http.StatusOK {
		t.Fatalf("comments status=%d body=%s", w.Code, w.Body.String())
	}
	if w := doAccess(engine, http.MethodGet, "/v1/pets/"+testPetID+"/access", ""); w.Code != http.StatusOK {
		t.Fatalf("access status=%d body=%s", w.Code, w.Body.String())
	}
}
