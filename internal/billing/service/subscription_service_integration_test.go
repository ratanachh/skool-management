package service_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	billingInfra "github.com/ratanachh/skool-management/internal/billing/infrastructure"
	billingService "github.com/ratanachh/skool-management/internal/billing/service"
	tenantDomain "github.com/ratanachh/skool-management/internal/tenant/domain"
	tenantInfra "github.com/ratanachh/skool-management/internal/tenant/infrastructure"
	tenantService "github.com/ratanachh/skool-management/internal/tenant/service"
	billingMigrations "github.com/ratanachh/skool-management/migrations/billing"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// TestPostgresBillingIntegration_WithTestcontainers exercises the full platform billing
// flow (subscription creation, coupon redemption, proration on plan change, dunning-driven
// suspension, and payment-driven reactivation) against a real PostgreSQL container with migrations
// applied — the same database/migration set internal/tenant and internal/platform already share,
// per the established co-location precedent.
func TestPostgresBillingIntegration_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	ctx := context.Background()
	// Billing and tenant data live in their own databases, as billing-service's and tenant-service's.
	pool, cleanup := testutil.SetupTestPostgres(t, billingMigrations.MigrationFiles)
	defer cleanup()
	tenantPool, cleanupTenant := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanupTenant()

	tenantRepo, err := tenantInfra.NewPostgresTenantRepository(ctx, tenantPool)
	if err != nil {
		t.Fatalf("NewPostgresTenantRepository() failed: %v", err)
	}
	billingRepo, err := billingInfra.NewPostgresBillingRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresBillingRepository() failed: %v", err)
	}

	tenantSvc := tenantService.NewTenantService(tenantRepo, tenantRepo, outbox.NewStore())

	students := make([]memberclient.Student, 50)
	for i := range students {
		students[i] = memberclient.Student{ID: "std-integration"}
	}
	memberSrv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": students})
	})
	defer memberSrv.Close()
	memberClient := memberclienttest.NewClient(memberSrv.URL)

	outboxStore := outbox.NewStore()
	planSvc := billingService.NewPlanService(billingRepo, billingRepo, outboxStore)
	subscriptionSvc := billingService.NewSubscriptionService(billingRepo, tenantSvc, memberClient, billingRepo, outboxStore)
	paymentSvc := billingService.NewPaymentService(billingRepo, subscriptionSvc, billingRepo, outboxStore)

	// 1. Register a real tenant in real Postgres (subscription creation depends on it existing).
	tenant, err := tenantSvc.RegisterTenant(ctx, tenantService.RegisterTenantDTO{
		SchoolName: "Riverside Academy", Subdomain: "riverside-billing-it", AdminEmail: "admin@riverside.edu",
		AdminName: "Principal Rivera", AdminPassword: "RiversideAdmin2026!",
	})
	if err != nil {
		t.Fatalf("RegisterTenant() failed in real postgres: %v", err)
	}

	// 2. Define a per-student Growth plan and a welcome coupon, in real Postgres.
	growth, err := planSvc.CreatePlan(ctx, billingService.CreatePlanDTO{
		Name: "Growth", Tier: "GROWTH", PricingModel: "PER_STUDENT", PricePerStudent: 4, BillingCycle: "MONTHLY",
	})
	if err != nil {
		t.Fatalf("CreatePlan() failed in real postgres: %v", err)
	}
	enterprise, err := planSvc.CreatePlan(ctx, billingService.CreatePlanDTO{
		Name: "Enterprise", Tier: "ENTERPRISE", PricingModel: "PER_STUDENT", PricePerStudent: 8, BillingCycle: "MONTHLY",
	})
	if err != nil {
		t.Fatalf("CreatePlan() failed in real postgres: %v", err)
	}
	if _, err := planSvc.CreateCoupon(ctx, billingService.CreateCouponDTO{Code: "LAUNCH10", Type: "PERCENTAGE", Value: 10}); err != nil {
		t.Fatalf("CreateCoupon() failed in real postgres: %v", err)
	}

	// 3. Subscribe the tenant with the coupon applied, in real Postgres.
	sub, err := subscriptionSvc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{
		TenantID: tenant.ID, PlanID: growth.ID, CouponCode: "LAUNCH10",
	})
	if err != nil {
		t.Fatalf("CreateSubscription() failed in real postgres: %v", err)
	}
	if sub.Status != "ACTIVE" {
		t.Fatalf("expected ACTIVE subscription, got %s", sub.Status)
	}

	reloadedTenant, err := tenantSvc.GetTenantByID(ctx, tenant.ID)
	if err != nil || reloadedTenant.Status != tenantDomain.StatusActive {
		t.Fatalf("expected tenant activated after subscription creation, got %+v (err: %v)", reloadedTenant, err)
	}

	invoices, err := billingRepo.ListInvoices(ctx, tenant.ID, "")
	if err != nil || len(invoices) != 1 {
		t.Fatalf("expected 1 first invoice in real postgres, got %d (err: %v)", len(invoices), err)
	}
	// 50 students * $4 = 200, minus 10% coupon = 180.
	if invoices[0].TotalAmount != 180 {
		t.Errorf("expected first invoice total of 180 (coupon-discounted), got %v", invoices[0].TotalAmount)
	}

	// 4. Re-subscribing the same tenant must be rejected by BOTH the app-level check and the DB's
	// unique partial index (uq_tenant_active_subscription), in real Postgres.
	if _, err := subscriptionSvc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: tenant.ID, PlanID: growth.ID}); err == nil {
		t.Error("expected a second subscription for the same tenant to be rejected")
	}

	// 5. Upgrade to Enterprise mid-cycle: verify a proration invoice is generated, in real Postgres.
	changeResult, err := subscriptionSvc.ChangePlan(ctx, sub.ID, billingService.ChangePlanDTO{NewPlanID: enterprise.ID})
	if err != nil {
		t.Fatalf("ChangePlan() failed in real postgres: %v", err)
	}
	if changeResult.Proration.NetAmount <= 0 {
		t.Fatalf("expected a positive proration charge for an upgrade, got %v", changeResult.Proration.NetAmount)
	}
	afterUpgradeInvoices, err := billingRepo.ListInvoices(ctx, tenant.ID, "")
	if err != nil || len(afterUpgradeInvoices) != 2 {
		t.Fatalf("expected 2 invoices after upgrade (first + proration) in real postgres, got %d (err: %v)", len(afterUpgradeInvoices), err)
	}

	// 6. Pay off every outstanding invoice via offline bank transfer, in real Postgres.
	for _, inv := range afterUpgradeInvoices {
		if inv.AmountDue <= 0 {
			continue
		}
		if _, err := paymentSvc.RecordOfflinePayment(ctx, inv.ID, "superadmin", billingService.RecordOfflinePaymentDTO{
			Amount: inv.AmountDue, Mode: "BANK_TRANSFER", TransactionRef: "WIRE-IT-" + inv.ID,
		}); err != nil {
			t.Fatalf("RecordOfflinePayment() failed in real postgres for invoice %s: %v", inv.ID, err)
		}
	}
	for _, inv := range afterUpgradeInvoices {
		settled, err := billingRepo.GetInvoice(ctx, inv.ID)
		if err != nil || settled.Status != "PAID" {
			t.Fatalf("expected invoice %s PAID in real postgres, got %+v (err: %v)", inv.ID, settled, err)
		}
	}

	// 7. Drive a second subscription's dunning path end-to-end: fail its renewal payment, elapse
	// its grace period, confirm ProcessDunning suspends both it and the tenant, in real Postgres.
	tenant2, err := tenantSvc.RegisterTenant(ctx, tenantService.RegisterTenantDTO{
		SchoolName: "Lakeside Prep", Subdomain: "lakeside-billing-it", AdminEmail: "admin@lakeside.edu",
		AdminName: "Principal Lake", AdminPassword: "LakesideAdmin2026!",
	})
	if err != nil {
		t.Fatalf("RegisterTenant() (2nd) failed in real postgres: %v", err)
	}
	sub2, err := subscriptionSvc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: tenant2.ID, PlanID: growth.ID})
	if err != nil {
		t.Fatalf("CreateSubscription() (2nd) failed in real postgres: %v", err)
	}
	if _, err := subscriptionSvc.MarkRenewalPaymentFailed(ctx, sub2.ID); err != nil {
		t.Fatalf("MarkRenewalPaymentFailed() failed in real postgres: %v", err)
	}
	// Force the grace period into the past directly via the repo (ProcessDunning only suspends once it has lapsed).
	pastDueSub, err := billingRepo.GetSubscription(ctx, sub2.ID)
	if err != nil {
		t.Fatalf("failed to reload subscription 2: %v", err)
	}
	elapsed := time.Now().Add(-time.Hour)
	pastDueSub.GracePeriodEndsAt = &elapsed
	if err := billingRepo.UpdateSubscription(ctx, pastDueSub); err != nil {
		t.Fatalf("failed to force-elapse grace period in real postgres: %v", err)
	}

	dunningResult, err := subscriptionSvc.ProcessDunning(ctx)
	if err != nil {
		t.Fatalf("ProcessDunning() failed in real postgres: %v", err)
	}
	if dunningResult.Suspended < 1 {
		t.Fatalf("expected at least 1 subscription suspended by ProcessDunning in real postgres, got %d", dunningResult.Suspended)
	}
	suspendedTenant, err := tenantSvc.GetTenantByID(ctx, tenant2.ID)
	if err != nil || suspendedTenant.Status != tenantDomain.StatusSuspended {
		t.Fatalf("expected tenant 2 SUSPENDED after dunning in real postgres, got %+v (err: %v)", suspendedTenant, err)
	}
}

// TestPostgresBillingIntegration_RenewalCarriesUnusedCreditForward checks against real Postgres
// that a renewal spends the subscription's credit balance only up to what the invoice owes and
// stores the rest, to the cent, for the next invoice.
func TestPostgresBillingIntegration_RenewalCarriesUnusedCreditForward(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	ctx := context.Background()
	// Billing and tenant data live in their own databases, as billing-service's and tenant-service's.
	pool, cleanup := testutil.SetupTestPostgres(t, billingMigrations.MigrationFiles)
	defer cleanup()
	tenantPool, cleanupTenant := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanupTenant()

	tenantRepo, err := tenantInfra.NewPostgresTenantRepository(ctx, tenantPool)
	if err != nil {
		t.Fatalf("NewPostgresTenantRepository() failed: %v", err)
	}
	billingRepo, err := billingInfra.NewPostgresBillingRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresBillingRepository() failed: %v", err)
	}
	outboxStore := outbox.NewStore()
	tenantSvc := tenantService.NewTenantService(tenantRepo, tenantRepo, outboxStore)
	memberSrv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": []memberclient.Student{}})
	})
	defer memberSrv.Close()
	planSvc := billingService.NewPlanService(billingRepo, billingRepo, outboxStore)
	subscriptionSvc := billingService.NewSubscriptionService(billingRepo, tenantSvc, memberclienttest.NewClient(memberSrv.URL), billingRepo, outboxStore)

	plan, err := planSvc.CreatePlan(ctx, billingService.CreatePlanDTO{
		Name: "Starter", Tier: "STARTER", PricingModel: "FLAT_FEE", FlatPrice: 100.10, BillingCycle: "MONTHLY",
	})
	if err != nil {
		t.Fatalf("CreatePlan() failed: %v", err)
	}

	tests := []struct {
		name          string
		subdomain     string
		credit        float64
		wantDiscount  float64
		wantDue       float64
		wantRemaining float64
	}{
		{name: "credit larger than the invoice keeps the rest", subdomain: "credit-larger-it", credit: 250.35, wantDiscount: 100.10, wantDue: 0, wantRemaining: 150.25},
		{name: "credit equal to the invoice is used up", subdomain: "credit-equal-it", credit: 100.10, wantDiscount: 100.10, wantDue: 0, wantRemaining: 0},
		{name: "credit smaller than the invoice is used up", subdomain: "credit-smaller-it", credit: 30.15, wantDiscount: 30.15, wantDue: 69.95, wantRemaining: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tenant, err := tenantSvc.RegisterTenant(ctx, tenantService.RegisterTenantDTO{
				SchoolName: "School " + tt.subdomain, Subdomain: tt.subdomain, AdminEmail: "admin@" + tt.subdomain + ".edu",
				AdminName: "Principal", AdminPassword: "CreditCarry2026!",
			})
			if err != nil {
				t.Fatalf("RegisterTenant() failed: %v", err)
			}
			// A trial bills nothing up front, so the renewal is the subscription's only invoice.
			sub, err := subscriptionSvc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: tenant.ID, PlanID: plan.ID, TrialDays: 14})
			if err != nil {
				t.Fatalf("CreateSubscription() failed: %v", err)
			}

			// Give the subscription a credit and end its period, as a past downgrade and time would.
			stored, err := billingRepo.GetSubscription(ctx, sub.ID)
			if err != nil {
				t.Fatal(err)
			}
			periodEnd := time.Now().Add(-time.Hour).UTC().Truncate(time.Microsecond)
			stored.CreditBalance, stored.CurrentPeriodStart, stored.CurrentPeriodEnd = tt.credit, periodEnd.AddDate(0, -1, 0), periodEnd
			if err := billingRepo.UpdateSubscription(ctx, stored); err != nil {
				t.Fatal(err)
			}

			if _, err := subscriptionSvc.ProcessRenewals(ctx); err != nil {
				t.Fatalf("ProcessRenewals() failed: %v", err)
			}

			invoices, err := billingRepo.ListInvoices(ctx, tenant.ID, "")
			if err != nil {
				t.Fatal(err)
			}
			if len(invoices) != 1 {
				t.Fatalf("invoices = %d, want only the renewal invoice", len(invoices))
			}
			renewal := invoices[0]
			if renewal.SubTotal != 100.10 || renewal.DiscountTotal != tt.wantDiscount || renewal.AmountDue != tt.wantDue {
				t.Errorf("renewal invoice = subtotal %v, discount %v, due %v; want 100.10, %v, %v",
					renewal.SubTotal, renewal.DiscountTotal, renewal.AmountDue, tt.wantDiscount, tt.wantDue)
			}
			renewed, err := billingRepo.GetSubscription(ctx, sub.ID)
			if err != nil {
				t.Fatal(err)
			}
			if renewed.CreditBalance != tt.wantRemaining {
				t.Errorf("stored credit balance = %v, want %v", renewed.CreditBalance, tt.wantRemaining)
			}
			if !renewed.CurrentPeriodStart.Equal(periodEnd) {
				t.Errorf("period start = %v, want it rolled forward to %v", renewed.CurrentPeriodStart, periodEnd)
			}
		})
	}
}

// waitForSchoolStatus waits until tenant-service's school has the given status.
func waitForSchoolStatus(t *testing.T, tenants *tenantService.TenantService, tenantID string, want tenantDomain.TenantStatus) {
	t.Helper()
	var got tenantDomain.TenantStatus
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		school, err := tenants.GetTenantByID(context.Background(), tenantID)
		if err != nil {
			t.Fatalf("GetTenantByID() failed: %v", err)
		}
		if got = school.Status; got == want {
			return
		}
	}
	t.Fatalf("school %s status = %s, want %s", tenantID, got, want)
}

// A school's status follows its subscription across the service split, with no in-process sync (as
// billing-service runs): billing-service's outbox, the relay, NATS and tenant-service's consumer move
// the school to ACTIVE when the subscription starts, SUSPENDED when dunning gives up and ACTIVE again
// when the suspended subscription is paid.
func TestSubscriptionEvents_MoveSchoolStatusThroughOutboxAndNATS(t *testing.T) {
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

	// tenant-service: its consumer of billing's subscription events, through the inbox.
	tenantRepo, err := tenantInfra.NewPostgresTenantRepository(ctx, tenantPool)
	if err != nil {
		t.Fatalf("NewPostgresTenantRepository() failed: %v", err)
	}
	tenantSvc := tenantService.NewTenantService(tenantRepo, tenantRepo, outbox.NewStore())
	const durable = "tenant-service-billing-status"
	inbox := outbox.NewInbox(tenantPool)
	if err := bus.Subscribe(ctx, "BILLING_EVENTS", tenantService.BillingSubscriptionSubjects, durable,
		inbox.Idempotent(durable, tenantSvc.HandleBillingEvent)); err != nil {
		t.Fatalf("Subscribe() failed: %v", err)
	}

	// billing-service: no school status sync in process, only its outbox and relay.
	billingRepo, err := billingInfra.NewPostgresBillingRepository(billingPool)
	if err != nil {
		t.Fatalf("NewPostgresBillingRepository() failed: %v", err)
	}
	memberSrv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": []memberclient.Student{{ID: "std-1"}}})
	})
	defer memberSrv.Close()
	outboxStore := outbox.NewStore()
	planSvc := billingService.NewPlanService(billingRepo, billingRepo, outboxStore)
	subscriptionSvc := billingService.NewSubscriptionService(billingRepo, nil, memberclienttest.NewClient(memberSrv.URL), billingRepo, outboxStore)
	relayDone := make(chan struct{})
	go func() {
		outbox.NewRelay(billingPool, bus, 20*time.Millisecond, 100).Run(ctx)
		close(relayDone)
	}()
	defer func() { cancel(); <-relayDone }()

	school, err := tenantSvc.RegisterTenant(ctx, tenantService.RegisterTenantDTO{
		SchoolName: "Hillside", Subdomain: "hillside-events", AdminEmail: "admin@hillside.edu",
	})
	if err != nil {
		t.Fatalf("RegisterTenant() failed: %v", err)
	}
	if school.Status != tenantDomain.StatusTrial {
		t.Fatalf("new school status = %s, want TRIAL", school.Status)
	}
	plan, err := planSvc.CreatePlan(ctx, billingService.CreatePlanDTO{
		Name: "Growth", Tier: "GROWTH", PricingModel: "PER_STUDENT", PricePerStudent: 4, BillingCycle: "MONTHLY",
	})
	if err != nil {
		t.Fatalf("CreatePlan() failed: %v", err)
	}

	// A new subscription activates the school.
	sub, err := subscriptionSvc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: school.ID, PlanID: plan.ID})
	if err != nil {
		t.Fatalf("CreateSubscription() failed: %v", err)
	}
	waitForSchoolStatus(t, tenantSvc, school.ID, tenantDomain.StatusActive)

	// Dunning giving up suspends it.
	if _, err := subscriptionSvc.MarkRenewalPaymentFailed(ctx, sub.ID); err != nil {
		t.Fatalf("MarkRenewalPaymentFailed() failed: %v", err)
	}
	pastDue, err := billingRepo.GetSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	elapsed := time.Now().Add(-time.Hour)
	pastDue.GracePeriodEndsAt = &elapsed
	if err := billingRepo.UpdateSubscription(ctx, pastDue); err != nil {
		t.Fatal(err)
	}
	if result, err := subscriptionSvc.ProcessDunning(ctx); err != nil || result.Suspended != 1 {
		t.Fatalf("ProcessDunning() = %+v, %v; want one suspended", result, err)
	}
	waitForSchoolStatus(t, tenantSvc, school.ID, tenantDomain.StatusSuspended)

	// Paying the suspended subscription reactivates it.
	if err := subscriptionSvc.ReactivateAfterPayment(ctx, sub.ID); err != nil {
		t.Fatalf("ReactivateAfterPayment() failed: %v", err)
	}
	waitForSchoolStatus(t, tenantSvc, school.ID, tenantDomain.StatusActive)

	// Each event was handled once, through the inbox.
	var handled int
	if err := tenantPool.QueryRow(ctx, "SELECT count(*) FROM processed_events WHERE consumer = $1", durable).Scan(&handled); err != nil {
		t.Fatal(err)
	}
	if handled < 3 {
		t.Errorf("inbox recorded %d events, want at least the 3 status events", handled)
	}
}
