package services_test

import (
	"context"
	"testing"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

type profileMap map[string]domain.AccountType

func (p profileMap) GetProfile(_ context.Context, userID string) (domain.Profile, error) {
	kind, ok := p[userID]
	if !ok {
		kind = domain.AccountOwner
	}
	return domain.Profile{UserID: userID, AccountType: kind}, nil
}

func linkedMem(userID string) *memOIDC {
	mem := &memOIDC{
		principal: domain.ExternalPrincipal{
			Provider: "google", Issuer: "https://accounts.example.test", Subject: "sub-1",
			Email: "ada@example.com", EmailVerified: true,
		},
	}
	seedUser(mem, userID, "ada@example.com", "CorrectHorseBattery1", true)
	mem.identities = map[string]domain.ExternalIdentity{
		"https://accounts.example.test\x00sub-1": {
			ID: "https://accounts.example.test\x00sub-1", Provider: "google",
			Issuer: "https://accounts.example.test", Subject: "sub-1", UserID: userID,
		},
	}
	return mem
}

func TestOIDC_WalkerAndVetCannotLinkOrLogin(t *testing.T) {
	t.Parallel()
	for _, kind := range []domain.AccountType{domain.AccountVet, domain.AccountWalker} {
		t.Run(string(kind)+" login", func(t *testing.T) {
			// A link made before the account type applied (or by hand) still
			// cannot sign in: same answer as an unlinked identity.
			mem := linkedMem("user-1")
			svc := newService(t, mem).WithProfiles(profileMap{"user-1": kind})
			start, err := svc.StartLogin(context.Background(), "google", "https://app.example.com/auth/oidc")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.FinishCallback(context.Background(), "google", start.State, start.State, "code-1"); err != domain.ErrOIDCIdentityNotLinked {
				t.Fatalf("login err=%v, want ErrOIDCIdentityNotLinked", err)
			}
		})
		t.Run(string(kind)+" link", func(t *testing.T) {
			mem := linkedMem("user-1")
			mem.identities = nil
			svc := newService(t, mem).WithProfiles(profileMap{"user-1": kind})
			if _, err := svc.StartLink(context.Background(), "google", "user-1", "CorrectHorseBattery1", "https://app.example.com/auth/oidc"); err != domain.ErrOIDCIdentityNotLinked {
				t.Fatalf("start link err=%v, want ErrOIDCIdentityNotLinked", err)
			}
			if len(mem.identities) != 0 {
				t.Fatalf("identities=%v", mem.identities)
			}
		})
		t.Run(string(kind)+" grant", func(t *testing.T) {
			// The account type is checked again when the grant is exchanged.
			mem := linkedMem("user-1")
			profiles := profileMap{}
			svc := newService(t, mem).WithProfiles(profiles)
			start, err := svc.StartLogin(context.Background(), "google", "https://app.example.com/auth/oidc")
			if err != nil {
				t.Fatal(err)
			}
			cb, err := svc.FinishCallback(context.Background(), "google", start.State, start.State, "code-1")
			if err != nil {
				t.Fatal(err)
			}
			profiles["user-1"] = kind
			if _, _, err := svc.ExchangeGrant(context.Background(), grantFrom(cb.RedirectURL)); err != domain.ErrOIDCIdentityNotLinked {
				t.Fatalf("exchange err=%v, want ErrOIDCIdentityNotLinked", err)
			}
		})
	}
	t.Run("owner still links and logs in", func(t *testing.T) {
		mem := linkedMem("user-1")
		svc := newService(t, mem).WithProfiles(profileMap{})
		start, err := svc.StartLogin(context.Background(), "google", "https://app.example.com/auth/oidc")
		if err != nil {
			t.Fatal(err)
		}
		cb, err := svc.FinishCallback(context.Background(), "google", start.State, start.State, "code-1")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := svc.ExchangeGrant(context.Background(), grantFrom(cb.RedirectURL)); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.StartLink(context.Background(), "google", "user-1", "CorrectHorseBattery1", "https://app.example.com/auth/oidc"); err != nil {
			t.Fatal(err)
		}
	})
}
