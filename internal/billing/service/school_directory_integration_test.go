package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	billingInfra "github.com/ratanachh/skool-management/internal/billing/infrastructure"
	billingService "github.com/ratanachh/skool-management/internal/billing/service"
	tenantDomain "github.com/ratanachh/skool-management/internal/tenant/domain"
	tenantInfra "github.com/ratanachh/skool-management/internal/tenant/infrastructure"
	tenantService "github.com/ratanachh/skool-management/internal/tenant/service"
	billingMigrations "github.com/ratanachh/skool-management/migrations/billing"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
	"github.com/testcontainers/testcontainers-go"
	tcnats "github.com/testcontainers/testcontainers-go/modules/nats"
	"github.com/testcontainers/testcontainers-go/wait"
)

// startEventStreams runs a JetStream NATS container with tenant-service's TENANT_EVENTS and
// billing-service's BILLING_EVENTS streams.
func startEventStreams(t *testing.T) *eventbus.NATSBus {
	t.Helper()
	ctx := context.Background()
	container, err := tcnats.Run(ctx, "nats:2.10-alpine", testcontainers.WithWaitStrategy(
		wait.ForListeningPort("4222/tcp").WithStartupTimeout(3*time.Minute)))
	if err != nil {
		testutil.DockerUnavailable(t, err)
	}
	t.Cleanup(func() { _ = container.Terminate(ctx) })
	url, err := container.ConnectionString(ctx)
	if err != nil {
		t.Fatal(err)
	}
	bus, err := eventbus.NewNATSBus(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bus.Close)
	if err := bus.EnsureStream(ctx, "TENANT_EVENTS", []string{"skool.tenant.>"}); err != nil {
		t.Fatal(err)
	}
	if err := bus.EnsureStream(ctx, "BILLING_EVENTS", []string{"skool.billing.>"}); err != nil {
		t.Fatal(err)
	}
	return bus
}

// waitForSchool waits until billing's schools table holds the tenant with the given name.
func waitForSchool(t *testing.T, pool *pgxpool.Pool, tenantID string, wantName string, wantSubdomain string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	var name, subdomain string
	for time.Now().Before(deadline) {
		err := pool.QueryRow(context.Background(),
			`SELECT name, subdomain FROM schools WHERE tenant_id = $1`, tenantID).Scan(&name, &subdomain)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("failed to read school %s: %v", tenantID, err)
		}
		if name == wantName && subdomain == wantSubdomain {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("school %s in billing = (%q, %q), want (%q, %q)", tenantID, name, subdomain, wantName, wantSubdomain)
}

// A school registered and then renamed in tenant-service reaches billing's schools table through
// the real path: tenant-service's outbox, the relay, NATS and the SchoolDirectory consumer.
func TestSchoolDirectory_FillsFromTenantOutboxThroughNATS(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	billingPool, cleanupBilling := testutil.SetupTestPostgres(t, billingMigrations.MigrationFiles)
	defer cleanupBilling()
	tenantPool, cleanupTenant := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanupTenant()
	bus := startEventStreams(t)

	tenantRepo, err := tenantInfra.NewPostgresTenantRepository(ctx, tenantPool)
	if err != nil {
		t.Fatalf("NewPostgresTenantRepository() failed: %v", err)
	}
	tenantSvc := tenantService.NewTenantService(tenantRepo, tenantRepo, outbox.NewStore())
	relayDone := make(chan struct{})
	go func() {
		outbox.NewRelay(tenantPool, bus, 20*time.Millisecond, 100).Run(ctx)
		close(relayDone)
	}()
	defer func() { cancel(); <-relayDone }()

	billingRepo, err := billingInfra.NewPostgresBillingRepository(billingPool)
	if err != nil {
		t.Fatalf("NewPostgresBillingRepository() failed: %v", err)
	}
	directory := billingService.NewSchoolDirectory(billingRepo)
	if err := bus.Subscribe(ctx, "TENANT_EVENTS", "skool.tenant.school.>", "billing-service-schools", directory.HandleTenantEvent); err != nil {
		t.Fatalf("Subscribe() failed: %v", err)
	}

	school, err := tenantSvc.RegisterTenant(ctx, tenantService.RegisterTenantDTO{
		SchoolName: "Riverside", Subdomain: "riverside", AdminEmail: "admin@riverside.edu",
	})
	if err != nil {
		t.Fatalf("RegisterTenant() failed: %v", err)
	}
	waitForSchool(t, billingPool, school.ID, "Riverside", "riverside")

	renamed := "Riverside Academy"
	if _, err := tenantSvc.UpdateSettings(ctx, school.ID, tenantDomain.TenantSettingsUpdate{Name: &renamed}); err != nil {
		t.Fatalf("UpdateSettings() failed: %v", err)
	}
	waitForSchool(t, billingPool, school.ID, "Riverside Academy", "riverside")
}
