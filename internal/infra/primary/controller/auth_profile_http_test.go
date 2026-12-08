package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	authBaseDomain "github.com/WilsonSayago/authBase/v4/core/domain"
	authBaseServices "github.com/WilsonSayago/authBase/v4/core/services"
	"github.com/WilsonSayago/authBase/v4/infra/secundary"
	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

// profileUsers answers ProfileOf and FindFullById from maps keyed by user id.
type profileUsers struct {
	core.UserUseCase
	profiles map[string]domain.Profile
	asked    []string
}

func (p *profileUsers) ProfileOf(_ context.Context, userID string) (domain.Profile, error) {
	p.asked = append(p.asked, userID)
	if prof, ok := p.profiles[userID]; ok {
		return prof, nil
	}
	return domain.Profile{UserID: userID, AccountType: domain.AccountOwner}, nil
}

func (p *profileUsers) FindFullById(_ context.Context, id string) (domain.User, error) {
	return domain.User{UserGeneric: authBaseDomain.NewUserGeneric(id, "N", id+"@ex.com", nil, false, true)}, nil
}

type loginBody struct {
	Data struct {
		AccessToken  string `json:"accessToken"`
		RefreshToken string `json:"refreshToken"`
		AccountType  string `json:"accountType"`
		Verified     *bool  `json:"verified"`
	} `json:"data"`
}

func TestLogin_ReturnsAccountType(t *testing.T) {
	gin.SetMode(gin.TestMode)
	jwtCfg := logoutJWT()
	identities := newMemIdentity()
	validate := secundary.NewValidationService()
	hash, err := validate.HashPassword("correct-horse-battery")
	if err != nil {
		t.Fatal(err)
	}
	identities.add(authBaseDomain.NewUserGeneric("owner-1", "Ana", "ana@ex.com", nil, false, true), "ana@ex.com", hash)
	identities.add(authBaseDomain.NewUserGeneric("vet-1", "Vera", "vera@ex.com", nil, false, true), "vera@ex.com", hash)
	identities.add(authBaseDomain.NewUserGeneric("vet-2", "Vito", "vito@ex.com", nil, false, true), "vito@ex.com", hash)
	identities.add(authBaseDomain.NewUserGeneric("walker-1", "Walter", "walter@ex.com", nil, false, true), "walter@ex.com", hash)
	authn, err := authBaseServices.NewAuthenticationService[authBaseDomain.UserGeneric](identities, identities, newMemRefresh(), validate, jwtCfg)
	if err != nil {
		t.Fatal(err)
	}
	tm, err := authBaseServices.NewTokenManager(jwtCfg)
	if err != nil {
		t.Fatal(err)
	}
	verifiedAt := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	users := &profileUsers{profiles: map[string]domain.Profile{
		"vet-1":    {UserID: "vet-1", AccountType: domain.AccountVet, VerifiedAt: &verifiedAt},
		"vet-2":    {UserID: "vet-2", AccountType: domain.AccountVet},
		"walker-1": {UserID: "walker-1", AccountType: domain.AccountWalker},
	}}
	engine := gin.New()
	NewAuthController(authn, nil, users, tm, engine, nil, nil, nil).RunController()

	cases := []struct {
		email, accountType string
		verified           bool
	}{
		{"ana@ex.com", "owner", false},
		{"vera@ex.com", "vet", true},
		{"vito@ex.com", "vet", false},
		{"walter@ex.com", "walker", false},
	}
	for _, tc := range cases {
		w := doPet(engine, http.MethodPost, "/v1/auth/login",
			`{"email":"`+tc.email+`","password":"correct-horse-battery"}`, "application/json")
		if w.Code != http.StatusOK {
			t.Fatalf("%s: code=%d body=%s", tc.email, w.Code, w.Body.String())
		}
		var body loginBody
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body.Data.AccessToken == "" || body.Data.RefreshToken == "" {
			t.Fatalf("%s: tokens missing: %s", tc.email, w.Body.String())
		}
		if body.Data.AccountType != tc.accountType || body.Data.Verified == nil || *body.Data.Verified != tc.verified {
			t.Fatalf("%s: body=%s, want accountType=%s verified=%v", tc.email, w.Body.String(), tc.accountType, tc.verified)
		}
	}
	// A failed login asks for no profile.
	before := len(users.asked)
	w := doPet(engine, http.MethodPost, "/v1/auth/login", `{"email":"ana@ex.com","password":"wrong-password-1"}`, "application/json")
	if w.Code != http.StatusUnauthorized || len(users.asked) != before {
		t.Fatalf("code=%d asked=%v", w.Code, users.asked)
	}
}

func TestMe_ReturnsAccountTypeAndVerified(t *testing.T) {
	gin.SetMode(gin.TestMode)
	verifiedAt := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	users := &profileUsers{profiles: map[string]domain.Profile{
		"vet-1":    {UserID: "vet-1", AccountType: domain.AccountVet, VerifiedAt: &verifiedAt},
		"walker-1": {UserID: "walker-1", AccountType: domain.AccountWalker},
	}}
	for id, want := range map[string]string{
		"vet-1":    `"accountType":"vet"`,
		"walker-1": `"accountType":"walker"`,
		"owner-1":  `"accountType":"owner"`,
	} {
		auth := permissionAuthz{user: domain.User{UserGeneric: authBaseDomain.NewUserGeneric(id, "N", id+"@ex.com", nil, false, true)}}
		engine := gin.New()
		NewUserController(auth, users, engine, nil).RunController()
		w := doPet(engine, http.MethodGet, "/v1/users/me", "", "")
		wantVerified := `"verified":false`
		if id == "vet-1" {
			wantVerified = `"verified":true`
		}
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) || !strings.Contains(w.Body.String(), wantVerified) {
			t.Fatalf("%s: code=%d body=%s", id, w.Code, w.Body.String())
		}
	}
}
