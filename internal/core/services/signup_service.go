package services

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	authBasePorts "github.com/WilsonSayago/authBase/v4/core/port"
	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

// SignupInput is a self-registration request (see core.SignupInput).
type SignupInput = core.SignupInput

// SignupService is public self-registration: it creates pending accounts,
// emails their single-use verification links and activates them. Its answers
// never tell whether an email already has an account.
type SignupService struct {
	store     ports.AccountTokenPort
	mailer    ports.Mailer
	hasher    authBasePorts.ValidationPort
	passwords domain.PasswordBlocklist
	limiter   ports.LoginLimiter
	audit     ports.PrivilegeAuditor
	pepper    []byte
	baseURL   string
	enabled   bool
	random    io.Reader
	now       func() time.Time
}

var _ core.SignupUseCase = (*SignupService)(nil)

// NewSignupService builds the service. baseURL is the web front end origin
// without a trailing slash; verification links are baseURL +
// "/verificar/<token>". pepper keys the hashes the rate-limit keys are made
// of (client IP, lower-cased email). passwords may be nil (length and context
// rules only) and a nil audit discards events. With enabled false every
// method answers core.ErrSignupDisabled.
func NewSignupService(
	store ports.AccountTokenPort,
	mailer ports.Mailer,
	hasher authBasePorts.ValidationPort,
	passwords domain.PasswordBlocklist,
	limiter ports.LoginLimiter,
	audit ports.PrivilegeAuditor,
	pepper []byte,
	baseURL string,
	enabled bool,
	random io.Reader,
) *SignupService {
	if audit == nil {
		audit = ports.NoopAuditor{}
	}
	return &SignupService{
		store: store, mailer: mailer, hasher: hasher, passwords: passwords, limiter: limiter,
		audit: audit, pepper: pepper, baseURL: baseURL, enabled: enabled, random: random,
		now: func() time.Time { return time.Now().UTC() },
	}
}

// WithClock replaces the time source (tests).
func (s *SignupService) WithClock(now func() time.Time) *SignupService {
	s.now = now
	return s
}

func (s *SignupService) Signup(ctx context.Context, in SignupInput) error {
	if !s.enabled {
		return core.ErrSignupDisabled
	}
	if err := s.allowIP(ctx, ports.SignupIPLimit, in.IP); err != nil {
		return err
	}
	in, err := normalizeSignup(in)
	if err != nil {
		return err
	}
	if err := domain.ValidatePasswordContext(ctx, in.Password, s.passwords, in.Name, in.Email); err != nil {
		return err
	}
	if allowed, err := s.allowEmail(ctx, ports.SignupEmailLimit, in.Email); err != nil || !allowed {
		return err
	}
	// Hashed whatever the email's state, so every path costs about the same.
	passwordHash, err := s.hasher.HashPassword(in.Password)
	if err != nil {
		return fmt.Errorf("hash signup password: %w", err)
	}
	state, err := s.store.StateOf(ctx, in.Email)
	if err != nil {
		return fmt.Errorf("signup account state: %w", err)
	}
	if !state.Exists {
		created, err := s.create(ctx, in, passwordHash)
		if err != nil || created {
			return err
		}
		// Created concurrently: answer for the account that won.
		if state, err = s.store.StateOf(ctx, in.Email); err != nil {
			return fmt.Errorf("signup account state: %w", err)
		}
	}
	return s.notifyExisting(ctx, in.Email, state)
}

func (s *SignupService) VerifyEmail(ctx context.Context, token string) error {
	if !s.enabled {
		return core.ErrSignupDisabled
	}
	if !domain.ValidAccountTokenFormat(token) {
		return domain.ErrAccountTokenInvalid
	}
	// One transaction consumes the token and activates only an account still
	// pending its email: an administrator-deactivated one stays deactivated.
	userID, activated, err := s.store.VerifyEmail(ctx, domain.AccountTokenHash(token), s.now())
	if err != nil {
		return err
	}
	if !activated {
		return domain.ErrAccountTokenInvalid
	}
	s.audit.PrivilegeChange(ctx, "email_verified", userID, userID, nil, nil)
	return nil
}

func (s *SignupService) ResendVerification(ctx context.Context, email string) error {
	if !s.enabled {
		return core.ErrSignupDisabled
	}
	email = normalizeEmail(email)
	if !validEmail(email) {
		return nil
	}
	if allowed, err := s.allowEmail(ctx, ports.ResendEmailLimit, email); err != nil || !allowed {
		return err
	}
	state, err := s.store.StateOf(ctx, email)
	if err != nil {
		return fmt.Errorf("resend account state: %w", err)
	}
	if !state.PendingEmail {
		return nil
	}
	return s.resendVerification(ctx, state.UserID, email)
}

// create stores the pending account with its verification token and emails
// the link. created is false when the email got an account concurrently.
func (s *SignupService) create(ctx context.Context, in SignupInput, passwordHash string) (bool, error) {
	token, hash, err := s.newToken()
	if err != nil {
		return false, err
	}
	id, err := s.store.CreateSelfRegistered(ctx, in.Name, in.Email, passwordHash, in.AccountType,
		in.ProfessionalName, in.Clinic, hash, s.now().Add(domain.VerifyEmailTTL))
	if errors.Is(err, domain.ErrConflict) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("create self-registered account: %w", err)
	}
	s.audit.PrivilegeChange(ctx, "signup", id, id, nil, nil)
	// Starts the cooldown so an immediate resend does not send a second link.
	if _, err := s.cooldownOver(ctx, in.Email); err != nil {
		return true, err
	}
	return true, s.sendVerification(ctx, in.Email, in.Name, token)
}

// notifyExisting answers a signup for an email that has an account: an
// "account exists" notice when it is active, a new verification link while
// it is pending, nothing for any other inactive account.
func (s *SignupService) notifyExisting(ctx context.Context, email string, state ports.AccountState) error {
	switch {
	case state.Active:
		msg := RenderAccountExists(email, "", s.baseURL+"/olvide-contrasena")
		if err := s.mailer.Send(ctx, msg); err != nil {
			return fmt.Errorf("send account exists email: %w", err)
		}
		return nil
	case state.PendingEmail:
		return s.resendVerification(ctx, state.UserID, email)
	default:
		return nil
	}
}

// resendVerification replaces the open verification link of a pending
// account and emails the new one, unless one was sent within the cooldown.
func (s *SignupService) resendVerification(ctx context.Context, userID, email string) error {
	if over, err := s.cooldownOver(ctx, email); err != nil || !over {
		return err
	}
	token, hash, err := s.newToken()
	if err != nil {
		return err
	}
	now := s.now()
	if err := s.store.IssueToken(ctx, userID, domain.TokenVerifyEmail, hash, now.Add(domain.VerifyEmailTTL), now); err != nil {
		return fmt.Errorf("issue verification token: %w", err)
	}
	return s.sendVerification(ctx, email, "", token)
}

func (s *SignupService) sendVerification(ctx context.Context, email, name, token string) error {
	msg := RenderVerifyEmail(email, name, s.baseURL+"/verificar/"+token)
	if err := s.mailer.Send(ctx, msg); err != nil {
		return fmt.Errorf("send verification email: %w", err)
	}
	return nil
}

// allowIP applies a per-IP quota: exceeding it is a *core.RateLimitedError.
func (s *SignupService) allowIP(ctx context.Context, scope ports.LoginLimitScope, ip string) error {
	res, err := s.limiter.Allow(ctx, scope, domain.KeyedHash(s.pepper, ip))
	if err != nil {
		return fmt.Errorf("signup ip limit: %w", err)
	}
	if !res.Allowed {
		return &core.RateLimitedError{RetryAfter: res.RetryAfter}
	}
	return nil
}

// allowEmail applies a per-email quota. Exceeding it is silent: the caller
// answers as usual and sends nothing.
func (s *SignupService) allowEmail(ctx context.Context, scope ports.LoginLimitScope, email string) (bool, error) {
	res, err := s.limiter.Allow(ctx, scope, s.emailKey(email))
	if err != nil {
		return false, fmt.Errorf("signup email limit: %w", err)
	}
	return res.Allowed, nil
}

// cooldownOver reports whether a verification email may go to email now, and
// starts a new cooldown when it may.
func (s *SignupService) cooldownOver(ctx context.Context, email string) (bool, error) {
	return s.allowEmail(ctx, ports.VerifyResendCooldown, email)
}

// emailKey is the rate-limit key of an email: a keyed hash of its lower-cased
// form, never the address itself.
func (s *SignupService) emailKey(email string) string {
	return domain.KeyedHash(s.pepper, strings.ToLower(email))
}

func (s *SignupService) newToken() (token, hash string, err error) {
	token, err = domain.NewAccountToken(s.random)
	if err != nil {
		return "", "", fmt.Errorf("account token: %w", err)
	}
	return token, domain.AccountTokenHash(token), nil
}

// normalizeSignup trims the fields, lower-cases the email and checks the
// account type and its data. Self-registration offers owner, vet and walker
// accounts only; a vet needs a professional name and a clinic.
func normalizeSignup(in SignupInput) (SignupInput, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Email = normalizeEmail(in.Email)
	in.ProfessionalName = strings.TrimSpace(in.ProfessionalName)
	in.Clinic = strings.TrimSpace(in.Clinic)
	if !validSignupField(in.Name) || !validEmail(in.Email) {
		return in, domain.ErrInvalidProfile
	}
	switch in.AccountType {
	case domain.AccountOwner, domain.AccountWalker:
		in.ProfessionalName, in.Clinic = "", ""
	case domain.AccountVet:
		if !validSignupField(in.ProfessionalName) || !validSignupField(in.Clinic) {
			return in, domain.ErrInvalidProfile
		}
	default:
		return in, domain.ErrInvalidProfile
	}
	return in, nil
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// validEmail is a sanity check; the API validates the address format.
func validEmail(email string) bool {
	local, domainPart, ok := strings.Cut(email, "@")
	return ok && local != "" && domainPart != "" && len(email) <= domain.MaxEmailBytes && utf8.ValidString(email)
}

func validSignupField(v string) bool {
	return v != "" && utf8.ValidString(v) && utf8.RuneCountInString(v) <= domain.MaxSignupFieldRunes
}
