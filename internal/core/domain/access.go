package domain

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"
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
	// SignupState is set only for self-registered accounts.
	SignupState SignupState
}

// IsVerifiedVet reports whether the profile is a vet verified by an administrator.
func (p Profile) IsVerifiedVet() bool {
	return p.AccountType == AccountVet && p.VerifiedAt != nil
}

// Walker comment limits (spec 10.3): each comment holds at most
// MaxWalkerCommentLength characters and a walker leaves at most
// MaxWalkerCommentsPerDay per pet per day (Chile time). The owner sees the
// latest MaxWalkerCommentsListed comments of the last WalkerCommentWindow.
const (
	MaxWalkerCommentLength  = 500
	MaxWalkerCommentsPerDay = 20
	MaxWalkerCommentsListed = 50
	WalkerCommentWindow     = 30 * 24 * time.Hour
	// MaxWalkerNameLength mirrors pet_walker_comments.walker_name.
	MaxWalkerNameLength = 120
)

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

// SharedPetView is a pet as a vet or walker with active access sees it. Kind
// selects the field allowlist (access.Fields); Pet holds the whole record and
// must only be exposed through that allowlist.
type SharedPetView struct {
	Pet  Pet
	Kind AccountType
}

// NormalizeWalkerComment trims a comment and checks it holds 1 to
// MaxWalkerCommentLength characters. It returns a *PetValidationError on
// field "body" (code required or length).
func NormalizeWalkerComment(raw string) (string, error) {
	body := strings.TrimSpace(raw)
	switch n := utf8.RuneCountInString(body); {
	case n == 0:
		return "", &PetValidationError{Issues: []PetFieldIssue{{Field: "body", Code: "required"}}}
	case n > MaxWalkerCommentLength:
		return "", &PetValidationError{Issues: []PetFieldIssue{{Field: "body", Code: "length"}}}
	}
	return body, nil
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
