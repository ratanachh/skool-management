package database_test

import (
	"context"
	"embed"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	academicMigrations "github.com/ratanachh/skool-management/migrations/academic"
	assessmentMigrations "github.com/ratanachh/skool-management/migrations/assessment"
	authMigrations "github.com/ratanachh/skool-management/migrations/auth"
	financeMigrations "github.com/ratanachh/skool-management/migrations/finance"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	notificationMigrations "github.com/ratanachh/skool-management/migrations/notification"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/database"
	"github.com/ratanachh/skool-management/pkg/testutil"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

//go:embed testdata/broken/*.sql
var brokenMigrations embed.FS

// newDatabase creates an empty database on a shared Postgres container and returns its URL.
func newDatabase(t *testing.T, ctx context.Context, admin *pgxpool.Pool, baseURL string, name string) string {
	t.Helper()
	if _, err := admin.Exec(ctx, fmt.Sprintf("CREATE DATABASE %q", name)); err != nil {
		t.Fatalf("failed to create database %s: %v", name, err)
	}
	parsed, err := url.Parse(baseURL)
	if err != nil {
		t.Fatalf("failed to parse container URL: %v", err)
	}
	parsed.Path = "/" + name
	return parsed.String()
}

// Every service refuses to start when its migrations fail, so each set has to apply to an empty
// database, and applying it again on the next boot has to be a no-op rather than an error.
func TestRunMigrations(t *testing.T) {
	ctx := context.Background()
	container, err := tcpostgres.Run(ctx, "postgres:16-alpine",
		tcpostgres.WithDatabase("admin"),
		tcpostgres.WithUsername("testuser"),
		tcpostgres.WithPassword("testpassword"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(30*time.Second),
		),
	)
	if err != nil {
		testutil.DockerUnavailable(t, err)
	}
	t.Cleanup(func() {
		if err := container.Terminate(context.Background()); err != nil {
			t.Logf("failed to terminate container: %v", err)
		}
	})
	baseURL, err := container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatalf("failed to read container URL: %v", err)
	}
	admin, err := pgxpool.New(ctx, baseURL)
	if err != nil {
		t.Fatalf("failed to connect to container: %v", err)
	}
	t.Cleanup(admin.Close)

	services := []struct {
		name  string
		files embed.FS
	}{
		{name: "auth", files: authMigrations.MigrationFiles},
		{name: "tenant", files: tenantMigrations.MigrationFiles},
		{name: "academic", files: academicMigrations.MigrationFiles},
		{name: "member", files: memberMigrations.MigrationFiles},
		{name: "assessment", files: assessmentMigrations.MigrationFiles},
		{name: "notification", files: notificationMigrations.MigrationFiles},
		{name: "finance", files: financeMigrations.MigrationFiles},
	}
	for _, svc := range services {
		t.Run(svc.name+" applies to an empty database and is a no-op the second time", func(t *testing.T) {
			dbURL := newDatabase(t, ctx, admin, baseURL, "svc_"+svc.name)
			if err := database.RunMigrations(dbURL, svc.files, "."); err != nil {
				t.Fatalf("first run: %v", err)
			}
			if err := database.RunMigrations(dbURL, svc.files, "."); err != nil {
				t.Fatalf("second run: %v", err)
			}
		})
	}

	t.Run("a failing migration returns an error, on every boot", func(t *testing.T) {
		dbURL := newDatabase(t, ctx, admin, baseURL, "svc_broken")
		if err := database.RunMigrations(dbURL, brokenMigrations, "testdata/broken"); err == nil {
			t.Fatal("first run: expected an error from invalid SQL")
		}
		if err := database.RunMigrations(dbURL, brokenMigrations, "testdata/broken"); err == nil {
			t.Fatal("second run: a database left dirty must keep failing")
		}
	})
}
