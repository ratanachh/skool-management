package domain_test

import (
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/platform/domain"
)

func TestLocalizationConfig_Validate(t *testing.T) {
	valid := domain.LocalizationConfig{DefaultTimezone: "Asia/Phnom_Penh", DefaultCurrency: "KHR", DateFormat: "DD/MM/YYYY", DefaultLanguage: "km", SupportedLanguages: []string{"en", "km"}}
	tests := []struct {
		name   string
		modify func(l *domain.LocalizationConfig)
		want   error
	}{
		{name: "valid", modify: func(l *domain.LocalizationConfig) {}},
		{name: "UTC is a valid zone", modify: func(l *domain.LocalizationConfig) { l.DefaultTimezone = "UTC" }},
		{name: "no supported list skips the language check", modify: func(l *domain.LocalizationConfig) { l.SupportedLanguages = nil }},
		{name: "missing timezone", modify: func(l *domain.LocalizationConfig) { l.DefaultTimezone = " " }, want: domain.ErrInvalidLocalization},
		{name: "missing currency", modify: func(l *domain.LocalizationConfig) { l.DefaultCurrency = "" }, want: domain.ErrInvalidLocalization},
		{name: "unknown timezone", modify: func(l *domain.LocalizationConfig) { l.DefaultTimezone = "Mars/Olympus_Mons" }, want: domain.ErrInvalidTimezone},
		{name: "host-local zone", modify: func(l *domain.LocalizationConfig) { l.DefaultTimezone = "Local" }, want: domain.ErrInvalidTimezone},
		{name: "lowercase currency", modify: func(l *domain.LocalizationConfig) { l.DefaultCurrency = "usd" }, want: domain.ErrInvalidCurrency},
		{name: "currency symbol", modify: func(l *domain.LocalizationConfig) { l.DefaultCurrency = "$" }, want: domain.ErrInvalidCurrency},
		{name: "default language not supported", modify: func(l *domain.LocalizationConfig) { l.SupportedLanguages = []string{"en"} }, want: domain.ErrInvalidDefaultLanguage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := valid
			l.SupportedLanguages = append([]string(nil), valid.SupportedLanguages...)
			tt.modify(&l)
			if err := l.Validate(); !errors.Is(err, tt.want) {
				t.Errorf("Validate() = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestSecurityPolicy_Validate(t *testing.T) {
	tests := []struct {
		name   string
		policy domain.SecurityPolicyConfig
		want   error
	}{
		{name: "valid", policy: domain.SecurityPolicyConfig{MinPasswordLength: 8, MFAEnforcement: "REQUIRED_FOR_ALL"}},
		{name: "unset values", policy: domain.SecurityPolicyConfig{}},
		{name: "short minimum", policy: domain.SecurityPolicyConfig{MinPasswordLength: 4}, want: domain.ErrInvalidSecurityPolicy},
		{name: "unknown MFA level", policy: domain.SecurityPolicyConfig{MFAEnforcement: "SOMETIMES"}, want: domain.ErrInvalidMFAEnforcement},
		{name: "negative attempts", policy: domain.SecurityPolicyConfig{MaxLoginAttempts: -1}, want: domain.ErrInvalidSecurityLimits},
		{name: "negative lockout", policy: domain.SecurityPolicyConfig{LockoutDurationMins: -1}, want: domain.ErrInvalidSecurityLimits},
		{name: "negative session", policy: domain.SecurityPolicyConfig{SessionTimeoutMins: -1}, want: domain.ErrInvalidSecurityLimits},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.policy.Validate(); !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestSMTPConfig_Validate(t *testing.T) {
	tests := []struct {
		name string
		smtp domain.SMTPConfig
		want error
	}{
		{name: "disabled allows incomplete", smtp: domain.SMTPConfig{IsEnabled: false}, want: nil},
		{name: "missing host", smtp: domain.SMTPConfig{IsEnabled: true, Port: 587, FromEmail: "a@b.c", Encryption: domain.SMTPEncryptionTLS}, want: domain.ErrInvalidSMTPConfig},
		{name: "bad port", smtp: domain.SMTPConfig{IsEnabled: true, Host: "smtp.local", Port: 0, FromEmail: "a@b.c", Encryption: domain.SMTPEncryptionTLS}, want: domain.ErrInvalidSMTPConfig},
		{name: "missing from", smtp: domain.SMTPConfig{IsEnabled: true, Host: "smtp.local", Port: 587, Encryption: domain.SMTPEncryptionTLS}, want: domain.ErrInvalidSMTPConfig},
		{name: "unknown encryption", smtp: domain.SMTPConfig{IsEnabled: true, Host: "smtp.local", Port: 587, FromEmail: "a@b.c", Encryption: "STARTTLS"}, want: domain.ErrInvalidSMTPEncryption},
		{name: "valid tls", smtp: domain.SMTPConfig{IsEnabled: true, Host: "smtp.local", Port: 587, FromEmail: "a@b.c", Encryption: domain.SMTPEncryptionTLS}, want: nil},
		{name: "valid ssl", smtp: domain.SMTPConfig{IsEnabled: true, Host: "smtp.local", Port: 465, FromEmail: "a@b.c", Encryption: domain.SMTPEncryptionSSL}, want: nil},
		{name: "valid none", smtp: domain.SMTPConfig{IsEnabled: true, Host: "smtp.local", Port: 25, FromEmail: "a@b.c", Encryption: domain.SMTPEncryptionNone}, want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.smtp.Validate(); !errors.Is(err, tt.want) {
				t.Errorf("Validate() = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestPlatformSettings_Validate(t *testing.T) {
	valid := func() domain.PlatformSettings {
		return domain.PlatformSettings{
			Localization: domain.LocalizationConfig{
				DefaultTimezone:    "Asia/Phnom_Penh",
				DefaultCurrency:    "USD",
				DefaultLanguage:    "en",
				SupportedLanguages: []string{"en", "km"},
			},
		}
	}
	tests := []struct {
		name  string
		build func(*domain.PlatformSettings)
		want  error
	}{
		{name: "valid defaults", build: func(*domain.PlatformSettings) {}, want: nil},
		{name: "bad security", build: func(s *domain.PlatformSettings) { s.Security.MinPasswordLength = 4 }, want: domain.ErrInvalidSecurityPolicy},
		{name: "empty feature flag name", build: func(s *domain.PlatformSettings) { s.FeatureFlags = map[string]bool{"": true} }, want: domain.ErrInvalidFeatureFlagName},
		{name: "negative storage limit", build: func(s *domain.PlatformSettings) { s.Storage.MaxUploadSizeMB = -1 }, want: domain.ErrInvalidStorageConfig},
		{name: "negative trial days", build: func(s *domain.PlatformSettings) { s.Subscription.DefaultTrialDays = -1 }, want: domain.ErrInvalidSubscriptionConfig},
		{name: "bad smtp", build: func(s *domain.PlatformSettings) { s.SMTP.IsEnabled = true }, want: domain.ErrInvalidSMTPConfig},
		{name: "bad localization", build: func(s *domain.PlatformSettings) { s.Localization.DefaultCurrency = "us" }, want: domain.ErrInvalidCurrency},
		{name: "bad backup frequency", build: func(s *domain.PlatformSettings) {
			s.BackupSchedule = domain.BackupScheduleConfig{IsEnabled: true, Frequency: "HOURLY"}
		}, want: domain.ErrInvalidBackupSchedule},
		{name: "valid backup frequency", build: func(s *domain.PlatformSettings) {
			s.BackupSchedule = domain.BackupScheduleConfig{IsEnabled: true, Frequency: "daily"}
		}, want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := valid()
			tt.build(&s)
			if err := s.Validate(); !errors.Is(err, tt.want) {
				t.Errorf("Validate() = %v, want %v", err, tt.want)
			}
		})
	}
}
