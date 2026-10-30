package platform_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/platform/domain"
	"github.com/ratanachh/skool-management/internal/platform/service"
	"github.com/ratanachh/skool-management/pkg/config"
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

func TestUpdateSettings_LocalizationTab(t *testing.T) {
	ctx := context.Background()
	repo := newMockPlatformRepository()
	svc := newPlatformServiceForTest(&config.Config{}, repo)
	if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
		t.Fatal(err)
	}
	before := storedSettings(t, repo)

	loc := &domain.LocalizationConfig{DefaultTimezone: "Asia/Bangkok", DefaultCurrency: "THB", DateFormat: "DD/MM/YYYY", DefaultLanguage: "km", SupportedLanguages: []string{"km", "en"}}
	if _, err := svc.UpdateSettings(ctx, service.UpdatePlatformSettingsDTO{Localization: loc}, "admin", "Admin"); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	after := storedSettings(t, repo)
	if after.Localization.DefaultTimezone != "Asia/Bangkok" || after.Localization.DefaultCurrency != "THB" || after.Localization.DefaultLanguage != "km" {
		t.Errorf("localization = %+v", after.Localization)
	}
	if after.General != before.General {
		t.Error("general changed")
	}

	bad := *loc
	bad.DefaultTimezone = "Not/AZone"
	if _, err := svc.UpdateSettings(ctx, service.UpdatePlatformSettingsDTO{Localization: &bad}, "admin", "Admin"); !errors.Is(err, domain.ErrInvalidTimezone) {
		t.Fatalf("err = %v, want ErrInvalidTimezone", err)
	}
	if got := storedSettings(t, repo).Localization.DefaultTimezone; got != "Asia/Bangkok" {
		t.Errorf("rejected update was saved: timezone = %s", got)
	}
}
