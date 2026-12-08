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
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/ratelimit"
)

const (
	testAccessID     = "3a2b1c0d-9e8f-4a7b-8c6d-5e4f3a2b1c0d"
	accessOwnerID    = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	accessStrangerID = "99999999-bbbb-cccc-dddd-eeeeeeeeeeee"
)

// stubAccessUC owns one pet and one access: anything else is not found,
// as the real service answers for foreign pets and accesses.
type stubAccessUC struct {
	calls     []string
	chipErr   error
	tagErr    error
	invErr    error
	decideErr error
}

func (s *stubAccessUC) RequestByTag(_ context.Context, vetID, code string) error {
	s.calls = append(s.calls, "tag:"+vetID+":"+code)
	return s.tagErr
}

func (s *stubAccessUC) RequestByChip(_ context.Context, vetID, chip string) error {
	s.calls = append(s.calls, "chip:"+vetID+":"+chip)
	return s.chipErr
}

func (s *stubAccessUC) InviteWalker(_ context.Context, ownerID, petID, email string) error {
	s.calls = append(s.calls, "invite:"+ownerID+":"+petID+":"+email)
	if ownerID != accessOwnerID || petID != testPetID {
		return domain.ErrNotFound
	}
	return s.invErr
}

func (s *stubAccessUC) ListForPet(_ context.Context, ownerID, petID string) ([]domain.AccessEntry, error) {
	if ownerID != accessOwnerID || petID != testPetID {
		return nil, domain.ErrNotFound
	}
	decided := time.Date(2026, 12, 9, 8, 30, 0, 0, time.UTC)
	return []domain.AccessEntry{
		{Access: domain.PetAccess{ID: testAccessID, PetID: petID, UserID: "vet-1", Kind: domain.AccountVet, Status: domain.AccessPending,
			RequestedAt: time.Date(2026, 12, 8, 12, 0, 0, 0, time.FixedZone("x", -3*3600))}, Name: "Dra. Vera Soto", Clinic: "Clínica Sur", Verified: true},
		{Access: domain.PetAccess{ID: "w1", PetID: petID, UserID: "walker-1", Kind: domain.AccountWalker, Status: domain.AccessActive,
			RequestedAt: decided, DecidedAt: &decided}, Name: "Walter"},
	}, nil
}

func (s *stubAccessUC) Decide(_ context.Context, ownerID, accessID string, approve bool) error {
	verb := "reject"
	if approve {
		verb = "approve"
	}
	s.calls = append(s.calls, verb+":"+ownerID+":"+accessID)
	if ownerID != accessOwnerID || accessID != testAccessID {
		return domain.ErrNotFound
	}
	return s.decideErr
}

func (s *stubAccessUC) Revoke(_ context.Context, ownerID, accessID string) error {
	s.calls = append(s.calls, "revoke:"+ownerID+":"+accessID)
	if ownerID != accessOwnerID || accessID != testAccessID {
		return domain.ErrNotFound
	}
	return nil
}

func accessEngine(uc *stubAccessUC, userID string, limiter ports.LoginLimiter) *gin.Engine {
	gin.SetMode(gin.TestMode)
	auth := guardAuthz{}
	if userID != "" {
		auth.user = domain.User{UserGeneric: authBaseDomain.NewUserGeneric(userID, "Ada", "ada@example.com", nil, false, true)}
	}
	engine := gin.New()
	NewAccessController(auth, uc, limiter, engine).RunController()
	return engine
}

func doAccess(engine *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	engine.ServeHTTP(w, req)
	return w
}

func TestAccessHTTP_ForeignOwnerGets404OnDecideAndRevoke(t *testing.T) {
	uc := &stubAccessUC{}
	stranger := accessEngine(uc, accessStrangerID, nil)
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/v1/access/" + testAccessID + "/approve"},
		{http.MethodPost, "/v1/access/" + testAccessID + "/reject"},
		{http.MethodDelete, "/v1/access/" + testAccessID},
		{http.MethodGet, "/v1/pets/" + testPetID + "/access"},
	} {
		w := doAccess(stranger, tc.method, tc.path, "")
		if w.Code != http.StatusNotFound || !strings.Contains(w.Header().Get("Content-Type"), "application/problem+json") {
			t.Fatalf("%s %s status=%d ct=%s body=%s", tc.method, tc.path, w.Code, w.Header().Get("Content-Type"), w.Body.String())
		}
	}
	w := doAccess(stranger, http.MethodPost, "/v1/pets/"+testPetID+"/access/walkers", `{"email":"walter@example.com"}`)
	if w.Code != http.StatusNotFound {
		t.Fatalf("invite on foreign pet status=%d", w.Code)
	}

	owner := accessEngine(uc, accessOwnerID, nil)
	for _, tc := range []struct{ method, path, call string }{
		{http.MethodPost, "/v1/access/" + testAccessID + "/approve", "approve:" + accessOwnerID + ":" + testAccessID},
		{http.MethodPost, "/v1/access/" + testAccessID + "/reject", "reject:" + accessOwnerID + ":" + testAccessID},
		{http.MethodDelete, "/v1/access/" + testAccessID, "revoke:" + accessOwnerID + ":" + testAccessID},
	} {
		w := doAccess(owner, tc.method, tc.path, "")
		if w.Code != http.StatusNoContent {
			t.Fatalf("%s %s status=%d body=%s", tc.method, tc.path, w.Code, w.Body.String())
		}
		if last := uc.calls[len(uc.calls)-1]; last != tc.call {
			t.Fatalf("call=%s, want %s", last, tc.call)
		}
	}
}

func TestAccessHTTP_ChipRateLimitedPerVet(t *testing.T) {
	limiter, err := ratelimit.NewMemory(ratelimit.Config{Scopes: ratelimit.AccessScopes(), MaxEntries: 100})
	if err != nil {
		t.Fatal(err)
	}
	uc := &stubAccessUC{}
	vet := accessEngine(uc, "11111111-bbbb-cccc-dddd-eeeeeeeeeeee", limiter)
	limit := ratelimit.AccessScopes()[ports.AccessChipLookupLimit].Limit
	for i := 0; i < limit; i++ {
		if w := doAccess(vet, http.MethodPost, "/v1/access/requests/by-chip", `{"chip":"900123456789012"}`); w.Code != http.StatusAccepted {
			t.Fatalf("request %d status=%d body=%s", i, w.Code, w.Body.String())
		}
	}
	w := doAccess(vet, http.MethodPost, "/v1/access/requests/by-chip", `{"chip":"900123456789012"}`)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("over limit status=%d retry=%q", w.Code, w.Header().Get("Retry-After"))
	}
	if len(uc.calls) != limit {
		t.Fatalf("service reached %d times, want %d", len(uc.calls), limit)
	}
	// The quota is per vet: another vet is not affected.
	other := accessEngine(uc, "22222222-bbbb-cccc-dddd-eeeeeeeeeeee", limiter)
	if w := doAccess(other, http.MethodPost, "/v1/access/requests/by-chip", `{"chip":"900123456789012"}`); w.Code != http.StatusAccepted {
		t.Fatalf("other vet status=%d", w.Code)
	}
}

func TestAccessHTTP_ChipAckIsFixed(t *testing.T) {
	uc := &stubAccessUC{}
	vet := accessEngine(uc, "11111111-bbbb-cccc-dddd-eeeeeeeeeeee", nil)
	a := doAccess(vet, http.MethodPost, "/v1/access/requests/by-chip", `{"chip":"111222333444"}`)
	b := doAccess(vet, http.MethodPost, "/v1/access/requests/by-chip", `{"chip":"900 123 456 789 012"}`)
	if a.Code != http.StatusAccepted || a.Body.String() != b.Body.String() {
		t.Fatalf("a=%d %s b=%d %s", a.Code, a.Body.String(), b.Code, b.Body.String())
	}
	if !strings.Contains(a.Body.String(), "Si el chip existe") {
		t.Fatalf("body=%s", a.Body.String())
	}
	if uc.calls[1] != "chip:11111111-bbbb-cccc-dddd-eeeeeeeeeeee:900 123 456 789 012" {
		t.Fatalf("calls=%v", uc.calls)
	}
}

func TestAccessHTTP_ErrorMapping(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(*stubAccessUC)
		method string
		path   string
		body   string
		status int
	}{
		{"unverified vet", func(s *stubAccessUC) { s.chipErr = domain.ErrVetNotVerified }, http.MethodPost, "/v1/access/requests/by-chip", `{"chip":"900123456789012"}`, http.StatusForbidden},
		{"bad chip", func(s *stubAccessUC) {
			s.chipErr = &domain.PetValidationError{Issues: []domain.PetFieldIssue{{Field: "chip", Code: "format"}}}
		}, http.MethodPost, "/v1/access/requests/by-chip", `{"chip":"12"}`, http.StatusUnprocessableEntity},
		{"cooldown", func(s *stubAccessUC) { s.tagErr = domain.ErrAccessCooldown }, http.MethodPost, "/v1/access/requests/by-tag", `{"code":"K7M2Q9XR4P"}`, http.StatusConflict},
		{"unknown tag", func(s *stubAccessUC) { s.tagErr = domain.ErrNotFound }, http.MethodPost, "/v1/access/requests/by-tag", `{"code":"K7M2Q9XR4P"}`, http.StatusNotFound},
		{"missing code", func(*stubAccessUC) {}, http.MethodPost, "/v1/access/requests/by-tag", `{}`, http.StatusUnprocessableEntity},
		{"other type", func(s *stubAccessUC) { s.invErr = domain.ErrEmailOtherAccountType }, http.MethodPost, "/v1/pets/" + testPetID + "/access/walkers", `{"email":"vera@example.com"}`, http.StatusConflict},
		{"deactivated walker", func(s *stubAccessUC) { s.invErr = domain.ErrInvitedAccountDisabled }, http.MethodPost, "/v1/pets/" + testPetID + "/access/walkers", `{"email":"paula@example.com"}`, http.StatusConflict},
		{"no inviter", func(s *stubAccessUC) { s.invErr = domain.ErrInvitationsUnavailable }, http.MethodPost, "/v1/pets/" + testPetID + "/access/walkers", `{"email":"new@example.com"}`, http.StatusServiceUnavailable},
		{"bad email", func(*stubAccessUC) {}, http.MethodPost, "/v1/pets/" + testPetID + "/access/walkers", `{"email":"nope"}`, http.StatusUnprocessableEntity},
		{"suspended vet", func(s *stubAccessUC) { s.decideErr = domain.ErrVetSuspended }, http.MethodPost, "/v1/access/" + testAccessID + "/approve", "", http.StatusConflict},
		{"invite ok", func(*stubAccessUC) {}, http.MethodPost, "/v1/pets/" + testPetID + "/access/walkers", `{"email":"walter@example.com"}`, http.StatusNoContent},
		{"tag ok", func(*stubAccessUC) {}, http.MethodPost, "/v1/access/requests/by-tag", `{"code":"K7M2Q9XR4P"}`, http.StatusAccepted},
	}
	for _, tc := range cases {
		uc := &stubAccessUC{}
		tc.setup(uc)
		w := doAccess(accessEngine(uc, accessOwnerID, nil), tc.method, tc.path, tc.body)
		if w.Code != tc.status {
			t.Fatalf("%s: status=%d, want %d body=%s", tc.name, w.Code, tc.status, w.Body.String())
		}
		if tc.status >= 400 && !strings.Contains(w.Header().Get("Content-Type"), "application/problem+json") {
			t.Fatalf("%s: content-type=%s", tc.name, w.Header().Get("Content-Type"))
		}
	}
}

func TestAccessHTTP_ListForPet(t *testing.T) {
	w := doAccess(accessEngine(&stubAccessUC{}, accessOwnerID, nil), http.MethodGet, "/v1/pets/"+testPetID+"/access", "")
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("status=%d cache=%q", w.Code, w.Header().Get("Cache-Control"))
	}
	var body struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Data) != 2 {
		t.Fatalf("data=%v", body.Data)
	}
	vet := body.Data[0]
	if vet["id"] != testAccessID || vet["kind"] != "vet" || vet["status"] != "pending" || vet["name"] != "Dra. Vera Soto" ||
		vet["clinic"] != "Clínica Sur" || vet["verified"] != true || vet["requestedAt"] != "2026-12-08T15:00:00Z" {
		t.Fatalf("vet=%v", vet)
	}
	if _, ok := vet["decidedAt"]; ok {
		t.Fatalf("pending row has decidedAt: %v", vet)
	}
	if _, ok := vet["userId"]; ok {
		t.Fatalf("user id leaked: %v", vet)
	}
	walker := body.Data[1]
	if walker["kind"] != "walker" || walker["decidedAt"] != "2026-12-09T08:30:00Z" {
		t.Fatalf("walker=%v", walker)
	}
	if _, ok := walker["clinic"]; ok {
		t.Fatalf("walker has clinic: %v", walker)
	}
}

func TestAccessHTTP_RequiresAuthentication(t *testing.T) {
	engine := accessEngine(&stubAccessUC{}, "", nil)
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/v1/access/requests/by-chip"},
		{http.MethodPost, "/v1/access/requests/by-tag"},
		{http.MethodGet, "/v1/pets/" + testPetID + "/access"},
		{http.MethodPost, "/v1/pets/" + testPetID + "/access/walkers"},
		{http.MethodPost, "/v1/access/" + testAccessID + "/approve"},
		{http.MethodDelete, "/v1/access/" + testAccessID},
	} {
		if w := doAccess(engine, tc.method, tc.path, ""); w.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s status=%d", tc.method, tc.path, w.Code)
		}
	}
}

func TestAccessHTTP_InviteRateLimitedPerOwner(t *testing.T) {
	limiter, err := ratelimit.NewMemory(ratelimit.Config{Scopes: ratelimit.AccessScopes(), MaxEntries: 100})
	if err != nil {
		t.Fatal(err)
	}
	uc := &stubAccessUC{}
	owner := accessEngine(uc, accessOwnerID, limiter)
	path := "/v1/pets/" + testPetID + "/access/walkers"
	limit := ratelimit.AccessScopes()[ports.AccessWalkerInviteLimit].Limit
	for i := 0; i < limit; i++ {
		if w := doAccess(owner, http.MethodPost, path, `{"email":"walter@example.com"}`); w.Code != http.StatusNoContent {
			t.Fatalf("invite %d status=%d body=%s", i, w.Code, w.Body.String())
		}
	}
	w := doAccess(owner, http.MethodPost, path, `{"email":"walter@example.com"}`)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" ||
		!strings.Contains(w.Header().Get("Content-Type"), "application/problem+json") {
		t.Fatalf("over limit status=%d retry=%q ct=%q", w.Code, w.Header().Get("Retry-After"), w.Header().Get("Content-Type"))
	}
	if len(uc.calls) != limit {
		t.Fatalf("service reached %d times, want %d", len(uc.calls), limit)
	}
	// The invite quota is per owner and separate from the chip quota.
	other := accessEngine(uc, accessStrangerID, limiter)
	if w := doAccess(other, http.MethodPost, path, `{"email":"walter@example.com"}`); w.Code != http.StatusNotFound {
		t.Fatalf("other owner status=%d, want 404 from the service (not 429)", w.Code)
	}
	if w := doAccess(owner, http.MethodPost, "/v1/access/requests/by-chip", `{"chip":"900123456789012"}`); w.Code != http.StatusAccepted {
		t.Fatalf("chip after invite quota status=%d", w.Code)
	}
}
