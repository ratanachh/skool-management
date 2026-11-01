package main

import (
	"context"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/testutil"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

func TestDemoDataEnabled(t *testing.T) {
	t.Parallel()
	for value, want := range map[string]bool{"true": true, "": false, "false": false, "TRUE": false, "1": false, "yes": false} {
		if got := demoDataEnabled(value); got != want {
			t.Errorf("demoDataEnabled(%q) = %v, want %v", value, got, want)
		}
	}
}

func TestEnsureDemoSchoolData(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	ctx := context.Background()
	pg, err := tcpostgres.Run(ctx, "postgres:16-alpine",
		tcpostgres.WithDatabase("admin"), tcpostgres.WithUsername("u"), tcpostgres.WithPassword("p"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").WithOccurrence(2).WithStartupTimeout(30*time.Second)),
	)
	if err != nil {
		testutil.DockerUnavailable(t, err)
	}
	t.Cleanup(func() { _ = pg.Terminate(context.Background()) })
	base, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	newDB := func(name string) string {
		if _, err := admin.Exec(ctx, fmt.Sprintf("CREATE DATABASE %q", name)); err != nil {
			t.Fatal(err)
		}
		parsed, err := url.Parse(base)
		if err != nil {
			t.Fatal(err)
		}
		parsed.Path = "/" + name
		return parsed.String()
	}
	count := func(dbURL string, table string) int {
		t.Helper()
		pool, err := pgxpool.New(ctx, dbURL)
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Close()
		var n int
		if err := pool.QueryRow(ctx, fmt.Sprintf("SELECT count(*) FROM %s WHERE school_id = $1", table), demoTenantID).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		return n
	}
	academicURL, memberURL := newDB("academic"), newDB("member")

	t.Run("empty URLs are skipped", func(t *testing.T) {
		if err := ensureDemoSchoolData(ctx, "", ""); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("seeds empty databases, migrating them first", func(t *testing.T) {
		if err := ensureDemoSchoolData(ctx, academicURL, memberURL); err != nil {
			t.Fatal(err)
		}
		if count(academicURL, "classes") == 0 {
			t.Error("no demo classes")
		}
		if count(memberURL, "staff_members") == 0 || count(memberURL, "students") == 0 {
			t.Error("no demo staff or students")
		}
	})
	t.Run("running it again changes nothing", func(t *testing.T) {
		classes, staff, students := count(academicURL, "classes"), count(memberURL, "staff_members"), count(memberURL, "students")
		if err := ensureDemoSchoolData(ctx, academicURL, memberURL); err != nil {
			t.Fatal(err)
		}
		if count(academicURL, "classes") != classes || count(memberURL, "staff_members") != staff || count(memberURL, "students") != students {
			t.Error("a second run changed the demo data")
		}
	})
	t.Run("an unreachable database is reported", func(t *testing.T) {
		if err := ensureDemoSchoolData(ctx, "postgres://u:p@127.0.0.1:1/x?sslmode=disable", ""); err == nil {
			t.Error("expected an error")
		}
	})
}

func TestEnsureDemoSMTP(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanup()
	url := pool.Config().ConnString()

	save := func(t *testing.T, smtp string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `
			INSERT INTO platform_settings (id, general, security_policy, storage_config, subscription_defaults, feature_flags, smtp_config, sms_config, localization, maintenance, backup_schedule, updated_at)
			VALUES ('global_settings', '{}', '{}', '{}', '{}', '{}', $1, '{}', '{}', '{}', '{}', NOW())
			ON CONFLICT (id) DO UPDATE SET smtp_config = EXCLUDED.smtp_config`, smtp); err != nil {
			t.Fatal(err)
		}
	}
	host := func(t *testing.T) string {
		t.Helper()
		var value string
		if err := pool.QueryRow(ctx, `SELECT smtp_config->>'host' FROM platform_settings WHERE id = 'global_settings'`).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}

	tests := []struct {
		name string
		smtp string
		want string
	}{
		{name: "disabled seed settings are replaced", smtp: `{"host":"smtp.sendgrid.net","is_enabled":false,"password":""}`, want: "mailpit"},
		{name: "real enabled settings are kept", smtp: `{"host":"real.example.com","is_enabled":true,"password":""}`, want: "real.example.com"},
		{name: "disabled settings with a saved password are kept", smtp: `{"host":"real.example.com","is_enabled":false,"password":"enc:v1:abc"}`, want: "real.example.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			save(t, tt.smtp)
			if err := ensureDemoSMTP(ctx, url, "mailpit"); err != nil {
				t.Fatal(err)
			}
			if got := host(t); got != tt.want {
				t.Errorf("host = %q, want %q", got, tt.want)
			}
		})
	}
}
