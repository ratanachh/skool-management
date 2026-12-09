package service_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/internal/finance/infrastructure"
	"github.com/ratanachh/skool-management/internal/finance/service"
	financeMigrations "github.com/ratanachh/skool-management/migrations/finance"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// concurrentPayers is how many payments race for the same invoice in each case below.
const concurrentPayers = 8

// TestPaymentService_ConcurrentPaymentsNeverCollectMoreThanTheInvoiceTotal races payments for
// the full amount of one invoice against real Postgres and checks that exactly one is applied:
// the invoice row is locked for the read-check-apply, so the others see nothing left due.
func TestPaymentService_ConcurrentPaymentsNeverCollectMoreThanTheInvoiceTotal(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, financeMigrations.MigrationFiles)
	defer cleanup()
	repo, err := infrastructure.NewPostgresFinanceRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresFinanceRepository() failed: %v", err)
	}
	outboxStore := outbox.NewStore()
	payments := service.NewPaymentService(repo, repo, outboxStore)
	invoices := service.NewInvoiceService(repo, nil, repo, outboxStore)
	const schoolID = "tenant-concurrency-001"
	// With only one warm connection, the first racer finishes its whole transaction while the
	// others are still dialling theirs and the race never happens; open them all up front.
	warmPool(t, pool, 2*concurrentPayers)

	t.Run("online confirmations", func(t *testing.T) {
		inv := seedPostgresInvoice(t, repo, schoolID, 500)
		var ids []string
		for range concurrentPayers {
			p, err := payments.InitiateOnlinePayment(ctx, schoolID, inv.ID, service.InitiateOnlinePaymentDTO{Amount: 500, Mode: domain.PaymentModeABAPayway})
			if err != nil {
				t.Fatalf("InitiateOnlinePayment() error: %v", err)
			}
			ids = append(ids, p.ID)
		}

		errs := runConcurrently(len(ids), func(i int) error {
			_, err := payments.ConfirmOnlinePayment(ctx, schoolID, ids[i], service.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed})
			return err
		})
		assertExactlyOnePaymentApplied(t, repo, schoolID, inv, errs)
		for i, id := range ids {
			p, err := repo.GetPayment(ctx, schoolID, id)
			if err != nil {
				t.Fatalf("GetPayment() error: %v", err)
			}
			if errs[i] != nil && p.Status != domain.PaymentStatusFailed {
				t.Errorf("refused payment %s status = %s; want FAILED", id, p.Status)
			}
		}
	})

	t.Run("the same online payment confirmed twice at once", func(t *testing.T) {
		inv := seedPostgresInvoice(t, repo, schoolID, 500)
		p, err := payments.InitiateOnlinePayment(ctx, schoolID, inv.ID, service.InitiateOnlinePaymentDTO{Amount: 200, Mode: domain.PaymentModeABAPayway})
		if err != nil {
			t.Fatalf("InitiateOnlinePayment() error: %v", err)
		}

		errs := runConcurrently(concurrentPayers, func(int) error {
			_, err := payments.ConfirmOnlinePayment(ctx, schoolID, p.ID, service.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed})
			return err
		})
		succeeded := 0
		for _, err := range errs {
			switch {
			case err == nil:
				succeeded++
			case !errors.Is(err, domain.ErrInvalidPaymentStatus):
				t.Errorf("a repeated confirmation failed with %v; want nil or ErrInvalidPaymentStatus", err)
			}
		}
		got, err := repo.GetInvoice(ctx, schoolID, inv.ID)
		if err != nil {
			t.Fatalf("GetInvoice() error: %v", err)
		}
		if succeeded != 1 || got.AmountPaid != 200 || got.AmountDue != 300 {
			t.Errorf("%d of %d confirmations succeeded, paid=%v due=%v; want exactly 1 and the 200 credited once",
				succeeded, len(errs), got.AmountPaid, got.AmountDue)
		}
	})

	t.Run("offline receipts", func(t *testing.T) {
		inv := seedPostgresInvoice(t, repo, schoolID, 500)
		errs := runConcurrently(concurrentPayers, func(int) error {
			_, err := payments.RecordOfflinePayment(ctx, schoolID, inv.ID, "user-bursar", service.RecordOfflinePaymentDTO{Amount: 500, Mode: domain.PaymentModeCash})
			return err
		})
		assertExactlyOnePaymentApplied(t, repo, schoolID, inv, errs)
	})

	t.Run("an online confirmation racing a cancellation", func(t *testing.T) {
		inv := seedPostgresInvoice(t, repo, schoolID, 500)
		p, err := payments.InitiateOnlinePayment(ctx, schoolID, inv.ID, service.InitiateOnlinePaymentDTO{Amount: 500, Mode: domain.PaymentModeStripe})
		if err != nil {
			t.Fatalf("InitiateOnlinePayment() error: %v", err)
		}

		errs := runConcurrently(2, func(i int) error {
			if i == 0 {
				_, err := payments.ConfirmOnlinePayment(ctx, schoolID, p.ID, service.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed})
				return err
			}
			_, err := invoices.CancelInvoice(ctx, schoolID, inv.ID, service.CancelInvoiceDTO{Reason: "withdrawn"})
			return err
		})

		got, err := repo.GetInvoice(ctx, schoolID, inv.ID)
		if err != nil {
			t.Fatalf("GetInvoice() error: %v", err)
		}
		switch {
		case errs[0] == nil && errs[1] == nil:
			t.Fatalf("both the confirmation and the cancellation succeeded: status=%s paid=%v", got.Status, got.AmountPaid)
		case errs[0] == nil: // paid first, so the cancel must have been refused
			if !errors.Is(errs[1], domain.ErrInvalidInvoiceCancel) || got.Status != domain.InvoiceStatusPaid || got.AmountPaid != 500 {
				t.Errorf("confirm won: cancel error=%v status=%s paid=%v; want ErrInvalidInvoiceCancel, PAID, 500", errs[1], got.Status, got.AmountPaid)
			}
		default: // cancelled first, so the confirmation must have been refused
			if !errors.Is(errs[0], domain.ErrInvoiceNotPayable) || got.Status != domain.InvoiceStatusCancelled || got.AmountPaid != 0 {
				t.Errorf("cancel won: confirm error=%v status=%s paid=%v; want ErrInvoiceNotPayable, CANCELLED, 0", errs[0], got.Status, got.AmountPaid)
			}
			refused, err := repo.GetPayment(ctx, schoolID, p.ID)
			if err != nil {
				t.Fatalf("GetPayment() error: %v", err)
			}
			if refused.Status != domain.PaymentStatusFailed {
				t.Errorf("cancel won: payment status = %s; want FAILED", refused.Status)
			}
		}
	})
}

// warmPool opens n pool connections at once (capped at the pool's MaxConns, which defaults to
// max(4, NumCPU): holding more than that would block forever) and hands them back, so racing
// goroutines start their transactions together instead of one by one as connections are dialled.
func warmPool(t *testing.T, pool *pgxpool.Pool, n int) {
	t.Helper()
	n = min(n, int(pool.Config().MaxConns))
	conns := make([]*pgxpool.Conn, 0, n)
	for range n {
		c, err := pool.Acquire(context.Background())
		if err != nil {
			t.Fatalf("pool.Acquire() error: %v", err)
		}
		conns = append(conns, c)
	}
	for _, c := range conns {
		c.Release()
	}
}

// seedPostgresInvoice stores a PENDING invoice with one line of amount in real Postgres.
func seedPostgresInvoice(t *testing.T, repo domain.FinanceRepository, schoolID string, amount float64) *domain.Invoice {
	t.Helper()
	inv := &domain.Invoice{
		ID: uuid.New().String(), SchoolID: schoolID, StudentID: "std-" + uuid.New().String()[:8],
		AcademicYearID: "year-2026", PeriodLabel: "Term 1", IssueDate: time.Now(), DueDate: time.Now().AddDate(0, 0, 14),
		Status:    domain.InvoiceStatusPending,
		LineItems: []domain.InvoiceLineItem{{FeeHeadType: domain.FeeHeadTuition, Description: "Tuition", Amount: amount}},
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	inv.RecalculateTotals()
	if err := repo.CreateInvoice(context.Background(), inv); err != nil {
		t.Fatalf("CreateInvoice() error: %v", err)
	}
	return inv
}

// runConcurrently starts n calls of fn at the same moment and returns each call's error by index.
func runConcurrently(n int, fn func(i int) error) []error {
	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs[i] = fn(i)
		}()
	}
	close(start)
	wg.Wait()
	return errs
}

// assertExactlyOnePaymentApplied checks that one racing payment succeeded, the rest were refused
// with ErrPaymentExceedsDue, and that the invoice and the CONFIRMED payments agree on what was
// collected: nothing above the total, and no confirmed payment lost from amount_paid.
func assertExactlyOnePaymentApplied(t *testing.T, repo domain.FinanceRepository, schoolID string, inv *domain.Invoice, errs []error) {
	t.Helper()
	ctx := context.Background()
	succeeded := 0
	for _, err := range errs {
		switch {
		case err == nil:
			succeeded++
		case !errors.Is(err, domain.ErrPaymentExceedsDue):
			t.Errorf("a racing payment failed with %v; want nil or ErrPaymentExceedsDue", err)
		}
	}
	if succeeded != 1 {
		t.Errorf("%d of %d racing payments succeeded; want exactly 1", succeeded, len(errs))
	}

	got, err := repo.GetInvoice(ctx, schoolID, inv.ID)
	if err != nil {
		t.Fatalf("GetInvoice() error: %v", err)
	}
	list, err := repo.ListPaymentsByInvoice(ctx, schoolID, inv.ID)
	if err != nil {
		t.Fatalf("ListPaymentsByInvoice() error: %v", err)
	}
	var confirmed int64
	for _, p := range list {
		if p.Status == domain.PaymentStatusConfirmed {
			confirmed += domain.ToCents(p.Amount)
		}
	}
	if got.AmountPaid > got.TotalAmount || domain.ToCents(got.AmountPaid) != confirmed {
		t.Errorf("invoice total=%v amount_paid=%v, confirmed payments=%v; want amount_paid = confirmed <= total",
			got.TotalAmount, got.AmountPaid, domain.FromCents(confirmed))
	}
	if got.Status != domain.InvoiceStatusPaid || got.AmountDue != 0 {
		t.Errorf("invoice status=%s due=%v; want PAID with nothing due", got.Status, got.AmountDue)
	}
}
