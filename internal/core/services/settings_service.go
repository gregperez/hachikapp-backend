package services

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

type SettingsService struct {
	store         ports.SettingsPort
	audit         ports.SettingsAuditor
	signupDefault bool
	logger        *slog.Logger
	now           func() time.Time
}

// NewSettingsService builds the settings service. signupDefault is the
// deployment's SIGNUP_ENABLED, used while no admin has saved the switch.
func NewSettingsService(store ports.SettingsPort, audit ports.SettingsAuditor, signupDefault bool) *SettingsService {
	if audit == nil {
		audit = ports.NoopSettingsAuditor{}
	}
	return &SettingsService{
		store: store, audit: audit, signupDefault: signupDefault,
		logger: slog.New(slog.DiscardHandler), now: time.Now,
	}
}

// WithLogger sets where unreadable-settings fallbacks are logged; nil
// discards them.
func (s *SettingsService) WithLogger(logger *slog.Logger) *SettingsService {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	s.logger = logger
	return s
}

var (
	_ core.SettingsUseCase = (*SettingsService)(nil)
	_ ports.PasswordPolicy = (*SettingsService)(nil)
)

func (s *SettingsService) Get(ctx context.Context) (domain.AppSettings, error) {
	if s.store == nil {
		return domain.AppSettings{}, fmt.Errorf("settings store is required")
	}
	settings, err := s.store.Get(ctx)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return domain.DefaultAppSettings(), nil
		}
		return domain.AppSettings{}, fmt.Errorf("get settings: %w", err)
	}
	return domain.NormalizeAppSettings(settings), nil
}

// SignupEnabled reports whether public signup is open right now. Any read
// failure closes signup.
func (s *SettingsService) SignupEnabled(ctx context.Context) bool {
	settings, err := s.Get(ctx)
	if err != nil {
		return false
	}
	return settings.SignupOn(s.signupDefault)
}

// PasswordMinLength returns the minimum password length in force right now.
// Any read failure falls back to domain.DefaultMinPasswordRunes and is
// logged as a warning with the class of the error only (its text may carry
// connection details).
func (s *SettingsService) PasswordMinLength(ctx context.Context) int {
	settings, err := s.Get(ctx)
	if err != nil {
		s.logger.WarnContext(ctx, "settings unreadable; using the default minimum password length",
			"error_class", domain.ErrorClass(err))
		return domain.DefaultMinPasswordRunes
	}
	return settings.PasswordMinOn()
}

// MinLength implements ports.PasswordPolicy.
func (s *SettingsService) MinLength(ctx context.Context) int {
	return s.PasswordMinLength(ctx)
}

func (s *SettingsService) Update(ctx context.Context, actorID string, patch domain.AppSettingsPatch) (domain.AppSettings, error) {
	if s.store == nil {
		return domain.AppSettings{}, fmt.Errorf("settings store is required")
	}
	if patch.Version <= 0 {
		return domain.AppSettings{}, fmt.Errorf("%w: version is required", domain.ErrInvalidSettings)
	}
	current, err := s.Get(ctx)
	if err != nil {
		return domain.AppSettings{}, err
	}
	if current.Version != patch.Version {
		return domain.AppSettings{}, domain.ErrStaleVersion
	}
	next := domain.NormalizeAppSettings(domain.AppSettings{
		DisplayName:       patch.DisplayName,
		LogoURL:           patch.LogoURL,
		DefaultLocale:     patch.DefaultLocale,
		SignupEnabled:     current.SignupEnabled,
		PasswordMinLength: current.PasswordMinLength,
		Version:           current.Version,
		UpdatedAt:         s.now().UTC(),
		UpdatedBy:         domain.NormalizeAuditActor(actorID),
	})
	if patch.PasswordMinLength != nil {
		value := *patch.PasswordMinLength
		next.PasswordMinLength = &value
	}
	if err := domain.ValidateAppSettings(next); err != nil {
		return domain.AppSettings{}, err
	}
	if patch.SignupEnabled != nil {
		value := *patch.SignupEnabled
		next.SignupEnabled = &value
	}
	fields := domain.ChangedSettingFields(current, next)
	if len(fields) == 0 {
		return current, nil
	}
	saved, err := s.store.Update(ctx, patch.Version, next)
	if err != nil {
		return domain.AppSettings{}, err
	}
	s.audit.SettingsChange(ctx, actorID, fields)
	return domain.NormalizeAppSettings(saved), nil
}
