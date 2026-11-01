package service

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/platform/domain"
)

// TenantSettingsDTO is what a super admin sees for one school. Overrides are what the school has of its
// own, Global is what it inherits otherwise, and Effective is the outcome. Credentials are masked.
type TenantSettingsDTO struct {
	Overrides *domain.TenantSettingsOverrides `json:"overrides"`
	Global    *domain.TenantSettingsOverrides `json:"global"`
	Effective *domain.TenantSettingsOverrides `json:"effective"`
}

// SchoolEffectiveSettingsDTO is what a school may see of its settings. Mail and SMS settings are left
// out, because a school without its own would otherwise see the platform's.
type SchoolEffectiveSettingsDTO struct {
	FeatureFlags map[string]bool             `json:"feature_flags"`
	Security     domain.SecurityPolicyConfig `json:"security"`
}

// maskedSettings returns a copy with every stored credential replaced by the mask.
func maskedSettings(settings *domain.PlatformSettings) *domain.PlatformSettings {
	masked := *settings
	masked.SMTP.Password = maskSecret(masked.SMTP.Password)
	masked.SMS.AuthToken = maskSecret(masked.SMS.AuthToken)
	masked.Storage.SecretKey = maskSecret(masked.Storage.SecretKey)
	return &masked
}

func maskSecret(secret string) string {
	if secret == "" {
		return ""
	}
	return domain.SecretMask
}

// maskedOverrides returns a copy with every stored credential replaced by the mask.
func maskedOverrides(overrides *domain.TenantSettingsOverrides) *domain.TenantSettingsOverrides {
	masked := *overrides
	if overrides.SMTP != nil {
		smtp := *overrides.SMTP
		smtp.Password = maskSecret(smtp.Password)
		masked.SMTP = &smtp
	}
	if overrides.SMS != nil {
		sms := *overrides.SMS
		sms.AuthToken = maskSecret(sms.AuthToken)
		masked.SMS = &sms
	}
	return &masked
}

// overridableView reduces settings to the sections a school can override.
func overridableView(settings *domain.PlatformSettings) *domain.TenantSettingsOverrides {
	security, smtp, sms := settings.Security, settings.SMTP, settings.SMS
	return &domain.TenantSettingsOverrides{FeatureFlags: settings.FeatureFlags, Security: &security, SMTP: &smtp, SMS: &sms}
}

// globalForOverrides reads the global settings, which a school can have overrides without: until they
// are seeded it inherits empty values.
func (s *PlatformService) globalForOverrides(ctx context.Context) (*domain.PlatformSettings, error) {
	global, err := s.repo.GetSettings(ctx)
	if errors.Is(err, domain.ErrSettingsNotFound) {
		return &domain.PlatformSettings{FeatureFlags: map[string]bool{}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load global platform settings: %w", err)
	}
	return global, nil
}

func (s *PlatformService) requireTenant(ctx context.Context, tenantID string) error {
	exists, err := s.repo.TenantExists(ctx, tenantID)
	if err != nil {
		return err
	}
	if !exists {
		return domain.ErrTenantNotFound
	}
	return nil
}

// GetTenantSettings returns a school's overrides, the global values and the outcome, for a super admin.
func (s *PlatformService) GetTenantSettings(ctx context.Context, tenantID string) (*TenantSettingsDTO, error) {
	if err := s.requireTenant(ctx, tenantID); err != nil {
		return nil, err
	}
	overrides, err := s.repo.GetTenantOverrides(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	global, err := s.globalForOverrides(ctx)
	if err != nil {
		return nil, err
	}
	return &TenantSettingsDTO{
		Overrides: maskedOverrides(overrides),
		Global:    maskedOverrides(overridableView(global)),
		Effective: maskedOverrides(overridableView(overrides.Apply(global))),
	}, nil
}

// GetEffectiveForSchool returns the feature flags and security policy in effect for a school.
func (s *PlatformService) GetEffectiveForSchool(ctx context.Context, tenantID string) (*SchoolEffectiveSettingsDTO, error) {
	overrides, err := s.repo.GetTenantOverrides(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	global, err := s.globalForOverrides(ctx)
	if err != nil {
		return nil, err
	}
	effective := overrides.Apply(global)
	return &SchoolEffectiveSettingsDTO{FeatureFlags: effective.FeatureFlags, Security: effective.Security}, nil
}

// UpdateTenantOverrides replaces each section present in update and leaves the rest as they are. A
// masked or empty credential keeps the one this school already has, never the global one.
func (s *PlatformService) UpdateTenantOverrides(ctx context.Context, tenantID string, update domain.TenantSettingsOverrides, operatorID string, operatorName string) (*TenantSettingsDTO, error) {
	if update.FeatureFlags == nil && update.Security == nil && update.SMTP == nil && update.SMS == nil {
		return nil, domain.ErrEmptyTenantOverride
	}
	if err := s.requireTenant(ctx, tenantID); err != nil {
		return nil, err
	}
	current, err := s.repo.GetTenantOverrides(ctx, tenantID)
	if err != nil {
		return nil, err
	}

	next := *current
	if update.FeatureFlags != nil {
		next.FeatureFlags = maps.Clone(update.FeatureFlags)
	}
	if update.Security != nil {
		security := *update.Security
		next.Security = &security
	}
	if update.SMTP != nil {
		smtp := *update.SMTP
		stored := ""
		// The limits on a school's server stay until a super admin actually points it elsewhere.
		smtp.ManagedBySchool = false
		if current.SMTP != nil {
			stored = current.SMTP.Password
			smtp.ManagedBySchool = current.SMTP.ManagedBySchool && current.SMTP.Host == smtp.Host && current.SMTP.Port == smtp.Port
		}
		if smtp.Password, err = s.sealTenantSecret(smtp.Password, stored); err != nil {
			return nil, fmt.Errorf("failed to encrypt SMTP password: %w", err)
		}
		next.SMTP = &smtp
	}
	if update.SMS != nil {
		sms := *update.SMS
		stored := ""
		if current.SMS != nil {
			stored = current.SMS.AuthToken
		}
		if sms.AuthToken, err = s.sealTenantSecret(sms.AuthToken, stored); err != nil {
			return nil, fmt.Errorf("failed to encrypt SMS auth token: %w", err)
		}
		next.SMS = &sms
	}
	if err := next.Validate(); err != nil {
		return nil, err
	}

	if err := s.saveTenantOverrides(ctx, tenantID, &next, "updated", operatorID, operatorName); err != nil {
		return nil, err
	}
	return s.GetTenantSettings(ctx, tenantID)
}

// sealTenantSecret encrypts a credential sent for a school, keeping the school's stored one when the
// form sent the mask or nothing.
func (s *PlatformService) sealTenantSecret(secret string, stored string) (string, error) {
	if secret == domain.SecretMask || secret == "" {
		secret = stored
	}
	return s.sealIfNeeded(secret, stored)
}

// ResetTenantOverrideSection puts one section of a school back to inheriting the global value.
func (s *PlatformService) ResetTenantOverrideSection(ctx context.Context, tenantID string, section string, operatorID string, operatorName string) (*TenantSettingsDTO, error) {
	if !domain.IsOverridableSection(section) {
		return nil, domain.ErrSectionNotOverridable
	}
	if err := s.requireTenant(ctx, tenantID); err != nil {
		return nil, err
	}
	current, err := s.repo.GetTenantOverrides(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	if err := s.saveTenantOverrides(ctx, tenantID, current.WithoutSection(section), "reset", operatorID, operatorName); err != nil {
		return nil, err
	}
	return s.GetTenantSettings(ctx, tenantID)
}

// saveTenantOverrides stores overrides with their activity record and event, all or nothing. The
// activity names the sections only, never their values.
func (s *PlatformService) saveTenantOverrides(ctx context.Context, tenantID string, overrides *domain.TenantSettingsOverrides, action string, operatorID string, operatorName string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.PlatformRepository, tx pgx.Tx) error {
		if err := txRepo.SaveTenantOverrides(ctx, tenantID, overrides); err != nil {
			return err
		}
		if err := txRepo.RecordActivity(ctx, &domain.SystemActivityEvent{
			ID:          uuid.New().String(),
			EventType:   "TENANT_SETTINGS_OVERRIDES_UPDATED",
			Description: fmt.Sprintf("School settings overrides %s by %s", action, operatorName),
			TenantID:    tenantID,
			ActorID:     operatorID,
			ActorName:   operatorName,
			Metadata: map[string]any{
				"feature_flags_overridden": overrides.FeatureFlags != nil,
				"security_overridden":      overrides.Security != nil,
				"smtp_overridden":          overrides.SMTP != nil,
				"sms_overridden":           overrides.SMS != nil,
			},
			CreatedAt: time.Now(),
		}); err != nil {
			return fmt.Errorf("failed to record settings-override activity: %w", err)
		}
		return s.publish(ctx, tx, domain.EventPlatformSettingsUpdated, tenantID, domain.SettingsUpdatedPayload{OperatorID: operatorID})
	})
}
