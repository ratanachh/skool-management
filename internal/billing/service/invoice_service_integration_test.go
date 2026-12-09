package service_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/ratanachh/skool-management/internal/billing/domain"
	billingService "github.com/ratanachh/skool-management/internal/billing/service"
	"github.com/ratanachh/skool-management/pkg/outbox"
)

// raceSweep and raceOffset start the competing call a little later each round, so across rounds
// it lands at every point of the payment's transaction, including between the invoice lock and
// the commit, where a write of a row read without the lock would erase the payment.
const raceSweep = 8

func raceOffset(round int) time.Duration {
	return time.Duration(round%raceSweep) * 250 * time.Microsecond
}

// TestInvoiceService_OverdueRefreshNeverErasesAConcurrentPayment views an overdue platform invoice
// (which flips it to OVERDUE and persists that) while a payment is being recorded on it, against
// real PostgreSQL. The refresh writes the whole invoice row, so it must write the locked, current
// row and never an amount_paid read before the payment committed.
func TestInvoiceService_OverdueRefreshNeverErasesAConcurrentPayment(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	const viewers, rounds = 6, 5 * raceSweep
	ctx := context.Background()
	paymentSvc, billingRepo, pool, invoiceID := newPostgresPaymentFixture(t, 300)
	invoiceSvc := billingService.NewInvoiceService(billingRepo, billingRepo, outbox.NewStore())
	warmPool(t, pool, viewers+1)

	for round := range rounds {
		// Each round pays 5 more against an invoice reset to PENDING and backdated past its due date.
		if _, err := pool.Exec(ctx, `UPDATE platform_invoices SET status = 'PENDING', due_date = $1 WHERE id = $2`,
			time.Now().AddDate(0, 0, -10), invoiceID); err != nil {
			t.Fatalf("backdating invoice: %v", err)
		}
		errs := runConcurrently(viewers+1, func(i int) error {
			if i == 0 {
				_, err := paymentSvc.RecordOfflinePayment(ctx, invoiceID, "user-finance", billingService.RecordOfflinePaymentDTO{Amount: 5, Mode: domain.PaymentModeBankTransfer})
				return err
			}
			time.Sleep(raceOffset(round))
			_, err := invoiceSvc.GetInvoice(ctx, invoiceID)
			return err
		})
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d: racing call %d failed: %v", round, i, err)
			}
		}
		got, err := billingRepo.GetInvoice(ctx, invoiceID)
		if err != nil {
			t.Fatal(err)
		}
		if want := float64(5 * (round + 1)); got.AmountPaid != want || got.AmountDue != 300-want {
			t.Fatalf("round %d: paid %v due %v (status %s) after a payment raced by overdue refreshes, want paid %v due %v",
				round, got.AmountPaid, got.AmountDue, got.Status, want, 300-want)
		}
	}
}

// TestInvoiceService_CancelNeverErasesAConcurrentPayment cancels a platform invoice while a payment
// is being recorded on it, against real PostgreSQL. Whichever commits first wins: either the
// payment is applied and the cancel is refused, or the invoice is cancelled and the payment is
// refused. A cancel must never write back an amount_paid read before the payment committed.
func TestInvoiceService_CancelNeverErasesAConcurrentPayment(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	const cancellers, rounds = 4, 6 * raceSweep
	ctx := context.Background()
	paymentSvc, billingRepo, pool, firstID := newPostgresPaymentFixture(t, 300)
	invoiceSvc := billingService.NewInvoiceService(billingRepo, billingRepo, outbox.NewStore())
	first, err := billingRepo.GetInvoice(ctx, firstID)
	if err != nil {
		t.Fatal(err)
	}
	warmPool(t, pool, cancellers+1)

	for round := range rounds {
		t.Run(fmt.Sprintf("round %d", round), func(t *testing.T) {
			now := time.Now()
			inv := &domain.PlatformInvoice{
				ID: uuid.New().String(), TenantID: first.TenantID, SubscriptionID: first.SubscriptionID,
				PeriodLabel: fmt.Sprintf("Cancel race %d", round), IssueDate: now, DueDate: now.AddDate(0, 0, 7), CreatedAt: now, UpdatedAt: now,
				LineItems: []domain.PlatformInvoiceLineItem{{Description: "Subscription", Amount: 300}},
			}
			inv.RecalculateTotals()
			if err := billingRepo.CreateInvoice(ctx, inv); err != nil {
				t.Fatal(err)
			}
			invoiceID := inv.ID

			errs := runConcurrently(cancellers+1, func(i int) error {
				if i == 0 {
					_, err := paymentSvc.RecordOfflinePayment(ctx, invoiceID, "user-finance", billingService.RecordOfflinePaymentDTO{Amount: 100, Mode: domain.PaymentModeBankTransfer})
					return err
				}
				time.Sleep(raceOffset(round) / 2)
				_, err := invoiceSvc.CancelInvoice(ctx, invoiceID, billingService.CancelInvoiceDTO{Reason: "duplicate"})
				return err
			})

			got, err := billingRepo.GetInvoice(ctx, invoiceID)
			if err != nil {
				t.Fatal(err)
			}
			payments, err := billingRepo.ListPaymentsByInvoice(ctx, invoiceID)
			if err != nil {
				t.Fatal(err)
			}
			var confirmed float64
			for _, p := range payments {
				if p.Status == domain.PaymentStatusConfirmed {
					confirmed += p.Amount
				}
			}
			if confirmed != got.AmountPaid {
				t.Fatalf("round %d: confirmed payments total %v but the invoice records %v paid (status %s): a payment was erased",
					round, confirmed, got.AmountPaid, got.Status)
			}

			paid := errs[0] == nil
			switch {
			case paid && (got.Status == domain.InvoiceStatusCancelled || got.AmountPaid != 100):
				t.Fatalf("round %d: payment succeeded but the invoice is %s with %v paid", round, got.Status, got.AmountPaid)
			case !paid && (!errors.Is(errs[0], domain.ErrInvoiceNotPayable) || got.Status != domain.InvoiceStatusCancelled):
				t.Fatalf("round %d: payment error = %v, invoice %s; want ErrInvoiceNotPayable on a CANCELLED invoice", round, errs[0], got.Status)
			}
			cancelled := 0
			for _, err := range errs[1:] {
				switch {
				case err == nil:
					cancelled++
				case errors.Is(err, domain.ErrInvoiceAlreadyCancelled), errors.Is(err, domain.ErrInvalidInvoiceCancel):
				default:
					t.Fatalf("round %d: cancel error = %v", round, err)
				}
			}
			if paid && cancelled != 0 || !paid && cancelled != 1 {
				t.Fatalf("round %d: payment applied=%v but %d cancels succeeded", round, paid, cancelled)
			}
		})
	}
}
