package billing_test

import (
	"context"
	"testing"

	"github.com/ratanachh/skool-management/internal/billing/domain"
	billingService "github.com/ratanachh/skool-management/internal/billing/service"
)

func TestPaymentService_RecordOfflinePayment(t *testing.T) {
	repo := newMockBillingRepository()
	plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 300})
	subSvc := newTestSubscriptionService(t, repo, 10)
	paymentSvc := billingService.NewPaymentService(nil, repo, subSvc, &mockBillingTxRunner{repo: repo}, &mockOutboxAppender{})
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
	paymentSvc := billingService.NewPaymentService(nil, repo, subSvc, &mockBillingTxRunner{repo: repo}, &mockOutboxAppender{})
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
	paymentSvc := billingService.NewPaymentService(nil, repo, subSvc, &mockBillingTxRunner{repo: repo}, &mockOutboxAppender{})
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
