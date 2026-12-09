package services

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	authBasePorts "github.com/WilsonSayago/authBase/v4/core/port"
	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

// InvitationService creates walker accounts by owner invitation and lets the
// invited walker set a password. It implements ports.WalkerInviter and
// ports.PendingInvitationRenewer for AccessService.
type InvitationService struct {
	store     ports.InvitationPort
	users     ports.UserPort
	profiles  ports.AccessPort
	mailer    ports.Mailer
	hasher    authBasePorts.ValidationPort
	passwords domain.PasswordBlocklist
	policy    ports.PasswordPolicy
	baseURL   string
	random    io.Reader
	now       func() time.Time
}

var (
	_ core.InvitationUseCase         = (*InvitationService)(nil)
	_ ports.WalkerInviter            = (*InvitationService)(nil)
	_ ports.PendingInvitationRenewer = (*InvitationService)(nil)
)

// NewInvitationService builds the service. baseURL is the web front end
// origin without a trailing slash; links are baseURL + "/invitacion/<token>".
// passwords may be nil (length and context rules only).
func NewInvitationService(
	store ports.InvitationPort,
	users ports.UserPort,
	profiles ports.AccessPort,
	mailer ports.Mailer,
	hasher authBasePorts.ValidationPort,
	passwords domain.PasswordBlocklist,
	baseURL string,
	random io.Reader,
) *InvitationService {
	return &InvitationService{
		store: store, users: users, profiles: profiles, mailer: mailer, hasher: hasher,
		passwords: passwords, baseURL: baseURL, random: random,
		now: func() time.Time { return time.Now().UTC() },
	}
}

// WithPasswordPolicy sets where the minimum password length is read, on
// every accepted invitation; nil (the default) uses
// domain.DefaultMinPasswordRunes.
func (s *InvitationService) WithPasswordPolicy(policy ports.PasswordPolicy) *InvitationService {
	s.policy = policy
	return s
}

// WithClock replaces the time source (tests).
func (s *InvitationService) WithClock(now func() time.Time) *InvitationService {
	s.now = now
	return s
}

// EnsureWalker returns the walker account of email. A new email gets an
// inactive walker account and an invitation email (created is true). An
// existing walker is returned as is, with a fresh invitation if it never
// accepted one. Any other account answers domain.ErrEmailOtherAccountType and
// nothing is created. When the email cannot be sent the account and token are
// kept and the error is returned: inviting again renews the link.
func (s *InvitationService) EnsureWalker(ctx context.Context, email, ownerName, petName string) (string, bool, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if id, err := s.existingWalker(ctx, email); err != nil || id != "" {
		if err != nil {
			return "", false, err
		}
		_, err := s.RenewPendingInvitation(ctx, id, email, ownerName, petName)
		return id, false, err
	}
	token, hash, err := s.newToken()
	if err != nil {
		return "", false, err
	}
	id, err := s.store.CreateWalker(ctx, domain.InvitedWalkerName(email), email, hash, s.now().Add(domain.InvitationTTL))
	if errors.Is(err, domain.ErrConflict) {
		// Created concurrently: decide again on the account that won.
		id, err = s.existingWalker(ctx, email)
		if err == nil && id == "" {
			err = domain.ErrConflict
		}
		if err != nil {
			return "", false, err
		}
		_, err = s.RenewPendingInvitation(ctx, id, email, ownerName, petName)
		return id, false, err
	}
	if err != nil {
		return "", false, fmt.Errorf("create invited walker: %w", err)
	}
	if err := s.send(ctx, email, ownerName, petName, token); err != nil {
		return "", false, err
	}
	return id, true, nil
}

// RenewPendingInvitation issues and emails a new link when the walker never
// accepted an invitation; older links stop working.
func (s *InvitationService) RenewPendingInvitation(ctx context.Context, userID, email, ownerName, petName string) (bool, error) {
	token, hash, err := s.newToken()
	if err != nil {
		return false, err
	}
	now := s.now()
	renewed, err := s.store.RenewPending(ctx, userID, hash, now.Add(domain.InvitationTTL), now)
	if err != nil {
		return false, fmt.Errorf("renew invitation: %w", err)
	}
	if !renewed {
		return false, nil
	}
	if err := s.send(ctx, email, ownerName, petName, token); err != nil {
		return true, err
	}
	return true, nil
}

func (s *InvitationService) Accept(ctx context.Context, token, password string) error {
	if !domain.ValidInvitationTokenFormat(token) {
		return domain.ErrInvitationInvalid
	}
	hash := domain.InvitationTokenHash(token)
	inv, err := s.store.FindValid(ctx, hash, s.now())
	if err != nil {
		return err
	}
	if err := domain.ValidatePasswordMin(ctx, password, minPasswordRunes(ctx, s.policy), s.passwords, inv.Name, inv.Email); err != nil {
		return err
	}
	passwordHash, err := s.hasher.HashPassword(password)
	if err != nil {
		return fmt.Errorf("hash invited password: %w", err)
	}
	// Accept re-checks the token atomically: a concurrent or replayed use fails.
	if _, err := s.store.Accept(ctx, hash, passwordHash, s.now()); err != nil {
		return err
	}
	return nil
}

// existingWalker returns the id of the walker account with email, "" when
// the email has no account, or domain.ErrEmailOtherAccountType.
func (s *InvitationService) existingWalker(ctx context.Context, email string) (string, error) {
	user, err := s.users.FindByEmailFold(ctx, email)
	if err != nil {
		return "", fmt.Errorf("find invited user: %w", err)
	}
	if user.GetId() == "" {
		return "", nil
	}
	profile, err := s.profiles.GetProfile(ctx, user.GetId())
	if err != nil {
		return "", fmt.Errorf("get invited profile: %w", err)
	}
	if profile.AccountType != domain.AccountWalker {
		return "", domain.ErrEmailOtherAccountType
	}
	return user.GetId(), nil
}

func (s *InvitationService) newToken() (token, hash string, err error) {
	token, err = domain.NewInvitationToken(s.random)
	if err != nil {
		return "", "", fmt.Errorf("invitation token: %w", err)
	}
	return token, domain.InvitationTokenHash(token), nil
}

func (s *InvitationService) send(ctx context.Context, email, ownerName, petName, token string) error {
	msg := RenderInvitationEmail(email, ownerName, petName, s.baseURL+"/invitacion/"+token)
	if err := s.mailer.Send(ctx, msg); err != nil {
		return fmt.Errorf("send invitation email: %w", err)
	}
	return nil
}

// RenderInvitationEmail builds the invitation email with the link to create
// the walker's password.
func RenderInvitationEmail(to, ownerName, petName, link string) domain.Email {
	who := domain.FirstName(ownerName)
	if who == "" {
		who = "El dueño de una mascota"
	}
	v := emailView{
		Greeting:    "Hola:",
		Simple:      true,
		Main:        fmt.Sprintf("%s te invitó a Hachikapp como paseador de %s.", who, petName),
		Tip:         "Crea tu contraseña con este enlace. Vence en 7 días y sirve una sola vez. Si no esperabas esta invitación, ignora este correo.",
		PetURL:      link,
		ButtonLabel: "Crear mi contraseña",
	}
	text := renderSimpleText(v)
	return domain.Email{
		To:      to,
		Subject: "Te invitaron a Hachikapp como paseador de " + petName,
		Text:    text,
		HTML:    renderHTML(emailTemplate, v, text),
	}
}
