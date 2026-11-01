package platform_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/platform/domain"
)

func fullSettings() *domain.PlatformSettings {
	end := time.Date(2026, 11, 1, 8, 30, 0, 0, time.UTC)
	return &domain.PlatformSettings{
		General:      domain.GeneralConfig{PlatformName: `Skool "Cloud"`, SupportEmail: "s@x.io"},
		Security:     domain.SecurityPolicyConfig{MinPasswordLength: 10, RequireNumbers: true, MFAEnforcement: "OPTIONAL"},
		Storage:      domain.StorageConfig{Provider: "S3", SecretKey: "k", MaxUploadSizeMB: 25, AllowedMIMETypes: []string{"image/png", "application/pdf"}},
		Subscription: domain.SubscriptionDefaultsConfig{DefaultTrialDays: 30, DefaultStorageMB: 10240},
		FeatureFlags: map[string]bool{"on": true, "off": false},
		SMTP:         domain.SMTPConfig{Host: "smtp.x.io", Port: 587, Password: "enc:v1:abc", IsEnabled: true},
		SMS:          domain.SMSConfig{Provider: "TWILIO", AuthToken: "t", IsEnabled: false},
		Localization: domain.LocalizationConfig{DefaultTimezone: "UTC", DefaultCurrency: "USD", SupportedLanguages: []string{"en", "km"}},
		Maintenance:  domain.MaintenanceConfig{NoticeMessage: "back soon", EstimatedEndAt: &end, AllowedIPs: []string{"::1"}},
		BackupSchedule: domain.BackupScheduleConfig{
			IsEnabled: true, Frequency: "DAILY", BackupTimeUTC: "02:00", RetentionDays: 30,
		},
	}
}

func TestSettingsFields_RoundTrip(t *testing.T) {
	tests := []struct {
		name     string
		settings *domain.PlatformSettings
		want     *domain.PlatformSettings
	}{
		{name: "every section with lists, a time and flags", settings: fullSettings(), want: fullSettings()},
		{
			name:     "empty settings read back with a usable flag map",
			settings: &domain.PlatformSettings{},
			want:     &domain.PlatformSettings{FeatureFlags: map[string]bool{}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fields, err := tt.settings.ToFields()
			if err != nil {
				t.Fatal(err)
			}
			got, err := domain.SettingsFromFields(fields)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				gotJSON, _ := json.Marshal(got)
				wantJSON, _ := json.Marshal(tt.want)
				t.Errorf("got %s\nwant %s", gotJSON, wantJSON)
			}
		})
	}
}

func TestSettingsFields_AreFlat(t *testing.T) {
	fields, err := fullSettings().ToFields()
	if err != nil {
		t.Fatal(err)
	}
	find := func(section string, name string) *domain.SettingField {
		for i := range fields {
			if fields[i].Section == section && fields[i].Name == name {
				return &fields[i]
			}
		}
		return nil
	}
	tests := []struct {
		section, name, value, valueType string
	}{
		{domain.SectionGeneral, "platform_name", `Skool "Cloud"`, domain.SettingTypeString},
		{domain.SectionSMTP, "port", "587", domain.SettingTypeNumber},
		{domain.SectionSMTP, "is_enabled", "true", domain.SettingTypeBoolean},
		{domain.SectionFeatureFlags, "off", "false", domain.SettingTypeBoolean},
		{domain.SectionLocalization, "supported_languages", `["en","km"]`, domain.SettingTypeJSON},
		{domain.SectionMaintenance, "estimated_end_at", "2026-11-01T08:30:00Z", domain.SettingTypeString},
	}
	for _, tt := range tests {
		got := find(tt.section, tt.name)
		if got == nil || got.Value != tt.value || got.Type != tt.valueType {
			t.Errorf("%s.%s = %+v, want %q of type %s", tt.section, tt.name, got, tt.value, tt.valueType)
		}
	}
	if got := find(domain.SectionStorage, "endpoint"); got != nil {
		t.Errorf("an omitted empty value got a field: %+v", got)
	}
}

func TestSettingsFromFields_BadValues(t *testing.T) {
	tests := []struct {
		name  string
		field domain.SettingField
	}{
		{name: "not JSON", field: domain.SettingField{Section: domain.SectionSMTP, Name: "port", Value: "not-a-number", Type: domain.SettingTypeNumber}},
		{name: "wrong type", field: domain.SettingField{Section: domain.SectionSMTP, Name: "port", Value: "true", Type: domain.SettingTypeBoolean}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := domain.SettingsFromFields([]domain.SettingField{tt.field}); err == nil {
				t.Error("expected an error instead of a silently empty setting")
			}
		})
	}

	t.Run("an error never contains the value", func(t *testing.T) {
		_, err := domain.SettingsFromFields([]domain.SettingField{{Section: domain.SectionSMS, Name: "auth_token", Value: "s3cret-value", Type: domain.SettingTypeJSON}})
		if err == nil || strings.Contains(err.Error(), "s3cret-value") {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("an unknown section is ignored", func(t *testing.T) {
		if _, err := domain.SettingsFromFields([]domain.SettingField{{Section: "future", Name: "x", Value: "1", Type: domain.SettingTypeNumber}}); err != nil {
			t.Error(err)
		}
	})
}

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
