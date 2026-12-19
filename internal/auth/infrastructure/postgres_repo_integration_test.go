package infrastructure_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/auth/domain"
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

// The owner recorded for a refresh token never changes, an unknown token has no owner, and records
// issued before the retention cutoff are dropped.
func TestRefreshTokenOwnerRepository_RecordFindAndPrune(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, authMigrations.MigrationFiles)
	defer cleanup()
	ctx := context.Background()
	repo := infrastructure.NewPostgresRefreshTokenOwnerRepository(pool)
	now := time.Now()
	longAgo := now.Add(-100 * 24 * time.Hour)

	if err := repo.Record(ctx, "hash-old", "ext-old", longAgo, longAgo.Add(-time.Hour)); err != nil {
		t.Fatalf("record old: %v", err)
	}
	if err := repo.Record(ctx, "hash-alice", "ext-alice", now, now.Add(-90*24*time.Hour)); err != nil {
		t.Fatalf("record alice: %v", err)
	}
	if err := repo.Record(ctx, "hash-alice", "ext-mallory", now, now.Add(-90*24*time.Hour)); err != nil {
		t.Fatalf("record alice's hash for another user: %v", err)
	}

	tests := []struct {
		name      string
		hash      string
		wantOwner string
		wantErr   error
	}{
		{name: "owner stays the first recorded user", hash: "hash-alice", wantOwner: "ext-alice"},
		{name: "unknown token has no owner", hash: "hash-nobody", wantErr: domain.ErrRefreshTokenOwnerUnknown},
		{name: "a record past retention is pruned", hash: "hash-old", wantErr: domain.ErrRefreshTokenOwnerUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			owner, err := repo.FindOwner(ctx, tt.hash)
			if !errors.Is(err, tt.wantErr) || owner != tt.wantOwner {
				t.Fatalf("FindOwner(%s) = (%q, %v), want (%q, %v)", tt.hash, owner, err, tt.wantOwner, tt.wantErr)
			}
		})
	}
}
