package service

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/billing/domain"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"go.uber.org/zap"
)

// dunningGracePeriod is how long a PAST_DUE subscription is given to resolve a failed renewal
// payment before ProcessDunning suspends it (see 5.2 "Dunning management").
const dunningGracePeriod = 7 * 24 * time.Hour

// maxDunningRetries caps how many renewal payment attempts are made before suspension is possible
// (ProcessDunning still respects the grace period on top of this).
const maxDunningRetries = 3

// -------------------------------------------------------------
// DTOs
// -------------------------------------------------------------

// CreateSubscriptionDTO starts a new tenant subscription to a plan, optionally with a coupon
// applied to its first invoice.
type CreateSubscriptionDTO struct {
	TenantID   string `json:"tenant_id"`
	PlanID     string `json:"plan_id"`
	CouponCode string `json:"coupon_code,omitempty"`
	TrialDays  int    `json:"trial_days,omitempty"`
}

// ChangePlanDTO requests an upgrade or downgrade to a different plan, effective immediately with
// prorated billing for the remainder of the current period.
type ChangePlanDTO struct {
	NewPlanID string `json:"new_plan_id"`
}

// CancelSubscriptionDTO requests cancellation, either immediately or at the end of the current
// billing period.
type CancelSubscriptionDTO struct {
	AtPeriodEnd bool `json:"at_period_end"`
}

// ChangePlanResult reports the subscription after the change plus the proration math applied.
type ChangePlanResult struct {
	Subscription *domain.TenantSubscription `json:"subscription"`
	Proration    domain.ProrationResult     `json:"proration"`
}

// -------------------------------------------------------------
// SubscriptionService
// -------------------------------------------------------------

// SchoolStatusSync moves a school's own status with its subscription: active when a subscription
// starts or a suspended one is paid again, suspended when dunning gives up on it.
//
// Where billing runs in tenant-service's process, tenant-service passes its tenant service. In
// billing-service there is none (nil): the status travels by the billing.subscription.* events
// the same changes publish, which tenant-service consumes (ADR-007).
type SchoolStatusSync interface {
	ActivateSchool(ctx context.Context, tenantID string) error
	SuspendSchool(ctx context.Context, tenantID string) error
}

type SubscriptionService struct {
	repo         domain.BillingRepository
	schools      SchoolStatusSync
	memberClient *memberclient.Client
	txs          TxRunner
	outbox       OutboxAppender
}

// NewSubscriptionService builds the subscription service. schools may be nil (see SchoolStatusSync).
func NewSubscriptionService(repo domain.BillingRepository, schools SchoolStatusSync, memberClient *memberclient.Client, txs TxRunner, outboxStore OutboxAppender) *SubscriptionService {
	return &SubscriptionService{repo: repo, schools: schools, memberClient: memberClient, txs: txs, outbox: outboxStore}
}

// activateSchool and suspendSchool sync the school's status in process when a SchoolStatusSync is
// set; without one there is nothing to do here, the subscription event carries the change.
func (s *SubscriptionService) activateSchool(ctx context.Context, tenantID string) error {
	if s.schools == nil {
		return nil
	}
	return s.schools.ActivateSchool(ctx, tenantID)
}

func (s *SubscriptionService) suspendSchool(ctx context.Context, tenantID string) error {
	if s.schools == nil {
		return nil
	}
	return s.schools.SuspendSchool(ctx, tenantID)
}

// CreateSubscription starts a tenant on a plan. If TrialDays > 0 the subscription starts TRIALING
// with no invoice generated until the trial ends; otherwise it starts ACTIVE with an invoice due
// immediately for the first period.
func (s *SubscriptionService) CreateSubscription(ctx context.Context, dto CreateSubscriptionDTO) (*domain.TenantSubscription, error) {
	if dto.TenantID == "" || dto.PlanID == "" {
		return nil, domain.ErrInvalidSubscription
	}
	if _, err := s.repo.GetActiveSubscriptionByTenant(ctx, dto.TenantID); err == nil {
		return nil, domain.ErrSubscriptionAlreadyExists
	}

	plan, err := s.repo.GetPlan(ctx, dto.PlanID)
	if err != nil {
		return nil, err
	}

	var couponID string
	if dto.CouponCode != "" {
		coupon, err := s.repo.GetCouponByCode(ctx, dto.CouponCode)
		if err != nil {
			return nil, err
		}
		if err := coupon.CheckRedeemable(time.Now()); err != nil {
			return nil, err
		}
		couponID = coupon.ID
	}

	now := time.Now()
	status := domain.SubscriptionStatusActive
	periodStart := now
	periodEnd := addBillingCycle(now, plan.BillingCycle)
	if dto.TrialDays > 0 {
		status = domain.SubscriptionStatusTrialing
		periodEnd = now.AddDate(0, 0, dto.TrialDays)
	}

	sub := &domain.TenantSubscription{
		ID: uuid.New().String(), TenantID: dto.TenantID, PlanID: plan.ID, CouponID: couponID,
		BillingCycle: plan.BillingCycle, CurrentPeriodStart: periodStart, CurrentPeriodEnd: periodEnd,
		Status: status, CreatedAt: now, UpdatedAt: now,
	}
	if err := sub.Validate(); err != nil {
		return nil, err
	}

	// The subscription create and its first invoice now run in ONE transaction: if invoice
	// generation fails, the whole transaction rolls back and the subscription row never exists
	// in the first place — no compensating cancel-and-leave-a-trail dance is needed anymore (the
	// old non-transactional version here, before the outbox pattern, had to fake atomicity that
	// way; the real transaction now gives it for free).
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
		if err := txRepo.CreateSubscription(ctx, sub); err != nil {
			return fmt.Errorf("failed to create tenant subscription: %w", err)
		}
		if status == domain.SubscriptionStatusActive {
			if _, err := s.generateInvoiceForPeriod(ctx, txRepo, sub, plan, periodStart, periodEnd); err != nil {
				return fmt.Errorf("failed to generate first invoice: %w", err)
			}
		}
		return publishBillingEvent(ctx, s.outbox, tx, domain.EventSubscriptionCreated, sub.TenantID, domain.SubscriptionChangedPayload{
			SubscriptionID: sub.ID, TenantID: sub.TenantID, PlanID: sub.PlanID, Status: string(sub.Status),
		})
	})
	if err != nil {
		return nil, err
	}

	// Activate the tenant record itself so it can begin using the platform. Non-fatal: the
	// subscription is the source of truth for billing; a tenant status sync failure (e.g. an
	// invalid state transition because it's already active) shouldn't roll back a successfully
	// created subscription, but it is logged so a mismatch can be investigated.
	if err := s.activateSchool(ctx, dto.TenantID); err != nil {
		logger.Warn("failed to sync tenant status to ACTIVE after subscription creation",
			zap.String("tenant_id", dto.TenantID), zap.String("subscription_id", sub.ID), zap.Error(err))
	}

	return s.repo.GetSubscription(ctx, sub.ID)
}

func (s *SubscriptionService) GetSubscription(ctx context.Context, id string) (*domain.TenantSubscription, error) {
	return s.repo.GetSubscription(ctx, id)
}

func (s *SubscriptionService) ListSubscriptions(ctx context.Context, tenantID string, status string) ([]*domain.TenantSubscription, error) {
	return s.repo.ListSubscriptions(ctx, tenantID, status)
}

// ChangePlan switches a subscription to a new plan immediately, prorating the cost difference for
// the remainder of the current billing period. A net charge is billed on an immediate proration
// invoice; a net credit is added to CreditBalance and absorbed by the next regular invoice.
func (s *SubscriptionService) ChangePlan(ctx context.Context, id string, dto ChangePlanDTO) (*ChangePlanResult, error) {
	sub, err := s.repo.GetSubscription(ctx, id)
	if err != nil {
		return nil, err
	}
	if sub.Status == domain.SubscriptionStatusCancelled {
		return nil, domain.ErrSubscriptionCancelled
	}

	oldPlan, err := s.repo.GetPlan(ctx, sub.PlanID)
	if err != nil {
		return nil, err
	}
	newPlan, err := s.repo.GetPlan(ctx, dto.NewPlanID)
	if err != nil {
		return nil, err
	}

	studentCount, err := s.activeStudentCount(ctx, sub.TenantID)
	if err != nil {
		return nil, err
	}
	oldPrice := oldPlan.ComputePrice(studentCount)
	newPrice := newPlan.ComputePrice(studentCount)

	now := time.Now()
	proration := domain.ComputeProration(sub.BillingCycle, sub.CurrentPeriodStart, sub.CurrentPeriodEnd, oldPrice, newPrice, now)

	sub.PlanID = newPlan.ID
	sub.BillingCycle = newPlan.BillingCycle
	if proration.NetAmount < 0 {
		sub.CreditBalance = domain.FromCents(domain.ToCents(sub.CreditBalance) - domain.ToCents(proration.NetAmount))
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateSubscription(ctx, sub); err != nil {
			return fmt.Errorf("failed to update subscription plan: %w", err)
		}
		if proration.NetAmount > 0 {
			if _, err := s.generateProrationInvoice(ctx, txRepo, sub, newPlan, proration.NetAmount, now); err != nil {
				return fmt.Errorf("failed to generate proration invoice: %w", err)
			}
		}
		return publishBillingEvent(ctx, s.outbox, tx, domain.EventSubscriptionPlanChanged, sub.TenantID, domain.SubscriptionChangedPayload{
			SubscriptionID: sub.ID, TenantID: sub.TenantID, PlanID: sub.PlanID, Status: string(sub.Status),
		})
	})
	if err != nil {
		return nil, err
	}

	updated, err := s.repo.GetSubscription(ctx, id)
	if err != nil {
		return nil, err
	}
	return &ChangePlanResult{Subscription: updated, Proration: proration}, nil
}

// CancelSubscription cancels a subscription either immediately (status -> CANCELLED right away) or
// marks it to cancel at the end of the current period (access continues until CurrentPeriodEnd,
// then ProcessRenewals will see CancelAtPeriodEnd and skip renewing it).
func (s *SubscriptionService) CancelSubscription(ctx context.Context, id string, dto CancelSubscriptionDTO) (*domain.TenantSubscription, error) {
	sub, err := s.repo.GetSubscription(ctx, id)
	if err != nil {
		return nil, err
	}
	if sub.Status == domain.SubscriptionStatusCancelled {
		return nil, domain.ErrSubscriptionCancelled
	}

	if dto.AtPeriodEnd {
		sub.CancelAtPeriodEnd = true
	} else {
		if !sub.CanTransitionTo(domain.SubscriptionStatusCancelled) {
			return nil, domain.ErrInvalidStatusTransition
		}
		sub.Status = domain.SubscriptionStatusCancelled
	}
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateSubscription(ctx, sub); err != nil {
			return fmt.Errorf("failed to cancel subscription: %w", err)
		}
		return publishBillingEvent(ctx, s.outbox, tx, domain.EventSubscriptionCanceled, sub.TenantID, domain.SubscriptionChangedPayload{
			SubscriptionID: sub.ID, TenantID: sub.TenantID, PlanID: sub.PlanID, Status: string(sub.Status),
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetSubscription(ctx, id)
}

// -------------------------------------------------------------
// Renewal & Dunning Batch Processing
// -------------------------------------------------------------

// ProcessRenewalsResult summarizes a renewal batch run.
type ProcessRenewalsResult struct {
	Renewed   int `json:"renewed"`
	Cancelled int `json:"cancelled"` // subscriptions with CancelAtPeriodEnd that reached period end
}

// ProcessRenewals generates the next period's invoice for every TRIALING/ACTIVE subscription whose
// current period has ended, rolling the period window forward. A subscription flagged
// CancelAtPeriodEnd is cancelled instead of renewed. There is no cron/scheduler wiring in this
// codebase (see the equivalent note on finance-service's RefreshOverdueInvoices) — this is the hook
// such a job would call, and is also safe to trigger manually by a platform administrator.
func (s *SubscriptionService) ProcessRenewals(ctx context.Context) (*ProcessRenewalsResult, error) {
	now := time.Now()
	due, err := s.repo.ListSubscriptionsDueForRenewal(ctx, now)
	if err != nil {
		return nil, fmt.Errorf("failed to list subscriptions due for renewal: %w", err)
	}

	result := &ProcessRenewalsResult{}
	for _, sub := range due {
		if sub.CancelAtPeriodEnd {
			sub.Status = domain.SubscriptionStatusCancelled
			err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
				if err := txRepo.UpdateSubscription(ctx, sub); err != nil {
					return fmt.Errorf("failed to cancel subscription %s at period end: %w", sub.ID, err)
				}
				return publishBillingEvent(ctx, s.outbox, tx, domain.EventSubscriptionCanceled, sub.TenantID, domain.SubscriptionChangedPayload{
					SubscriptionID: sub.ID, TenantID: sub.TenantID, PlanID: sub.PlanID, Status: string(sub.Status),
				})
			})
			if err != nil {
				return result, err
			}
			result.Cancelled++
			continue
		}

		plan, err := s.repo.GetPlan(ctx, sub.PlanID)
		if err != nil {
			return result, fmt.Errorf("failed to load plan for subscription %s: %w", sub.ID, err)
		}

		newStart := sub.CurrentPeriodEnd
		newEnd := addBillingCycle(newStart, sub.BillingCycle)

		// Generate the renewal invoice and roll the period window forward in ONE transaction per
		// subscription. If either step fails, the whole thing rolls back and
		// current_period_end stays exactly where ListSubscriptionsDueForRenewal found it, so the
		// next run retries this same tenant instead of silently skipping a billed period.
		err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
			if _, err := s.generateInvoiceForPeriod(ctx, txRepo, sub, plan, newStart, newEnd); err != nil {
				return fmt.Errorf("failed to generate renewal invoice for subscription %s: %w", sub.ID, err)
			}
			sub.CurrentPeriodStart = newStart
			sub.CurrentPeriodEnd = newEnd
			if sub.Status == domain.SubscriptionStatusTrialing {
				sub.Status = domain.SubscriptionStatusActive
			}
			if err := txRepo.UpdateSubscription(ctx, sub); err != nil {
				return fmt.Errorf("failed to roll forward subscription %s: %w", sub.ID, err)
			}
			return publishBillingEvent(ctx, s.outbox, tx, domain.EventSubscriptionRenewed, sub.TenantID, domain.SubscriptionChangedPayload{
				SubscriptionID: sub.ID, TenantID: sub.TenantID, PlanID: sub.PlanID, Status: string(sub.Status),
			})
		})
		if err != nil {
			return result, err
		}
		result.Renewed++
	}
	return result, nil
}

// ProcessDunningResult summarizes a dunning batch run.
type ProcessDunningResult struct {
	Suspended int `json:"suspended"`
}

// ProcessDunning suspends every PAST_DUE subscription whose grace period has lapsed, also flipping
// the underlying tenant to SUSPENDED so it loses platform access (per 5.2 "automatic suspension
// upon default"). A subscription that resolves its payment before the grace period ends is moved
// back to ACTIVE by RecordPayment/ConfirmOnlinePayment instead, never touched here.
func (s *SubscriptionService) ProcessDunning(ctx context.Context) (*ProcessDunningResult, error) {
	now := time.Now()
	pastDue, err := s.repo.ListPastDueSubscriptions(ctx, now)
	if err != nil {
		return nil, fmt.Errorf("failed to list past-due subscriptions: %w", err)
	}

	result := &ProcessDunningResult{}
	for _, sub := range pastDue {
		gracePeriodElapsed := sub.GracePeriodEndsAt != nil && !now.Before(*sub.GracePeriodEndsAt)
		retriesExhausted := sub.FailedPaymentAttempts >= maxDunningRetries
		// Suspend once EITHER the grace period has lapsed OR the retry cap is hit, whichever comes
		// first — a subscription that has already failed maxDunningRetries times doesn't need to
		// wait out the rest of the grace period before automatic suspension.
		if !gracePeriodElapsed && !retriesExhausted {
			continue
		}
		if !sub.CanTransitionTo(domain.SubscriptionStatusSuspended) {
			continue
		}
		sub.Status = domain.SubscriptionStatusSuspended
		err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
			if err := txRepo.UpdateSubscription(ctx, sub); err != nil {
				return fmt.Errorf("failed to suspend subscription %s: %w", sub.ID, err)
			}
			return publishBillingEvent(ctx, s.outbox, tx, domain.EventSubscriptionSuspended, sub.TenantID, domain.SubscriptionChangedPayload{
				SubscriptionID: sub.ID, TenantID: sub.TenantID, PlanID: sub.PlanID, Status: string(sub.Status),
			})
		})
		if err != nil {
			return result, err
		}
		if err := s.suspendSchool(ctx, sub.TenantID); err != nil {
			// Non-fatal to the dunning run itself (e.g. tenant may already be suspended by another
			// path), but logged so a mismatch between subscription and tenant status is visible.
			logger.Warn("failed to sync tenant status to SUSPENDED during dunning",
				zap.String("tenant_id", sub.TenantID), zap.String("subscription_id", sub.ID), zap.Error(err))
		}
		result.Suspended++
	}
	return result, nil
}

// MarkRenewalPaymentFailed records a failed renewal attempt, moving an ACTIVE subscription to
// PAST_DUE and starting its dunning grace period on the first failure.
func (s *SubscriptionService) MarkRenewalPaymentFailed(ctx context.Context, subscriptionID string) (*domain.TenantSubscription, error) {
	sub, err := s.repo.GetSubscription(ctx, subscriptionID)
	if err != nil {
		return nil, err
	}
	sub.FailedPaymentAttempts++
	if sub.Status == domain.SubscriptionStatusActive && sub.CanTransitionTo(domain.SubscriptionStatusPastDue) {
		sub.Status = domain.SubscriptionStatusPastDue
		graceEnd := time.Now().Add(dunningGracePeriod)
		sub.GracePeriodEndsAt = &graceEnd
	}
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateSubscription(ctx, sub); err != nil {
			return fmt.Errorf("failed to record failed renewal payment: %w", err)
		}
		return publishBillingEvent(ctx, s.outbox, tx, domain.EventSubscriptionPastDue, sub.TenantID, domain.SubscriptionChangedPayload{
			SubscriptionID: sub.ID, TenantID: sub.TenantID, PlanID: sub.PlanID, Status: string(sub.Status),
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetSubscription(ctx, subscriptionID)
}

// ReactivateAfterPayment moves a PAST_DUE or SUSPENDED subscription (and its tenant) back to
// ACTIVE once an outstanding invoice is paid in full, clearing dunning state.
func (s *SubscriptionService) ReactivateAfterPayment(ctx context.Context, subscriptionID string) error {
	sub, err := s.repo.GetSubscription(ctx, subscriptionID)
	if err != nil {
		return err
	}
	if sub.Status != domain.SubscriptionStatusPastDue && sub.Status != domain.SubscriptionStatusSuspended {
		return nil
	}
	wasSuspended := sub.Status == domain.SubscriptionStatusSuspended
	sub.Status = domain.SubscriptionStatusActive
	sub.FailedPaymentAttempts = 0
	sub.GracePeriodEndsAt = nil
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateSubscription(ctx, sub); err != nil {
			return fmt.Errorf("failed to reactivate subscription: %w", err)
		}
		return publishBillingEvent(ctx, s.outbox, tx, domain.EventSubscriptionReactivated, sub.TenantID, domain.SubscriptionChangedPayload{
			SubscriptionID: sub.ID, TenantID: sub.TenantID, PlanID: sub.PlanID, Status: string(sub.Status),
		})
	})
	if err != nil {
		return err
	}
	if wasSuspended {
		if err := s.activateSchool(ctx, sub.TenantID); err != nil {
			return fmt.Errorf("failed to reactivate tenant after payment: %w", err)
		}
	}
	return nil
}

// -------------------------------------------------------------
// Usage-Based Metering
// -------------------------------------------------------------

// GetUsageSnapshot resolves a tenant's current active enrolled student count from member-service
// for PER_STUDENT plan pricing. Storage consumption is not tracked anywhere in this codebase (no
// storage accounting service exists), so StorageMB always reads 0.
func (s *SubscriptionService) GetUsageSnapshot(ctx context.Context, tenantID string) (*domain.UsageSnapshot, error) {
	count, err := s.activeStudentCount(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	return &domain.UsageSnapshot{TenantID: tenantID, ActiveStudentCount: count, ComputedAt: time.Now()}, nil
}

func (s *SubscriptionService) activeStudentCount(ctx context.Context, tenantID string) (int, error) {
	students, err := s.memberClient.ListStudents(ctx, tenantID, "", "", "ENROLLED")
	if err != nil {
		return 0, fmt.Errorf("failed to resolve active student count: %w", err)
	}
	return len(students), nil
}

// -------------------------------------------------------------
// Invoice Generation
// -------------------------------------------------------------

// generateInvoiceForPeriod creates the regular renewal invoice for one billing period: prices the
// plan against the tenant's current usage, applies the subscription's coupon (if any, incrementing
// its redemption count) and any accumulated CreditBalance up to the amount still owed, carrying
// the unused credit forward.
func (s *SubscriptionService) generateInvoiceForPeriod(ctx context.Context, txRepo domain.BillingRepository, sub *domain.TenantSubscription, plan *domain.SubscriptionPlan, periodStart time.Time, periodEnd time.Time) (*domain.PlatformInvoice, error) {
	studentCount, err := s.activeStudentCount(ctx, sub.TenantID)
	if err != nil {
		return nil, err
	}
	amount := plan.ComputePrice(studentCount)

	lineItem := domain.PlatformInvoiceLineItem{
		Description: fmt.Sprintf("%s subscription (%s)", plan.Name, sub.BillingCycle),
		Amount:      amount,
	}

	if sub.CouponID != "" {
		coupon, err := txRepo.GetCoupon(ctx, sub.CouponID)
		if err == nil && coupon.CheckRedeemable(periodStart) == nil {
			lineItem.DiscountAmount = coupon.ComputeDiscount(amount)
			if err := txRepo.IncrementCouponRedemption(ctx, coupon.ID); err != nil {
				logger.Warn("failed to record coupon redemption", zap.String("coupon_id", coupon.ID), zap.Error(err))
			}
		}
	}

	now := time.Now()
	inv := &domain.PlatformInvoice{
		ID: uuid.New().String(), TenantID: sub.TenantID, SubscriptionID: sub.ID,
		PeriodLabel: periodLabel(periodStart, sub.BillingCycle), IssueDate: periodStart, DueDate: periodStart.AddDate(0, 0, 7),
		LineItems: []domain.PlatformInvoiceLineItem{lineItem}, CreatedAt: now, UpdatedAt: now,
	}

	// Absorb credit balance from a prior downgrade into this invoice, up to what the line still
	// owes after the coupon; the unused part stays in CreditBalance for the next invoice.
	if credit := domain.ToCents(sub.CreditBalance); credit > 0 {
		owed := max(domain.ToCents(lineItem.Amount)-domain.ToCents(lineItem.DiscountAmount), 0)
		used := min(credit, owed)
		inv.LineItems[0].DiscountAmount = domain.FromCents(domain.ToCents(lineItem.DiscountAmount) + used)
		sub.CreditBalance = domain.FromCents(credit - used)
		if err := txRepo.UpdateSubscription(ctx, sub); err != nil {
			return nil, fmt.Errorf("failed to update consumed credit balance: %w", err)
		}
	}

	inv.RecalculateTotals()
	if err := inv.Validate(); err != nil {
		return nil, err
	}
	if err := txRepo.CreateInvoice(ctx, inv); err != nil {
		return nil, fmt.Errorf("failed to create platform invoice: %w", err)
	}
	return txRepo.GetInvoice(ctx, inv.ID)
}

// generateProrationInvoice creates an immediate, separate invoice for a net additional charge from
// a mid-cycle plan upgrade (see ChangePlan).
func (s *SubscriptionService) generateProrationInvoice(ctx context.Context, txRepo domain.BillingRepository, sub *domain.TenantSubscription, newPlan *domain.SubscriptionPlan, netAmount float64, asOf time.Time) (*domain.PlatformInvoice, error) {
	now := time.Now()
	inv := &domain.PlatformInvoice{
		ID: uuid.New().String(), TenantID: sub.TenantID, SubscriptionID: sub.ID,
		PeriodLabel: fmt.Sprintf("Plan change proration — %s", asOf.Format("2006-01-02")),
		IssueDate:   asOf, DueDate: asOf.AddDate(0, 0, 7),
		LineItems: []domain.PlatformInvoiceLineItem{{
			Description: fmt.Sprintf("Prorated upgrade to %s", newPlan.Name),
			Amount:      netAmount,
		}},
		CreatedAt: now, UpdatedAt: now,
	}
	inv.RecalculateTotals()
	if err := inv.Validate(); err != nil {
		return nil, err
	}
	if err := txRepo.CreateInvoice(ctx, inv); err != nil {
		return nil, fmt.Errorf("failed to create proration invoice: %w", err)
	}
	return txRepo.GetInvoice(ctx, inv.ID)
}

func periodLabel(periodStart time.Time, cycle domain.BillingCycle) string {
	if cycle == domain.BillingCycleYearly {
		return fmt.Sprintf("%d Annual", periodStart.Year())
	}
	return periodStart.Format("January 2006")
}

// -------------------------------------------------------------
// Shared helpers
// -------------------------------------------------------------

func addBillingCycle(t time.Time, cycle domain.BillingCycle) time.Time {
	if cycle == domain.BillingCycleYearly {
		return t.AddDate(1, 0, 0)
	}
	return t.AddDate(0, 1, 0)
}
