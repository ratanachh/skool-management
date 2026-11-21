package tenant_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/ratanachh/skool-management/internal/tenant/domain"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/testutil"

	_ "github.com/golang-migrate/migrate/v4/database/postgres"
)

// Migration 000011 points the default plan setting, the tenants.plan_id column default and the
// schools registered since 000010 at real plans. A real plan a super admin chose is left alone.
func TestUseRealPlanIDsMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	tests := []struct {
		name        string
		setting     string
		wantSetting string
	}{
		{name: "seeded legacy default", setting: "starter", wantSetting: domain.PlanStarterMonthly},
		{name: "legacy tier a super admin chose", setting: "growth", wantSetting: domain.PlanGrowthMonthly},
		{name: "real plan a super admin chose", setting: "plan-public-pro", wantSetting: "plan-public-pro"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
			defer cleanup()
			source, err := iofs.New(tenantMigrations.MigrationFiles, ".")
			if err != nil {
				t.Fatal(err)
			}
			m, err := migrate.NewWithSourceInstance("iofs", source, pool.Config().ConnString())
			if err != nil {
				t.Fatal(err)
			}
			defer m.Close()

			if err := m.Migrate(10); err != nil {
				t.Fatalf("down to 10: %v", err)
			}
			// Schools registered after 000010 with legacy names, and one that took the old column default.
			if _, err := pool.Exec(ctx, `
				INSERT INTO platform_settings (tenant_id, section, field_name, field_value, value_type)
				VALUES (NULL, 'subscription', 'default_plan_id', $1, 'string');
				`, tt.setting); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `
				INSERT INTO tenants (id, name, subdomain, email, trial_ends_at, plan_id) VALUES
					('legacy-starter', 'A', 'legacy-starter', 'a@a.edu', NOW(), 'starter'),
					('legacy-growth', 'B', 'legacy-growth', 'b@b.edu', NOW(), 'growth_monthly'),
					('legacy-enterprise', 'C', 'legacy-enterprise', 'c@c.edu', NOW(), 'enterprise'),
					('real-plan', 'D', 'real-plan', 'd@d.edu', NOW(), 'plan-public-free');
				INSERT INTO tenants (id, name, subdomain, email, trial_ends_at) VALUES
					('column-default', 'E', 'column-default', 'e@e.edu', NOW());
				`); err != nil {
				t.Fatal(err)
			}

			if err := m.Up(); err != nil {
				t.Fatalf("up: %v", err)
			}

			var setting string
			if err := pool.QueryRow(ctx, `SELECT field_value FROM platform_settings
				WHERE tenant_id IS NULL AND section = 'subscription' AND field_name = 'default_plan_id'`).Scan(&setting); err != nil {
				t.Fatal(err)
			}
			if setting != tt.wantSetting {
				t.Errorf("default_plan_id = %q, want %q", setting, tt.wantSetting)
			}

			if _, err := pool.Exec(ctx, `INSERT INTO tenants (id, name, subdomain, email, trial_ends_at)
				VALUES ('after-011', 'F', 'after-011', 'f@f.edu', NOW())`); err != nil {
				t.Fatal(err)
			}
			want := map[string]string{
				"legacy-starter":    domain.PlanStarterMonthly,
				"legacy-growth":     domain.PlanGrowthMonthly,
				"legacy-enterprise": domain.PlanEnterpriseMonthly,
				"real-plan":         "plan-public-free",
				"column-default":    domain.PlanStarterMonthly,
				"after-011":         domain.PlanStarterMonthly,
			}
			for id, wantPlan := range want {
				var plan string
				var real bool
				if err := pool.QueryRow(ctx, `SELECT t.plan_id, EXISTS (SELECT 1 FROM subscription_plans p WHERE p.id = t.plan_id)
					FROM tenants t WHERE t.id = $1`, id).Scan(&plan, &real); err != nil {
					t.Fatalf("%s: %v", id, err)
				}
				if plan != wantPlan || !real {
					t.Errorf("%s: plan_id = %q (in subscription_plans: %v), want %q", id, plan, real, wantPlan)
				}
			}

			if err := m.Migrate(10); err != nil {
				t.Fatalf("down again: %v", err)
			}
		})
	}
}
