package service_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/billing/domain"
	billingService "github.com/ratanachh/skool-management/internal/billing/service"
)

func TestPaymentService_RecordOfflinePayment(t *testing.T) {
	repo := newMockBillingRepository()
	plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 300})
	subSvc := newTestSubscriptionService(t, repo, 10)
	paymentSvc := billingService.NewPaymentService(repo, subSvc, &mockBillingTxRunner{repo: repo}, &mockOutboxAppender{})
	ctx := context.Background()

	if _, err := subSvc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID}); err != nil {
		t.Fatalf("CreateSubscription() failed: %v", err)
	}
	invoices, _ := repo.ListInvoices(ctx, testTenantID, "")
	if len(invoices) != 1 {
		t.Fatalf("expected 1 seed invoice, got %d", len(invoices))
	}
	invoiceID := invoices[0].ID

	t.Run("happy - full payment settles the invoice", func(t *testing.T) {
		p, err := paymentSvc.RecordOfflinePayment(ctx, invoiceID, "superadmin", billingService.RecordOfflinePaymentDTO{
			Amount: 300, Mode: domain.PaymentModeBankTransfer, TransactionRef: "WIRE-001",
		})
		if err != nil {
			t.Fatalf("RecordOfflinePayment() failed: %v", err)
		}
		if p.Status != domain.PaymentStatusConfirmed {
			t.Errorf("expected offline payment CONFIRMED immediately, got %s", p.Status)
		}
		updated, err := repo.GetInvoice(ctx, invoiceID)
		if err != nil || updated.Status != domain.InvoiceStatusPaid {
			t.Fatalf("expected invoice PAID, got %+v (err: %v)", updated, err)
		}
	})

	t.Run("unhappy - an online mode is rejected on the offline endpoint", func(t *testing.T) {
		if _, err := paymentSvc.RecordOfflinePayment(ctx, invoiceID, "superadmin", billingService.RecordOfflinePaymentDTO{
			Amount: 100, Mode: domain.PaymentModeStripeBilling,
		}); err != domain.ErrInvalidPaymentMode {
			t.Errorf("expected ErrInvalidPaymentMode, got %v", err)
		}
	})
}

func TestPaymentService_ReactivatesSuspendedSubscriptionOnFullPayment(t *testing.T) {
	repo := newMockBillingRepository()
	plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 100})
	subSvc := newTestSubscriptionService(t, repo, 10)
	paymentSvc := billingService.NewPaymentService(repo, subSvc, &mockBillingTxRunner{repo: repo}, &mockOutboxAppender{})
	ctx := context.Background()

	sub, err := subSvc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID})
	if err != nil {
		t.Fatalf("CreateSubscription() failed: %v", err)
	}
	invoices, _ := repo.ListInvoices(ctx, testTenantID, "")
	invoiceID := invoices[0].ID

	// Drive the subscription into SUSPENDED via the dunning path.
	if _, err := subSvc.MarkRenewalPaymentFailed(ctx, sub.ID); err != nil {
		t.Fatalf("MarkRenewalPaymentFailed() failed: %v", err)
	}
	forceGracePeriodElapsed(t, repo, sub.ID)
	dunningResult, err := subSvc.ProcessDunning(ctx)
	if err != nil || dunningResult.Suspended != 1 {
		t.Fatalf("expected ProcessDunning to suspend the subscription, got %+v (err: %v)", dunningResult, err)
	}
	suspended, err := repo.GetSubscription(ctx, sub.ID)
	if err != nil || suspended.Status != domain.SubscriptionStatusSuspended {
		t.Fatalf("expected subscription SUSPENDED before payment, got %+v (err: %v)", suspended, err)
	}

	// Now the outstanding invoice gets paid in full — this must reactivate the subscription.
	if _, err := paymentSvc.RecordOfflinePayment(ctx, invoiceID, "superadmin", billingService.RecordOfflinePaymentDTO{
		Amount: 100, Mode: domain.PaymentModeBankTransfer,
	}); err != nil {
		t.Fatalf("RecordOfflinePayment() failed: %v", err)
	}

	reactivated, err := repo.GetSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatalf("failed to reload subscription: %v", err)
	}
	if reactivated.Status != domain.SubscriptionStatusActive {
		t.Errorf("expected subscription reactivated to ACTIVE after full payment, got %s", reactivated.Status)
	}
	if reactivated.FailedPaymentAttempts != 0 || reactivated.GracePeriodEndsAt != nil {
		t.Errorf("expected dunning state cleared after reactivation, got attempts=%d grace=%v", reactivated.FailedPaymentAttempts, reactivated.GracePeriodEndsAt)
	}
}

func TestPaymentService_OnlinePaymentFailureAdvancesDunning(t *testing.T) {
	repo := newMockBillingRepository()
	plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 100})
	subSvc := newTestSubscriptionService(t, repo, 10)
	paymentSvc := billingService.NewPaymentService(repo, subSvc, &mockBillingTxRunner{repo: repo}, &mockOutboxAppender{})
	ctx := context.Background()

	sub, err := subSvc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID})
	if err != nil {
		t.Fatalf("CreateSubscription() failed: %v", err)
	}
	invoices, _ := repo.ListInvoices(ctx, testTenantID, "")
	invoiceID := invoices[0].ID

	p, err := paymentSvc.InitiateOnlinePayment(ctx, invoiceID, billingService.InitiateOnlinePaymentDTO{
		Amount: 100, Mode: domain.PaymentModeStripeBilling, GatewayReference: "gw-1",
	})
	if err != nil {
		t.Fatalf("InitiateOnlinePayment() failed: %v", err)
	}

	if _, err := paymentSvc.ConfirmOnlinePayment(ctx, p.ID, billingService.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusFailed}); err != nil {
		t.Fatalf("ConfirmOnlinePayment(FAILED) failed: %v", err)
	}

	reloaded, err := repo.GetSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatalf("failed to reload subscription: %v", err)
	}
	if reloaded.Status != domain.SubscriptionStatusPastDue {
		t.Errorf("expected subscription moved to PAST_DUE after a failed gateway payment, got %s", reloaded.Status)
	}

	// The invoice balance must be untouched by the failed attempt.
	inv, err := repo.GetInvoice(ctx, invoiceID)
	if err != nil || inv.AmountPaid != 0 {
		t.Errorf("expected invoice untouched by a failed payment, got amount_paid=%v (err: %v)", inv.AmountPaid, err)
	}
}

// paymentFixture is an ACTIVE subscription for testTenantID with its first invoice of total, ready to pay.
type paymentFixture struct {
	repo       *mockBillingRepository
	paymentSvc *billingService.PaymentService
	outbox     *mockOutboxAppender
	invoiceID  string
	subID      string
}

func newPaymentFixture(t *testing.T, total float64) paymentFixture {
	t.Helper()
	repo := newMockBillingRepository()
	plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: total})
	subSvc := newTestSubscriptionService(t, repo, 10)
	outboxStore := &mockOutboxAppender{}
	paymentSvc := billingService.NewPaymentService(repo, subSvc, &mockBillingTxRunner{repo: repo}, outboxStore)
	sub, err := subSvc.CreateSubscription(context.Background(), billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID})
	if err != nil {
		t.Fatalf("CreateSubscription() failed: %v", err)
	}
	invoices, _ := repo.ListInvoices(context.Background(), testTenantID, "")
	if len(invoices) != 1 {
		t.Fatalf("expected 1 seed invoice, got %d", len(invoices))
	}
	return paymentFixture{repo: repo, paymentSvc: paymentSvc, outbox: outboxStore, invoiceID: invoices[0].ID, subID: sub.ID}
}

func (f paymentFixture) invoice(t *testing.T) *domain.PlatformInvoice {
	t.Helper()
	inv, err := f.repo.GetInvoice(context.Background(), f.invoiceID)
	if err != nil {
		t.Fatalf("reload invoice: %v", err)
	}
	return inv
}

func (f paymentFixture) cancelInvoice(t *testing.T) {
	t.Helper()
	inv := f.invoice(t)
	inv.Status = domain.InvoiceStatusCancelled
	if err := f.repo.UpdateInvoice(context.Background(), inv); err != nil {
		t.Fatalf("cancel invoice: %v", err)
	}
}

func TestPaymentService_RecordOfflinePaymentAmounts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		amounts       []float64
		cancelled     bool
		wantErr       error
		wantPaid      float64
		wantDue       float64
		wantStatus    domain.PlatformInvoiceStatus
		wantPayments  int
		wantSubStatus domain.SubscriptionStatus
	}{
		{name: "a partial payment leaves the rest due", amounts: []float64{120.50}, wantPaid: 120.50, wantDue: 179.50, wantStatus: domain.InvoiceStatusPartiallyPaid, wantPayments: 1},
		{name: "two partial payments settle the invoice", amounts: []float64{100, 200}, wantPaid: 300, wantDue: 0, wantStatus: domain.InvoiceStatusPaid, wantPayments: 2},
		{name: "a final small payment clears the balance", amounts: []float64{299.75, 0.25}, wantPaid: 300, wantDue: 0, wantStatus: domain.InvoiceStatusPaid, wantPayments: 2},
		{name: "a zero payment is rejected", amounts: []float64{0}, wantErr: domain.ErrPaymentExceedsDue, wantDue: 300, wantStatus: domain.InvoiceStatusPending},
		{name: "a negative payment is rejected", amounts: []float64{-50}, wantErr: domain.ErrPaymentExceedsDue, wantDue: 300, wantStatus: domain.InvoiceStatusPending},
		{name: "paying more than is due is rejected", amounts: []float64{300.01}, wantErr: domain.ErrPaymentExceedsDue, wantDue: 300, wantStatus: domain.InvoiceStatusPending},
		{name: "paying more than the remainder is rejected", amounts: []float64{200, 100.01}, wantErr: domain.ErrPaymentExceedsDue, wantPaid: 200, wantDue: 100, wantStatus: domain.InvoiceStatusPartiallyPaid, wantPayments: 1},
		{name: "a cancelled invoice takes no payment", amounts: []float64{300}, cancelled: true, wantErr: domain.ErrInvoiceNotPayable, wantDue: 300, wantStatus: domain.InvoiceStatusCancelled},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newPaymentFixture(t, 300)
			if tt.cancelled {
				f.cancelInvoice(t)
			}
			var err error
			for _, amount := range tt.amounts {
				_, err = f.paymentSvc.RecordOfflinePayment(context.Background(), f.invoiceID, "superadmin", billingService.RecordOfflinePaymentDTO{
					Amount: amount, Mode: domain.PaymentModeBankTransfer,
				})
				if err != nil {
					break
				}
			}
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("RecordOfflinePayment() error = %v, want %v", err, tt.wantErr)
			}
			inv := f.invoice(t)
			if !sameCents(inv.AmountPaid, tt.wantPaid) || !sameCents(inv.AmountDue, tt.wantDue) {
				t.Errorf("invoice paid %v due %v, want paid %v due %v", inv.AmountPaid, inv.AmountDue, tt.wantPaid, tt.wantDue)
			}
			if inv.Status != tt.wantStatus {
				t.Errorf("invoice status = %s, want %s", inv.Status, tt.wantStatus)
			}
			payments, _ := f.paymentSvc.ListPaymentsByInvoice(context.Background(), f.invoiceID)
			if len(payments) != tt.wantPayments {
				t.Errorf("payments stored = %d, want %d", len(payments), tt.wantPayments)
			}
		})
	}

	t.Run("the payment belongs to the invoice's tenant and records who took it", func(t *testing.T) {
		t.Parallel()
		f := newPaymentFixture(t, 300)
		p, err := f.paymentSvc.RecordOfflinePayment(context.Background(), f.invoiceID, "kc-superadmin", billingService.RecordOfflinePaymentDTO{
			Amount: 50, Mode: domain.PaymentModeBankTransfer, TransactionRef: "WIRE-42", Notes: "first instalment",
		})
		if err != nil {
			t.Fatal(err)
		}
		if p.TenantID != testTenantID || p.InvoiceID != f.invoiceID || p.RecordedByUserID != "kc-superadmin" || p.TransactionRef != "WIRE-42" {
			t.Errorf("payment = %+v", p)
		}
		if got := f.outbox.eventTypes(); !slices.Equal(got, []string{domain.EventInvoiceUpdated, domain.EventPaymentRecorded}) {
			t.Errorf("events = %v", got)
		}
	})

	t.Run("an unknown invoice is not found", func(t *testing.T) {
		t.Parallel()
		f := newPaymentFixture(t, 300)
		if _, err := f.paymentSvc.RecordOfflinePayment(context.Background(), "missing", "u", billingService.RecordOfflinePaymentDTO{Amount: 1, Mode: domain.PaymentModeBankTransfer}); !errors.Is(err, domain.ErrInvoiceNotFound) {
			t.Fatalf("error = %v, want ErrInvoiceNotFound", err)
		}
	})

	t.Run("nothing is stored when the payment event cannot be written", func(t *testing.T) {
		t.Parallel()
		f := newPaymentFixture(t, 300)
		subSvc := newTestSubscriptionService(t, f.repo, 10)
		failing := billingService.NewPaymentService(f.repo, subSvc, &mockBillingTxRunner{repo: f.repo}, failingOutboxAppender{})
		if _, err := failing.RecordOfflinePayment(context.Background(), f.invoiceID, "u", billingService.RecordOfflinePaymentDTO{Amount: 300, Mode: domain.PaymentModeBankTransfer}); err == nil {
			t.Fatal("error = nil, want the outbox failure")
		}
		inv := f.invoice(t)
		if inv.AmountPaid != 0 || inv.Status != domain.InvoiceStatusPending {
			t.Errorf("invoice paid %v status %s after rollback, want 0 PENDING", inv.AmountPaid, inv.Status)
		}
		if payments, _ := f.repo.ListPaymentsByInvoice(context.Background(), f.invoiceID); len(payments) != 0 {
			t.Errorf("payments stored after rollback = %d", len(payments))
		}
	})
}

func TestPaymentService_InitiateOnlinePayment(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		dto       billingService.InitiateOnlinePaymentDTO
		cancelled bool
		invoiceID string
		wantErr   error
	}{
		{name: "a Stripe payment is recorded without touching the invoice", dto: billingService.InitiateOnlinePaymentDTO{Amount: 300, Mode: domain.PaymentModeStripeBilling, GatewayReference: "pi_1"}},
		{name: "an ABA Payway partial payment is recorded", dto: billingService.InitiateOnlinePaymentDTO{Amount: 0.5, Mode: domain.PaymentModeABAPayway}},
		{name: "a bank transfer is not an online payment", dto: billingService.InitiateOnlinePaymentDTO{Amount: 10, Mode: domain.PaymentModeBankTransfer}, wantErr: domain.ErrInvalidPaymentMode},
		{name: "an unknown mode is rejected", dto: billingService.InitiateOnlinePaymentDTO{Amount: 10, Mode: "PAYPAL"}, wantErr: domain.ErrInvalidPaymentMode},
		{name: "a zero amount is rejected", dto: billingService.InitiateOnlinePaymentDTO{Amount: 0, Mode: domain.PaymentModeStripeBilling}, wantErr: domain.ErrPaymentExceedsDue},
		{name: "more than is due is rejected", dto: billingService.InitiateOnlinePaymentDTO{Amount: 300.01, Mode: domain.PaymentModeStripeBilling}, wantErr: domain.ErrPaymentExceedsDue},
		{name: "a cancelled invoice takes no payment", dto: billingService.InitiateOnlinePaymentDTO{Amount: 10, Mode: domain.PaymentModeStripeBilling}, cancelled: true, wantErr: domain.ErrInvoiceNotPayable},
		{name: "an unknown invoice is not found", dto: billingService.InitiateOnlinePaymentDTO{Amount: 10, Mode: domain.PaymentModeStripeBilling}, invoiceID: "missing", wantErr: domain.ErrInvoiceNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newPaymentFixture(t, 300)
			if tt.cancelled {
				f.cancelInvoice(t)
			}
			id := f.invoiceID
			if tt.invoiceID != "" {
				id = tt.invoiceID
			}
			p, err := f.paymentSvc.InitiateOnlinePayment(context.Background(), id, tt.dto)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("InitiateOnlinePayment() error = %v, want %v", err, tt.wantErr)
			}
			inv := f.invoice(t)
			if inv.AmountPaid != 0 {
				t.Errorf("invoice AmountPaid = %v, an initiated payment must not be applied yet", inv.AmountPaid)
			}
			if tt.wantErr != nil {
				if payments, _ := f.repo.ListPaymentsByInvoice(context.Background(), f.invoiceID); len(payments) != 0 {
					t.Errorf("a rejected payment was stored: %+v", payments)
				}
				return
			}
			if p.Status != domain.PaymentStatusRecorded || p.Amount != tt.dto.Amount || p.TenantID != testTenantID {
				t.Errorf("payment = %+v, want RECORDED for %v on %s", p, tt.dto.Amount, testTenantID)
			}
			if got := f.outbox.eventTypes(); !slices.Equal(got, []string{domain.EventPaymentRecorded}) {
				t.Errorf("events = %v", got)
			}
		})
	}
}

func TestPaymentService_ConfirmOnlinePayment(t *testing.T) {
	t.Parallel()

	initiate := func(t *testing.T, f paymentFixture, amount float64) *domain.Payment {
		t.Helper()
		p, err := f.paymentSvc.InitiateOnlinePayment(context.Background(), f.invoiceID, billingService.InitiateOnlinePaymentDTO{Amount: amount, Mode: domain.PaymentModeStripeBilling})
		if err != nil {
			t.Fatalf("InitiateOnlinePayment() = %v", err)
		}
		return p
	}

	t.Run("a confirmed full payment settles the invoice and keeps the subscription active", func(t *testing.T) {
		t.Parallel()
		f := newPaymentFixture(t, 300)
		p := initiate(t, f, 300)

		got, err := f.paymentSvc.ConfirmOnlinePayment(context.Background(), p.ID, billingService.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed})
		if err != nil {
			t.Fatalf("ConfirmOnlinePayment() = %v", err)
		}
		if got.Status != domain.PaymentStatusConfirmed {
			t.Errorf("payment status = %s, want CONFIRMED", got.Status)
		}
		inv := f.invoice(t)
		if inv.Status != domain.InvoiceStatusPaid || inv.AmountPaid != 300 || inv.AmountDue != 0 {
			t.Errorf("invoice = %s paid %v due %v, want PAID 300 0", inv.Status, inv.AmountPaid, inv.AmountDue)
		}
		sub, _ := f.repo.GetSubscription(context.Background(), f.subID)
		if sub.Status != domain.SubscriptionStatusActive {
			t.Errorf("subscription = %s, want ACTIVE", sub.Status)
		}
		if events := f.outbox.eventTypes(); !slices.Contains(events, domain.EventPaymentConfirmed) || !slices.Contains(events, domain.EventInvoiceUpdated) {
			t.Errorf("events = %v, want payment confirmed and invoice updated", events)
		}
	})

	t.Run("a confirmed partial payment leaves the rest due", func(t *testing.T) {
		t.Parallel()
		f := newPaymentFixture(t, 300)
		p := initiate(t, f, 100.25)
		if _, err := f.paymentSvc.ConfirmOnlinePayment(context.Background(), p.ID, billingService.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed}); err != nil {
			t.Fatal(err)
		}
		inv := f.invoice(t)
		if inv.Status != domain.InvoiceStatusPartiallyPaid || !sameCents(inv.AmountDue, 199.75) {
			t.Errorf("invoice = %s due %v, want PARTIALLY_PAID 199.75", inv.Status, inv.AmountDue)
		}
	})

	t.Run("a payment cannot be confirmed twice", func(t *testing.T) {
		t.Parallel()
		f := newPaymentFixture(t, 300)
		p := initiate(t, f, 100)
		if _, err := f.paymentSvc.ConfirmOnlinePayment(context.Background(), p.ID, billingService.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.paymentSvc.ConfirmOnlinePayment(context.Background(), p.ID, billingService.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed}); !errors.Is(err, domain.ErrInvalidPaymentStatus) {
			t.Fatalf("second confirm error = %v, want ErrInvalidPaymentStatus", err)
		}
		if inv := f.invoice(t); inv.AmountPaid != 100 {
			t.Errorf("AmountPaid = %v after a repeated confirm, want 100", inv.AmountPaid)
		}
	})

	t.Run("a failed payment cannot later be confirmed", func(t *testing.T) {
		t.Parallel()
		f := newPaymentFixture(t, 300)
		p := initiate(t, f, 300)
		if _, err := f.paymentSvc.ConfirmOnlinePayment(context.Background(), p.ID, billingService.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusFailed}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.paymentSvc.ConfirmOnlinePayment(context.Background(), p.ID, billingService.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed}); !errors.Is(err, domain.ErrInvalidPaymentStatus) {
			t.Fatalf("confirm after failure error = %v, want ErrInvalidPaymentStatus", err)
		}
		if inv := f.invoice(t); inv.AmountPaid != 0 {
			t.Errorf("AmountPaid = %v, want 0", inv.AmountPaid)
		}
	})

	t.Run("only CONFIRMED or FAILED is accepted as a gateway result", func(t *testing.T) {
		t.Parallel()
		f := newPaymentFixture(t, 300)
		p := initiate(t, f, 300)
		for _, status := range []domain.PaymentStatus{domain.PaymentStatusRefunded, domain.PaymentStatusRecorded, ""} {
			if _, err := f.paymentSvc.ConfirmOnlinePayment(context.Background(), p.ID, billingService.ConfirmOnlinePaymentDTO{Status: status}); !errors.Is(err, domain.ErrInvalidPaymentStatus) {
				t.Errorf("status %q: error = %v, want ErrInvalidPaymentStatus", status, err)
			}
		}
	})

	t.Run("an unknown payment is not found", func(t *testing.T) {
		t.Parallel()
		f := newPaymentFixture(t, 300)
		if _, err := f.paymentSvc.ConfirmOnlinePayment(context.Background(), "missing", billingService.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed}); !errors.Is(err, domain.ErrPaymentNotFound) {
			t.Fatalf("error = %v, want ErrPaymentNotFound", err)
		}
	})

	t.Run("confirming two initiated payments never collects more than the invoice total", func(t *testing.T) {
		t.Parallel()
		f := newPaymentFixture(t, 300)
		first := initiate(t, f, 300)
		second := initiate(t, f, 300)
		if _, err := f.paymentSvc.ConfirmOnlinePayment(context.Background(), first.ID, billingService.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed}); err != nil {
			t.Fatal(err)
		}
		_, err := f.paymentSvc.ConfirmOnlinePayment(context.Background(), second.ID, billingService.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed})
		if !errors.Is(err, domain.ErrInvoiceNotPayable) {
			t.Errorf("second confirm error = %v, want ErrInvoiceNotPayable", err)
		}
		if inv := f.invoice(t); inv.AmountPaid > inv.TotalAmount {
			t.Errorf("AmountPaid = %v exceeds TotalAmount %v", inv.AmountPaid, inv.TotalAmount)
		}
		assertRejectedConfirm(t, f, second.ID)
	})

	t.Run("a payment confirmed after its invoice was cancelled is not applied", func(t *testing.T) {
		t.Parallel()
		f := newPaymentFixture(t, 300)
		p := initiate(t, f, 300)
		f.cancelInvoice(t)
		_, err := f.paymentSvc.ConfirmOnlinePayment(context.Background(), p.ID, billingService.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed})
		if !errors.Is(err, domain.ErrInvoiceNotPayable) {
			t.Errorf("confirm error = %v, want ErrInvoiceNotPayable", err)
		}
		if inv := f.invoice(t); inv.AmountPaid != 0 {
			t.Errorf("cancelled invoice AmountPaid = %v, want 0", inv.AmountPaid)
		}
		assertRejectedConfirm(t, f, p.ID)
	})

	t.Run("a confirm larger than what is still due is not applied", func(t *testing.T) {
		t.Parallel()
		f := newPaymentFixture(t, 300)
		p := initiate(t, f, 200)
		if _, err := f.paymentSvc.RecordOfflinePayment(context.Background(), f.invoiceID, "u", billingService.RecordOfflinePaymentDTO{Amount: 150, Mode: domain.PaymentModeBankTransfer}); err != nil {
			t.Fatal(err)
		}
		_, err := f.paymentSvc.ConfirmOnlinePayment(context.Background(), p.ID, billingService.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed})
		if !errors.Is(err, domain.ErrPaymentExceedsDue) {
			t.Errorf("confirm error = %v, want ErrPaymentExceedsDue", err)
		}
		if inv := f.invoice(t); inv.AmountPaid != 150 || inv.AmountDue != 150 {
			t.Errorf("invoice paid %v due %v, want 150 and 150", inv.AmountPaid, inv.AmountDue)
		}
		assertRejectedConfirm(t, f, p.ID)
	})
}

// assertRejectedConfirm checks a CONFIRMED callback the invoice could not take: the payment is
// marked FAILED (its money needs a refund), FAILED is final — a retried confirm or failure report
// is refused — and the subscription takes no dunning step for it.
func assertRejectedConfirm(t *testing.T, f paymentFixture, paymentID string) {
	t.Helper()
	for _, status := range []domain.PaymentStatus{domain.PaymentStatusConfirmed, domain.PaymentStatusFailed} {
		if _, err := f.paymentSvc.ConfirmOnlinePayment(context.Background(), paymentID, billingService.ConfirmOnlinePaymentDTO{Status: status}); !errors.Is(err, domain.ErrInvalidPaymentStatus) {
			t.Errorf("reporting %s for a refused payment: error = %v, want ErrInvalidPaymentStatus", status, err)
		}
	}
	got, err := f.repo.GetPayment(context.Background(), paymentID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.PaymentStatusFailed {
		t.Errorf("rejected payment status = %s, want FAILED", got.Status)
	}
	sub, err := f.repo.GetSubscription(context.Background(), f.subID)
	if err != nil {
		t.Fatal(err)
	}
	if sub.Status != domain.SubscriptionStatusActive {
		t.Errorf("subscription status = %s after a rejected confirm, want ACTIVE (no dunning)", sub.Status)
	}
}

func TestPaymentService_GetAndListPayments(t *testing.T) {
	t.Parallel()
	f := newPaymentFixture(t, 300)
	ctx := context.Background()

	// A second tenant's invoice with its own payment must never appear in the first invoice's list.
	other := seedInvoice(t, f.repo, otherTenantID, 500, 0, 72*time.Hour)
	if _, err := f.paymentSvc.RecordOfflinePayment(ctx, other.ID, "u", billingService.RecordOfflinePaymentDTO{Amount: 500, Mode: domain.PaymentModeBankTransfer}); err != nil {
		// The other invoice's subscription does not exist in the mock, so reactivation may fail
		// after the payment is stored; only the stored payment matters here.
		t.Logf("other tenant payment: %v", err)
	}

	first, err := f.paymentSvc.RecordOfflinePayment(ctx, f.invoiceID, "u", billingService.RecordOfflinePaymentDTO{Amount: 100, Mode: domain.PaymentModeBankTransfer})
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.paymentSvc.InitiateOnlinePayment(ctx, f.invoiceID, billingService.InitiateOnlinePaymentDTO{Amount: 50, Mode: domain.PaymentModeABAPayway})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("a stored payment is returned", func(t *testing.T) {
		got, err := f.paymentSvc.GetPayment(ctx, first.ID)
		if err != nil || got.Amount != 100 || got.InvoiceID != f.invoiceID {
			t.Fatalf("GetPayment() = %+v, %v", got, err)
		}
	})
	t.Run("an unknown payment is not found", func(t *testing.T) {
		if _, err := f.paymentSvc.GetPayment(ctx, "missing"); !errors.Is(err, domain.ErrPaymentNotFound) {
			t.Fatalf("GetPayment() = %v, want ErrPaymentNotFound", err)
		}
	})
	t.Run("listing returns only this invoice's payments", func(t *testing.T) {
		list, err := f.paymentSvc.ListPaymentsByInvoice(ctx, f.invoiceID)
		if err != nil {
			t.Fatal(err)
		}
		ids := []string{}
		for _, p := range list {
			ids = append(ids, p.ID)
			if p.TenantID != testTenantID {
				t.Errorf("payment %s of tenant %s listed under tenant %s's invoice", p.ID, p.TenantID, testTenantID)
			}
		}
		slices.Sort(ids)
		want := []string{first.ID, second.ID}
		slices.Sort(want)
		if !slices.Equal(ids, want) {
			t.Errorf("ids = %v, want %v", ids, want)
		}
	})
	t.Run("an invoice without payments lists none", func(t *testing.T) {
		list, err := f.paymentSvc.ListPaymentsByInvoice(ctx, "missing")
		if err != nil || len(list) != 0 {
			t.Fatalf("ListPaymentsByInvoice() = %d, %v", len(list), err)
		}
	})
}

func TestPaymentService_FullPaymentOfCentAmountsSettlesTheInvoice(t *testing.T) {
	t.Parallel()
	f := newPaymentFixture(t, 300)
	ctx := context.Background()

	now := time.Now()
	inv := &domain.PlatformInvoice{
		ID: "inv-two-lines", TenantID: testTenantID, SubscriptionID: f.subID, PeriodLabel: "October 2026",
		IssueDate: now, DueDate: now.AddDate(0, 0, 14), CreatedAt: now, UpdatedAt: now,
		LineItems: []domain.PlatformInvoiceLineItem{{Description: "Subscription", Amount: 120.45}, {Description: "Proration", Amount: 80.15}},
	}
	inv.RecalculateTotals()
	if err := f.repo.CreateInvoice(ctx, inv); err != nil {
		t.Fatal(err)
	}

	if _, err := f.paymentSvc.RecordOfflinePayment(ctx, inv.ID, "u", billingService.RecordOfflinePaymentDTO{Amount: 200.60, Mode: domain.PaymentModeBankTransfer}); err != nil {
		t.Fatalf("paying the full 200.60 = %v", err)
	}
	got, _ := f.repo.GetInvoice(ctx, inv.ID)
	if got.Status != domain.InvoiceStatusPaid || got.AmountDue != 0 {
		t.Errorf("invoice = %s with %v due after paying in full, want PAID and 0", got.Status, got.AmountDue)
	}
}
