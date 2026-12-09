package services

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

type SettingsService struct {
	store         ports.SettingsPort
	audit         ports.SettingsAuditor
	signupDefault bool
	now           func() time.Time
}

// NewSettingsService builds the settings service. signupDefault is the
// deployment's SIGNUP_ENABLED, used while no admin has saved the switch.
func NewSettingsService(store ports.SettingsPort, audit ports.SettingsAuditor, signupDefault bool) *SettingsService {
	if audit == nil {
		audit = ports.NoopSettingsAuditor{}
	}
	return &SettingsService{store: store, audit: audit, signupDefault: signupDefault, now: time.Now}
}

var _ core.SettingsUseCase = (*SettingsService)(nil)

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
		DisplayName:   patch.DisplayName,
		LogoURL:       patch.LogoURL,
		DefaultLocale: patch.DefaultLocale,
		SignupEnabled: current.SignupEnabled,
		Version:       current.Version,
		UpdatedAt:     s.now().UTC(),
		UpdatedBy:     domain.NormalizeAuditActor(actorID),
	})
	if err := domain.ValidateAppSettings(next); err != nil {
		return domain.AppSettings{}, err
	}
	storedSignupChanged := false
	if patch.SignupEnabled != nil {
		value := *patch.SignupEnabled
		next.SignupEnabled = &value
		storedSignupChanged = current.SignupEnabled == nil || *current.SignupEnabled != value
	}
	fields := domain.ChangedSettingFields(current, next, s.signupDefault)
	if len(fields) == 0 && !storedSignupChanged {
		return current, nil
	}
	saved, err := s.store.Update(ctx, patch.Version, next)
	if err != nil {
		return domain.AppSettings{}, err
	}
	if len(fields) > 0 {
		s.audit.SettingsChange(ctx, actorID, fields)
	}
	return domain.NormalizeAppSettings(saved), nil
}
