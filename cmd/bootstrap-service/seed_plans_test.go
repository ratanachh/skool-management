package main

import (
	"context"
	"testing"

	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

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

	if err := ensureSeedTenants(ctx, pool.Config().ConnString()); err != nil {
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
