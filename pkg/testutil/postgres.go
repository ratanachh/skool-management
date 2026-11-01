// Package testutil provides real dependencies for integration tests, started with Testcontainers.
package testutil

import (
	"context"
	"embed"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/pkg/database"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

// DockerUnavailable ends a test that needs Docker when a container wouldn't start. It skips the test
// on a developer's machine, but fails it when REQUIRE_INTEGRATION_TESTS is set, as it is in CI, so a
// run can't pass without having run the integration tests.
func DockerUnavailable(t *testing.T, err error) {
	t.Helper()
	if os.Getenv("REQUIRE_INTEGRATION_TESTS") != "" {
		t.Fatalf("integration test needs Docker: %v", err)
	}
	t.Skipf("Skipping integration test (Docker unavailable): %v", err)
}

// SetupTestPostgres initializes an isolated real PostgreSQL database using testcontainers-go
// and applies the service's embedded golang-migrate database migrations.
func SetupTestPostgres(t *testing.T, migrationFS embed.FS) (*pgxpool.Pool, func()) {
	t.Helper()
	ctx := context.Background()

	pgContainer, err := tcpostgres.Run(ctx,
		"postgres:16-alpine",
		tcpostgres.WithDatabase("skool_test_db"),
		tcpostgres.WithUsername("testuser"),
		tcpostgres.WithPassword("testpassword"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(30*time.Second),
		),
	)
	if err != nil {
		DockerUnavailable(t, err)
		return nil, func() {}
	}

	connStr, err := pgContainer.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		_ = pgContainer.Terminate(ctx)
		t.Fatalf("Failed to obtain testcontainer connection string: %v", err)
	}

	// Run standard database migrations against testcontainer
	if err := database.RunMigrations(connStr, migrationFS, "."); err != nil {
		_ = pgContainer.Terminate(ctx)
		t.Fatalf("Failed to run migrations on testcontainer: %v", err)
	}

	// Create pgxpool connection
	pool, err := pgxpool.New(ctx, connStr)
	if err != nil {
		_ = pgContainer.Terminate(ctx)
		t.Fatalf("Failed to connect pgxpool to testcontainer: %v", err)
	}

	cleanup := func() {
		pool.Close()
		if err := pgContainer.Terminate(ctx); err != nil {
			fmt.Printf("Warning: failed to terminate testcontainer: %v\n", err)
		}
	}

	return pool, cleanup
}
