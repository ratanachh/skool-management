package infrastructure_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/auth/infrastructure"
	authMigrations "github.com/ratanachh/skool-management/migrations/auth"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestLockedUntilMigrationAndRepository(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, authMigrations.MigrationFiles)
	defer cleanup()
	ctx := context.Background()
	repo, err := infrastructure.NewPostgresUserRepository(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}

	migrator := authMigrator(t, pool)
	defer migrator.Close()
	if err := migrator.Migrate(2); err != nil {
		t.Fatalf("down: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, tenant_id, subdomain, username, email, full_name, role, is_locked, failed_login_attempts)
		VALUES ('old-lock', 't', 's', 'old', 'old@x.io', 'Old', 'TEACHER', TRUE, 5)`); err != nil {
		t.Fatal(err)
	}
	if err := migrator.Up(); err != nil {
		t.Fatalf("up: %v", err)
	}

	old, err := repo.FindByID(ctx, "old-lock")
	if err != nil {
		t.Fatal(err)
	}
	if !old.IsLocked || old.LockedUntil != nil {
		t.Errorf("an account locked before the migration must stay locked: %+v", old)
	}

	until := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	old.LockedUntil = &until
	if err := repo.Update(ctx, old); err != nil {
		t.Fatal(err)
	}
	saved, err := repo.FindByID(ctx, "old-lock")
	if err != nil {
		t.Fatal(err)
	}
	if saved.LockedUntil == nil || !saved.LockedUntil.Equal(until) {
		t.Errorf("locked until = %v, want %v", saved.LockedUntil, until)
	}
	saved.LockedUntil = nil
	if err := repo.Update(ctx, saved); err != nil {
		t.Fatal(err)
	}
	if cleared, err := repo.FindByID(ctx, "old-lock"); err != nil || cleared.LockedUntil != nil {
		t.Errorf("clearing: %v, %v", cleared, err)
	}

	if err := migrator.Migrate(2); err != nil {
		t.Fatalf("down: %v", err)
	}
	var locked bool
	if err := pool.QueryRow(ctx, `SELECT is_locked FROM users WHERE id = 'old-lock'`).Scan(&locked); err != nil || !locked {
		t.Errorf("after down: locked = %v, err = %v", locked, err)
	}
}

func authMigrator(t *testing.T, pool *pgxpool.Pool) *migrate.Migrate {
	t.Helper()
	source, err := iofs.New(authMigrations.MigrationFiles, ".")
	if err != nil {
		t.Fatal(err)
	}
	m, err := migrate.NewWithSourceInstance("iofs", source, pool.Config().ConnString())
	if err != nil {
		t.Fatal(fmt.Errorf("migrator: %w", err))
	}
	return m
}
