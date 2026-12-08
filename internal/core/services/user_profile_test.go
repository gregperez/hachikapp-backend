package services_test

import (
	"context"
	"errors"
	"testing"
	"time"

	authBaseDomain "github.com/WilsonSayago/authBase/v4/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/core/services"
)

// memAccess keeps profiles in memory; the embedded port panics on any other use.
type memAccess struct {
	ports.AccessPort
	profiles  map[string]domain.Profile
	upserts   int
	upsertErr error
}

func newMemAccess() *memAccess { return &memAccess{profiles: map[string]domain.Profile{}} }

func (m *memAccess) GetProfile(_ context.Context, userID string) (domain.Profile, error) {
	if p, ok := m.profiles[userID]; ok {
		return p, nil
	}
	return domain.Profile{UserID: userID, AccountType: domain.AccountOwner}, nil
}

func (m *memAccess) UpsertProfile(_ context.Context, p domain.Profile) (domain.Profile, error) {
	if m.upsertErr != nil {
		return domain.Profile{}, m.upsertErr
	}
	m.upserts++
	m.profiles[p.UserID] = p
	return p, nil
}

func newProfileService() (*services.UserService, *memUsers, *memAccess) {
	repo := newMemUsers()
	access := newMemAccess()
	svc := services.NewUserService(repo, nil, nil).WithAccess(access)
	return svc, repo, access
}

func newVetUser() domain.User {
	return domain.WithPlainPassword(domain.User{
		UserGeneric: authBaseDomain.NewUserGeneric("", "Vera", "vera@ex.com", nil, false, true),
	}, "CorrectHorseBattery1")
}

func vetProfile() domain.Profile {
	return domain.Profile{AccountType: domain.AccountVet, ProfessionalName: "Dra. Vera Soto", Clinic: "Clinica Sur"}
}

func TestCreateUser_VetGetsProfileAndVerified(t *testing.T) {
	t.Parallel()
	svc, repo, access := newProfileService()
	before := time.Now()
	if err := svc.CreateWithProfile(context.Background(), newVetUser(), vetProfile()); err != nil {
		t.Fatalf("CreateWithProfile: %v", err)
	}
	if len(repo.saved) != 1 {
		t.Fatalf("saved=%d", len(repo.saved))
	}
	if got := repo.saved[0]; len(got.GetRole()) != 0 || got.GetIsAdmin() {
		t.Fatalf("vet must have no roles and no admin flag: %+v", got)
	}
	p := access.profiles["new-id"]
	if p.AccountType != domain.AccountVet || p.ProfessionalName != "Dra. Vera Soto" || p.Clinic != "Clinica Sur" {
		t.Fatalf("profile=%+v", p)
	}
	if p.VerifiedAt == nil || p.VerifiedAt.Before(before.Add(-time.Second)) {
		t.Fatalf("vet created by an admin must be verified now, got %v", p.VerifiedAt)
	}
	if !p.IsVerifiedVet() {
		t.Fatal("IsVerifiedVet must be true")
	}
}

func TestCreateUser_VetRequiresNameAndClinic(t *testing.T) {
	t.Parallel()
	cases := map[string]domain.Profile{
		"no name":       {AccountType: domain.AccountVet, Clinic: "Clinica Sur"},
		"no clinic":     {AccountType: domain.AccountVet, ProfessionalName: "Dra. Vera"},
		"blank strings": {AccountType: domain.AccountVet, ProfessionalName: "  ", Clinic: " "},
	}
	for name, profile := range cases {
		t.Run(name, func(t *testing.T) {
			svc, repo, access := newProfileService()
			err := svc.CreateWithProfile(context.Background(), newVetUser(), profile)
			if !errors.Is(err, domain.ErrInvalidProfile) {
				t.Fatalf("err=%v", err)
			}
			if len(repo.saved) != 0 || access.upserts != 0 {
				t.Fatal("nothing may be persisted when the profile is invalid")
			}
		})
	}
}

func TestCreateUser_WalkerTypeRejectedFromAdmin(t *testing.T) {
	t.Parallel()
	svc, repo, access := newProfileService()
	err := svc.CreateWithProfile(context.Background(), newVetUser(), domain.Profile{
		AccountType: domain.AccountWalker, ProfessionalName: "Pablo", Clinic: "x",
	})
	if !errors.Is(err, domain.ErrInvalidProfile) {
		t.Fatalf("err=%v", err)
	}
	if len(repo.saved) != 0 || access.upserts != 0 {
		t.Fatal("nothing may be persisted for a walker")
	}
}

func TestCreateUser_OwnerHasNoProfileRow(t *testing.T) {
	t.Parallel()
	svc, repo, access := newProfileService()
	if err := svc.CreateWithProfile(context.Background(), newVetUser(), domain.Profile{AccountType: domain.AccountOwner}); err != nil {
		t.Fatal(err)
	}
	if len(repo.saved) != 1 || access.upserts != 0 {
		t.Fatalf("saved=%d upserts=%d", len(repo.saved), access.upserts)
	}
}

func TestSetVerification_TogglesVetOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, repo, access := newProfileService()
	repo.put(domain.User{UserGeneric: authBaseDomain.NewUserGeneric("vet-1", "Vera", "v@ex.com", nil, false, true)})
	repo.put(domain.User{UserGeneric: authBaseDomain.NewUserGeneric("owner-1", "Olga", "o@ex.com", nil, false, true)})
	access.profiles["vet-1"] = domain.Profile{
		UserID: "vet-1", AccountType: domain.AccountVet, ProfessionalName: "Dra. Vera", Clinic: "Sur",
	}

	if err := svc.SetVerification(ctx, "admin", "vet-1", true); err != nil {
		t.Fatalf("verify: %v", err)
	}
	p := access.profiles["vet-1"]
	if p.VerifiedAt == nil || p.ProfessionalName != "Dra. Vera" || p.Clinic != "Sur" || p.AccountType != domain.AccountVet {
		t.Fatalf("verify must only set VerifiedAt: %+v", p)
	}
	if err := svc.SetVerification(ctx, "admin", "vet-1", false); err != nil {
		t.Fatalf("unverify: %v", err)
	}
	p = access.profiles["vet-1"]
	if p.VerifiedAt != nil || p.ProfessionalName != "Dra. Vera" || p.AccountType != domain.AccountVet {
		t.Fatalf("unverify must only clear VerifiedAt: %+v", p)
	}

	if err := svc.SetVerification(ctx, "admin", "owner-1", true); !errors.Is(err, domain.ErrInvalidProfile) {
		t.Fatalf("owner err=%v", err)
	}
	if _, ok := access.profiles["owner-1"]; ok {
		t.Fatal("verifying an owner must not create a profile row")
	}
	if err := svc.SetVerification(ctx, "admin", "missing", true); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing err=%v", err)
	}
}

func TestSetVerification_AlreadyVerifiedKeepsOriginalDate(t *testing.T) {
	t.Parallel()
	svc, repo, access := newProfileService()
	repo.put(domain.User{UserGeneric: authBaseDomain.NewUserGeneric("vet-1", "Vera", "v@ex.com", nil, false, true)})
	first := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	access.profiles["vet-1"] = domain.Profile{UserID: "vet-1", AccountType: domain.AccountVet, VerifiedAt: &first}
	if err := svc.SetVerification(context.Background(), "admin", "vet-1", true); err != nil {
		t.Fatal(err)
	}
	if got := access.profiles["vet-1"].VerifiedAt; got == nil || !got.Equal(first) || access.upserts != 0 {
		t.Fatalf("verifiedAt=%v upserts=%d", got, access.upserts)
	}
}

func TestCreateUser_UpsertFailureLeavesNoUsableAccount(t *testing.T) {
	t.Parallel()
	svc, repo, access := newProfileService()
	boom := errors.New("profile store down")
	access.upsertErr = boom
	err := svc.CreateWithProfile(context.Background(), newVetUser(), vetProfile())
	if !errors.Is(err, boom) {
		t.Fatalf("err=%v", err)
	}
	if len(repo.revoked) != 1 || repo.revoked[0] != "new-id" {
		t.Fatalf("created account must be deactivated, revoked=%v", repo.revoked)
	}
	if u, _ := repo.FindById(context.Background(), "new-id"); u.GetActive() {
		t.Fatal("account must not stay active")
	}
}

func TestSetVerification_AuditsOnlyRealChanges(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := newMemUsers()
	access := newMemAccess()
	audit := &memAudit{}
	svc := services.NewUserService(repo, nil, audit).WithAccess(access)
	repo.put(domain.User{UserGeneric: authBaseDomain.NewUserGeneric("vet-1", "Vera", "v@ex.com", nil, false, true)})
	access.profiles["vet-1"] = domain.Profile{UserID: "vet-1", AccountType: domain.AccountVet}

	if err := svc.SetVerification(ctx, "admin-1", "vet-1", true); err != nil {
		t.Fatal(err)
	}
	if len(audit.logs) != 1 || audit.logs[0] != "set_verification:admin-1:vet-1" {
		t.Fatalf("audit=%v", audit.logs)
	}
	if err := svc.SetVerification(ctx, "admin-1", "vet-1", true); err != nil {
		t.Fatal(err)
	}
	if len(audit.logs) != 1 {
		t.Fatalf("no-op must not audit: %v", audit.logs)
	}
	if err := svc.SetVerification(ctx, "admin-1", "vet-1", false); err != nil {
		t.Fatal(err)
	}
	if len(audit.logs) != 2 {
		t.Fatalf("unverify must audit: %v", audit.logs)
	}
}

func TestPrivilegesRejectedForVetAndWalker(t *testing.T) {
	t.Parallel()
	for _, kind := range []domain.AccountType{domain.AccountVet, domain.AccountWalker} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := context.Background()
			repo := newMemUsers()
			access := newMemAccess()
			svc := services.NewUserService(repo, nil, nil).WithAccess(access)
			repo.put(domain.User{UserGeneric: authBaseDomain.NewUserGeneric("u1", "X", "x@ex.com", nil, false, true)})
			access.profiles["u1"] = domain.Profile{UserID: "u1", AccountType: kind}
			if err := svc.AssignRoles(ctx, "admin", "u1", []string{"r1"}); !errors.Is(err, domain.ErrInvalidProfile) {
				t.Fatalf("AssignRoles err=%v", err)
			}
			if err := svc.SetAdminFlag(ctx, "admin", "u1", true); !errors.Is(err, domain.ErrInvalidProfile) {
				t.Fatalf("SetAdminFlag err=%v", err)
			}
			if got, _ := repo.FindById(ctx, "u1"); got.GetIsAdmin() || len(got.GetRole()) != 0 {
				t.Fatalf("privileges leaked: %+v", got)
			}
		})
	}
}

func TestPrivilegesStillWorkForOwner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := newMemUsers()
	svc := services.NewUserService(repo, nil, nil).WithAccess(newMemAccess())
	repo.put(domain.User{UserGeneric: authBaseDomain.NewUserGeneric("u1", "X", "x@ex.com", nil, false, true)})
	if err := svc.AssignRoles(ctx, "admin", "u1", []string{"r1"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetAdminFlag(ctx, "admin", "u1", true); err != nil {
		t.Fatal(err)
	}
}
