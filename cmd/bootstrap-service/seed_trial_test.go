package main

import (
	"context"
	"testing"
	"time"

	platformDomain "github.com/ratanachh/skool-management/internal/platform/domain"
	platformInfra "github.com/ratanachh/skool-management/internal/platform/infrastructure"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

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
			if err := ensureSeedTenants(ctx, pool.Config().ConnString()); err != nil {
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
