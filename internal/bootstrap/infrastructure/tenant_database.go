package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	platform "github.com/ratanachh/skool-management/internal/platform/defaults"
	platformDomain "github.com/ratanachh/skool-management/internal/platform/domain"
	platformInfra "github.com/ratanachh/skool-management/internal/platform/infrastructure"
	tenantDomain "github.com/ratanachh/skool-management/internal/tenant/domain"
	tenantInfra "github.com/ratanachh/skool-management/internal/tenant/infrastructure"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/database"
)

// EnsureTenantDatabase applies the tenant database's migrations and fills it. It can't wait for
// tenant-service to create the tables, because tenant-service only starts after this program finishes.
// Migrating twice is safe, so tenant-service finds nothing left to do. A failed seed is only logged, as
// the rest can still be useful, but there's nothing to seed without the tables.
func (Seeds) EnsureTenantDatabase(ctx context.Context, dbURL string, demoData bool) error {
	if err := database.RunMigrations(dbURL, tenantMigrations.MigrationFiles, "."); err != nil {
		return fmt.Errorf("failed to apply tenant migrations: %w", err)
	}
	if demoData {
		if err := ensureSeedTenants(ctx, dbURL); err != nil {
			log.Printf("bootstrap-service: warning: failed to ensure seed tenants: %v", err)
		}
	}
	if err := ensureSeedPlatformSettings(ctx, dbURL); err != nil {
		log.Printf("bootstrap-service: warning: failed to ensure platform settings: %v", err)
	}
	if demoData {
		if err := ensureDemoSMTP(ctx, dbURL); err != nil {
			log.Printf("bootstrap-service: warning: failed to point demo email at the local mail catcher: %v", err)
		}
	}
	return nil
}

func ensureSeedTenants(ctx context.Context, dbURL string) error {
	var tenantRecords []SeedTenantRecord
	if err := json.Unmarshal(SeedTenantsJSON, &tenantRecords); err != nil {
		return fmt.Errorf("failed to decode embedded seed tenants JSON: %w", err)
	}

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		return fmt.Errorf("failed to connect to tenant database: %w", err)
	}
	defer pool.Close()

	repo, err := tenantInfra.NewPostgresTenantRepository(ctx, pool)
	if err != nil {
		return fmt.Errorf("failed to set up tenant repository: %w", err)
	}

	trialDays := seedTrialDays(ctx, pool)
	for _, t := range tenantRecords {
		var exists bool
		if err := pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM tenants WHERE subdomain = $1)", t.Subdomain).Scan(&exists); err != nil {
			log.Printf("bootstrap-service: warning: failed to check tenant %s: %v", t.Subdomain, err)
			continue
		}
		if exists {
			log.Printf("bootstrap-service: tenant %s already exists, skipping", t.Subdomain)
			continue
		}

		tenant := &tenantDomain.SchoolTenant{
			ID: t.ID, Name: t.Name, Subdomain: t.Subdomain, CustomDomain: t.CustomDomain, RegistrationNo: t.RegistrationNumber,
			Email: t.Email, Phone: t.Phone, Address: t.Address, Status: tenantDomain.TenantStatus(t.Status), PlanID: t.PlanID,
			Branding: tenantDomain.TenantBranding{
				LogoURL: t.Branding.LogoURL, PrimaryColor: t.Branding.PrimaryColor, AccentColor: t.Branding.AccentColor, SchoolMotto: t.Branding.SchoolMotto,
			},
			OnboardingStep: tenantDomain.OnboardingStep(t.OnboardingStep),
			TrialEndsAt:    time.Now().Add(time.Duration(trialDays) * 24 * time.Hour),
			CreatedAt:      time.Now(),
			UpdatedAt:      time.Now(),
		}
		if len(t.Quota) > 0 {
			if err := json.Unmarshal(t.Quota, &tenant.Quota); err != nil {
				log.Printf("bootstrap-service: warning: invalid quota for seed tenant %s: %v", t.Subdomain, err)
				continue
			}
		}
		err = repo.RunInTx(ctx, func(ctx context.Context, txRepo tenantDomain.TenantRepository, _ pgx.Tx) error {
			return txRepo.Save(ctx, tenant)
		})
		if err != nil {
			log.Printf("bootstrap-service: warning: failed to insert seed tenant %s: %v", t.Subdomain, err)
			continue
		}
		log.Printf("bootstrap-service: ensured seed tenant %s (%s)", t.Subdomain, t.Name)
	}

	return nil
}

// seedTrialDays returns the trial length saved in platform settings. On a fresh database they aren't
// seeded yet, and seed schools get the same 30 days the seeded settings hold.
func seedTrialDays(ctx context.Context, pool *pgxpool.Pool) int {
	const defaultTrialDays = 30
	repo, err := platformInfra.NewPostgresPlatformRepository(ctx, pool)
	if err != nil {
		return defaultTrialDays
	}
	settings, err := repo.GetSettings(ctx)
	if err != nil || settings.Subscription.DefaultTrialDays <= 0 {
		return defaultTrialDays
	}
	return settings.Subscription.DefaultTrialDays
}

func ensureSeedPlatformSettings(ctx context.Context, dbURL string) error {
	var settings platformDomain.PlatformSettings
	if err := json.Unmarshal(platform.DefaultSettingsJSON, &settings); err != nil {
		return fmt.Errorf("failed to decode platform settings JSON: %w", err)
	}

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		return fmt.Errorf("failed to connect to platform database: %w", err)
	}
	defer pool.Close()

	repo, err := platformInfra.NewPostgresPlatformRepository(ctx, pool)
	if err != nil {
		return fmt.Errorf("failed to set up platform settings repository: %w", err)
	}
	if _, err := repo.GetSettings(ctx); err == nil {
		log.Printf("bootstrap-service: platform settings already exist, skipping")
		return nil
	} else if !errors.Is(err, platformDomain.ErrSettingsNotFound) {
		return fmt.Errorf("failed to check platform settings: %w", err)
	}

	if err := repo.SaveSettings(ctx, &settings); err != nil {
		return fmt.Errorf("failed to insert default platform settings: %w", err)
	}
	log.Printf("bootstrap-service: ensured default platform settings (global_settings)")
	return nil
}
