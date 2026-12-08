package service_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/internal/finance/service"
)

func seedInvoice(t *testing.T, repo *mockFinanceRepository, amountPaid float64) *domain.Invoice {
	t.Helper()
	// t.Name() may contain "/" for subtests, which would corrupt any HTTP path built from this ID
	// (e.g. "/invoices/{id}/payments/offline"), so it's sanitized before use; a uuid suffix keeps
	// IDs unique across the multiple invoices a single (sub)test can seed.
	safeName := strings.ReplaceAll(t.Name(), "/", "_")
	inv := &domain.Invoice{
		ID: "inv-" + safeName + "-" + uuid.New().String()[:8], SchoolID: testSchoolID, StudentID: "std-1", AcademicYearID: testAcademicYearID,
		PeriodLabel: "Term 1", IssueDate: time.Now(), DueDate: time.Now().AddDate(0, 0, 14),
		LineItems:     []domain.InvoiceLineItem{{Amount: 500, NetAmount: 500}},
		GuardianPhone: "+1-555-0100",
		GuardianEmail: "parent@example.com",
		Status:        domain.InvoiceStatusPending,
	}
	inv.AmountPaid = amountPaid
	inv.RecalculateTotals()
	if err := repo.CreateInvoice(context.Background(), inv); err != nil {
		t.Fatalf("failed to seed invoice: %v", err)
	}
	return inv
}

func TestPaymentService_RecordOfflinePayment(t *testing.T) {
	repo := newMockFinanceRepository()
	svc := service.NewPaymentService(repo, newTxRunner(repo), newOutboxAppender())
	ctx := context.Background()
	inv := seedInvoice(t, repo, 0)

	t.Run("happy - full cash payment settles the invoice", func(t *testing.T) {
		p, err := svc.RecordOfflinePayment(ctx, testSchoolID, inv.ID, "staff-sarah", service.RecordOfflinePaymentDTO{
			Amount: 500, Mode: domain.PaymentModeCash, TransactionRef: "RCPT-001",
		})
		if err != nil {
			t.Fatalf("RecordOfflinePayment() failed: %v", err)
		}
		if p.Status != domain.PaymentStatusConfirmed {
			t.Errorf("expected offline payment to be CONFIRMED immediately, got %s", p.Status)
		}

		updated, err := repo.GetInvoice(ctx, testSchoolID, inv.ID)
		if err != nil {
			t.Fatalf("failed to reload invoice: %v", err)
		}
		if updated.Status != domain.InvoiceStatusPaid || updated.AmountDue != 0 {
			t.Errorf("expected invoice to be fully PAID, got status=%s amountDue=%v", updated.Status, updated.AmountDue)
		}
	})

	t.Run("unhappy - rejects an online mode on the offline endpoint", func(t *testing.T) {
		inv2 := seedInvoice(t, repo, 0)
		if _, err := svc.RecordOfflinePayment(ctx, testSchoolID, inv2.ID, "staff-sarah", service.RecordOfflinePaymentDTO{
			Amount: 100, Mode: domain.PaymentModeStripe,
		}); err != domain.ErrInvalidPaymentMode {
			t.Errorf("expected ErrInvalidPaymentMode, got %v", err)
		}
	})

	t.Run("unhappy - rejects a payment exceeding the amount due", func(t *testing.T) {
		inv3 := seedInvoice(t, repo, 0)
		if _, err := svc.RecordOfflinePayment(ctx, testSchoolID, inv3.ID, "staff-sarah", service.RecordOfflinePaymentDTO{
			Amount: 10000, Mode: domain.PaymentModeCash,
		}); err != domain.ErrPaymentExceedsDue {
			t.Errorf("expected ErrPaymentExceedsDue, got %v", err)
		}
	})

	t.Run("happy - partial payment leaves the invoice partially paid", func(t *testing.T) {
		inv4 := seedInvoice(t, repo, 0)
		if _, err := svc.RecordOfflinePayment(ctx, testSchoolID, inv4.ID, "staff-sarah", service.RecordOfflinePaymentDTO{
			Amount: 200, Mode: domain.PaymentModeBankTransfer, TransactionRef: "TXN-77",
		}); err != nil {
			t.Fatalf("RecordOfflinePayment() failed: %v", err)
		}
		updated, err := repo.GetInvoice(ctx, testSchoolID, inv4.ID)
		if err != nil {
			t.Fatalf("failed to reload invoice: %v", err)
		}
		if updated.Status != domain.InvoiceStatusPartiallyPaid || updated.AmountDue != 300 {
			t.Errorf("expected PARTIALLY_PAID with 300 due, got status=%s due=%v", updated.Status, updated.AmountDue)
		}
	})
}

func TestPaymentService_OnlinePaymentLifecycle(t *testing.T) {
	repo := newMockFinanceRepository()
	svc := service.NewPaymentService(repo, newTxRunner(repo), newOutboxAppender())
	ctx := context.Background()

	t.Run("happy - initiate then confirm applies the payment", func(t *testing.T) {
		inv := seedInvoice(t, repo, 0)

		p, err := svc.InitiateOnlinePayment(ctx, testSchoolID, inv.ID, service.InitiateOnlinePaymentDTO{
			Amount: 500, Mode: domain.PaymentModeABAPayway, GatewayReference: "gw-ref-123",
		})
		if err != nil {
			t.Fatalf("InitiateOnlinePayment() failed: %v", err)
		}
		if p.Status != domain.PaymentStatusRecorded {
			t.Fatalf("expected initiated payment to be RECORDED, got %s", p.Status)
		}

		// The invoice must NOT be touched until confirmation.
		untouched, err := repo.GetInvoice(ctx, testSchoolID, inv.ID)
		if err != nil {
			t.Fatalf("failed to reload invoice: %v", err)
		}
		if untouched.AmountPaid != 0 {
			t.Errorf("expected invoice to be untouched before confirmation, got amount_paid=%v", untouched.AmountPaid)
		}

		confirmed, err := svc.ConfirmOnlinePayment(ctx, testSchoolID, p.ID, service.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed})
		if err != nil {
			t.Fatalf("ConfirmOnlinePayment() failed: %v", err)
		}
		if confirmed.Status != domain.PaymentStatusConfirmed {
			t.Errorf("expected CONFIRMED, got %s", confirmed.Status)
		}

		settled, err := repo.GetInvoice(ctx, testSchoolID, inv.ID)
		if err != nil {
			t.Fatalf("failed to reload invoice: %v", err)
		}
		if settled.Status != domain.InvoiceStatusPaid {
			t.Errorf("expected invoice to be PAID after confirmation, got %s", settled.Status)
		}
	})

	t.Run("happy - a failed gateway callback never touches the invoice balance", func(t *testing.T) {
		inv := seedInvoice(t, repo, 0)
		p, err := svc.InitiateOnlinePayment(ctx, testSchoolID, inv.ID, service.InitiateOnlinePaymentDTO{
			Amount: 500, Mode: domain.PaymentModeStripe,
		})
		if err != nil {
			t.Fatalf("InitiateOnlinePayment() failed: %v", err)
		}
		if _, err := svc.ConfirmOnlinePayment(ctx, testSchoolID, p.ID, service.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusFailed}); err != nil {
			t.Fatalf("ConfirmOnlinePayment(FAILED) failed: %v", err)
		}
		untouched, err := repo.GetInvoice(ctx, testSchoolID, inv.ID)
		if err != nil {
			t.Fatalf("failed to reload invoice: %v", err)
		}
		if untouched.AmountPaid != 0 || untouched.Status != domain.InvoiceStatusPending {
			t.Errorf("expected invoice unaffected by a failed payment, got status=%s paid=%v", untouched.Status, untouched.AmountPaid)
		}
	})

	t.Run("unhappy - offline mode rejected on the online initiate endpoint", func(t *testing.T) {
		inv := seedInvoice(t, repo, 0)
		if _, err := svc.InitiateOnlinePayment(ctx, testSchoolID, inv.ID, service.InitiateOnlinePaymentDTO{
			Amount: 100, Mode: domain.PaymentModeCash,
		}); err != domain.ErrInvalidPaymentMode {
			t.Errorf("expected ErrInvalidPaymentMode, got %v", err)
		}
	})

	t.Run("unhappy - cannot re-confirm an already-confirmed payment", func(t *testing.T) {
		inv := seedInvoice(t, repo, 0)
		p, err := svc.InitiateOnlinePayment(ctx, testSchoolID, inv.ID, service.InitiateOnlinePaymentDTO{Amount: 100, Mode: domain.PaymentModePayPal})
		if err != nil {
			t.Fatalf("InitiateOnlinePayment() failed: %v", err)
		}
		if _, err := svc.ConfirmOnlinePayment(ctx, testSchoolID, p.ID, service.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed}); err != nil {
			t.Fatalf("first confirmation failed: %v", err)
		}
		if _, err := svc.ConfirmOnlinePayment(ctx, testSchoolID, p.ID, service.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed}); err == nil {
			t.Error("expected an error re-confirming an already-confirmed payment")
		}
	})
}

func TestPaymentService_SendReminder(t *testing.T) {
	repo := newMockFinanceRepository()
	svc := service.NewPaymentService(repo, newTxRunner(repo), newOutboxAppender())
	ctx := context.Background()
	inv := seedInvoice(t, repo, 0)

	t.Run("happy - logs an SMS reminder using the invoice's guardian phone", func(t *testing.T) {
		log, err := svc.SendReminder(ctx, testSchoolID, inv.ID, "staff-sarah", service.SendReminderDTO{Channel: domain.ReminderChannelSMS})
		if err != nil {
			t.Fatalf("SendReminder() failed: %v", err)
		}
		if log.SentToContact != inv.GuardianPhone {
			t.Errorf("expected reminder sent to guardian phone %q, got %q", inv.GuardianPhone, log.SentToContact)
		}
	})

	t.Run("unhappy - no guardian contact on file for the requested channel", func(t *testing.T) {
		noContact := &domain.Invoice{
			ID: "inv-no-contact", SchoolID: testSchoolID, StudentID: "std-2", AcademicYearID: testAcademicYearID,
			PeriodLabel: "Term 1", IssueDate: time.Now(), DueDate: time.Now().AddDate(0, 0, 14),
			LineItems: []domain.InvoiceLineItem{{Amount: 500, NetAmount: 500}},
		}
		noContact.RecalculateTotals()
		if err := repo.CreateInvoice(ctx, noContact); err != nil {
			t.Fatalf("failed to seed invoice: %v", err)
		}
		if _, err := svc.SendReminder(ctx, testSchoolID, noContact.ID, "staff-sarah", service.SendReminderDTO{Channel: domain.ReminderChannelEmail}); err == nil {
			t.Error("expected an error when no guardian email is on file")
		}
	})
}

func TestPaymentService_RecordOfflinePayment_FullPaymentOfCentAmountsSettlesTheInvoice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := newMockFinanceRepository()
	svc := service.NewPaymentService(repo, newTxRunner(repo), newOutboxAppender())
	inv := &domain.Invoice{
		ID: "inv-cents", SchoolID: testSchoolID, StudentID: "std-1", AcademicYearID: testAcademicYearID, PeriodLabel: "Term 1",
		IssueDate: time.Now(), DueDate: time.Now().AddDate(0, 0, 14), Status: domain.InvoiceStatusPending,
		LineItems: []domain.InvoiceLineItem{{FeeHeadType: domain.FeeHeadTuition, Amount: 120.45}, {FeeHeadType: domain.FeeHeadTransport, Amount: 80.15}},
	}
	inv.RecalculateTotals()
	if err := repo.CreateInvoice(ctx, inv); err != nil {
		t.Fatalf("CreateInvoice() error: %v", err)
	}

	if _, err := svc.RecordOfflinePayment(ctx, testSchoolID, "inv-cents", "user-bursar", service.RecordOfflinePaymentDTO{Amount: 200.60, Mode: domain.PaymentModeCash}); err != nil {
		t.Fatalf("RecordOfflinePayment() error: %v", err)
	}
	got, _ := repo.GetInvoice(ctx, testSchoolID, "inv-cents")
	if got.Status != domain.InvoiceStatusPaid || got.AmountDue != 0 {
		t.Errorf("after paying 200.60 in full: status=%s due=%g; want PAID with nothing due", got.Status, got.AmountDue)
	}
}

func TestPaymentService_ConfirmOnlinePayment_NeverCollectsMoreThanIsDue(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := newMockFinanceRepository()
	svc := service.NewPaymentService(repo, newTxRunner(repo), newOutboxAppender())
	inv := seedInvoice(t, repo, 0) // 500.00 due

	first, err := svc.InitiateOnlinePayment(ctx, testSchoolID, inv.ID, service.InitiateOnlinePaymentDTO{Amount: 500, Mode: domain.PaymentModeABAPayway})
	if err != nil {
		t.Fatalf("InitiateOnlinePayment() error: %v", err)
	}
	second, err := svc.InitiateOnlinePayment(ctx, testSchoolID, inv.ID, service.InitiateOnlinePaymentDTO{Amount: 500, Mode: domain.PaymentModeStripe})
	if err != nil {
		t.Fatalf("second InitiateOnlinePayment() error: %v", err)
	}
	if _, err := svc.ConfirmOnlinePayment(ctx, testSchoolID, first.ID, service.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed}); err != nil {
		t.Fatalf("ConfirmOnlinePayment() error: %v", err)
	}
	_, secondErr := svc.ConfirmOnlinePayment(ctx, testSchoolID, second.ID, service.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed})

	got, _ := repo.GetInvoice(ctx, testSchoolID, inv.ID)
	if got.AmountPaid > got.TotalAmount {
		t.Errorf("invoice total %v but %v credited as paid (second confirm error: %v); a confirmation must not collect more than is still due",
			got.TotalAmount, got.AmountPaid, secondErr)
	}
	if !errors.Is(secondErr, domain.ErrPaymentExceedsDue) {
		t.Errorf("second confirm error = %v; want ErrPaymentExceedsDue", secondErr)
	}
	refused, _ := repo.GetPayment(ctx, testSchoolID, second.ID)
	if refused.Status != domain.PaymentStatusRecorded {
		t.Errorf("refused payment status = %s; want it left RECORDED (not applied, awaiting refund)", refused.Status)
	}
}

func TestPaymentService_ConfirmOnlinePayment_IsNotAppliedToACancelledInvoice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := newMockFinanceRepository()
	payments := service.NewPaymentService(repo, newTxRunner(repo), newOutboxAppender())
	invoices := newTestInvoiceService(t, repo, nil)
	inv := seedInvoice(t, repo, 0)

	p, err := payments.InitiateOnlinePayment(ctx, testSchoolID, inv.ID, service.InitiateOnlinePaymentDTO{Amount: 500, Mode: domain.PaymentModeABAPayway})
	if err != nil {
		t.Fatalf("InitiateOnlinePayment() error: %v", err)
	}
	if _, err := invoices.CancelInvoice(ctx, testSchoolID, inv.ID, service.CancelInvoiceDTO{Reason: "withdrawn"}); err != nil {
		t.Fatalf("CancelInvoice() error: %v", err)
	}
	_, confirmErr := payments.ConfirmOnlinePayment(ctx, testSchoolID, p.ID, service.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed})

	got, _ := repo.GetInvoice(ctx, testSchoolID, inv.ID)
	if got.AmountPaid != 0 {
		t.Errorf("cancelled invoice credited with %v paid (confirm error: %v); a confirmation must not apply to a cancelled invoice", got.AmountPaid, confirmErr)
	}
	if !errors.Is(confirmErr, domain.ErrInvoiceNotPayable) {
		t.Errorf("confirm error = %v; want ErrInvoiceNotPayable", confirmErr)
	}
	if got.Status != domain.InvoiceStatusCancelled {
		t.Errorf("invoice status = %s; want it to stay CANCELLED", got.Status)
	}
	refused, _ := repo.GetPayment(ctx, testSchoolID, p.ID)
	if refused.Status != domain.PaymentStatusRecorded {
		t.Errorf("refused payment status = %s; want it left RECORDED (not applied, awaiting refund)", refused.Status)
	}
}
