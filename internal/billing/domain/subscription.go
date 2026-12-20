package domain

import (
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrSubscriptionNotFound      = apperr.New("tenant subscription not found")
	ErrInvalidSubscription       = apperr.New("tenant_id and plan_id are required")
	ErrSubscriptionAlreadyExists = apperr.New("tenant already has an active or trialing subscription")
	ErrInvalidStatusTransition   = apperr.New("invalid subscription status transition")
	ErrSubscriptionCancelled     = apperr.New("subscription is already cancelled")
)

// SubscriptionStatus represents the billing lifecycle state of a tenant's platform subscription.
type SubscriptionStatus string

const (
	SubscriptionStatusTrialing  SubscriptionStatus = "TRIALING"
	SubscriptionStatusActive    SubscriptionStatus = "ACTIVE"
	SubscriptionStatusPastDue   SubscriptionStatus = "PAST_DUE"  // payment failed, within grace period
	SubscriptionStatusSuspended SubscriptionStatus = "SUSPENDED" // grace period lapsed, tenant access suspended
	SubscriptionStatusCancelled SubscriptionStatus = "CANCELLED"
)

// TenantSubscription links a school tenant to a subscription plan and tracks its billing cycle,
// dunning state, and any accumulated proration credit.
type TenantSubscription struct {
	ID       string `json:"id"`
	TenantID string `json:"tenant_id"`

	SchoolName string `json:"school_name,omitempty"`
	Subdomain  string `json:"subdomain,omitempty"`

	PlanID   string `json:"plan_id"`
	PlanName string `json:"plan_name,omitempty"`
	PlanTier string `json:"plan_tier,omitempty"`

	CouponID string `json:"coupon_id,omitempty"`

	BillingCycle       BillingCycle `json:"billing_cycle"`
	PriceFormatted     string       `json:"price_formatted,omitempty"`
	CurrentPeriodStart time.Time    `json:"current_period_start"`
	CurrentPeriodEnd   time.Time    `json:"current_period_end"`

	Status            SubscriptionStatus `json:"status"`
	CancelAtPeriodEnd bool               `json:"cancel_at_period_end"`

	// Dunning state (see 5.2 "Dunning management"): a failed renewal payment moves the
	// subscription to PAST_DUE and starts a grace period; if it isn't resolved by
	// GracePeriodEndsAt, ProcessDunning suspends the subscription.
	FailedPaymentAttempts int        `json:"failed_payment_attempts"`
	GracePeriodEndsAt     *time.Time `json:"grace_period_ends_at,omitempty"`

	// CreditBalance accumulates negative proration from plan downgrades (see ChangePlan); it is
	// applied against the AmountDue of the next generated invoice.
	CreditBalance float64 `json:"credit_balance"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (s *TenantSubscription) Validate() error {
	if strings.TrimSpace(s.TenantID) == "" || strings.TrimSpace(s.PlanID) == "" {
		return ErrInvalidSubscription
	}
	if !IsValidBillingCycle(s.BillingCycle) {
		return ErrInvalidBillingCycle
	}
	if s.CurrentPeriodEnd.Before(s.CurrentPeriodStart) {
		return apperr.New("current_period_end cannot be before current_period_start")
	}
	if s.Status == "" {
		s.Status = SubscriptionStatusTrialing
	}
	return nil
}

// CanTransitionTo validates the dunning/lifecycle state machine.
func (s *TenantSubscription) CanTransitionTo(next SubscriptionStatus) bool {
	switch s.Status {
	case SubscriptionStatusTrialing:
		return next == SubscriptionStatusActive || next == SubscriptionStatusCancelled
	case SubscriptionStatusActive:
		return next == SubscriptionStatusPastDue || next == SubscriptionStatusCancelled
	case SubscriptionStatusPastDue:
		return next == SubscriptionStatusActive || next == SubscriptionStatusSuspended || next == SubscriptionStatusCancelled
	case SubscriptionStatusSuspended:
		return next == SubscriptionStatusActive || next == SubscriptionStatusCancelled
	case SubscriptionStatusCancelled:
		return false // terminal state
	default:
		return false
	}
}

// IsUsable reports whether the tenant should retain full platform access under this subscription.
func (s *TenantSubscription) IsUsable() bool {
	return s.Status == SubscriptionStatusTrialing || s.Status == SubscriptionStatusActive || s.Status == SubscriptionStatusPastDue
}

// ProrationResult captures the outcome of a mid-cycle plan change.
type ProrationResult struct {
	RemainingDays    int     `json:"remaining_days"`
	CreditForOldPlan float64 `json:"credit_for_old_plan"`
	ChargeForNewPlan float64 `json:"charge_for_new_plan"`
	NetAmount        float64 `json:"net_amount"` // positive = charged now, negative = credited to next invoice
}

// ComputeProration calculates the prorated cost of switching from oldPrice to newPrice partway
// through a billing cycle, based on the days remaining in the current period as of asOf.
func ComputeProration(cycle BillingCycle, periodStart time.Time, periodEnd time.Time, oldPrice float64, newPrice float64, asOf time.Time) ProrationResult {
	totalDays := cycle.DaysInCycle()
	remaining := int(periodEnd.Sub(asOf).Hours() / 24)
	if remaining < 0 {
		remaining = 0
	}
	if remaining > totalDays {
		remaining = totalDays
	}

	// Each share is rounded once to the cent (half away from zero); the net is their exact difference.
	credit := ScaleCents(ToCents(oldPrice), int64(remaining), int64(totalDays))
	charge := ScaleCents(ToCents(newPrice), int64(remaining), int64(totalDays))
	return ProrationResult{
		RemainingDays:    remaining,
		CreditForOldPlan: FromCents(credit),
		ChargeForNewPlan: FromCents(charge),
		NetAmount:        FromCents(charge - credit),
	}
}
