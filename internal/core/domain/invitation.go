package domain

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"time"
)

// InvitationTTL is how long a walker invitation link can be used.
const InvitationTTL = 7 * 24 * time.Hour

const invitationTokenBytes = 32

// ErrInvitationInvalid is returned for an invitation token that is unknown,
// expired or already used. The three cases share one error (and one HTTP
// answer) so a link cannot be probed.
var ErrInvitationInvalid = errors.New("invitation is invalid or expired")

// ErrInvitedAccountDisabled is returned when an owner invites the email of a
// walker account an administrator deactivated (maps to HTTP 409). No new
// invitation is issued for it.
var ErrInvitedAccountDisabled = errors.New("walker account is deactivated")

// Invitation is a pending walker invitation as the acceptance flow sees it:
// the invited account and the data the password policy checks against.
type Invitation struct {
	UserID string
	Name   string
	Email  string
}

// NewInvitationToken returns 32 random bytes from r as unpadded base64url.
func NewInvitationToken(r io.Reader) (string, error) {
	buf := make([]byte, invitationTokenBytes)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// InvitationTokenHash is the stored form of an invitation token: the hex
// SHA-256 of the token as sent in the link.
func InvitationTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// ValidInvitationTokenFormat reports whether token can be a token made by
// NewInvitationToken, so malformed input never reaches the database.
func ValidInvitationTokenFormat(token string) bool {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	return err == nil && len(raw) == invitationTokenBytes
}

// InvitedWalkerName is the account name given to a walker created by an
// invitation: the local part of the email, until the walker changes it.
func InvitedWalkerName(email string) string {
	local, _, _ := strings.Cut(email, "@")
	if local = strings.TrimSpace(local); local != "" {
		return local
	}
	return email
}
