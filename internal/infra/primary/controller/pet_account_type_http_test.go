package controller

import (
	"context"
	"net/http"
	"testing"

	authBaseDomain "github.com/WilsonSayago/authBase/v4/core/domain"
	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/core/services"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/httpapi"
)

// createOnlyPets is a PetPort that supports only what POST /v1/pets needs.
type createOnlyPets struct {
	ports.PetPort
	created int
}

func (p *createOnlyPets) CountByOwner(context.Context, string) (int, error) { return p.created, nil }

func (p *createOnlyPets) Create(_ context.Context, ownerID string, details domain.PetDetails) (domain.Pet, error) {
	p.created++
	return domain.Pet{ID: testPetID, OwnerID: ownerID, PetDetails: details, Version: 1}, nil
}

type accountTypeProfiles domain.AccountType

func (a accountTypeProfiles) GetProfile(_ context.Context, userID string) (domain.Profile, error) {
	return domain.Profile{UserID: userID, AccountType: domain.AccountType(a)}, nil
}

func TestPetCreateRejectsVetAndWalkerAccounts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		kind domain.AccountType
		want int
	}{
		{domain.AccountVet, http.StatusForbidden},
		{domain.AccountWalker, http.StatusForbidden},
		{domain.AccountOwner, http.StatusCreated},
	} {
		pets := &createOnlyPets{}
		uc := services.NewPetService(pets, &memPhotos{}).WithProfiles(accountTypeProfiles(tc.kind))
		auth := guardAuthz{user: domain.User{UserGeneric: authBaseDomain.NewUserGeneric("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "Ada", "ada@example.com", nil, true, false)}}
		engine := gin.New()
		NewPetController(auth, uc, engine, nil).RunController()
		w := doPet(engine, http.MethodPost, "/v1/pets", validPetJSON, "application/json")
		if w.Code != tc.want {
			t.Fatalf("%s: status=%d want %d body=%s", tc.kind, w.Code, tc.want, w.Body.String())
		}
		if tc.want == http.StatusForbidden {
			if problem := decodeProblem(t, w); problem.Code != httpapi.CodeForbidden {
				t.Fatalf("%s: problem=%+v", tc.kind, problem)
			}
			if pets.created != 0 {
				t.Fatalf("%s: a pet was created", tc.kind)
			}
		}
	}
}
