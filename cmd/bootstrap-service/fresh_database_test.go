package main

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/database"
	"github.com/ratanachh/skool-management/pkg/testutil"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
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
				testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").WithOccurrence(2).WithStartupTimeout(30*time.Second)),
			)
			if err != nil {
				testutil.DockerUnavailable(t, err)
			}
			t.Cleanup(func() { _ = pg.Terminate(context.Background()) })
			dbURL, err := pg.ConnectionString(ctx, "sslmode=disable")
			if err != nil {
				t.Fatal(err)
			}

			started := time.Now()
			if err := ensureTenantDatabase(ctx, dbURL, tt.demoData); err != nil {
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
			if tt.wantTenants && count(t, `SELECT COUNT(*) FROM tenants WHERE id = '`+demoTenantID+`'`) != 1 {
				t.Errorf("the demo school %s wasn't seeded", demoTenantID)
			}
			if tt.wantTenants {
				if got := count(t, `SELECT COUNT(*) FROM platform_settings WHERE tenant_id = '`+demoTenantID+`' AND section = 'branding' AND field_name = 'primary_color' AND field_value = '#2563EB'`); got != 1 {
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
			if err := ensureTenantDatabase(ctx, dbURL, tt.demoData); err != nil {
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
