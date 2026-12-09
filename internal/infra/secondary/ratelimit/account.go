package ratelimit

import (
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

// AccountScopes returns the fixed quotas of public self-registration and
// password recovery: per client IP (signup, resend and forgot 5/hour, verify
// and reset 20/hour), per email (3/hour for signup, resend and forgot) and
// the 60 s cooldown between verification emails.
func AccountScopes() map[ports.LoginLimitScope]ScopeConfig {
	return map[ports.LoginLimitScope]ScopeConfig{
		ports.SignupIPLimit:        {Limit: 5, Window: time.Hour},
		ports.SignupEmailLimit:     {Limit: 3, Window: time.Hour},
		ports.ResendIPLimit:        {Limit: 5, Window: time.Hour},
		ports.ResendEmailLimit:     {Limit: 3, Window: time.Hour},
		ports.VerifyIPLimit:        {Limit: 20, Window: time.Hour},
		ports.VerifyResendCooldown: {Limit: 1, Window: time.Minute},
		ports.ForgotIPLimit:        {Limit: 5, Window: time.Hour},
		ports.ForgotEmailLimit:     {Limit: 3, Window: time.Hour},
		ports.ResetIPLimit:         {Limit: 20, Window: time.Hour},
	}
}
