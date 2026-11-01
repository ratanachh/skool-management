package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ratanachh/skool-management/internal/platform/domain"
)

// PublicInfoDTO is what anyone may know about the platform, shown on sign-in pages and in email. Fields
// are listed one by one so a setting added to GeneralConfig is never made public by accident.
type PublicInfoDTO struct {
	PlatformName      string `json:"platform_name"`
	PlatformTagline   string `json:"platform_tagline"`
	SupportEmail      string `json:"support_email"`
	SupportPhone      string `json:"support_phone"`
	LogoURL           string `json:"logo_url"`
	FaviconURL        string `json:"favicon_url"`
	TermsOfServiceURL string `json:"terms_of_service_url"`
	PrivacyPolicyURL  string `json:"privacy_policy_url"`
	// How the platform shows dates and which languages it offers.
	DateFormat         string   `json:"date_format"`
	DefaultLanguage    string   `json:"default_language"`
	SupportedLanguages []string `json:"supported_languages"`
}

// PublicMaintenanceDTO is the maintenance state anyone may read. The addresses that may pass during
// maintenance are left out.
type PublicMaintenanceDTO struct {
	IsActive       bool       `json:"is_active"`
	NoticeMessage  string     `json:"notice_message"`
	EstimatedEndAt *time.Time `json:"estimated_end_at,omitempty"`
}

// UploadLimitsDTO are the upload rules the gateway applies. A zero size or an empty list means no rule.
type UploadLimitsDTO struct {
	MaxUploadSizeMB  int      `json:"max_upload_size_mb"`
	AllowedMIMETypes []string `json:"allowed_mime_types"`
}

// GatewayPolicyDTO is what the gateway enforces on every request.
type GatewayPolicyDTO struct {
	Maintenance domain.MaintenanceConfig `json:"maintenance"`
	Uploads     UploadLimitsDTO          `json:"uploads"`
}

// GetPublicInfo returns the platform's public identity. Before settings are seeded it is empty, and
// callers fall back to their own defaults.
func (s *PlatformService) GetPublicInfo(ctx context.Context) (*PublicInfoDTO, error) {
	settings, err := s.globalForOverrides(ctx)
	if err != nil {
		return nil, err
	}
	general := settings.General
	return &PublicInfoDTO{
		PlatformName:      general.PlatformName,
		PlatformTagline:   general.PlatformTagline,
		SupportEmail:      general.SupportEmail,
		SupportPhone:      general.SupportPhone,
		LogoURL:           general.LogoURL,
		FaviconURL:        general.FaviconURL,
		TermsOfServiceURL: general.TermsOfServiceURL,
		PrivacyPolicyURL:  general.PrivacyPolicyURL,

		DateFormat:         settings.Localization.DateFormat,
		DefaultLanguage:    settings.Localization.DefaultLanguage,
		SupportedLanguages: settings.Localization.SupportedLanguages,
	}, nil
}

// GetGatewayPolicy returns what the gateway enforces. A failed read is an error, not "no maintenance", so
// the gateway can keep the last value it knows.
func (s *PlatformService) GetGatewayPolicy(ctx context.Context) (*GatewayPolicyDTO, error) {
	settings, err := s.repo.GetSettings(ctx)
	if errors.Is(err, domain.ErrSettingsNotFound) {
		return &GatewayPolicyDTO{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load gateway policy: %w", err)
	}
	return &GatewayPolicyDTO{
		Maintenance: settings.Maintenance,
		Uploads: UploadLimitsDTO{
			MaxUploadSizeMB:  settings.Storage.MaxUploadSizeMB,
			AllowedMIMETypes: settings.Storage.AllowedMIMETypes,
		},
	}, nil
}

// effectiveFor returns the settings in effect for a school. An empty tenantID means the global ones, as
// for a super admin, who belongs to no school.
func (s *PlatformService) effectiveFor(ctx context.Context, tenantID string) (*domain.PlatformSettings, error) {
	global, err := s.globalForOverrides(ctx)
	if err != nil {
		return nil, err
	}
	if tenantID == "" {
		return global, nil
	}
	overrides, err := s.repo.GetTenantOverrides(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	return overrides.Apply(global), nil
}

// GetEffectiveSecurity returns the security policy in effect for a school, or the global one for an
// empty tenantID.
func (s *PlatformService) GetEffectiveSecurity(ctx context.Context, tenantID string) (*domain.SecurityPolicyConfig, error) {
	settings, err := s.effectiveFor(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	return &settings.Security, nil
}

// GetEffectiveFeatureFlags returns the feature flags in effect for a school, or the global ones for an
// empty tenantID.
func (s *PlatformService) GetEffectiveFeatureFlags(ctx context.Context, tenantID string) (map[string]bool, error) {
	settings, err := s.effectiveFor(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	return settings.FeatureFlags, nil
}

// GetNewSchoolDefaults returns the settings a new school starts from. Before settings are seeded they
// are empty.
func (s *PlatformService) GetNewSchoolDefaults(ctx context.Context) (*domain.SubscriptionDefaultsConfig, *domain.LocalizationConfig, error) {
	settings, err := s.globalForOverrides(ctx)
	if err != nil {
		return nil, nil, err
	}
	return &settings.Subscription, &settings.Localization, nil
}
