package services

import (
	"context"
	"fmt"
	"strings"
	"time"

	authBaseDomain "github.com/WilsonSayago/authBase/v4/core/domain"
	authBasePorts "github.com/WilsonSayago/authBase/v4/core/port"
	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

type UserService struct {
	userRepository ports.UserPort
	validation     authBasePorts.ValidationPort
	audit          ports.PrivilegeAuditor
	passwords      domain.PasswordBlocklist
	policy         ports.PasswordPolicy
	access         ports.AccessPort
	invitations    ports.InvitationRevoker
	pendingSignups ports.PendingSignupClearer
	now            func() time.Time
}

func GetUserServiceInstance(
	userRepository ports.UserPort,
	validation authBasePorts.ValidationPort,
	audit ports.PrivilegeAuditor,
	passwords ...domain.PasswordBlocklist,
) core.UserUseCase {
	return NewUserService(userRepository, validation, audit, passwords...)
}

// NewUserService constructs a UserService without process-wide state.
func NewUserService(
	userRepository ports.UserPort,
	validation authBasePorts.ValidationPort,
	audit ports.PrivilegeAuditor,
	passwords ...domain.PasswordBlocklist,
) *UserService {
	if audit == nil {
		audit = ports.NoopAuditor{}
	}
	var passwordBlocklist domain.PasswordBlocklist
	if len(passwords) > 0 {
		passwordBlocklist = passwords[0]
	}
	return &UserService{
		userRepository: userRepository,
		validation:     validation,
		audit:          audit,
		passwords:      passwordBlocklist,
		now:            time.Now,
	}
}

// WithPasswordPolicy sets where the minimum password length is read, on
// every user creation and password change; nil (the default) uses
// domain.DefaultMinPasswordRunes.
func (s *UserService) WithPasswordPolicy(policy ports.PasswordPolicy) *UserService {
	s.policy = policy
	return s
}

// WithAccess enables account profiles (vet accounts and verification).
func (s *UserService) WithAccess(access ports.AccessPort) *UserService {
	s.access = access
	return s
}

// WithInvitations makes deactivating an account also revoke its unaccepted
// walker invitations, so the invitation cannot reactivate it.
func (s *UserService) WithInvitations(invitations ports.InvitationRevoker) *UserService {
	s.invitations = invitations
	return s
}

// WithPendingSignups makes deactivating an account also drop its pending
// self-registration (and revoke its open verify and reset links), so an old
// verification link can never activate an account an administrator turned
// off.
func (s *UserService) WithPendingSignups(pendingSignups ports.PendingSignupClearer) *UserService {
	s.pendingSignups = pendingSignups
	return s
}

func (s *UserService) FindByID(ctx context.Context, id string) (domain.User, error) {
	return s.userRepository.FindByID(ctx, id)
}

func (s *UserService) FindAll(ctx context.Context, request authBaseDomain.PageRequest) (authBaseDomain.Page[domain.User], error) {
	return s.userRepository.FindAll(ctx, request)
}

func (s *UserService) FindByEmail(ctx context.Context, email string) (domain.User, error) {
	return s.userRepository.FindByEmail(ctx, email)
}

func (s *UserService) FindFullById(ctx context.Context, id string) (domain.User, error) {
	return s.userRepository.FindFullById(ctx, id)
}

func (s *UserService) Create(ctx context.Context, user domain.User) error {
	return s.CreateWithProfile(ctx, user, domain.Profile{AccountType: domain.AccountOwner})
}

func (s *UserService) CreateWithProfile(ctx context.Context, user domain.User, profile domain.Profile) error {
	accountType := profile.AccountType
	if accountType == "" {
		accountType = domain.AccountOwner
	}
	name := strings.TrimSpace(profile.ProfessionalName)
	clinic := strings.TrimSpace(profile.Clinic)
	switch accountType {
	case domain.AccountOwner:
	case domain.AccountVet:
		if name == "" || clinic == "" || s.access == nil {
			return domain.ErrInvalidProfile
		}
	default:
		// Walkers join only by owner invitation, never through the admin path.
		return domain.ErrInvalidProfile
	}
	if err := domain.ValidatePasswordMin(
		ctx,
		user.PlainPassword(),
		minPasswordRunes(ctx, s.policy),
		s.passwords,
		user.GetName(),
		user.GetEmail(),
	); err != nil {
		return err
	}
	clean := domain.WithPlainPassword(domain.User{
		UserGeneric: authBaseDomain.NewUserGeneric(
			"",
			user.GetName(),
			user.GetEmail(),
			nil,
			false,
			true,
		),
	}, user.PlainPassword())
	if err := s.userRepository.Save(ctx, clean); err != nil {
		return err
	}
	if accountType != domain.AccountVet {
		return nil
	}
	// Save does not return the new id and the profile lives in another table, so
	// any failure from here on must not leave a usable owner account behind.
	created, err := s.userRepository.FindByEmail(ctx, user.GetEmail())
	if err == nil && created.GetId() == "" {
		err = domain.ErrNotFound
	}
	if err != nil {
		s.deactivateByEmail(ctx, user.GetEmail())
		return err
	}
	verifiedAt := s.now().UTC()
	if _, err := s.access.UpsertProfile(ctx, domain.Profile{
		UserID:           created.GetId(),
		AccountType:      domain.AccountVet,
		ProfessionalName: name,
		Clinic:           clinic,
		VerifiedAt:       &verifiedAt,
	}); err != nil {
		s.deactivateByEmail(ctx, user.GetEmail())
		return err
	}
	return nil
}

// deactivateByEmail is the compensating action of a half-created vet. UserPort
// has no delete, so the account is deactivated and its sessions revoked; it can
// no longer log in, and a retry with the same email answers a visible conflict.
// It is best effort: the caller returns the original error.
func (s *UserService) deactivateByEmail(ctx context.Context, email string) {
	ctx = context.WithoutCancel(ctx)
	created, err := s.userRepository.FindByEmail(ctx, email)
	if err != nil || created.GetId() == "" {
		return
	}
	_ = s.userRepository.DeactivateAndRevokeSessions(ctx, created.GetId())
}

// rejectNonOwner keeps administrative privileges away from vet and walker accounts.
func (s *UserService) rejectNonOwner(ctx context.Context, userID string) error {
	profile, err := s.ProfileOf(ctx, userID)
	if err != nil {
		return err
	}
	if profile.AccountType != domain.AccountOwner {
		return domain.ErrInvalidProfile
	}
	return nil
}

func (s *UserService) ProfileOf(ctx context.Context, userID string) (domain.Profile, error) {
	if s.access == nil {
		return domain.Profile{UserID: userID, AccountType: domain.AccountOwner}, nil
	}
	return s.access.GetProfile(ctx, userID)
}

func (s *UserService) SetVerification(ctx context.Context, actorID, userID string, verified bool) error {
	if s.access == nil {
		return domain.ErrInvalidProfile
	}
	if _, err := s.userRepository.FindById(ctx, userID); err != nil {
		return err
	}
	// Read-modify-write: UpsertProfile overwrites every column, so only
	// VerifiedAt may differ from what is stored.
	profile, err := s.access.GetProfile(ctx, userID)
	if err != nil {
		return err
	}
	if profile.AccountType != domain.AccountVet {
		return domain.ErrInvalidProfile
	}
	switch {
	case verified && profile.VerifiedAt == nil:
		now := s.now().UTC()
		profile.VerifiedAt = &now
	case !verified:
		profile.VerifiedAt = nil
	default:
		return nil
	}
	if _, err = s.access.UpsertProfile(ctx, profile); err != nil {
		return err
	}
	flag := verified
	s.audit.PrivilegeChange(ctx, "set_verification", actorID, userID, nil, &flag)
	return nil
}

func (s *UserService) FindById(ctx context.Context, id string) (domain.User, error) {
	return s.userRepository.FindById(ctx, id)
}

func (s *UserService) UpdateOwnProfile(ctx context.Context, actorID, userID, name string) error {
	if actorID == "" || userID == "" || actorID != userID {
		return domain.ErrForbidden
	}
	existing, err := s.userRepository.FindFullById(ctx, userID)
	if err != nil {
		return err
	}
	updated := domain.User{
		UserGeneric: authBaseDomain.NewUserGeneric(
			existing.GetId(),
			name,
			existing.GetEmail(),
			existing.GetRole(),
			existing.GetIsAdmin(),
			existing.GetActive(),
		),
	}
	return s.userRepository.Update(ctx, updated)
}

func (s *UserService) AdminUpdateUser(ctx context.Context, userID, name, email string) error {
	existing, err := s.userRepository.FindFullById(ctx, userID)
	if err != nil {
		return err
	}
	updated := domain.User{
		UserGeneric: authBaseDomain.NewUserGeneric(
			existing.GetId(),
			name,
			email,
			existing.GetRole(),
			existing.GetIsAdmin(),
			existing.GetActive(),
		),
	}
	return s.userRepository.Update(ctx, updated)
}

func (s *UserService) AssignRoles(ctx context.Context, actorID, userID string, roleIDs []string) error {
	if len(roleIDs) == 0 {
		return fmt.Errorf("errors.users.roles-required")
	}
	existing, err := s.userRepository.FindFullById(ctx, userID)
	if err != nil {
		return err
	}
	if err := s.rejectNonOwner(ctx, userID); err != nil {
		return err
	}
	roles := make([]authBaseDomain.Role, 0, len(roleIDs))
	for _, id := range roleIDs {
		roles = append(roles, authBaseDomain.Role{Base: authBaseDomain.Base{Id: id, Active: true}})
	}
	updated := domain.User{
		UserGeneric: authBaseDomain.NewUserGeneric(
			existing.GetId(),
			existing.GetName(),
			existing.GetEmail(),
			roles,
			existing.GetIsAdmin(),
			existing.GetActive(),
		),
	}
	if err := s.userRepository.Update(ctx, updated); err != nil {
		return err
	}
	s.audit.PrivilegeChange(ctx, "assign_roles", actorID, userID, roleIDs, nil)
	return nil
}

func (s *UserService) SetAdminFlag(ctx context.Context, actorID, userID string, isAdmin bool) error {
	existing, err := s.userRepository.FindFullById(ctx, userID)
	if err != nil {
		return err
	}
	if err := s.rejectNonOwner(ctx, userID); err != nil {
		return err
	}
	if existing.GetIsAdmin() == isAdmin {
		return nil
	}
	if existing.GetIsAdmin() && !isAdmin {
		if err := s.userRepository.DemoteAdminIfNotLast(ctx, userID); err != nil {
			return err
		}
		flag := false
		s.audit.PrivilegeChange(ctx, "set_admin_flag", actorID, userID, nil, &flag)
		return nil
	}
	updated := domain.User{
		UserGeneric: authBaseDomain.NewUserGeneric(
			existing.GetId(),
			existing.GetName(),
			existing.GetEmail(),
			existing.GetRole(),
			true,
			existing.GetActive(),
		),
	}
	if err := s.userRepository.Update(ctx, updated); err != nil {
		return err
	}
	flag := true
	s.audit.PrivilegeChange(ctx, "set_admin_flag", actorID, userID, nil, &flag)
	return nil
}

func (s *UserService) ChangePassword(ctx context.Context, userID, currentPassword, newPassword string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	existing, err := s.userRepository.FindFullById(ctx, userID)
	if err != nil {
		return err
	}
	if err := domain.ValidatePasswordMin(
		ctx,
		newPassword,
		minPasswordRunes(ctx, s.policy),
		s.passwords,
		existing.GetName(),
		existing.GetEmail(),
	); err != nil {
		return err
	}
	cred, err := s.userRepository.FindCredentialsByUsername(ctx, existing.GetEmail())
	if err != nil {
		return err
	}
	if s.validation == nil || !s.validation.CheckPassword(cred.PasswordHash, currentPassword) {
		return domain.ErrForbidden
	}
	hash, err := s.validation.HashPassword(newPassword)
	if err != nil {
		return fmt.Errorf("errors.users.hash-password")
	}
	return s.userRepository.UpdatePasswordAndRevokeSessions(ctx, userID, hash)
}

func (s *UserService) SetActive(ctx context.Context, actorID, userID string, active bool) error {
	existing, err := s.userRepository.FindFullById(ctx, userID)
	if err != nil {
		return err
	}
	if !active && (s.invitations != nil || s.pendingSignups != nil) {
		// Revoke first, even when the account is already inactive (an invited
		// walker who never accepted, a self-registered account pending its
		// email): if this fails nothing is deactivated, and neither a pending
		// invitation nor a verification link can turn the account back on
		// afterwards.
		if s.pendingSignups != nil {
			if err := s.pendingSignups.ClearPendingSignup(ctx, userID); err != nil {
				return fmt.Errorf("clear pending signup: %w", err)
			}
		}
		if s.invitations != nil {
			if err := s.invitations.RevokeOpen(ctx, userID, s.now().UTC()); err != nil {
				return fmt.Errorf("revoke invitations: %w", err)
			}
		}
		// Read again: an invitation accepted or an email verified just before
		// the revoke may have activated the account since the first read.
		if existing, err = s.userRepository.FindFullById(ctx, userID); err != nil {
			return err
		}
	}
	if existing.GetActive() == active {
		return nil
	}
	if existing.GetIsAdmin() && existing.GetActive() && !active {
		if err := s.userRepository.DeactivateAdminAndRevokeSessions(ctx, userID); err != nil {
			return err
		}
		s.audit.PrivilegeChange(ctx, "set_active", actorID, userID, nil, nil)
		return nil
	}
	if !active {
		if err := s.userRepository.DeactivateAndRevokeSessions(ctx, userID); err != nil {
			return err
		}
		s.audit.PrivilegeChange(ctx, "set_active", actorID, userID, nil, nil)
		return nil
	}
	if err := s.userRepository.SetActive(ctx, userID, active); err != nil {
		return err
	}
	s.audit.PrivilegeChange(ctx, "set_active", actorID, userID, nil, nil)
	return nil
}
