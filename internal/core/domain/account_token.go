package domain

import (
	"errors"
	"time"
)

// AccountTokenPurpose is what a single-use account link is for. A token only
// works for the purpose it was issued for.
type AccountTokenPurpose string

const (
	TokenVerifyEmail   AccountTokenPurpose = "verify_email"
	TokenResetPassword AccountTokenPurpose = "reset_password"
)

// SignupState is the email verification state of a self-registered account.
// Accounts created any other way have none (the empty value).
type SignupState string

const (
	SignupPendingEmail SignupState = "pending_email"
	SignupVerified     SignupState = "verified"
)

// ErrAccountTokenInvalid is returned for an account token that is unknown,
// used, revoked, expired or issued for another purpose. All cases share one
// error (and one HTTP answer) so a link cannot be probed.
var ErrAccountTokenInvalid = errors.New("account token is invalid or expired")

// AccountToken is a consumed single-use account link.
type AccountToken struct {
	ID        string
	UserID    string
	Purpose   AccountTokenPurpose
	ExpiresAt time.Time
}
