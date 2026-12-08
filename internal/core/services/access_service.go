package services

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

// maxChipMatches caps how many pets one chip request acts on. Chips are unique
// per account, so more than a handful of owners sharing one is already abuse.
const maxChipMatches = 20

const maxEmailLen = 254

// AccessService implements the pet access use cases: vet requests, walker
// invitations and the owner's review. Every pet or access that is not the
// caller's behaves as domain.ErrNotFound.
type AccessService struct {
	access  ports.AccessPort
	pets    ports.PetPort
	tags    ports.TagPort
	users   ports.UserPort
	audit   ports.AccessAuditor
	inviter ports.WalkerInviter
	renewer ports.PendingInvitationRenewer
	now     func() time.Time
}

var _ core.AccessUseCase = (*AccessService)(nil)

// NewAccessService builds the service. A nil auditor discards events. Without
// a WalkerInviter (see WithWalkerInviter) only emails that already belong to a
// walker can be invited.
func NewAccessService(access ports.AccessPort, pets ports.PetPort, tags ports.TagPort, users ports.UserPort, audit ports.AccessAuditor) *AccessService {
	if audit == nil {
		audit = ports.NoopAuditor{}
	}
	return &AccessService{
		access: access, pets: pets, tags: tags, users: users, audit: audit,
		now: func() time.Time { return time.Now().UTC() },
	}
}

// WithWalkerInviter sets who creates and invites new walker accounts.
func (s *AccessService) WithWalkerInviter(inviter ports.WalkerInviter) *AccessService {
	s.inviter = inviter
	return s
}

// WithInvitationRenewer sets who re-sends the invitation of a walker account
// that has not accepted it yet, when that walker is invited again.
func (s *AccessService) WithInvitationRenewer(renewer ports.PendingInvitationRenewer) *AccessService {
	s.renewer = renewer
	return s
}

// WithClock replaces the time source (tests).
func (s *AccessService) WithClock(now func() time.Time) *AccessService {
	s.now = now
	return s
}

func (s *AccessService) RequestByTag(ctx context.Context, vetID, tagCode string) error {
	vet, err := s.requireVerifiedVet(ctx, vetID)
	if err != nil {
		return err
	}
	code, ok := domain.NormalizeTagCode(tagCode)
	if !ok {
		return domain.ErrNotFound
	}
	tag, err := s.tags.GetByCode(ctx, code)
	if err != nil {
		return err
	}
	if tag.Status != domain.TagStatusActive {
		return domain.ErrNotFound
	}
	pet, err := s.pets.GetForOwner(ctx, tag.OwnerID, tag.PetID)
	if err != nil {
		return err
	}
	cooling, err := s.inCooldown(ctx, vetID, pet.ID)
	if err != nil {
		return err
	}
	if cooling {
		return domain.ErrAccessCooldown
	}
	return s.request(ctx, vet, pet)
}

// RequestByChip opens one request per pet with the chip (at most
// maxChipMatches). Its answer never depends on the matches (spec 7.3): it is
// nil whether 0, 1 or N pets matched, and pets whose owner rejected this vet in
// the last 30 days are skipped silently instead of answering ErrAccessCooldown.
// Only the requester (verified vet) and the chip format can make it fail.
func (s *AccessService) RequestByChip(ctx context.Context, vetID, chip string) error {
	vet, err := s.requireVerifiedVet(ctx, vetID)
	if err != nil {
		return err
	}
	normalized, ok := domain.NormalizeChipQuery(chip)
	if !ok {
		return &domain.PetValidationError{Issues: []domain.PetFieldIssue{{Field: "chip", Code: "format"}}}
	}
	pets, err := s.access.FindPetsByChip(ctx, normalized)
	if err != nil {
		return fmt.Errorf("find pets by chip: %w", err)
	}
	if len(pets) > maxChipMatches {
		pets = pets[:maxChipMatches]
	}
	for _, pet := range pets {
		blocked, err := s.inCooldown(ctx, vetID, pet.ID)
		if err != nil {
			return err
		}
		if blocked {
			continue
		}
		// A pet deleted since the lookup is simply skipped.
		if err := s.request(ctx, vet, pet); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
	}
	return nil
}

func (s *AccessService) InviteWalker(ctx context.Context, ownerID, petID, email string) error {
	pet, err := s.ownedPet(ctx, ownerID, petID)
	if err != nil {
		return err
	}
	email, ok := normalizeInviteEmail(email)
	if !ok {
		return &domain.PetValidationError{Issues: []domain.PetFieldIssue{{Field: "email", Code: "format"}}}
	}
	existing, err := s.users.FindByEmailFold(ctx, email)
	if err != nil {
		return fmt.Errorf("find invited user: %w", err)
	}
	walkerID := existing.GetId()
	// An existing walker gets a bell about the new access; a new account
	// learns about it from its invitation email instead.
	var notify ports.AccessNotice
	if walkerID != "" {
		notify = walkerInvitedNotice
	} else {
		if s.inviter == nil {
			return domain.ErrInvitationsUnavailable
		}
		owner, err := s.users.FindById(ctx, ownerID)
		if err != nil {
			return fmt.Errorf("find owner: %w", err)
		}
		walkerID, _, err = s.inviter.EnsureWalker(ctx, email, owner.GetName(), pet.Name)
		if err != nil {
			return err
		}
	}
	// One email, one account type: only a walker account may get walker access.
	profile, err := s.access.GetProfile(ctx, walkerID)
	if err != nil {
		return fmt.Errorf("get invited profile: %w", err)
	}
	if profile.AccountType != domain.AccountWalker {
		return domain.ErrEmailOtherAccountType
	}
	if notify != nil && s.renewer != nil {
		// A walker who never set a password gets a fresh link (the email tells
		// about the access) instead of a bell they cannot see.
		owner, err := s.users.FindById(ctx, ownerID)
		if err != nil {
			return fmt.Errorf("find owner: %w", err)
		}
		renewed, err := s.renewer.RenewPendingInvitation(ctx, walkerID, email, owner.GetName(), pet.Name)
		if err != nil {
			return err
		}
		if renewed {
			notify = nil
		}
	}
	granted, err := s.access.Grant(ctx, pet.ID, walkerID, domain.AccountWalker, s.now(), notify)
	if err != nil {
		return err
	}
	if granted.Kind != domain.AccountWalker || granted.Status != domain.AccessActive {
		// Grant returns an open row of another kind unchanged (ports.AccessPort),
		// so this only happens if the account changed type under us: nothing was granted.
		return domain.ErrEmailOtherAccountType
	}
	s.audit.AccessChange(ctx, "access_invite", ownerID, granted.ID)
	return nil
}

func (s *AccessService) ListForPet(ctx context.Context, ownerID, petID string) ([]domain.AccessEntry, error) {
	if _, err := s.ownedPet(ctx, ownerID, petID); err != nil {
		return nil, err
	}
	rows, err := s.access.ListForPet(ctx, ownerID, petID)
	if err != nil {
		return nil, err
	}
	out := make([]domain.AccessEntry, 0, len(rows))
	for _, row := range rows {
		entry, err := s.entry(ctx, row)
		if err != nil {
			return nil, err
		}
		out = append(out, entry)
	}
	return out, nil
}

// Decide returns domain.ErrVetSuspended when approving the request of a vet
// whose verification was withdrawn (the store checks it atomically). The vet
// gets an access_decided notice (bell and email) with the decision.
func (s *AccessService) Decide(ctx context.Context, ownerID, accessID string, approve bool) error {
	if strings.TrimSpace(ownerID) == "" {
		return domain.ErrForbidden
	}
	if !isPetID(accessID) {
		return domain.ErrNotFound
	}
	decided, err := s.access.Decide(ctx, ownerID, accessID, approve, s.now(), decisionNotice)
	if err != nil {
		return err
	}
	action := "access_reject"
	if approve {
		action = "access_approve"
	}
	s.audit.AccessChange(ctx, action, ownerID, decided.ID)
	return nil
}

func (s *AccessService) Revoke(ctx context.Context, ownerID, accessID string) error {
	if strings.TrimSpace(ownerID) == "" {
		return domain.ErrForbidden
	}
	if !isPetID(accessID) {
		return domain.ErrNotFound
	}
	revoked, err := s.access.Revoke(ctx, ownerID, accessID, s.now())
	if err != nil {
		return err
	}
	s.audit.AccessChange(ctx, "access_revoke", ownerID, revoked.ID)
	return nil
}

// request opens (or finds) the vet's request for the pet and audits a pending
// one. A new request notifies the pet's owner (bell and email) with the vet's
// name and clinic, so the owner can judge it (spec 12.2).
func (s *AccessService) request(ctx context.Context, vet domain.Profile, pet domain.Pet) error {
	notify := func(created domain.PetAccess, petName string) *domain.NotificationDraft {
		return &domain.NotificationDraft{
			UserID: pet.OwnerID, PetID: created.PetID, Kind: domain.NotificationAccessRequested, Email: true,
			Payload: domain.NotificationPayload{PetName: petName, VetName: vet.ProfessionalName, Clinic: vet.Clinic},
		}
	}
	row, err := s.access.CreateRequest(ctx, pet.ID, vet.UserID, s.now(), notify)
	if err != nil {
		return err
	}
	if row.Status == domain.AccessPending {
		s.audit.AccessChange(ctx, "access_request", vet.UserID, row.ID)
	}
	return nil
}

// decisionNotice tells the vet the owner's answer (bell and email). A
// rejection does not name the pet: the vet got no access to it, and a chip
// request must not reveal which pet the chip belongs to.
func decisionNotice(decided domain.PetAccess, petName string) *domain.NotificationDraft {
	if decided.Kind != domain.AccountVet {
		return nil
	}
	draft := &domain.NotificationDraft{
		UserID: decided.UserID, PetID: decided.PetID, Kind: domain.NotificationAccessDecided, Email: true,
		Payload: domain.NotificationPayload{Decision: domain.AccessDecisionRejected},
	}
	if decided.Status == domain.AccessActive {
		draft.Payload = domain.NotificationPayload{PetName: petName, Decision: domain.AccessDecisionApproved}
	}
	return draft
}

// walkerInvitedNotice tells an existing walker that an owner shared a pet
// (bell only).
func walkerInvitedNotice(granted domain.PetAccess, petName string) *domain.NotificationDraft {
	return &domain.NotificationDraft{
		UserID: granted.UserID, PetID: granted.PetID, Kind: domain.NotificationAccessDecided,
		Payload: domain.NotificationPayload{PetName: petName, Decision: domain.AccessDecisionInvited},
	}
}

func (s *AccessService) requireVerifiedVet(ctx context.Context, userID string) (domain.Profile, error) {
	if strings.TrimSpace(userID) == "" {
		return domain.Profile{}, domain.ErrForbidden
	}
	profile, err := s.access.GetProfile(ctx, userID)
	if err != nil {
		return domain.Profile{}, fmt.Errorf("get requester profile: %w", err)
	}
	if !profile.IsVerifiedVet() {
		return domain.Profile{}, domain.ErrVetNotVerified
	}
	return profile, nil
}

func (s *AccessService) inCooldown(ctx context.Context, vetID, petID string) (bool, error) {
	at, rejected, err := s.access.LastRejection(ctx, vetID, petID)
	if err != nil {
		return false, fmt.Errorf("last rejection: %w", err)
	}
	return rejected && s.now().Sub(at) < domain.AccessRequestCooldown, nil
}

func (s *AccessService) ownedPet(ctx context.Context, ownerID, petID string) (domain.Pet, error) {
	if strings.TrimSpace(ownerID) == "" {
		return domain.Pet{}, domain.ErrForbidden
	}
	if !isPetID(petID) {
		return domain.Pet{}, domain.ErrNotFound
	}
	return s.pets.GetForOwner(ctx, ownerID, petID)
}

func (s *AccessService) entry(ctx context.Context, row domain.PetAccess) (domain.AccessEntry, error) {
	entry := domain.AccessEntry{Access: row}
	if row.Kind == domain.AccountVet {
		profile, err := s.access.GetProfile(ctx, row.UserID)
		if err != nil {
			return domain.AccessEntry{}, fmt.Errorf("get vet profile: %w", err)
		}
		entry.Name = profile.ProfessionalName
		entry.Clinic = profile.Clinic
		entry.Verified = profile.IsVerifiedVet()
		return entry, nil
	}
	user, err := s.users.FindById(ctx, row.UserID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return domain.AccessEntry{}, fmt.Errorf("get walker: %w", err)
	}
	entry.Name = user.GetName()
	return entry, nil
}

// normalizeInviteEmail trims and lowercases the address (one inbox, one
// account, whatever case the owner typed) and accepts only a bare address
// (no display name), at most maxEmailLen long.
func normalizeInviteEmail(raw string) (string, bool) {
	email := strings.ToLower(strings.TrimSpace(raw))
	if email == "" || len(email) > maxEmailLen {
		return "", false
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Name != "" || addr.Address != email {
		return "", false
	}
	return email, true
}
