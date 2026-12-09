package services

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"
	"unicode"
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
// never tell whether an email already has an account: once the account
// state of the email is known, every failure (store, limiter, token, mail) is
// logged without the email, token or error text and answered with nil.
type SignupService struct {
	accountFlow
	store     ports.AccountTokenPort
	mailer    ports.Mailer
	hasher    authBasePorts.ValidationPort
	passwords domain.PasswordBlocklist
	policy    ports.PasswordPolicy
	audit     ports.PrivilegeAuditor
	baseURL   string
	now       func() time.Time
}

var _ core.SignupUseCase = (*SignupService)(nil)

// NewSignupService builds the service. baseURL is the web front end origin
// without a trailing slash; verification links are baseURL +
// "/verificar/<token>". pepper keys the hashes the rate-limit keys are made
// of (client IP, lower-cased email). passwords may be nil (length and context
// rules only) and a nil audit discards events. The service does not decide
// whether signup is open: the account controller asks the settings switch
// (ports.SignupSwitch) on every request and is the only gate.
func NewSignupService(
	store ports.AccountTokenPort,
	mailer ports.Mailer,
	hasher authBasePorts.ValidationPort,
	passwords domain.PasswordBlocklist,
	limiter ports.LoginLimiter,
	audit ports.PrivilegeAuditor,
	pepper []byte,
	baseURL string,
	random io.Reader,
) *SignupService {
	if audit == nil {
		audit = ports.NoopAuditor{}
	}
	return &SignupService{
		accountFlow: newAccountFlow(limiter, pepper, random),
		store:       store, mailer: mailer, hasher: hasher, passwords: passwords,
		audit: audit, baseURL: baseURL,
		now: func() time.Time { return time.Now().UTC() },
	}
}

// WithLogger sets where failures answered as success are logged; nil
// discards them.
func (s *SignupService) WithLogger(logger *slog.Logger) *SignupService {
	s.setLogger(logger)
	return s
}

// WithJobs runs the work after the account state lookup (creating or
// updating the account, its link, the audit and the email) in jobs, so every
// answer takes the same time; nil (the default) runs it inline.
func (s *SignupService) WithJobs(jobs ports.BackgroundJobs) *SignupService {
	s.setJobs(jobs)
	return s
}

// WithPasswordPolicy sets where the minimum password length is read, on
// every signup; nil (the default) uses domain.DefaultMinPasswordRunes.
func (s *SignupService) WithPasswordPolicy(policy ports.PasswordPolicy) *SignupService {
	s.policy = policy
	return s
}

// WithClock replaces the time source (tests).
func (s *SignupService) WithClock(now func() time.Time) *SignupService {
	s.now = now
	return s
}

func (s *SignupService) Signup(ctx context.Context, in SignupInput) error {
	if err := s.allowIP(ctx, ports.SignupIPLimit, in.IP); err != nil {
		return err
	}
	in, err := normalizeSignup(in)
	if err != nil {
		return err
	}
	if err := domain.ValidatePasswordMin(ctx, in.Password, minPasswordRunes(ctx, s.policy), s.passwords, in.Name, in.Email); err != nil {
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
	// The job keeps the password hash only, never the plain password.
	job := signupJob{name: in.Name, email: in.Email, passwordHash: passwordHash, accountType: in.AccountType,
		professionalName: in.ProfessionalName, clinic: in.Clinic}
	s.background(ctx, "signup", state.UserID, func(ctx context.Context) error {
		return s.signupFor(ctx, job, state)
	})
	return nil
}

// signupJob is what the background part of a signup needs: the normalized
// fields and the password hash.
type signupJob struct {
	name, email, passwordHash string
	accountType               domain.AccountType
	professionalName, clinic  string
}

// signupFor is the work of a signup once the state of the email's account
// is known: create the account, take over a pending one, notify an active
// one, or nothing for an inactive account that is not pending.
func (s *SignupService) signupFor(ctx context.Context, in signupJob, state ports.AccountState) error {
	if !state.Exists {
		created, _, err := s.create(ctx, in)
		if err != nil || created {
			return err
		}
		// Created concurrently: answer for the account that won.
		if state, err = s.store.StateOf(ctx, in.email); err != nil {
			return stepError{"state_after_conflict", err}
		}
	}
	switch {
	case state.Active:
		msg := RenderAccountExists(in.email, "", s.baseURL+"/olvide-contrasena")
		if err := s.mailer.Send(ctx, msg); err != nil {
			return stepError{"send_account_exists", err}
		}
		return nil
	case state.PendingEmail:
		return s.replacePending(ctx, in, state.UserID)
	default:
		return nil
	}
}

// replacePending makes a new signup for an email whose account is still
// pending its verification take that account over: the latest name,
// password and account data win (never on an account that is no longer
// pending). A new link is issued and sent unless one went out within the
// cooldown, in which case the open link now verifies the new data. A pending
// account older than domain.PendingSignupMaxAge is recreated from scratch.
// Accepted residual risk: someone who signs up with another person's email
// after them, before they click, sets the password their link activates.
func (s *SignupService) replacePending(ctx context.Context, in signupJob, userID string) error {
	over, err := s.cooldownOver(ctx, in.email)
	if err != nil {
		return err
	}
	token, hash, err := s.newToken()
	if err != nil {
		return err
	}
	now := s.now()
	got, err := s.store.ReplacePendingSignup(ctx, ports.SignupReplacement{
		UserID: userID, Name: in.name, PasswordHash: in.passwordHash, AccountType: in.accountType,
		ProfessionalName: in.professionalName, Clinic: in.clinic,
		TokenHash: hash, IssueToken: over, ExpiresAt: now.Add(domain.VerifyEmailTTL), Now: now,
		StaleBefore: now.Add(-domain.PendingSignupMaxAge),
	})
	if err != nil {
		return stepError{"replace_pending", err}
	}
	if !got.Replaced {
		return nil
	}
	s.audit.PrivilegeChange(ctx, "signup", got.UserID, got.UserID, nil, nil)
	if !got.TokenIssued {
		return nil
	}
	return s.sendVerification(ctx, in.email, in.name, token)
}

func (s *SignupService) VerifyEmail(ctx context.Context, token string) error {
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
	s.background(ctx, "resend_verification", state.UserID, func(ctx context.Context) error {
		return s.resendVerification(ctx, state.UserID, email)
	})
	return nil
}

// create stores the pending account with its verification token and emails
// the link. created is false when the email got an account concurrently.
// When the email cannot be sent the account stays pending: a resend after the
// cooldown (or a new signup) sends a new link.
func (s *SignupService) create(ctx context.Context, in signupJob) (created bool, userID string, err error) {
	token, hash, err := s.newToken()
	if err != nil {
		return false, "", err
	}
	id, err := s.store.CreateSelfRegistered(ctx, in.name, in.email, in.passwordHash, in.accountType,
		in.professionalName, in.clinic, hash, s.now().Add(domain.VerifyEmailTTL))
	if errors.Is(err, domain.ErrConflict) {
		return false, "", nil
	}
	if err != nil {
		return false, "", stepError{"create_account", err}
	}
	s.audit.PrivilegeChange(ctx, "signup", id, id, nil, nil)
	// Starts the cooldown so an immediate resend does not send a second link.
	if _, err := s.cooldownOver(ctx, in.email); err != nil {
		return true, id, err
	}
	return true, id, s.sendVerification(ctx, in.email, in.name, token)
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
		return stepError{"issue_token", err}
	}
	return s.sendVerification(ctx, email, "", token)
}

func (s *SignupService) sendVerification(ctx context.Context, email, name, token string) error {
	msg := RenderVerifyEmail(email, name, s.baseURL+"/verificar/"+token)
	if err := s.mailer.Send(ctx, msg); err != nil {
		return stepError{"send_verification", err}
	}
	return nil
}

// cooldownOver reports whether a verification email may go to email now, and
// starts a new cooldown when it may.
func (s *SignupService) cooldownOver(ctx context.Context, email string) (bool, error) {
	over, err := s.allowEmail(ctx, ports.VerifyResendCooldown, email)
	if err != nil {
		return false, stepError{"cooldown", err}
	}
	return over, nil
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

// validEmail is a sanity check; the API validates the address format. It
// refuses spaces and control characters (header injection, look-alikes).
func validEmail(email string) bool {
	local, domainPart, ok := strings.Cut(email, "@")
	if !ok || local == "" || domainPart == "" || len(email) > domain.MaxEmailBytes || !utf8.ValidString(email) {
		return false
	}
	return !strings.ContainsFunc(email, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
}

func validSignupField(v string) bool {
	return v != "" && utf8.ValidString(v) && utf8.RuneCountInString(v) <= domain.MaxSignupFieldRunes
}
