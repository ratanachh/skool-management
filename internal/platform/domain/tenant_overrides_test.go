package domain_test

import (
	"reflect"
	"testing"

	"github.com/ratanachh/skool-management/internal/platform/domain"
)

func TestTenantOverrides_Apply(t *testing.T) {
	global := fullSettings()
	schoolSMTP := domain.SMTPConfig{Host: "mail.school.edu", Port: 25, IsEnabled: true}

	tests := []struct {
		name      string
		overrides domain.TenantSettingsOverrides
		check     func(t *testing.T, got *domain.PlatformSettings)
	}{
		{
			name: "no overrides inherit everything",
			check: func(t *testing.T, got *domain.PlatformSettings) {
				if !reflect.DeepEqual(got, global) {
					t.Errorf("got %+v", got)
				}
			},
		},
		{
			name:      "flags combine key by key",
			overrides: domain.TenantSettingsOverrides{FeatureFlags: map[string]bool{"on": false, "school_only": true}},
			check: func(t *testing.T, got *domain.PlatformSettings) {
				want := map[string]bool{"on": false, "off": false, "school_only": true}
				if !reflect.DeepEqual(got.FeatureFlags, want) {
					t.Errorf("flags = %v, want %v", got.FeatureFlags, want)
				}
			},
		},
		{
			name:      "an SMTP override never inherits the global password",
			overrides: domain.TenantSettingsOverrides{SMTP: &schoolSMTP},
			check: func(t *testing.T, got *domain.PlatformSettings) {
				if got.SMTP.Host != "mail.school.edu" || got.SMTP.Password != "" {
					t.Errorf("smtp = %+v", got.SMTP)
				}
			},
		},
		{
			name:      "an SMS override never inherits the global token",
			overrides: domain.TenantSettingsOverrides{SMS: &domain.SMSConfig{Provider: "LOCAL_GATEWAY"}},
			check: func(t *testing.T, got *domain.PlatformSettings) {
				if got.SMS.Provider != "LOCAL_GATEWAY" || got.SMS.AuthToken != "" {
					t.Errorf("sms = %+v", got.SMS)
				}
			},
		},
		{
			name:      "a security override replaces the whole section",
			overrides: domain.TenantSettingsOverrides{Security: &domain.SecurityPolicyConfig{MinPasswordLength: 14}},
			check: func(t *testing.T, got *domain.PlatformSettings) {
				if got.Security.MinPasswordLength != 14 || got.Security.RequireNumbers {
					t.Errorf("security = %+v", got.Security)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.check(t, tt.overrides.Apply(global))
			if !reflect.DeepEqual(global, fullSettings()) {
				t.Error("Apply changed the global settings")
			}
		})
	}
}

func TestTenantOverrides_FieldsRoundTrip(t *testing.T) {
	overrides := &domain.TenantSettingsOverrides{
		FeatureFlags: map[string]bool{"a": true, "b": false},
		SMTP:         &domain.SMTPConfig{Host: "h", Port: 25, Password: "enc:v1:x"},
	}
	fields, err := overrides.ToFields()
	if err != nil {
		t.Fatal(err)
	}
	// A stray row in a section a school can't override must have no effect.
	fields = append(fields, domain.SettingField{Section: domain.SectionMaintenance, Name: "is_active", Value: "true", Type: domain.SettingTypeBoolean})
	got, err := domain.TenantOverridesFromFields(fields)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, overrides) {
		t.Errorf("got %+v, want %+v", got, overrides)
	}
	if got.Security != nil || got.SMS != nil {
		t.Errorf("sections with no fields must stay nil: %+v", got)
	}
}

func TestIsOverridableSection(t *testing.T) {
	for section, want := range map[string]bool{
		domain.SectionFeatureFlags: true, domain.SectionSecurity: true, domain.SectionSMTP: true, domain.SectionSMS: true,
		domain.SectionMaintenance: false, domain.SectionStorage: false, domain.SectionBackupSchedule: false, domain.SectionGeneral: false,
		domain.SectionLocalization: false, domain.SectionSubscription: false, "nonsense": false,
	} {
		if got := domain.IsOverridableSection(section); got != want {
			t.Errorf("%s = %v, want %v", section, got, want)
		}
	}
}

func TestTenantSettingsOverrides_ValidateAndWithoutSection(t *testing.T) {
	valid := domain.TenantSettingsOverrides{
		FeatureFlags: map[string]bool{"beta": true},
		Security:     &domain.SecurityPolicyConfig{MinPasswordLength: 10},
		SMTP:         &domain.SMTPConfig{IsEnabled: true, Host: "smtp.school", Port: 587, FromEmail: "no@school", Encryption: domain.SMTPEncryptionTLS},
		SMS:          &domain.SMSConfig{Provider: "twilio"},
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid.Validate() = %v, want nil", err)
	}

	badFlag := &domain.TenantSettingsOverrides{FeatureFlags: map[string]bool{"": true}}
	if err := badFlag.Validate(); err == nil {
		t.Error("expected error for empty feature flag name")
	}
	badSec := &domain.TenantSettingsOverrides{Security: &domain.SecurityPolicyConfig{MinPasswordLength: 3}}
	if err := badSec.Validate(); err == nil {
		t.Error("expected error for invalid security policy")
	}
	badSMTP := &domain.TenantSettingsOverrides{SMTP: &domain.SMTPConfig{IsEnabled: true}}
	if err := badSMTP.Validate(); err == nil {
		t.Error("expected error for invalid SMTP config")
	}

	if cleared := valid.WithoutSection(domain.SectionFeatureFlags); cleared.FeatureFlags != nil || valid.FeatureFlags == nil {
		t.Error("WithoutSection(feature_flags) did not return a cleared copy")
	}
	if cleared := valid.WithoutSection(domain.SectionSecurity); cleared.Security != nil || valid.Security == nil {
		t.Error("WithoutSection(security) did not return a cleared copy")
	}
	if cleared := valid.WithoutSection(domain.SectionSMTP); cleared.SMTP != nil || valid.SMTP == nil {
		t.Error("WithoutSection(smtp) did not return a cleared copy")
	}
	if cleared := valid.WithoutSection(domain.SectionSMS); cleared.SMS != nil || valid.SMS == nil {
		t.Error("WithoutSection(sms) did not return a cleared copy")
	}
}
