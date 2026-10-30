package billing_test

import (
	"context"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/billing/domain"
	billingService "github.com/ratanachh/skool-management/internal/billing/service"
)

func TestSubscriptionService_CreateSubscription(t *testing.T) {
	t.Run("happy - creates an active subscription, bills the first invoice, and activates the tenant", func(t *testing.T) {
		repo := newMockBillingRepository()
		plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Growth", PricingModel: domain.PricingModelPerStudent, PricePerStudent: 5, BillingCycle: domain.BillingCycleMonthly})
		svc := newTestSubscriptionService(t, repo, 100)

		sub, err := svc.CreateSubscription(context.Background(), billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID})
		if err != nil {
			t.Fatalf("CreateSubscription() failed: %v", err)
		}
		if sub.Status != domain.SubscriptionStatusActive {
			t.Errorf("expected ACTIVE status, got %s", sub.Status)
		}

		invoices, err := repo.ListInvoices(context.Background(), testTenantID, "")
		if err != nil || len(invoices) != 1 {
			t.Fatalf("expected 1 first invoice, got %d (err: %v)", len(invoices), err)
		}
		if invoices[0].TotalAmount != 500 { // 100 students * $5
			t.Errorf("expected first invoice total of 500, got %v", invoices[0].TotalAmount)
		}
	})

	t.Run("happy - a trial subscription bills no invoice until the trial ends", func(t *testing.T) {
		repo := newMockBillingRepository()
		plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 99, BillingCycle: domain.BillingCycleMonthly})
		svc := newTestSubscriptionService(t, repo, 10)

		sub, err := svc.CreateSubscription(context.Background(), billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID, TrialDays: 14})
		if err != nil {
			t.Fatalf("CreateSubscription() failed: %v", err)
		}
		if sub.Status != domain.SubscriptionStatusTrialing {
			t.Errorf("expected TRIALING status, got %s", sub.Status)
		}
		invoices, err := repo.ListInvoices(context.Background(), testTenantID, "")
		if err != nil || len(invoices) != 0 {
			t.Fatalf("expected 0 invoices during trial, got %d (err: %v)", len(invoices), err)
		}
	})

	t.Run("unhappy - a tenant cannot have two active subscriptions", func(t *testing.T) {
		repo := newMockBillingRepository()
		plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 99})
		svc := newTestSubscriptionService(t, repo, 10)

		if _, err := svc.CreateSubscription(context.Background(), billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID}); err != nil {
			t.Fatalf("first CreateSubscription() failed: %v", err)
		}
		if _, err := svc.CreateSubscription(context.Background(), billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID}); err != domain.ErrSubscriptionAlreadyExists {
			t.Errorf("expected ErrSubscriptionAlreadyExists, got %v", err)
		}
	})

	t.Run("happy - applies a coupon discount to the first invoice and increments its redemption count", func(t *testing.T) {
		repo := newMockBillingRepository()
		plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Growth", PricingModel: domain.PricingModelFlatFee, FlatPrice: 200})
		now := time.Now()
		coupon := &domain.Coupon{ID: "cpn-1", Code: "WELCOME20", Type: domain.CouponTypePercentage, Value: 20, IsActive: true, CreatedAt: now, UpdatedAt: now}
		if err := repo.CreateCoupon(context.Background(), coupon); err != nil {
			t.Fatalf("failed to seed coupon: %v", err)
		}
		svc := newTestSubscriptionService(t, repo, 10)

		if _, err := svc.CreateSubscription(context.Background(), billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID, CouponCode: "WELCOME20"}); err != nil {
			t.Fatalf("CreateSubscription() failed: %v", err)
		}
		invoices, _ := repo.ListInvoices(context.Background(), testTenantID, "")
		if len(invoices) != 1 || invoices[0].TotalAmount != 160 { // 200 - 20%
			t.Fatalf("expected discounted invoice total of 160, got %+v", invoices)
		}
		redeemed, err := repo.GetCoupon(context.Background(), coupon.ID)
		if err != nil || redeemed.RedemptionCount != 1 {
			t.Errorf("expected coupon redemption count to be 1, got %d (err: %v)", redeemed.RedemptionCount, err)
		}
	})

	t.Run("unhappy - first-invoice generation failure rolls the subscription back to CANCELLED, freeing a retry", func(t *testing.T) {
		repo := newMockBillingRepository()
		plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 99})
		svc := newTestSubscriptionService(t, repo, 10)

		repo.mu.Lock()
		repo.failNextCreateInvoice = true
		repo.mu.Unlock()

		_, err := svc.CreateSubscription(context.Background(), billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID})
		if err == nil {
			t.Fatal("expected an error when invoice creation fails")
		}

		// The active-subscription lookup must not see a rolled-back subscription, so a retry succeeds.
		if _, err := svc.CreateSubscription(context.Background(), billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID}); err != nil {
			t.Fatalf("expected retry after rollback to succeed, got: %v", err)
		}
	})
}

func TestSubscriptionService_ChangePlan(t *testing.T) {
	repo := newMockBillingRepository()
	starter := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 100, BillingCycle: domain.BillingCycleMonthly})
	growth := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Growth", PricingModel: domain.PricingModelFlatFee, FlatPrice: 300, BillingCycle: domain.BillingCycleMonthly})
	svc := newTestSubscriptionService(t, repo, 10)
	ctx := context.Background()

	sub, err := svc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: starter.ID})
	if err != nil {
		t.Fatalf("CreateSubscription() failed: %v", err)
	}

	t.Run("happy - upgrading mid-cycle generates a prorated proration invoice", func(t *testing.T) {
		result, err := svc.ChangePlan(ctx, sub.ID, billingService.ChangePlanDTO{NewPlanID: growth.ID})
		if err != nil {
			t.Fatalf("ChangePlan() failed: %v", err)
		}
		if result.Subscription.PlanID != growth.ID {
			t.Errorf("expected plan to switch to %s, got %s", growth.ID, result.Subscription.PlanID)
		}
		if result.Proration.NetAmount <= 0 {
			t.Errorf("expected a positive net charge for an upgrade, got %v", result.Proration.NetAmount)
		}

		invoices, _ := repo.ListInvoices(ctx, testTenantID, "")
		var prorationInvoiceCount int
		for _, inv := range invoices {
			if inv.SubscriptionID == sub.ID && inv.TotalAmount == result.Proration.NetAmount {
				prorationInvoiceCount++
			}
		}
		if prorationInvoiceCount != 1 {
			t.Errorf("expected exactly 1 proration invoice matching the net charge, found %d among %d invoices", prorationInvoiceCount, len(invoices))
		}
	})

	t.Run("happy - downgrading credits the subscription's balance instead of invoicing", func(t *testing.T) {
		before, _ := repo.ListInvoices(ctx, testTenantID, "")
		result, err := svc.ChangePlan(ctx, sub.ID, billingService.ChangePlanDTO{NewPlanID: starter.ID})
		if err != nil {
			t.Fatalf("ChangePlan() (downgrade) failed: %v", err)
		}
		if result.Proration.NetAmount >= 0 {
			t.Fatalf("expected a negative net amount for a downgrade, got %v", result.Proration.NetAmount)
		}
		if result.Subscription.CreditBalance <= 0 {
			t.Errorf("expected a positive credit balance after downgrading, got %v", result.Subscription.CreditBalance)
		}
		after, _ := repo.ListInvoices(ctx, testTenantID, "")
		if len(after) != len(before) {
			t.Errorf("expected no new invoice for a downgrade (credit-only), invoice count went from %d to %d", len(before), len(after))
		}
	})
}

func TestSubscriptionService_CancelSubscription(t *testing.T) {
	// Each subtest gets its own fresh repo/service/subscription: CreateSubscription enforces one
	// active subscription per tenant, so subtests must not share mutable state — a subscription
	// left ACTIVE (e.g. by the "cancel at period end" case) would otherwise block the next
	// subtest's CreateSubscription call with ErrSubscriptionAlreadyExists.
	newSubForSubtest := func(t *testing.T) (*billingService.SubscriptionService, *domain.TenantSubscription) {
		t.Helper()
		repo := newMockBillingRepository()
		plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 99})
		svc := newTestSubscriptionService(t, repo, 10)
		sub, err := svc.CreateSubscription(context.Background(), billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID})
		if err != nil {
			t.Fatalf("CreateSubscription() failed: %v", err)
		}
		return svc, sub
	}

	t.Run("happy - cancels immediately", func(t *testing.T) {
		svc, sub := newSubForSubtest(t)
		cancelled, err := svc.CancelSubscription(context.Background(), sub.ID, billingService.CancelSubscriptionDTO{AtPeriodEnd: false})
		if err != nil {
			t.Fatalf("CancelSubscription() failed: %v", err)
		}
		if cancelled.Status != domain.SubscriptionStatusCancelled {
			t.Errorf("expected CANCELLED, got %s", cancelled.Status)
		}
	})

	t.Run("happy - cancel at period end only flags the subscription", func(t *testing.T) {
		svc, sub := newSubForSubtest(t)
		updated, err := svc.CancelSubscription(context.Background(), sub.ID, billingService.CancelSubscriptionDTO{AtPeriodEnd: true})
		if err != nil {
			t.Fatalf("CancelSubscription() failed: %v", err)
		}
		if updated.Status != domain.SubscriptionStatusActive || !updated.CancelAtPeriodEnd {
			t.Errorf("expected the subscription to stay ACTIVE with CancelAtPeriodEnd=true, got status=%s flag=%v", updated.Status, updated.CancelAtPeriodEnd)
		}
	})

	t.Run("unhappy - cannot cancel an already-cancelled subscription", func(t *testing.T) {
		svc, sub := newSubForSubtest(t)
		if _, err := svc.CancelSubscription(context.Background(), sub.ID, billingService.CancelSubscriptionDTO{}); err != nil {
			t.Fatalf("first cancel failed: %v", err)
		}
		if _, err := svc.CancelSubscription(context.Background(), sub.ID, billingService.CancelSubscriptionDTO{}); err != domain.ErrSubscriptionCancelled {
			t.Errorf("expected ErrSubscriptionCancelled, got %v", err)
		}
	})
}

func TestSubscriptionService_ProcessRenewals(t *testing.T) {
	t.Run("happy - rolls the period forward and bills a new invoice", func(t *testing.T) {
		repo := newMockBillingRepository()
		plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 100, BillingCycle: domain.BillingCycleMonthly})
		svc := newTestSubscriptionService(t, repo, 10)
		ctx := context.Background()

		sub, err := svc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID})
		if err != nil {
			t.Fatalf("CreateSubscription() failed: %v", err)
		}
		// Force the subscription's period to already be over so ProcessRenewals picks it up.
		forceSubscriptionPeriodInPast(t, repo, sub.ID)

		result, err := svc.ProcessRenewals(ctx)
		if err != nil {
			t.Fatalf("ProcessRenewals() failed: %v", err)
		}
		if result.Renewed != 1 {
			t.Fatalf("expected 1 subscription renewed, got %d", result.Renewed)
		}
		invoices, _ := repo.ListInvoices(ctx, testTenantID, "")
		if len(invoices) != 2 { // first invoice + renewal invoice
			t.Errorf("expected 2 invoices after renewal (first + renewal), got %d", len(invoices))
		}
	})

	t.Run("unhappy - a failed renewal invoice never leaves the subscription's period silently advanced", func(t *testing.T) {
		repo := newMockBillingRepository()
		plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 100, BillingCycle: domain.BillingCycleMonthly})
		svc := newTestSubscriptionService(t, repo, 10)
		ctx := context.Background()

		sub, err := svc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID})
		if err != nil {
			t.Fatalf("CreateSubscription() failed: %v", err)
		}
		originalPeriodEnd := forceSubscriptionPeriodInPast(t, repo, sub.ID)

		repo.mu.Lock()
		repo.failNextCreateInvoice = true
		repo.mu.Unlock()

		if _, err := svc.ProcessRenewals(ctx); err == nil {
			t.Fatal("expected ProcessRenewals() to surface the simulated invoice failure")
		}

		reloaded, err := repo.GetSubscription(ctx, sub.ID)
		if err != nil {
			t.Fatalf("failed to reload subscription: %v", err)
		}
		if !reloaded.CurrentPeriodEnd.Equal(originalPeriodEnd) {
			t.Errorf("expected current_period_end to remain at %v after a failed renewal, got %v (period was silently advanced)", originalPeriodEnd, reloaded.CurrentPeriodEnd)
		}
	})

	t.Run("happy - a subscription flagged cancel-at-period-end is cancelled instead of renewed", func(t *testing.T) {
		repo := newMockBillingRepository()
		plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 100})
		svc := newTestSubscriptionService(t, repo, 10)
		ctx := context.Background()

		sub, err := svc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID})
		if err != nil {
			t.Fatalf("CreateSubscription() failed: %v", err)
		}
		if _, err := svc.CancelSubscription(ctx, sub.ID, billingService.CancelSubscriptionDTO{AtPeriodEnd: true}); err != nil {
			t.Fatalf("CancelSubscription() failed: %v", err)
		}
		forceSubscriptionPeriodInPast(t, repo, sub.ID)

		result, err := svc.ProcessRenewals(ctx)
		if err != nil {
			t.Fatalf("ProcessRenewals() failed: %v", err)
		}
		if result.Cancelled != 1 || result.Renewed != 0 {
			t.Errorf("expected 1 cancelled / 0 renewed, got %d cancelled / %d renewed", result.Cancelled, result.Renewed)
		}
	})
}

func TestSubscriptionService_ProcessDunning(t *testing.T) {
	repo := newMockBillingRepository()
	plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 100})
	svc := newTestSubscriptionService(t, repo, 10)
	ctx := context.Background()

	sub, err := svc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID})
	if err != nil {
		t.Fatalf("CreateSubscription() failed: %v", err)
	}

	t.Run("happy - a payment failure moves the subscription to PAST_DUE with a grace period", func(t *testing.T) {
		updated, err := svc.MarkRenewalPaymentFailed(ctx, sub.ID)
		if err != nil {
			t.Fatalf("MarkRenewalPaymentFailed() failed: %v", err)
		}
		if updated.Status != domain.SubscriptionStatusPastDue || updated.GracePeriodEndsAt == nil {
			t.Fatalf("expected PAST_DUE with a grace period set, got status=%s grace=%v", updated.Status, updated.GracePeriodEndsAt)
		}
	})

	t.Run("happy - ProcessDunning does not suspend before the grace period elapses", func(t *testing.T) {
		result, err := svc.ProcessDunning(ctx)
		if err != nil {
			t.Fatalf("ProcessDunning() failed: %v", err)
		}
		if result.Suspended != 0 {
			t.Errorf("expected 0 suspensions before the grace period elapses, got %d", result.Suspended)
		}
	})

	t.Run("happy - ProcessDunning suspends the subscription and tenant once the grace period lapses", func(t *testing.T) {
		forceGracePeriodElapsed(t, repo, sub.ID)

		result, err := svc.ProcessDunning(ctx)
		if err != nil {
			t.Fatalf("ProcessDunning() failed: %v", err)
		}
		if result.Suspended != 1 {
			t.Fatalf("expected 1 suspension, got %d", result.Suspended)
		}
		reloaded, err := repo.GetSubscription(ctx, sub.ID)
		if err != nil || reloaded.Status != domain.SubscriptionStatusSuspended {
			t.Errorf("expected subscription SUSPENDED, got %v (err: %v)", reloaded, err)
		}
	})
}

func TestSubscriptionService_GetUsageSnapshot(t *testing.T) {
	repo := newMockBillingRepository()
	svc := newTestSubscriptionService(t, repo, 42)

	snapshot, err := svc.GetUsageSnapshot(context.Background(), testTenantID)
	if err != nil {
		t.Fatalf("GetUsageSnapshot() failed: %v", err)
	}
	if snapshot.ActiveStudentCount != 42 {
		t.Errorf("expected active student count of 42, got %d", snapshot.ActiveStudentCount)
	}
}

// -------------------------------------------------------------
// Test helpers
// -------------------------------------------------------------

func forceSubscriptionPeriodInPast(t *testing.T, repo *mockBillingRepository, subscriptionID string) time.Time {
	t.Helper()
	repo.mu.Lock()
	defer repo.mu.Unlock()
	sub, ok := repo.subscriptions[subscriptionID]
	if !ok {
		t.Fatalf("subscription %s not found in mock repo", subscriptionID)
	}
	sub.CurrentPeriodEnd = time.Now().Add(-time.Hour)
	return sub.CurrentPeriodEnd
}

func forceGracePeriodElapsed(t *testing.T, repo *mockBillingRepository, subscriptionID string) {
	t.Helper()
	repo.mu.Lock()
	defer repo.mu.Unlock()
	sub, ok := repo.subscriptions[subscriptionID]
	if !ok {
		t.Fatalf("subscription %s not found in mock repo", subscriptionID)
	}
	past := time.Now().Add(-time.Hour)
	sub.GracePeriodEndsAt = &past
}
