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
