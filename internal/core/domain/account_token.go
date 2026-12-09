package domain

import (
	"errors"
	"io"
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

// VerifyEmailTTL is how long an email verification link can be used.
const VerifyEmailTTL = 24 * time.Hour

// PendingSignupMaxAge is how long a self-registered account waits for its
// email verification before a new signup for the same email recreates it
// from scratch.
const PendingSignupMaxAge = 7 * 24 * time.Hour

// ResetPasswordTTL is how long a password reset link can be used.
const ResetPasswordTTL = time.Hour

// ErrEmailNotVerified is the answer to a login with the right password for a
// self-registered account whose email is not verified yet.
var ErrEmailNotVerified = errors.New("email not verified")

// Limits of the self-registration fields, as the API validates them.
const (
	MaxSignupFieldRunes = 120
	MaxEmailBytes       = 254
)

// NewAccountToken returns a new account link token: 256 random bits from r
// as unpadded base64url, like an invitation token.
func NewAccountToken(r io.Reader) (string, error) {
	return NewInvitationToken(r)
}

// AccountTokenHash is the stored form of an account token: the hex SHA-256
// of the token as sent in the link.
func AccountTokenHash(token string) string {
	return InvitationTokenHash(token)
}

// ValidAccountTokenFormat reports whether token can be a token made by
// NewAccountToken, so malformed input never reaches the database.
func ValidAccountTokenFormat(token string) bool {
	return ValidInvitationTokenFormat(token)
}
