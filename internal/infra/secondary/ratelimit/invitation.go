package ratelimit

import (
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

// InvitationScopes returns the fixed per-IP quota of the anonymous walker
// invitation acceptance. A token has 256 random bits; the quota keeps password
// attempts and token probes cheap to absorb.
func InvitationScopes() map[ports.LoginLimitScope]ScopeConfig {
	return map[ports.LoginLimitScope]ScopeConfig{
		ports.InvitationAcceptLimit: {Limit: 10, Window: time.Hour},
	}
}
