package controller

import (
	"context"
	"net/http"
	"strings"
	"testing"

	authBaseDomain "github.com/WilsonSayago/authBase/v4/core/domain"
	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/authz"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/httpapi"
)

// stubUserUC records the calls of the admin user routes under test.
type stubUserUC struct {
	core.UserUseCase
	err      error
	created  domain.Profile
	creates  int
	verified *bool
	verifyID string
	profile  domain.Profile
}

func (s *stubUserUC) CreateWithProfile(_ context.Context, _ domain.User, p domain.Profile) error {
	s.creates++
	s.created = p
	return s.err
}

func (s *stubUserUC) SetVerification(_ context.Context, _, userID string, verified bool) error {
	s.verifyID = userID
	s.verified = &verified
	return s.err
}

func (s *stubUserUC) ProfileOf(context.Context, string) (domain.Profile, error) {
	return s.profile, nil
}

func (s *stubUserUC) FindById(_ context.Context, id string) (domain.User, error) {
	return domain.User{UserGeneric: authBaseDomain.NewUserGeneric(id, "Vera", "v@ex.com", nil, false, true)}, nil
}

func adminUserEngine(uc *stubUserUC, granted ...string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	auth := permissionAuthz{
		user:    domain.User{UserGeneric: authBaseDomain.NewUserGeneric(publicTestOwnerID, "Ada", "ada@example.com", nil, true, false)},
		granted: map[string]bool{},
	}
	for _, g := range granted {
		auth.granted[g] = true
	}
	engine := gin.New()
	engine.Use(httpapi.LimitRequestBody(httpapi.DefaultMaxBodyBytes, nil))
	NewUserController(auth, uc, engine, nil).RunController()
	return engine
}

var (
	usersCreate = authz.EntityUsers + ":" + string(authz.Create)
	usersUpdate = authz.EntityUsers + ":" + string(authz.Update)
	usersRead   = authz.EntityUsers + ":" + string(authz.Read)
)

func TestSetVerificationRequiresUsersUpdate(t *testing.T) {
	uc := &stubUserUC{}
	w := doPet(adminUserEngine(uc, usersRead, usersCreate), http.MethodPut, "/v1/users/vet-1/verification", `{"verified":true}`, "application/json")
	if w.Code != http.StatusForbidden || uc.verified != nil {
		t.Fatalf("code=%d called=%v", w.Code, uc.verified != nil)
	}
}

func TestSetVerificationPassesFlag(t *testing.T) {
	uc := &stubUserUC{}
	w := doPet(adminUserEngine(uc, usersUpdate), http.MethodPut, "/v1/users/vet-1/verification", `{"verified":false}`, "application/json")
	if w.Code != http.StatusOK || uc.verified == nil || *uc.verified || uc.verifyID != "vet-1" {
		t.Fatalf("code=%d body=%s", w.Code, w.Body.String())
	}
	w = doPet(adminUserEngine(&stubUserUC{}, usersUpdate), http.MethodPut, "/v1/users/vet-1/verification", `{}`, "application/json")
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing flag: code=%d", w.Code)
	}
}

func TestSetVerificationNonVetIs422(t *testing.T) {
	uc := &stubUserUC{err: domain.ErrInvalidProfile}
	w := doPet(adminUserEngine(uc, usersUpdate), http.MethodPut, "/v1/users/o-1/verification", `{"verified":true}`, "application/json")
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("code=%d", w.Code)
	}
}

func TestCreateUserAcceptsVetFields(t *testing.T) {
	uc := &stubUserUC{}
	body := `{"name":"Vera","email":"v@ex.com","password":"CorrectHorseBattery1","accountType":"vet","professionalName":"Dra. Vera","clinic":"Sur"}`
	w := doPet(adminUserEngine(uc, usersCreate), http.MethodPost, "/v1/users/", body, "application/json")
	if w.Code != http.StatusCreated {
		t.Fatalf("code=%d body=%s", w.Code, w.Body.String())
	}
	if uc.created.AccountType != domain.AccountVet || uc.created.ProfessionalName != "Dra. Vera" || uc.created.Clinic != "Sur" {
		t.Fatalf("profile=%+v", uc.created)
	}
	if uc.created.VerifiedAt != nil {
		t.Fatal("verified must never come from the payload")
	}
}

func TestCreateUserRejectsBadAccountFields(t *testing.T) {
	cases := map[string]string{
		"walker":        `"accountType":"walker"`,
		"unknown":       `"accountType":"admin"`,
		"vet no name":   `"accountType":"vet","clinic":"Sur"`,
		"vet no clinic": `"accountType":"vet","professionalName":"Dra. Vera"`,
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			uc := &stubUserUC{}
			body := `{"name":"Vera","email":"v@ex.com","password":"CorrectHorseBattery1",` + extra + `}`
			w := doPet(adminUserEngine(uc, usersCreate), http.MethodPost, "/v1/users/", body, "application/json")
			if w.Code != http.StatusUnprocessableEntity || uc.creates != 0 {
				t.Fatalf("code=%d creates=%d body=%s", w.Code, uc.creates, w.Body.String())
			}
		})
	}
}

func TestGetUserReturnsAccountTypeAndVerified(t *testing.T) {
	uc := &stubUserUC{profile: domain.Profile{AccountType: domain.AccountVet}}
	w := doPet(adminUserEngine(uc, usersRead), http.MethodGet, "/v1/users/vet-1", "", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"accountType":"vet"`) || !strings.Contains(w.Body.String(), `"verified":false`) {
		t.Fatalf("code=%d body=%s", w.Code, w.Body.String())
	}
}
