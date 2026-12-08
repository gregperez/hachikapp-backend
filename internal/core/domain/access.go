package domain

import (
	"errors"
	"time"
)

// AccessRequestCooldown is how long a vet must wait to request the same pet
// again after its owner rejected a request.
const AccessRequestCooldown = 30 * 24 * time.Hour

// AccountType is the kind of account a user holds. It never changes after signup.
type AccountType string

const (
	AccountOwner  AccountType = "owner"
	AccountVet    AccountType = "vet"
	AccountWalker AccountType = "walker"
)

// AccessStatus is the lifecycle state of a PetAccess row.
type AccessStatus string

const (
	AccessPending  AccessStatus = "pending"
	AccessActive   AccessStatus = "active"
	AccessRejected AccessStatus = "rejected"
	AccessRevoked  AccessStatus = "revoked"
)

// PetAccess grants a vet or walker a view over one pet.
type PetAccess struct {
	ID          string
	PetID       string
	UserID      string
	Kind        AccountType
	Status      AccessStatus
	RequestedAt time.Time
	DecidedAt   *time.Time
	RevokedAt   *time.Time
}

// Profile holds the professional data of a non-owner account.
type Profile struct {
	UserID           string
	AccountType      AccountType
	ProfessionalName string
	Clinic           string
	VerifiedAt       *time.Time
}

// IsVerifiedVet reports whether the profile is a vet verified by an administrator.
func (p Profile) IsVerifiedVet() bool {
	return p.AccountType == AccountVet && p.VerifiedAt != nil
}

// WalkerComment is a note a walker leaves on a pet's record. The walker name
// is stored with the comment so it survives account deletion.
type WalkerComment struct {
	ID         string
	PetID      string
	WalkerID   *string
	WalkerName string
	Body       string
	CreatedAt  time.Time
}

var (
	// ErrInvalidProfile is returned when an account type or its professional data is not acceptable (maps to HTTP 422).
	ErrInvalidProfile = errors.New("invalid account profile")

	// ErrAccessCooldown is returned when a vet re-requests a pet within 30 days of a rejection.
	ErrAccessCooldown = errors.New("access request cooldown active")

	// ErrEmailOtherAccountType is returned when an email already belongs to another account type.
	ErrEmailOtherAccountType = errors.New("email belongs to another account type")

	// ErrCommentLimit is returned when a walker exceeds the comment limit.
	ErrCommentLimit = errors.New("comment limit reached")

	// ErrVetNotVerified is returned when an account that is not a verified vet
	// asks for access to a pet (maps to HTTP 403).
	ErrVetNotVerified = errors.New("only verified vets can request access")

	// ErrVetSuspended is returned when an owner approves a pending request of a
	// vet whose verification was withdrawn (maps to HTTP 409).
	ErrVetSuspended = errors.New("vet is suspended")

	// ErrInvitationsUnavailable is returned when a walker invitation needs a new
	// account and no inviter is configured (maps to HTTP 503).
	ErrInvitationsUnavailable = errors.New("walker invitations are unavailable")
)

// AccessEntry is one row of a pet's "who has access" list as its owner sees
// it: the access plus the person's display data. For a vet, Name and Clinic
// come from the profile and Verified is false while the vet is suspended.
type AccessEntry struct {
	Access   PetAccess
	Name     string
	Clinic   string
	Verified bool
}

// NormalizeChipQuery strips the separators people type in a chip number and
// checks it has the format pets store (digits only, MinPetChipDigits to
// MaxPetChipDigits long).
func NormalizeChipQuery(raw string) (string, bool) {
	chip := stripChipSeparators(raw)
	if !isDigits(chip) || len(chip) < MinPetChipDigits || len(chip) > MaxPetChipDigits {
		return "", false
	}
	return chip, true
}
