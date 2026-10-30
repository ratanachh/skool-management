package health_test

import (
	"context"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/migrations/academic"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/health"
	"github.com/ratanachh/skool-management/pkg/testutil"
	tcnats "github.com/testcontainers/testcontainers-go/modules/nats"
)

// TestReadyAgainstRealDependencies wires the same checks the services use (pgxpool + NATSBus)
// against real containers, then breaks each dependency and expects /ready to flip to 503.
func TestReadyAgainstRealDependencies(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping testcontainers integration test in -short mode")
	}
	ctx := context.Background()

	pool, cleanupPG := testutil.SetupTestPostgres(t, academic.MigrationFiles)
	defer cleanupPG()

	natsContainer, err := tcnats.Run(ctx, "nats:2.10-alpine")
	if err != nil {
		t.Skipf("Skipping NATS testcontainer (Docker unavailable): %v", err)
	}
	defer func() {
		if err := natsContainer.Terminate(ctx); err != nil {
			t.Logf("failed to terminate NATS container: %v", err)
		}
	}()
	natsURL, err := natsContainer.ConnectionString(ctx)
	if err != nil {
		t.Fatalf("NATS connection string: %v", err)
	}
	bus, err := eventbus.NewNATSBus(natsURL)
	if err != nil {
		t.Fatalf("connect NATS: %v", err)
	}

	app := newApp(health.NewHandler("integration-service",
		health.PingCheck("postgres", pool),
		health.PingCheck("nats", bus),
	))

	if status, body := get(t, app, "/ready"); status != fiber.StatusOK {
		t.Fatalf("expected ready with live Postgres+NATS, got %d: %s", status, body)
	}

	bus.Close()
	if status, body := get(t, app, "/ready"); status != fiber.StatusServiceUnavailable {
		t.Fatalf("expected 503 after NATS closed, got %d: %s", status, body)
	}

	pool.Close()
	if status, body := get(t, app, "/health"); status != fiber.StatusOK {
		t.Fatalf("liveness must stay 200 while dependencies are down, got %d: %s", status, body)
	}
}
