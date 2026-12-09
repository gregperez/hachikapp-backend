package services

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	authBasePorts "github.com/WilsonSayago/authBase/v4/core/port"
	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

// PasswordRecoveryService is "forgot my password": it emails single-use
// reset links to active accounts and sets the new password. Like signup, its
// answers never tell whether an email has an account: once the account
// state is known, every failure is logged without the email, token or error
// text and answered with nil. It also explains failed logins of accounts
// still pending their email verification.
type PasswordRecoveryService struct {
	accountFlow
	store     ports.AccountTokenPort
	users     ports.PasswordResetUsers
	mailer    ports.Mailer
	hasher    authBasePorts.ValidationPort
	passwords domain.PasswordBlocklist
	policy    ports.PasswordPolicy
	audit     ports.PrivilegeAuditor
	baseURL   string
	now       func() time.Time
	// dummyHash is what a failed login of an account that is not pending is
	// checked against, so every failed login costs one password check.
	dummyHash    string
	dummyHashErr error
}

// loginDummyPassword is hashed once, with the login hasher's parameters, for
// the password checks of accounts that are not pending.
const loginDummyPassword = "hachikapp-unverified-login-dummy-password"

var (
	_ core.PasswordRecoveryUseCase = (*PasswordRecoveryService)(nil)
	_ core.UnverifiedLoginChecker  = (*PasswordRecoveryService)(nil)
)

// NewPasswordRecoveryService builds the service. baseURL is the web front
// end origin without a trailing slash; reset links are baseURL +
// "/restablecer/<token>". pepper keys the hashes the rate-limit keys are made
// of. passwords may be nil (length and context rules only) and a nil audit
// discards events.
func NewPasswordRecoveryService(
	store ports.AccountTokenPort,
	users ports.PasswordResetUsers,
	mailer ports.Mailer,
	hasher authBasePorts.ValidationPort,
	passwords domain.PasswordBlocklist,
	limiter ports.LoginLimiter,
	audit ports.PrivilegeAuditor,
	pepper []byte,
	baseURL string,
	random io.Reader,
) *PasswordRecoveryService {
	if audit == nil {
		audit = ports.NoopAuditor{}
	}
	dummyHash, dummyErr := hasher.HashPassword(loginDummyPassword)
	if dummyErr != nil {
		dummyErr = fmt.Errorf("login dummy hash: %w", dummyErr)
	}
	return &PasswordRecoveryService{
		accountFlow: newAccountFlow(limiter, pepper, random),
		store:       store, users: users, mailer: mailer, hasher: hasher, passwords: passwords,
		audit: audit, baseURL: baseURL,
		now:       func() time.Time { return time.Now().UTC() },
		dummyHash: dummyHash, dummyHashErr: dummyErr,
	}
}

// WithLogger sets where failures answered as success are logged; nil
// discards them.
func (s *PasswordRecoveryService) WithLogger(logger *slog.Logger) *PasswordRecoveryService {
	s.setLogger(logger)
	return s
}

// WithJobs runs the work after the account state lookup (the link, its
// audit and the emails) in jobs, so every Forgot answer takes the same time;
// nil (the default) runs it inline.
func (s *PasswordRecoveryService) WithJobs(jobs ports.BackgroundJobs) *PasswordRecoveryService {
	s.setJobs(jobs)
	return s
}

// WithPasswordPolicy sets where the minimum password length is read, on
// every reset; nil (the default) uses domain.DefaultMinPasswordRunes.
func (s *PasswordRecoveryService) WithPasswordPolicy(policy ports.PasswordPolicy) *PasswordRecoveryService {
	s.policy = policy
	return s
}

// WithClock replaces the time source (tests).
func (s *PasswordRecoveryService) WithClock(now func() time.Time) *PasswordRecoveryService {
	s.now = now
	return s
}

func (s *PasswordRecoveryService) Forgot(ctx context.Context, email, ip string) error {
	if err := s.allowIP(ctx, ports.ForgotIPLimit, ip); err != nil {
		return err
	}
	email = normalizeEmail(email)
	if !validEmail(email) {
		return nil
	}
	if allowed, err := s.allowEmail(ctx, ports.ForgotEmailLimit, email); err != nil || !allowed {
		return err
	}
	state, err := s.store.StateOf(ctx, email)
	if err != nil {
		return fmt.Errorf("forgot password account state: %w", err)
	}
	// Pending, deactivated and invited-not-accepted accounts get nothing.
	if !state.Exists || !state.Active {
		return nil
	}
	s.background(ctx, "forgot_password", state.UserID, func(ctx context.Context) error {
		return s.sendReset(ctx, state.UserID, email)
	})
	return nil
}

// sendReset replaces the open reset link of userID and emails the new one.
func (s *PasswordRecoveryService) sendReset(ctx context.Context, userID, email string) error {
	token, hash, err := s.newToken()
	if err != nil {
		return err
	}
	now := s.now()
	if err := s.store.IssueToken(ctx, userID, domain.TokenResetPassword, hash, now.Add(domain.ResetPasswordTTL), now); err != nil {
		return stepError{"issue_token", err}
	}
	s.audit.PrivilegeChange(ctx, "password_reset_requested", userID, userID, nil, nil)
	if err := s.mailer.Send(ctx, RenderPasswordReset(email, "", s.baseURL+"/restablecer/"+token)); err != nil {
		return stepError{"send_password_reset", err}
	}
	return nil
}

func (s *PasswordRecoveryService) Reset(ctx context.Context, token, newPassword string) error {
	if !domain.ValidAccountTokenFormat(token) {
		return domain.ErrAccountTokenInvalid
	}
	hash := domain.AccountTokenHash(token)
	now := s.now()
	// The token is only read here: a password outside the policy must leave
	// it usable, and the policy needs the account's name and email.
	found, err := s.store.FindValid(ctx, domain.TokenResetPassword, hash, now)
	if err != nil {
		return err
	}
	user, err := s.users.FindFullById(ctx, found.UserID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.ErrAccountTokenInvalid
	}
	if err != nil {
		return fmt.Errorf("find reset account: %w", err)
	}
	// A link sent before an administrator deactivated the account is dead.
	if !user.GetActive() {
		return domain.ErrAccountTokenInvalid
	}
	if err := domain.ValidatePasswordMin(ctx, newPassword, minPasswordRunes(ctx, s.policy), s.passwords, user.GetName(), user.GetEmail()); err != nil {
		return err
	}
	passwordHash, err := s.hasher.HashPassword(newPassword)
	if err != nil {
		return fmt.Errorf("hash reset password: %w", err)
	}
	// One transaction re-checks the token and that the account is still
	// active, sets the password and closes every session: of concurrent
	// resets one wins, and a deactivation that landed since the check above
	// refuses it with the token left unused.
	userID, err := s.store.ResetPassword(ctx, hash, passwordHash, now)
	if err != nil {
		if errors.Is(err, domain.ErrAccountTokenInvalid) {
			return err
		}
		return fmt.Errorf("reset password: %w", err)
	}
	s.audit.PrivilegeChange(ctx, "password_reset", userID, userID, nil, nil)
	// The password did change: the notice failing does not undo that.
	s.background(ctx, "password_reset", userID, func(ctx context.Context) error {
		if err := s.mailer.Send(ctx, RenderPasswordChanged(user.GetEmail(), user.GetName())); err != nil {
			return stepError{"send_password_changed", err}
		}
		return nil
	})
	return nil
}

// EmailNotVerified costs the same for every email: one lookup and one
// password check, against the account's hash only when it is pending and
// against a dummy hash otherwise, so its timing does not tell the states
// apart.
func (s *PasswordRecoveryService) EmailNotVerified(ctx context.Context, email, password string) (bool, error) {
	if s.dummyHashErr != nil {
		return false, s.dummyHashErr
	}
	hash, pending, err := s.store.PendingPasswordHash(ctx, email)
	if err != nil {
		return false, fmt.Errorf("login pending account: %w", err)
	}
	if !pending {
		hash = s.dummyHash
	}
	matches := s.hasher.CheckPassword(hash, password)
	return pending && matches, nil
}
