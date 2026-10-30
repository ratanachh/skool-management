package platform_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/platform/domain"
	"github.com/ratanachh/skool-management/internal/platform/infrastructure"
	"github.com/ratanachh/skool-management/internal/platform/service"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// storedSettings reads the raw (unmasked) settings straight from the repository.
func storedSettings(t *testing.T, repo domain.PlatformRepository) *domain.PlatformSettings {
	t.Helper()
	s, err := repo.GetSettings(context.Background())
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	return s
}

// TestUpdateSettings_OnlyChangesSentSections covers the settings page, which saves one tab at a
// time and sends only that tab's section.
func TestUpdateSettings_OnlyChangesSentSections(t *testing.T) {
	tests := []struct {
		name  string
		dto   service.UpdatePlatformSettingsDTO
		check func(t *testing.T, before *domain.PlatformSettings, after *domain.PlatformSettings)
	}{
		{
			name: "general tab only",
			dto:  service.UpdatePlatformSettingsDTO{General: &domain.GeneralConfig{PlatformName: "Renamed", SupportEmail: "help@example.com"}},
			check: func(t *testing.T, before *domain.PlatformSettings, after *domain.PlatformSettings) {
				if after.General.PlatformName != "Renamed" || after.General.SupportEmail != "help@example.com" {
					t.Errorf("general = %+v", after.General)
				}
				if after.Localization.DefaultTimezone != before.Localization.DefaultTimezone || after.Localization.DefaultCurrency != before.Localization.DefaultCurrency {
					t.Errorf("localization changed: %+v -> %+v", before.Localization, after.Localization)
				}
				if after.Security != before.Security || after.Storage.BucketName != before.Storage.BucketName || after.SMTP.Host != before.SMTP.Host {
					t.Error("another section changed")
				}
			},
		},
		{
			name: "security tab only",
			dto:  service.UpdatePlatformSettingsDTO{Security: &domain.SecurityPolicyConfig{MinPasswordLength: 12, MaxLoginAttempts: 3}},
			check: func(t *testing.T, before *domain.PlatformSettings, after *domain.PlatformSettings) {
				if after.Security.MinPasswordLength != 12 || after.Security.MaxLoginAttempts != 3 {
					t.Errorf("security = %+v", after.Security)
				}
				if after.General.PlatformName != before.General.PlatformName {
					t.Error("general changed")
				}
			},
		},
		{
			name: "smtp tab with masked password keeps the stored password",
			dto:  service.UpdatePlatformSettingsDTO{SMTP: &domain.SMTPConfig{IsEnabled: true, Host: "smtp.example.com", Port: 587, FromEmail: "no-reply@example.com", Password: "********"}},
			check: func(t *testing.T, before *domain.PlatformSettings, after *domain.PlatformSettings) {
				if after.SMTP.Host != "smtp.example.com" || after.SMTP.Password != before.SMTP.Password {
					t.Errorf("smtp = %+v, want stored password %q kept", after.SMTP, before.SMTP.Password)
				}
			},
		},
		{
			name: "feature flags only",
			dto:  service.UpdatePlatformSettingsDTO{FeatureFlags: map[string]bool{"enable_khqr_payments": true}},
			check: func(t *testing.T, before *domain.PlatformSettings, after *domain.PlatformSettings) {
				if len(after.FeatureFlags) != 1 || !after.FeatureFlags["enable_khqr_payments"] {
					t.Errorf("flags = %v", after.FeatureFlags)
				}
				if after.Localization.DefaultCurrency != before.Localization.DefaultCurrency {
					t.Error("localization changed")
				}
			},
		},
		{
			name: "empty payload changes nothing",
			dto:  service.UpdatePlatformSettingsDTO{},
			check: func(t *testing.T, before *domain.PlatformSettings, after *domain.PlatformSettings) {
				if after.General != before.General || after.Localization.DefaultTimezone != before.Localization.DefaultTimezone || after.SMTP != before.SMTP {
					t.Error("settings changed")
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newMockPlatformRepository()
			svc := newPlatformServiceForTest(&config.Config{}, repo)
			ctx := context.Background()
			if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
				t.Fatal(err)
			}
			// Give the stored SMTP config a real password to check it survives.
			seeded := storedSettings(t, repo)
			seeded.SMTP.Password = "stored-secret"
			if err := repo.SaveSettings(ctx, seeded); err != nil {
				t.Fatal(err)
			}
			before := storedSettings(t, repo)

			if _, err := svc.UpdateSettings(ctx, tt.dto, "admin", "Admin"); err != nil {
				t.Fatalf("UpdateSettings: %v", err)
			}
			tt.check(t, before, storedSettings(t, repo))
		})
	}
}

func TestUpdateSettings_ValidatesMergedResult(t *testing.T) {
	ctx := context.Background()

	t.Run("sent section that is invalid is rejected and nothing is saved", func(t *testing.T) {
		repo := newMockPlatformRepository()
		svc := newPlatformServiceForTest(&config.Config{}, repo)
		_ = svc.SyncInitialPlatformSettings(ctx)
		before := storedSettings(t, repo)

		_, err := svc.UpdateSettings(ctx, service.UpdatePlatformSettingsDTO{Localization: &domain.LocalizationConfig{}}, "admin", "Admin")
		if !errors.Is(err, domain.ErrInvalidLocalization) {
			t.Fatalf("err = %v, want ErrInvalidLocalization", err)
		}
		if after := storedSettings(t, repo); after.Localization.DefaultTimezone != before.Localization.DefaultTimezone {
			t.Error("invalid update was saved")
		}
	})

	t.Run("first save with nothing stored still needs localization", func(t *testing.T) {
		repo := newMockPlatformRepository()
		svc := newPlatformServiceForTest(&config.Config{}, repo)
		_, err := svc.UpdateSettings(ctx, service.UpdatePlatformSettingsDTO{General: &domain.GeneralConfig{PlatformName: "X"}}, "admin", "Admin")
		if !errors.Is(err, domain.ErrInvalidLocalization) {
			t.Fatalf("err = %v, want ErrInvalidLocalization", err)
		}
	})
}

func TestUpdateSettings_PartialUpdateOnPostgres(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanup()
	ctx := context.Background()
	repo, err := infrastructure.NewPostgresPlatformRepository(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	svc := service.NewPlatformService(&config.Config{}, repo, repo, outbox.NewStore())
	if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
		t.Fatal(err)
	}
	before := storedSettings(t, repo)

	// Exactly what the web client's General Branding tab sends.
	dto := service.UpdatePlatformSettingsDTO{General: &domain.GeneralConfig{
		PlatformName: "Skool Cloud", PlatformTagline: "Run your school", SupportEmail: "support@skool.example",
	}}
	if _, err := svc.UpdateSettings(ctx, dto, "usr-super-admin-001", "Super Administrator"); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}

	after := storedSettings(t, repo)
	if after.General.PlatformName != "Skool Cloud" || after.General.PlatformTagline != "Run your school" {
		t.Errorf("general = %+v", after.General)
	}
	if after.Localization.DefaultTimezone != before.Localization.DefaultTimezone || after.Localization.DefaultCurrency != before.Localization.DefaultCurrency {
		t.Errorf("localization = %+v, want %+v", after.Localization, before.Localization)
	}
	if after.Security != before.Security || after.BackupSchedule != before.BackupSchedule {
		t.Error("other sections changed")
	}
}
