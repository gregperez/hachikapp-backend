package services

import (
	"context"

	authBaseDomain "github.com/WilsonSayago/authBase/v4/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

const adminRoleName = "admin"

// AdminBootstrap creates the first administrator exactly once.
type AdminBootstrap struct {
	users     ports.UserPort
	passwords domain.PasswordBlocklist
	policy    ports.PasswordPolicy
}

func NewAdminBootstrap(users ports.UserPort, passwords ...domain.PasswordBlocklist) *AdminBootstrap {
	var passwordBlocklist domain.PasswordBlocklist
	if len(passwords) > 0 {
		passwordBlocklist = passwords[0]
	}
	return &AdminBootstrap{users: users, passwords: passwordBlocklist}
}

// WithPasswordPolicy sets where the minimum password length is read; nil
// (the default) uses domain.DefaultMinPasswordRunes.
func (b *AdminBootstrap) WithPasswordPolicy(policy ports.PasswordPolicy) *AdminBootstrap {
	b.policy = policy
	return b
}

// Run creates an administrator with the admin role. Fails if any admin exists.
// Persistence must serialize concurrent bootstraps (advisory lock inside SaveFirstAdmin).
func (b *AdminBootstrap) Run(ctx context.Context, name, email, password string) error {
	if name == "" || email == "" {
		return domain.ErrWeakPassword
	}
	if err := domain.ValidatePasswordMin(ctx, password, minPasswordRunes(ctx, b.policy), b.passwords, name, email); err != nil {
		return err
	}
	roleID, err := b.users.FindRoleIDByName(ctx, adminRoleName)
	if err != nil {
		return err
	}
	user := domain.WithPlainPassword(domain.User{
		UserGeneric: authBaseDomain.NewUserGeneric(
			"",
			name,
			email,
			[]authBaseDomain.Role{{Base: authBaseDomain.Base{Id: roleID, Active: true}}},
			true,
			true,
		),
	}, password)
	return b.users.SaveFirstAdmin(ctx, user)
}
