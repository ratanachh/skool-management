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
	billingMigrations "github.com/ratanachh/skool-management/migrations/billing"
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

			warmPool(t, pool, concurrentConfirms)
			errs := runConcurrently(len(ids), func(i int) error {
				_, err := paymentSvc.ConfirmOnlinePayment(ctx, ids[i], billingService.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed})
				return err
			})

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

// TestPaymentService_RetriedConfirmsOfOnePaymentApplyItOnce sends the same gateway confirmation
// for one payment several times at once, then once more after they settle, as a retried webhook
// does, against real PostgreSQL. The payment's status is re-read under the invoice row lock, so it
// is applied once and every retry is refused.
func TestPaymentService_RetriedConfirmsOfOnePaymentApplyItOnce(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	const retries = 8
	ctx := context.Background()
	paymentSvc, billingRepo, pool, invoiceID := newPostgresPaymentFixture(t, 300)
	warmPool(t, pool, retries)

	for round := range 3 {
		p, err := paymentSvc.InitiateOnlinePayment(ctx, invoiceID, billingService.InitiateOnlinePaymentDTO{Amount: 100, Mode: domain.PaymentModeABAPayway})
		if err != nil {
			t.Fatalf("round %d: InitiateOnlinePayment() failed: %v", round, err)
		}
		confirm := func(int) error {
			_, err := paymentSvc.ConfirmOnlinePayment(ctx, p.ID, billingService.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed})
			return err
		}
		errs := append(runConcurrently(retries, confirm), confirm(0))

		applied := 0
		for _, err := range errs {
			switch {
			case err == nil:
				applied++
			case !errors.Is(err, domain.ErrInvalidPaymentStatus):
				t.Errorf("round %d: retried confirm error = %v, want ErrInvalidPaymentStatus", round, err)
			}
		}
		if applied != 1 {
			t.Errorf("round %d: the payment was confirmed %d times, want once", round, applied)
		}
		inv, err := billingRepo.GetInvoice(ctx, invoiceID)
		if err != nil {
			t.Fatal(err)
		}
		if want := float64(100 * (round + 1)); inv.AmountPaid != want {
			t.Fatalf("round %d: invoice paid %v, want %v", round, inv.AmountPaid, want)
		}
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

// warmPool opens up to n connections (never more than the pool's MaxConns, or Acquire blocks)
// and releases them. pgxpool opens connections lazily: without this the first racing call
// finishes on the one idle connection while the others are still connecting, and nothing races.
func warmPool(t *testing.T, pool *pgxpool.Pool, n int) {
	t.Helper()
	conns := make([]*pgxpool.Conn, min(n, int(pool.Config().MaxConns)))
	for i := range conns {
		c, err := pool.Acquire(context.Background())
		if err != nil {
			t.Fatalf("warm the pool: %v", err)
		}
		conns[i] = c
	}
	for _, c := range conns {
		c.Release()
	}
}

// runConcurrently starts fn(0..n-1) together and returns each call's error by index.
func runConcurrently(n int, fn func(i int) error) []error {
	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			<-start
			errs[i] = fn(i)
		})
	}
	close(start)
	wg.Wait()
	return errs
}

// newPostgresPaymentFixture registers a tenant on a flat-fee plan priced at total in a fresh
// PostgreSQL database and returns the payment service, the repository, its pool and the
// tenant's first invoice.
func newPostgresPaymentFixture(t *testing.T, total float64) (*billingService.PaymentService, *billingInfra.PostgresBillingRepository, *pgxpool.Pool, string) {
	t.Helper()
	ctx := context.Background()
	// Billing and tenant data live in their own databases, as billing-service's and tenant-service's.
	pool, cleanup := testutil.SetupTestPostgres(t, billingMigrations.MigrationFiles)
	t.Cleanup(cleanup)
	tenantPool, cleanupTenant := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	t.Cleanup(cleanupTenant)

	tenantRepo, err := tenantInfra.NewPostgresTenantRepository(ctx, tenantPool)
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
