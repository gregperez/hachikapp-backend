package core

import (
	"context"

	"github.com/WilsonSayago/authBase/v4/core"
	authBaseDomain "github.com/WilsonSayago/authBase/v4/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

type UserUseCase interface {
	core.GenericUseCase[domain.User]
	FindAll(ctx context.Context, request authBaseDomain.PageRequest) (authBaseDomain.Page[domain.User], error)
	FindByEmail(ctx context.Context, email string) (domain.User, error)
	Create(ctx context.Context, user domain.User) error
	// CreateWithProfile creates an owner or vet account. Only AccountType,
	// ProfessionalName and Clinic of profile are read; a vet is verified at creation.
	CreateWithProfile(ctx context.Context, user domain.User, profile domain.Profile) error
	// SetVerification verifies or unverifies a vet; any other account type is domain.ErrInvalidProfile.
	SetVerification(ctx context.Context, actorID, userID string, verified bool) error
	// ProfileOf returns the account profile (owner when the user has none).
	ProfileOf(ctx context.Context, userID string) (domain.Profile, error)
	FindById(ctx context.Context, id string) (domain.User, error)
	FindFullById(ctx context.Context, id string) (domain.User, error)
	UpdateOwnProfile(ctx context.Context, actorID, userID, name string) error
	AdminUpdateUser(ctx context.Context, userID, name, email string) error
	AssignRoles(ctx context.Context, actorID, userID string, roleIDs []string) error
	SetAdminFlag(ctx context.Context, actorID, userID string, isAdmin bool) error
	ChangePassword(ctx context.Context, userID, currentPassword, newPassword string) error
	SetActive(ctx context.Context, actorID, userID string, active bool) error
}
