// Package testutil provides real dependencies for integration tests, started with Testcontainers.
package testutil

import (
	"context"
	"embed"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/pkg/database"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

// ryukReconnectionTimeout keeps the reaper container alive between test packages.
//
// Every test binary of one `go test ./...` shares a single Ryuk (reaper) container: Testcontainers
// derives the session from the parent `go` process. Ryuk shuts down once no binary has been connected
// for its reconnection timeout, 10s by default. A package that starts in such a gap finds the stopping
// container by its session label and waits 60s for a port it never opens, then fails with
// "reaper: wait for reaper: context deadline exceeded". Ten minutes covers any gap between packages;
// Ryuk still removes everything once the last binary has gone.
const ryukReconnectionTimeout = "10m"

// startupTimeout bounds starting the shared container. A -race run of the whole repository starts
// containers from many packages at once, so Docker can be slow to answer.
const startupTimeout = 3 * time.Minute

func init() {
	// Testcontainers reads its configuration once, on first use, so this runs before any container
	// starts. A value set in the environment or ~/.testcontainers.properties wins.
	if os.Getenv("TESTCONTAINERS_RYUK_RECONNECTION_TIMEOUT") == "" && os.Getenv("RYUK_RECONNECTION_TIMEOUT") == "" {
		_ = os.Setenv("TESTCONTAINERS_RYUK_RECONNECTION_TIMEOUT", ryukReconnectionTimeout)
	}
}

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

// shared is the one PostgreSQL container a test binary uses. Each SetupTestPostgres call gets its own
// database in it, so tests stay isolated without starting a container each.
var shared struct {
	mu        sync.Mutex
	container *tcpostgres.PostgresContainer
	adminURL  string
}

var databaseSeq atomic.Int64

// sharedPostgres starts the binary's container on first use and returns the URL of its admin database.
func sharedPostgres() (string, error) {
	shared.mu.Lock()
	defer shared.mu.Unlock()
	if shared.container != nil {
		return shared.adminURL, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), startupTimeout)
	defer cancel()
	container, err := tcpostgres.Run(ctx,
		"postgres:16-alpine",
		tcpostgres.WithDatabase("skool_test_db"),
		tcpostgres.WithUsername("testuser"),
		tcpostgres.WithPassword("testpassword"),
		testcontainers.WithWaitStrategy(PostgresReady()),
	)
	if err != nil {
		if container != nil {
			_ = container.Terminate(context.Background())
		}
		return "", PostgresStartError(err)
	}
	adminURL, err := container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		_ = container.Terminate(context.Background())
		return "", fmt.Errorf("postgres connection string for %s: %w", testPackage(), err)
	}
	shared.container = container
	shared.adminURL = adminURL
	return adminURL, nil
}

// PostgresStartError wraps a container startup error with the package name and a hint to reduce
// parallel test packages when Docker is overloaded.
func PostgresStartError(err error) error {
	return fmt.Errorf("start postgres container for %s (waited up to %s; Docker is overloaded or down, "+
		"rerun with fewer parallel packages, e.g. VERIFY_PARALLEL=2 make verify, or go test -p 2): %w", testPackage(), startupTimeout, err)
}

// PostgresReady is the wait strategy for every PostgreSQL container a test starts, including one a
// test starts itself with tcpostgres.Run. The log line appears twice: once for the init script's
// server, once for the real one. Waiting for the mapped port too means ConnectionString can't race
// Docker publishing it ("port 5432/tcp not found"). The limit allows for a busy Docker.
func PostgresReady() wait.Strategy {
	return wait.ForAll(
		wait.ForLog("database system is ready to accept connections").WithOccurrence(2),
		wait.ForListeningPort("5432/tcp"),
	).WithStartupTimeoutDefault(startupTimeout).WithDeadline(startupTimeout)
}

// Main runs a package's tests and then stops the package's shared container, so it doesn't outlive
// the test binary. Call it from TestMain in every package that uses SetupTestPostgres:
//
//	func TestMain(m *testing.M) { testutil.Main(m) }
//
// Without it the container is still removed, by the Testcontainers reaper, once the run ends.
func Main(m *testing.M) {
	code := m.Run()
	shared.mu.Lock()
	if shared.container != nil {
		if err := shared.container.Terminate(context.Background()); err != nil {
			fmt.Fprintf(os.Stderr, "testutil: failed to terminate the postgres container: %v\n", err)
		}
		shared.container = nil
	}
	shared.mu.Unlock()
	os.Exit(code)
}

// SetupTestPostgres gives the test an empty database in a real PostgreSQL (started with
// testcontainers-go, once per test binary) with the service's embedded golang-migrate migrations
// applied. The cleanup closes the pool and drops the database.
func SetupTestPostgres(t *testing.T, migrationFS embed.FS) (*pgxpool.Pool, func()) {
	t.Helper()
	ctx := context.Background()

	adminURL, err := sharedPostgres()
	if err != nil {
		DockerUnavailable(t, err)
		return nil, func() {}
	}

	name := fmt.Sprintf("test_%d", databaseSeq.Add(1))
	if err := adminExec(ctx, adminURL, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatalf("Failed to create test database: %v", err)
	}
	dropDatabase := func() {
		if err := adminExec(ctx, adminURL, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
			fmt.Printf("Warning: failed to drop test database %s: %v\n", name, err)
		}
	}

	connStr, err := withDatabase(adminURL, name)
	if err != nil {
		dropDatabase()
		t.Fatalf("Failed to build test database URL: %v", err)
	}

	// Run standard database migrations against the test database
	if err := database.RunMigrations(connStr, migrationFS, "."); err != nil {
		dropDatabase()
		t.Fatalf("Failed to run migrations on test database: %v", err)
	}

	pool, err := pgxpool.New(ctx, connStr)
	if err != nil {
		dropDatabase()
		t.Fatalf("Failed to connect pgxpool to test database: %v", err)
	}

	cleanup := func() {
		pool.Close()
		dropDatabase()
	}

	return pool, cleanup
}

// adminExec runs one statement on the container's admin database. CREATE and DROP DATABASE can't run
// inside a transaction, so this uses a plain connection.
func adminExec(ctx context.Context, adminURL string, sql string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	conn, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(ctx, sql); err != nil {
		return fmt.Errorf("exec: %w", err)
	}
	return nil
}

// testPackage names the package under test for error messages: go test runs each test binary in its
// package's directory, so this is that directory relative to the module root.
func testPackage() string {
	dir, err := os.Getwd()
	if err != nil {
		return "this package"
	}
	for root := dir; ; {
		if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
			if rel, err := filepath.Rel(root, dir); err == nil {
				return "package ./" + filepath.ToSlash(rel)
			}
			break
		}
		parent := filepath.Dir(root)
		if parent == root {
			break
		}
		root = parent
	}
	return "package " + dir
}

// withDatabase returns connStr pointing at the named database.
func withDatabase(connStr string, name string) (string, error) {
	u, err := url.Parse(connStr)
	if err != nil {
		return "", fmt.Errorf("parse connection string: %w", err)
	}
	u.Path = "/" + name
	return u.String(), nil
}
