package ports

import (
	"context"
	"time"
)

// LoginLimitScope identifies an independently configured authentication quota.
type LoginLimitScope string

const (
	LoginLimitAccount  LoginLimitScope = "login_account"
	LoginLimitOrigin   LoginLimitScope = "login_origin"
	RefreshLimitFamily LoginLimitScope = "refresh_family"

	// PublicTagViewLimit caps anonymous profile and photo views per client IP.
	PublicTagViewLimit LoginLimitScope = "public_tag_view"
	// PublicTagScanLimit caps anonymous scan registrations per client IP.
	PublicTagScanLimit LoginLimitScope = "public_tag_scan"
	// PublicTagMessageLimit caps anonymous messages per client IP and tag.
	PublicTagMessageLimit LoginLimitScope = "public_tag_message"
	// PublicTagContactLimit caps anonymous contact reveals per client IP and tag.
	PublicTagContactLimit LoginLimitScope = "public_tag_contact"
	// PublicTagLocationLimit caps anonymous location shares per client IP.
	PublicTagLocationLimit LoginLimitScope = "public_tag_location"

	// AccessChipLookupLimit caps chip-based access requests per vet account.
	AccessChipLookupLimit LoginLimitScope = "access_chip_lookup"
	// AccessWalkerInviteLimit caps walker invitations per owner account, so the
	// distinct answers for other account types cannot be used to enumerate emails.
	AccessWalkerInviteLimit LoginLimitScope = "access_walker_invite"

	// InvitationAcceptLimit caps anonymous walker invitation acceptances per
	// client IP, so invitation tokens cannot be guessed at speed.
	InvitationAcceptLimit LoginLimitScope = "invitation_accept"

	// Public self-registration. IP scopes are keyed by a hash of the client
	// IP and answer 429 when exceeded; email scopes are keyed by a hash of the
	// lower-cased email and are silent (same answer, nothing sent), so a third
	// party can neither block a victim nor learn whether the email exists.
	SignupIPLimit    LoginLimitScope = "signup_ip"
	SignupEmailLimit LoginLimitScope = "signup_email"
	ResendIPLimit    LoginLimitScope = "resend_verification_ip"
	ResendEmailLimit LoginLimitScope = "resend_verification_email"
	VerifyIPLimit    LoginLimitScope = "verify_email_ip"
	// VerifyResendCooldown spaces the verification emails of one email
	// address (sent by signup or resend-verification).
	VerifyResendCooldown LoginLimitScope = "verify_resend_cooldown"
	// Password recovery, with the same rules as the scopes above.
	ForgotIPLimit    LoginLimitScope = "forgot_password_ip"
	ForgotEmailLimit LoginLimitScope = "forgot_password_email"
	ResetIPLimit     LoginLimitScope = "reset_password_ip"
)

// LoginLimitResult reports whether a request may proceed.
type LoginLimitResult struct {
	Allowed    bool
	RetryAfter time.Duration
}

// LoginLimiter protects authentication work using opaque, pre-hashed keys.
type LoginLimiter interface {
	Allow(ctx context.Context, scope LoginLimitScope, key string) (LoginLimitResult, error)
	Reset(ctx context.Context, scope LoginLimitScope, key string) error
}
