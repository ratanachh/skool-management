package infrastructure_test

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/billing/domain"
	"github.com/ratanachh/skool-management/internal/billing/infrastructure"
	billingMigrations "github.com/ratanachh/skool-management/migrations/billing"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

const (
	tenantA = "tenant-a-billing-it"
	tenantB = "tenant-b-billing-it"
)

// newTestRepository gives a billing repository on a fresh, migrated PostgreSQL database.
func newTestRepository(t *testing.T) *infrastructure.PostgresBillingRepository {
	t.Helper()
	repo, _ := newTestRepositoryAndPool(t)
	return repo
}

// newTestRepositoryAndPool also gives the database's pool, for rows the repository doesn't write.
func newTestRepositoryAndPool(t *testing.T) (*infrastructure.PostgresBillingRepository, *pgxpool.Pool) {
	t.Helper()
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, billingMigrations.MigrationFiles)
	t.Cleanup(cleanup)
	repo, err := infrastructure.NewPostgresBillingRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresBillingRepository() = %v", err)
	}
	return repo, pool
}

// createPlan stores an active flat-fee plan priced at price.
func createPlan(t *testing.T, repo *infrastructure.PostgresBillingRepository, name string, price float64) *domain.SubscriptionPlan {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	plan := &domain.SubscriptionPlan{
		ID: uuid.New().String(), Name: name, Tier: domain.PlanTierStarter, PricingModel: domain.PricingModelFlatFee,
		FlatPrice: price, BillingCycle: domain.BillingCycleMonthly, Features: []string{"academics.basic"},
		IsActive: true, CreatedAt: now, UpdatedAt: now,
	}
	if err := repo.CreatePlan(context.Background(), plan); err != nil {
		t.Fatalf("CreatePlan() = %v", err)
	}
	return plan
}

// createSubscription stores a subscription for tenantID on planID in status, its period ending at periodEnd.
func createSubscription(t *testing.T, repo *infrastructure.PostgresBillingRepository, tenantID string, planID string, status domain.SubscriptionStatus, periodEnd time.Time) *domain.TenantSubscription {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	sub := &domain.TenantSubscription{
		ID: uuid.New().String(), TenantID: tenantID, PlanID: planID, BillingCycle: domain.BillingCycleMonthly,
		CurrentPeriodStart: periodEnd.AddDate(0, -1, 0), CurrentPeriodEnd: periodEnd, Status: status,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := repo.CreateSubscription(context.Background(), sub); err != nil {
		t.Fatalf("CreateSubscription() = %v", err)
	}
	return sub
}

// createInvoice stores an invoice for sub with the given line items and amount paid, due on dueDate.
func createInvoice(t *testing.T, repo *infrastructure.PostgresBillingRepository, sub *domain.TenantSubscription, label string, dueDate time.Time, paid float64, items ...domain.PlatformInvoiceLineItem) *domain.PlatformInvoice {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	inv := &domain.PlatformInvoice{
		ID: uuid.New().String(), TenantID: sub.TenantID, TenantName: "School " + sub.TenantID, SubscriptionID: sub.ID,
		PeriodLabel: label, IssueDate: dueDate.AddDate(0, 0, -14), DueDate: dueDate, LineItems: items, AmountPaid: paid,
		CreatedAt: now, UpdatedAt: now,
	}
	inv.RecalculateTotals()
	if err := repo.CreateInvoice(context.Background(), inv); err != nil {
		t.Fatalf("CreateInvoice() = %v", err)
	}
	return inv
}

func day(offset int) time.Time {
	return time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, offset)
}

func sameCents(a float64, b float64) bool {
	return math.Round(a*100) == math.Round(b*100)
}

var errAbort = errors.New("abort the transaction")

func TestPostgresBillingRepository_New(t *testing.T) {
	t.Parallel()
	if _, err := infrastructure.NewPostgresBillingRepository(nil); err == nil {
		t.Fatal("NewPostgresBillingRepository(nil) = nil error, want an error")
	}
}

func TestPostgresBillingRepository_RunInTx(t *testing.T) {
	repo := newTestRepository(t)
	ctx := context.Background()

	t.Run("work in a successful transaction is committed", func(t *testing.T) {
		planID := uuid.New().String()
		err := repo.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
			if tx == nil {
				t.Error("RunInTx handed fn a nil transaction")
			}
			now := time.Now()
			return txRepo.CreatePlan(ctx, &domain.SubscriptionPlan{ID: planID, Name: "Committed", Tier: domain.PlanTierCustom, PricingModel: domain.PricingModelFlatFee, FlatPrice: 10, BillingCycle: domain.BillingCycleMonthly, Features: []string{}, IsActive: true, CreatedAt: now, UpdatedAt: now})
		})
		if err != nil {
			t.Fatalf("RunInTx() = %v", err)
		}
		if _, err := repo.GetPlan(ctx, planID); err != nil {
			t.Errorf("committed plan not found: %v", err)
		}
	})

	t.Run("an error rolls back every write, invoice line items included", func(t *testing.T) {
		plan := createPlan(t, repo, "Rollback", 50)
		sub := createSubscription(t, repo, tenantA, plan.ID, domain.SubscriptionStatusActive, day(10))
		var invoiceID string
		err := repo.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
			inv := &domain.PlatformInvoice{
				ID: uuid.New().String(), TenantID: tenantA, SubscriptionID: sub.ID, PeriodLabel: "Rolled back",
				IssueDate: day(0), DueDate: day(14), LineItems: []domain.PlatformInvoiceLineItem{{Description: "x", Amount: 50, NetAmount: 50}},
				TotalAmount: 50, AmountDue: 50, Status: domain.InvoiceStatusPending, CreatedAt: time.Now(), UpdatedAt: time.Now(),
			}
			invoiceID = inv.ID
			if err := txRepo.CreateInvoice(ctx, inv); err != nil {
				return err
			}
			if err := txRepo.IncrementCouponRedemption(ctx, "missing"); !errors.Is(err, domain.ErrCouponNotFound) {
				t.Errorf("IncrementCouponRedemption(missing) = %v, want ErrCouponNotFound", err)
			}
			return errAbort
		})
		if !errors.Is(err, errAbort) {
			t.Fatalf("RunInTx() = %v, want the fn error", err)
		}
		if _, err := repo.GetInvoice(ctx, invoiceID); !errors.Is(err, domain.ErrInvoiceNotFound) {
			t.Errorf("invoice survived the rollback (err %v)", err)
		}
	})
}
