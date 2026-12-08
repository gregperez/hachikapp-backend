package ratelimit

import (
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

// AccessScopes returns the fixed per-account quotas of the pet access routes.
// Chip lookups are keyed by the vet's account id: a chip request reaches every
// pet with that number, so the quota bounds chip enumeration. Walker
// invitations are keyed by the owner's account id and bound email enumeration.
func AccessScopes() map[ports.LoginLimitScope]ScopeConfig {
	return map[ports.LoginLimitScope]ScopeConfig{
		ports.AccessChipLookupLimit:   {Limit: 10, Window: time.Hour},
		ports.AccessWalkerInviteLimit: {Limit: 20, Window: time.Hour},
	}
}
