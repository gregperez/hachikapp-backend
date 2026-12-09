package services

import (
	"context"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

// minPasswordRunes is the minimum password length in force for one password
// creation or change: the policy's live value, asked on every call, or
// domain.DefaultMinPasswordRunes when no policy is set.
func minPasswordRunes(ctx context.Context, policy ports.PasswordPolicy) int {
	if policy == nil {
		return domain.DefaultMinPasswordRunes
	}
	return policy.MinLength(ctx)
}
