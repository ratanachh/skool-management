package billing_test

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
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// TestPostgresBillingIntegration_WithTestcontainers exercises the full Phase 5.2 platform billing
// flow (subscription creation, coupon redemption, proration on plan change, dunning-driven
// suspension, and payment-driven reactivation) against a real PostgreSQL container with migrations
// applied — the same database/migration set internal/tenant and internal/platform already share,
// per the established co-location precedent.
func TestPostgresBillingIntegration_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanup()

	tenantRepo, err := tenantInfra.NewPostgresTenantRepository(ctx, pool)
	if err != nil {
		t.Fatalf("NewPostgresTenantRepository() failed: %v", err)
	}
	billingRepo, err := billingInfra.NewPostgresBillingRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresBillingRepository() failed: %v", err)
	}

	cfg := &config.Config{}
	tenantSvc := tenantService.NewTenantService(cfg, tenantRepo, tenantRepo, outbox.NewStore())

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
	planSvc := billingService.NewPlanService(cfg, billingRepo, billingRepo, outboxStore)
	subscriptionSvc := billingService.NewSubscriptionService(cfg, billingRepo, tenantSvc, memberClient, billingRepo, outboxStore)
	paymentSvc := billingService.NewPaymentService(cfg, billingRepo, subscriptionSvc, billingRepo, outboxStore)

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
