package infrastructure_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/bootstrap/domain"
	"github.com/ratanachh/skool-management/internal/bootstrap/infrastructure"
	platformDomain "github.com/ratanachh/skool-management/internal/platform/domain"
	platformInfra "github.com/ratanachh/skool-management/internal/platform/infrastructure"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/database"
	"github.com/ratanachh/skool-management/pkg/testutil"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

// An empty database, as on a first start: bootstrap runs before tenant-service, so nothing else has
// created the tables yet.
func TestEnsureTenantDatabase_FromEmpty(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	tests := []struct {
		name        string
		demoData    bool
		wantTenants bool
		wantHost    string
	}{
		{name: "local development with the demo school", demoData: true, wantTenants: true, wantHost: "mailpit"},
		{name: "a real deployment gets settings and no demo data", demoData: false, wantTenants: false, wantHost: "smtp.sendgrid.net"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			pg, err := tcpostgres.Run(ctx, "postgres:16-alpine",
				tcpostgres.WithDatabase("skool_tenant"), tcpostgres.WithUsername("u"), tcpostgres.WithPassword("p"),
				testcontainers.WithWaitStrategy(testutil.PostgresReady()),
			)
			if err != nil {
				testutil.DockerUnavailable(t, testutil.PostgresStartError(err))
			}
			t.Cleanup(func() { _ = pg.Terminate(context.Background()) })
			dbURL, err := pg.ConnectionString(ctx, "sslmode=disable")
			if err != nil {
				t.Fatal(err)
			}

			started := time.Now()
			if err := (infrastructure.Seeds{}).EnsureTenantDatabase(ctx, dbURL, tt.demoData); err != nil {
				t.Fatal(err)
			}
			if elapsed := time.Since(started); elapsed > 20*time.Second {
				t.Errorf("took %s: it must not wait for another service", elapsed)
			}

			pool, err := pgxpool.New(ctx, dbURL)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			count := func(t *testing.T, query string) int {
				t.Helper()
				var n int
				if err := pool.QueryRow(ctx, query).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			smtpHost := func(t *testing.T) string {
				t.Helper()
				var host string
				if err := pool.QueryRow(ctx, `SELECT field_value FROM platform_settings WHERE tenant_id IS NULL AND section = 'smtp' AND field_name = 'host'`).Scan(&host); err != nil {
					t.Fatal(err)
				}
				return host
			}

			tenants := count(t, `SELECT COUNT(*) FROM tenants`)
			if (tenants > 0) != tt.wantTenants {
				t.Errorf("tenants = %d, want some: %v", tenants, tt.wantTenants)
			}
			if tt.wantTenants && count(t, `SELECT COUNT(*) FROM tenants WHERE id = '`+infrastructure.DemoTenantID+`'`) != 1 {
				t.Errorf("the demo school %s wasn't seeded", infrastructure.DemoTenantID)
			}
			if tt.wantTenants {
				if got := count(t, `SELECT COUNT(*) FROM platform_settings WHERE tenant_id = '`+infrastructure.DemoTenantID+`' AND section = 'branding' AND field_name = 'primary_color' AND field_value = '#2563EB'`); got != 1 {
					t.Error("the demo school's branding wasn't seeded")
				}
			}
			settings := count(t, `SELECT COUNT(*) FROM platform_settings WHERE tenant_id IS NULL`)
			if settings == 0 {
				t.Fatal("no platform settings were seeded")
			}
			if sections := count(t, `SELECT COUNT(DISTINCT section) FROM platform_settings WHERE tenant_id IS NULL`); sections != 10 {
				t.Errorf("sections = %d, want all 10", sections)
			}
			if got := smtpHost(t); got != tt.wantHost {
				t.Errorf("SMTP host = %q, want %q", got, tt.wantHost)
			}

			// A later start, and tenant-service's own migration run, must change nothing.
			if _, err := pool.Exec(ctx, `UPDATE platform_settings SET field_value = 'Renamed' WHERE tenant_id IS NULL AND section = 'general' AND field_name = 'platform_name'`); err != nil {
				t.Fatal(err)
			}
			if err := (infrastructure.Seeds{}).EnsureTenantDatabase(ctx, dbURL, tt.demoData); err != nil {
				t.Fatal(err)
			}
			if err := database.RunMigrations(dbURL, tenantMigrations.MigrationFiles, "."); err != nil {
				t.Fatalf("tenant-service's migration run: %v", err)
			}
			if got := count(t, `SELECT COUNT(*) FROM tenants`); got != tenants {
				t.Errorf("tenants went from %d to %d", tenants, got)
			}
			if got := count(t, `SELECT COUNT(*) FROM platform_settings WHERE tenant_id IS NULL`); got != settings {
				t.Errorf("settings went from %d to %d rows", settings, got)
			}
			if got := count(t, `SELECT COUNT(*) FROM platform_settings WHERE field_value = 'Renamed'`); got != 1 {
				t.Error("a second start overwrote saved settings")
			}
		})
	}
}

// Seed schools are created after the migrations have run, so migration 000010's mapping of
// legacy plan names (starter_monthly, growth, ...) never reaches them: each must name a plan that
// exists in subscription_plans, or it has no real plan and can't get a subscription.
func TestEnsureSeedTenants_UseRealPlans(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanup()

	if err := infrastructure.EnsureSeedTenants(ctx, pool.Config().ConnString()); err != nil {
		t.Fatal(err)
	}
	rows, err := pool.Query(ctx, `
		SELECT t.subdomain, t.plan_id
		FROM tenants t
		WHERE NOT EXISTS (SELECT 1 FROM subscription_plans p WHERE p.id = t.plan_id)`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var subdomain, planID string
		if err := rows.Scan(&subdomain, &planID); err != nil {
			t.Fatal(err)
		}
		t.Errorf("seed school %s names plan %q, which is not in subscription_plans", subdomain, planID)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestEnsureSeedTenants_TrialFollowsPlatformSettings(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	tests := []struct {
		name      string
		trialDays int
		wantDays  float64
	}{
		{name: "saved trial length", trialDays: 7, wantDays: 7},
		{name: "settings not seeded yet", wantDays: 30},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
			defer cleanup()
			if tt.trialDays > 0 {
				repo, err := platformInfra.NewPostgresPlatformRepository(ctx, pool)
				if err != nil {
					t.Fatal(err)
				}
				settings := &platformDomain.PlatformSettings{
					ID:           "global_settings",
					Subscription: platformDomain.SubscriptionDefaultsConfig{DefaultTrialDays: tt.trialDays},
				}
				if err := repo.SaveSettings(ctx, settings); err != nil {
					t.Fatal(err)
				}
			}

			before := time.Now()
			if err := infrastructure.EnsureSeedTenants(ctx, pool.Config().ConnString()); err != nil {
				t.Fatal(err)
			}
			rows, err := pool.Query(ctx, `SELECT subdomain, trial_ends_at FROM tenants`)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			seen := 0
			for rows.Next() {
				var subdomain string
				var ends time.Time
				if err := rows.Scan(&subdomain, &ends); err != nil {
					t.Fatal(err)
				}
				seen++
				if days := ends.Sub(before).Hours() / 24; days < tt.wantDays-0.01 || days > tt.wantDays+0.01 {
					t.Errorf("%s: trial = %.2f days, want %.0f", subdomain, days, tt.wantDays)
				}
			}
			if seen == 0 {
				t.Fatal("no seed schools were created")
			}
		})
	}
}

// A failure after the migrations, here the platform settings refused by the database, fails the
// step instead of being logged and passed over.
func TestEnsureTenantDatabase_FailsWhenTheSettingsCannotBeSaved(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	ctx := context.Background()
	pg, err := tcpostgres.Run(ctx, "postgres:16-alpine",
		tcpostgres.WithDatabase("skool_tenant"), tcpostgres.WithUsername("u"), tcpostgres.WithPassword("p"),
		testcontainers.WithWaitStrategy(testutil.PostgresReady()),
	)
	if err != nil {
		testutil.DockerUnavailable(t, testutil.PostgresStartError(err))
	}
	t.Cleanup(func() { _ = pg.Terminate(context.Background()) })
	dbURL, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	if err := database.RunMigrations(dbURL, tenantMigrations.MigrationFiles, "."); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, `
		CREATE FUNCTION refuse_settings() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'settings refused'; END $$;
		CREATE TRIGGER refuse_settings BEFORE INSERT ON platform_settings FOR EACH ROW EXECUTE FUNCTION refuse_settings();`); err != nil {
		t.Fatal(err)
	}

	err = (infrastructure.Seeds{}).EnsureTenantDatabase(ctx, dbURL, false)
	if err == nil || !strings.Contains(err.Error(), "failed to ensure platform settings") {
		t.Fatalf("err = %v, want the platform settings failure", err)
	}
	if domain.IsTransient(err) {
		t.Errorf("a refused insert is transient: %v", err)
	}
}
