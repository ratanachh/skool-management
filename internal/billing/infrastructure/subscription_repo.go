package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/billing/domain"
)

const subscriptionColumns = `
	s.id, s.tenant_id, s.plan_id, p.name, COALESCE(s.coupon_id, ''), s.billing_cycle,
	s.current_period_start, s.current_period_end, s.status, s.cancel_at_period_end,
	s.failed_payment_attempts, s.grace_period_ends_at, s.credit_balance, s.created_at, s.updated_at,
	COALESCE(t.name, ''), COALESCE(t.subdomain, ''), p.tier, p.flat_price, p.price_per_student, p.pricing_model
`

func (r *PostgresBillingRepository) scanSubscription(row pgx.Row) (*domain.TenantSubscription, error) {
	var s domain.TenantSubscription
	var billingCycle, status string
	var schoolName, subdomain, planTier, pricingModel string
	var flatPrice, pricePerStudent float64
	err := row.Scan(
		&s.ID, &s.TenantID, &s.PlanID, &s.PlanName, &s.CouponID, &billingCycle,
		&s.CurrentPeriodStart, &s.CurrentPeriodEnd, &status, &s.CancelAtPeriodEnd,
		&s.FailedPaymentAttempts, &s.GracePeriodEndsAt, &s.CreditBalance, &s.CreatedAt, &s.UpdatedAt,
		&schoolName, &subdomain, &planTier, &flatPrice, &pricePerStudent, &pricingModel,
	)
	if err != nil {
		return nil, err
	}
	s.BillingCycle = domain.BillingCycle(billingCycle)
	s.Status = domain.SubscriptionStatus(status)
	s.SchoolName = schoolName
	s.Subdomain = subdomain
	s.PlanTier = planTier
	if flatPrice > 0 {
		s.PriceFormatted = fmt.Sprintf("$%d / mo", int(flatPrice))
	} else if pricePerStudent > 0 {
		s.PriceFormatted = fmt.Sprintf("$%.2f / student / mo", pricePerStudent)
	} else {
		s.PriceFormatted = "$0 / mo"
	}
	return &s, nil
}

func (r *PostgresBillingRepository) CreateSubscription(ctx context.Context, sub *domain.TenantSubscription) error {
	query := `
		INSERT INTO tenant_subscriptions (
			id, tenant_id, plan_id, coupon_id, billing_cycle, current_period_start, current_period_end,
			status, cancel_at_period_end, failed_payment_attempts, grace_period_ends_at, credit_balance,
			created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
	`
	_, err := r.db.Exec(ctx, query,
		sub.ID, sub.TenantID, sub.PlanID, nullIfEmpty(sub.CouponID), string(sub.BillingCycle),
		sub.CurrentPeriodStart, sub.CurrentPeriodEnd, string(sub.Status), sub.CancelAtPeriodEnd,
		sub.FailedPaymentAttempts, sub.GracePeriodEndsAt, sub.CreditBalance, sub.CreatedAt, sub.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert tenant subscription: %w", err)
	}
	return nil
}

func (r *PostgresBillingRepository) GetSubscription(ctx context.Context, id string) (*domain.TenantSubscription, error) {
	query := `
		SELECT ` + subscriptionColumns + `
		FROM tenant_subscriptions s
		INNER JOIN subscription_plans p ON s.plan_id = p.id
		LEFT JOIN tenants t ON s.tenant_id = t.id
		WHERE s.id = $1
	`
	sub, err := r.scanSubscription(r.db.QueryRow(ctx, query, id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrSubscriptionNotFound
		}
		return nil, fmt.Errorf("failed to get tenant subscription: %w", err)
	}
	return sub, nil
}

func (r *PostgresBillingRepository) GetActiveSubscriptionByTenant(ctx context.Context, tenantID string) (*domain.TenantSubscription, error) {
	query := `
		SELECT ` + subscriptionColumns + `
		FROM tenant_subscriptions s
		INNER JOIN subscription_plans p ON s.plan_id = p.id
		LEFT JOIN tenants t ON s.tenant_id = t.id
		WHERE s.tenant_id = $1 AND s.status <> 'CANCELLED'
		ORDER BY s.created_at DESC
		LIMIT 1
	`
	sub, err := r.scanSubscription(r.db.QueryRow(ctx, query, tenantID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrSubscriptionNotFound
		}
		return nil, fmt.Errorf("failed to get active tenant subscription: %w", err)
	}
	return sub, nil
}

func (r *PostgresBillingRepository) ListSubscriptions(ctx context.Context, tenantID string, status string) ([]*domain.TenantSubscription, error) {
	query := `
		SELECT ` + subscriptionColumns + `
		FROM tenant_subscriptions s
		INNER JOIN subscription_plans p ON s.plan_id = p.id
		LEFT JOIN tenants t ON s.tenant_id = t.id
		WHERE (s.tenant_id = $1 OR $1 = '')
		  AND (s.status = $2 OR $2 = '')
		ORDER BY s.created_at DESC
	`
	rows, err := r.db.Query(ctx, query, tenantID, status)
	if err != nil {
		return nil, fmt.Errorf("failed to list tenant subscriptions: %w", err)
	}
	defer rows.Close()

	var list []*domain.TenantSubscription
	for rows.Next() {
		s, err := r.scanSubscription(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, s)
	}
	return list, rows.Err()
}

// ListSubscriptionsDueForRenewal returns every TRIALING/ACTIVE subscription whose period has
// ended, WHETHER OR NOT it is flagged cancel_at_period_end: ProcessRenewals needs to see both, so
// it can cancel the latter instead of renewing them. Filtering cancel_at_period_end out here would
// make that branch of ProcessRenewals unreachable dead code (as a regression test now verifies).
func (r *PostgresBillingRepository) ListSubscriptionsDueForRenewal(ctx context.Context, asOf time.Time) ([]*domain.TenantSubscription, error) {
	query := `
		SELECT ` + subscriptionColumns + `
		FROM tenant_subscriptions s
		INNER JOIN subscription_plans p ON s.plan_id = p.id
		LEFT JOIN tenants t ON s.tenant_id = t.id
		WHERE s.status IN ('TRIALING', 'ACTIVE') AND s.current_period_end <= $1
	`
	rows, err := r.db.Query(ctx, query, asOf)
	if err != nil {
		return nil, fmt.Errorf("failed to list subscriptions due for renewal: %w", err)
	}
	defer rows.Close()

	var list []*domain.TenantSubscription
	for rows.Next() {
		s, err := r.scanSubscription(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, s)
	}
	return list, rows.Err()
}

func (r *PostgresBillingRepository) ListPastDueSubscriptions(ctx context.Context, asOf time.Time) ([]*domain.TenantSubscription, error) {
	query := `
		SELECT ` + subscriptionColumns + `
		FROM tenant_subscriptions s
		INNER JOIN subscription_plans p ON s.plan_id = p.id
		LEFT JOIN tenants t ON s.tenant_id = t.id
		WHERE s.status = 'PAST_DUE'
	`
	rows, err := r.db.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("failed to list past-due subscriptions: %w", err)
	}
	defer rows.Close()

	var list []*domain.TenantSubscription
	for rows.Next() {
		s, err := r.scanSubscription(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, s)
	}
	return list, rows.Err()
}

func (r *PostgresBillingRepository) UpdateSubscription(ctx context.Context, sub *domain.TenantSubscription) error {
	query := `
		UPDATE tenant_subscriptions
		SET plan_id = $2, coupon_id = $3, billing_cycle = $4, current_period_start = $5,
		    current_period_end = $6, status = $7, cancel_at_period_end = $8, failed_payment_attempts = $9,
		    grace_period_ends_at = $10, credit_balance = $11, updated_at = NOW()
		WHERE id = $1
	`
	tag, err := r.db.Exec(ctx, query,
		sub.ID, sub.PlanID, nullIfEmpty(sub.CouponID), string(sub.BillingCycle), sub.CurrentPeriodStart,
		sub.CurrentPeriodEnd, string(sub.Status), sub.CancelAtPeriodEnd, sub.FailedPaymentAttempts,
		sub.GracePeriodEndsAt, sub.CreditBalance,
	)
	if err != nil {
		return fmt.Errorf("failed to update tenant subscription: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrSubscriptionNotFound
	}
	return nil
}
