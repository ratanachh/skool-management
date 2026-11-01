package database_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/pkg/database"
)

// ConnectPostgres creates its pool without needing the server to answer, so nothing listens here.
const unreachablePostgres = "postgres://u:p@127.0.0.1:1/db?sslmode=disable"

func TestConnectPostgres_AppliesPoolConfig(t *testing.T) {
	t.Parallel()

	db, err := database.ConnectPostgres(context.Background(), unreachablePostgres, database.PoolConfig{
		MaxConns:        7,
		MinConns:        3,
		MaxConnLifetime: 20 * time.Minute,
		MaxConnIdleTime: 4 * time.Minute,
	})
	if err != nil {
		t.Fatalf("ConnectPostgres: %v", err)
	}
	defer db.Close()

	got := db.Pool.Config()
	if got.MaxConns != 7 || got.MinConns != 3 || got.MaxConnLifetime != 20*time.Minute || got.MaxConnIdleTime != 4*time.Minute {
		t.Errorf("pool = max %d, min %d, lifetime %s, idle %s", got.MaxConns, got.MinConns, got.MaxConnLifetime, got.MaxConnIdleTime)
	}
}

func TestConnectPostgres_ZeroPoolConfigKeepsPgxDefaults(t *testing.T) {
	t.Parallel()

	db, err := database.ConnectPostgres(context.Background(), unreachablePostgres, database.PoolConfig{})
	if err != nil {
		t.Fatalf("ConnectPostgres: %v", err)
	}
	defer db.Close()

	got := db.Pool.Config()
	if got.MaxConns <= 0 || got.MinConns != 0 || got.MaxConnLifetime <= 0 {
		t.Errorf("pool = max %d, min %d, lifetime %s, want pgx defaults", got.MaxConns, got.MinConns, got.MaxConnLifetime)
	}
}

func TestConnectPostgres_RejectsInvalidInput(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		connString  string
		pool        database.PoolConfig
		errContains string
	}{
		{name: "min above max", connString: unreachablePostgres, pool: database.PoolConfig{MaxConns: 2, MinConns: 5}, errContains: "exceeds max connections"},
		{name: "malformed connection string", connString: "postgres://%zz", errContains: "invalid postgres conn string"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			db, err := database.ConnectPostgres(context.Background(), tt.connString, tt.pool)
			if err == nil {
				db.Close()
				t.Fatalf("expected error containing %q, got nil", tt.errContains)
			}
			if !strings.Contains(err.Error(), tt.errContains) {
				t.Errorf("err = %v, want it to contain %q", err, tt.errContains)
			}
		})
	}
}
