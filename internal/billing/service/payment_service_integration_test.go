package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/billing/domain"
	billingInfra "github.com/ratanachh/skool-management/internal/billing/infrastructure"
	billingService "github.com/ratanachh/skool-management/internal/billing/service"
	tenantInfra "github.com/ratanachh/skool-management/internal/tenant/infrastructure"
	tenantService "github.com/ratanachh/skool-management/internal/tenant/service"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// TestPaymentService_ConcurrentConfirmsNeverOverCollect confirms several initiated online payments
// for the same invoice at the same moment against real PostgreSQL. The invoice row lock taken in
// ConfirmOnlinePayment must serialize them: one is applied, the others are marked FAILED, and the
// invoice never collects more than its total.
func TestPaymentService_ConcurrentConfirmsNeverOverCollect(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	const concurrentConfirms = 8
	tests := []struct {
		name       string
		amount     float64
		wantPaid   float64
		wantStatus domain.PlatformInvoiceStatus
	}{
		{name: "full payments of a 300 invoice", amount: 300, wantPaid: 300, wantStatus: domain.InvoiceStatusPaid},
		{name: "part payments that together exceed the total", amount: 200, wantPaid: 200, wantStatus: domain.InvoiceStatusPartiallyPaid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			paymentSvc, billingRepo, pool, invoiceID := newPostgresPaymentFixture(t, 300)

			ids := make([]string, concurrentConfirms)
			for i := range ids {
				p, err := paymentSvc.InitiateOnlinePayment(ctx, invoiceID, billingService.InitiateOnlinePaymentDTO{Amount: tt.amount, Mode: domain.PaymentModeABAPayway})
				if err != nil {
					t.Fatalf("InitiateOnlinePayment(%v) failed: %v", tt.amount, err)
				}
				ids[i] = p.ID
			}

			// pgxpool opens connections lazily: without warming it, the first confirm finishes on
			// the one idle connection while the others are still connecting, and they never race.
			// Hold no more than the pool's MaxConns (max(4, NumCPU) by default) or Acquire blocks.
			warm := make([]*pgxpool.Conn, min(concurrentConfirms, int(pool.Config().MaxConns)))
			for i := range warm {
				c, err := pool.Acquire(ctx)
				if err != nil {
					t.Fatalf("warm the pool: %v", err)
				}
				warm[i] = c
			}
			for _, c := range warm {
				c.Release()
			}

			var wg sync.WaitGroup
			start := make(chan struct{})
			errs := make([]error, len(ids))
			for i, id := range ids {
				wg.Go(func() {
					<-start
					_, errs[i] = paymentSvc.ConfirmOnlinePayment(ctx, id, billingService.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed})
				})
			}
			close(start)
			wg.Wait()

			var applied, rejected int
			for _, err := range errs {
				switch {
				case err == nil:
					applied++
				case errors.Is(err, domain.ErrInvoiceNotPayable), errors.Is(err, domain.ErrPaymentExceedsDue):
					rejected++
				default:
					t.Errorf("unexpected confirm error: %v", err)
				}
			}
			if applied != 1 || rejected != concurrentConfirms-1 {
				t.Errorf("applied %d / rejected %d confirms, want 1 / %d", applied, rejected, concurrentConfirms-1)
			}

			inv, err := billingRepo.GetInvoice(ctx, invoiceID)
			if err != nil {
				t.Fatal(err)
			}
			if inv.AmountPaid > inv.TotalAmount || inv.AmountPaid != tt.wantPaid || inv.Status != tt.wantStatus {
				t.Errorf("invoice paid %v of %v, status %s; want paid %v, status %s", inv.AmountPaid, inv.TotalAmount, inv.Status, tt.wantPaid, tt.wantStatus)
			}

			statuses := map[domain.PaymentStatus]int{}
			for _, id := range ids {
				p, err := billingRepo.GetPayment(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				statuses[p.Status]++
			}
			if statuses[domain.PaymentStatusConfirmed] != 1 || statuses[domain.PaymentStatusFailed] != concurrentConfirms-1 {
				t.Errorf("payment statuses = %v, want one CONFIRMED and the rest FAILED", statuses)
			}
		})
	}
}

// TestPaymentService_FullPaymentOfCentAmountsSettlesTheInvoiceInPostgres pays a 200.60 invoice
// made of 120.45 + 80.15 through real PostgreSQL and expects it PAID with nothing due.
func TestPaymentService_FullPaymentOfCentAmountsSettlesTheInvoiceInPostgres(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	ctx := context.Background()
	paymentSvc, billingRepo, _, invoiceID := newPostgresPaymentFixture(t, 300)

	seed, err := billingRepo.GetInvoice(ctx, invoiceID)
	if err != nil {
		t.Fatal(err)
	}
	inv := &domain.PlatformInvoice{
		ID: "11111111-2222-3333-4444-555555555555", TenantID: seed.TenantID, SubscriptionID: seed.SubscriptionID,
		PeriodLabel: "Cent amounts", IssueDate: seed.IssueDate, DueDate: seed.DueDate, CreatedAt: seed.CreatedAt, UpdatedAt: seed.UpdatedAt,
		LineItems: []domain.PlatformInvoiceLineItem{{Description: "Subscription", Amount: 120.45}, {Description: "Proration", Amount: 80.15}},
	}
	inv.RecalculateTotals()
	if err := billingRepo.CreateInvoice(ctx, inv); err != nil {
		t.Fatal(err)
	}
	if _, err := paymentSvc.RecordOfflinePayment(ctx, inv.ID, "u", billingService.RecordOfflinePaymentDTO{Amount: 200.60, Mode: domain.PaymentModeBankTransfer}); err != nil {
		t.Fatalf("paying the full 200.60 = %v", err)
	}
	got, err := billingRepo.GetInvoice(ctx, inv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.InvoiceStatusPaid || got.AmountDue != 0 || got.AmountPaid != 200.60 {
		t.Errorf("invoice = %s, paid %v, due %v; want PAID, 200.60, 0", got.Status, got.AmountPaid, got.AmountDue)
	}
}

// newPostgresPaymentFixture registers a tenant on a flat-fee plan priced at total in a fresh
// PostgreSQL database and returns the payment service, the repository, its pool and the
// tenant's first invoice.
func newPostgresPaymentFixture(t *testing.T, total float64) (*billingService.PaymentService, *billingInfra.PostgresBillingRepository, *pgxpool.Pool, string) {
	t.Helper()
	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	t.Cleanup(cleanup)

	tenantRepo, err := tenantInfra.NewPostgresTenantRepository(ctx, pool)
	if err != nil {
		t.Fatalf("NewPostgresTenantRepository() failed: %v", err)
	}
	billingRepo, err := billingInfra.NewPostgresBillingRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresBillingRepository() failed: %v", err)
	}
	tenantSvc := tenantService.NewTenantService(tenantRepo, tenantRepo, outbox.NewStore())

	memberSrv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": []any{}})
	})
	t.Cleanup(memberSrv.Close)

	outboxStore := outbox.NewStore()
	planSvc := billingService.NewPlanService(billingRepo, billingRepo, outboxStore)
	subscriptionSvc := billingService.NewSubscriptionService(billingRepo, tenantSvc, memberclienttest.NewClient(memberSrv.URL), billingRepo, outboxStore)
	paymentSvc := billingService.NewPaymentService(billingRepo, subscriptionSvc, billingRepo, outboxStore)

	tenant, err := tenantSvc.RegisterTenant(ctx, tenantService.RegisterTenantDTO{
		SchoolName: "Lakeside School", Subdomain: "lakeside-payments-it", AdminEmail: "admin@lakeside.edu",
		AdminName: "Principal Lake", AdminPassword: "LakesideAdmin2026!",
	})
	if err != nil {
		t.Fatalf("RegisterTenant() failed: %v", err)
	}
	plan, err := planSvc.CreatePlan(ctx, billingService.CreatePlanDTO{
		Name: "Flat", Tier: "STARTER", PricingModel: "FLAT_FEE", FlatPrice: total, BillingCycle: "MONTHLY",
	})
	if err != nil {
		t.Fatalf("CreatePlan() failed: %v", err)
	}
	if _, err := subscriptionSvc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: tenant.ID, PlanID: plan.ID}); err != nil {
		t.Fatalf("CreateSubscription() failed: %v", err)
	}
	invoices, err := billingRepo.ListInvoices(ctx, tenant.ID, "")
	if err != nil || len(invoices) != 1 {
		t.Fatalf("expected 1 first invoice, got %d (err: %v)", len(invoices), err)
	}
	if invoices[0].TotalAmount != total {
		t.Fatalf("first invoice total = %v, want %v", invoices[0].TotalAmount, total)
	}
	return paymentSvc, billingRepo, pool, invoices[0].ID
}
