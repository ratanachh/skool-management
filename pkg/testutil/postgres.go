package testutil

import (
	"context"
	"embed"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/pkg/database"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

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
		t.Skipf("Skipping testcontainers integration test (Docker daemon unavailable): %v", err)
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
