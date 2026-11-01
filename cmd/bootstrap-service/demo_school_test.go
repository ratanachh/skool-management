package main

import (
	"context"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	platformDomain "github.com/ratanachh/skool-management/internal/platform/domain"
	platformInfra "github.com/ratanachh/skool-management/internal/platform/infrastructure"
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

	repo, err := platformInfra.NewPostgresPlatformRepository(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	save := func(t *testing.T, smtp platformDomain.SMTPConfig) {
		t.Helper()
		if err := repo.SaveSettings(ctx, &platformDomain.PlatformSettings{SMTP: smtp}); err != nil {
			t.Fatal(err)
		}
	}
	host := func(t *testing.T) string {
		t.Helper()
		var value string
		if err := pool.QueryRow(ctx, `SELECT field_value FROM platform_settings WHERE tenant_id IS NULL AND section = 'smtp' AND field_name = 'host'`).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}

	tests := []struct {
		name string
		smtp platformDomain.SMTPConfig
		want string
	}{
		{name: "disabled seed settings are replaced", smtp: platformDomain.SMTPConfig{Host: "smtp.sendgrid.net"}, want: "mailpit"},
		{name: "real enabled settings are kept", smtp: platformDomain.SMTPConfig{Host: "real.example.com", IsEnabled: true}, want: "real.example.com"},
		{name: "disabled settings with a saved password are kept", smtp: platformDomain.SMTPConfig{Host: "real.example.com", Password: "enc:v1:abc"}, want: "real.example.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			save(t, tt.smtp)
			if err := ensureDemoSMTP(ctx, url); err != nil {
				t.Fatal(err)
			}
			if got := host(t); got != tt.want {
				t.Errorf("host = %q, want %q", got, tt.want)
			}
		})
	}
}
