package infrastructure_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/ratanachh/skool-management/internal/bootstrap/domain"
	"github.com/ratanachh/skool-management/internal/bootstrap/infrastructure"
)

// refusingDatabaseURL is a Postgres URL on a port nothing listens on, so connecting is refused.
func refusingDatabaseURL(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("postgres://postgres:not-in-errors-pw@%s/skool_tenant?sslmode=disable&connect_timeout=2", addr)
}

// A database that refuses connections, as Postgres does while it starts, is a transient error, so
// bootstrap waits for it; the error does not carry the password.
func TestEnsureTenantDatabase_RefusedConnectionIsTransient(t *testing.T) {
	t.Parallel()
	for _, demoData := range []bool{false, true} {
		err := (infrastructure.Seeds{}).EnsureTenantDatabase(context.Background(), refusingDatabaseURL(t), demoData)
		if err == nil || !domain.IsTransient(err) {
			t.Fatalf("demo %v: err = %v, want a transient error", demoData, err)
		}
		if strings.Contains(err.Error(), "not-in-errors-pw") {
			t.Errorf("the error shows the database password: %v", err)
		}
	}
}

type pqLikeError struct{ code string }

func (e pqLikeError) Error() string    { return "pq: " + e.code }
func (e pqLikeError) SQLState() string { return e.code }

func TestTransientIfUnreachable(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"cannot connect now (pgx)", fmt.Errorf("seed: %w", &pgconn.PgError{Code: "57P03"}), true},
		{"cannot connect now (lib/pq, used by migrate)", fmt.Errorf("migrate: %w", pqLikeError{"57P03"}), true},
		{"admin shutdown of the init-time server", &pgconn.PgError{Code: "57P01"}, true},
		{"connection failure", &pgconn.PgError{Code: "08006"}, true},
		{"refused", &net.OpError{Op: "dial", Err: errors.New("connection refused")}, true},
		{"unique violation", &pgconn.PgError{Code: "23505"}, false},
		{"dirty migration", errors.New("Dirty database version 4. Fix and force version."), false},
		{"nil", nil, false},
	}
	for _, tt := range tests {
		if got := domain.IsTransient(infrastructure.TransientIfUnreachable(tt.err)); got != tt.want {
			t.Errorf("%s: transient = %v, want %v", tt.name, got, tt.want)
		}
	}
}
