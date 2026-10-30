package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/billing/domain"
)

// -------------------------------------------------------------
// Subscription Plans
// -------------------------------------------------------------

func (r *PostgresBillingRepository) CreatePlan(ctx context.Context, plan *domain.SubscriptionPlan) error {
	featuresJSON, err := json.Marshal(plan.Features)
	if err != nil {
		return fmt.Errorf("failed to marshal plan features: %w", err)
	}
	query := `
		INSERT INTO subscription_plans (
			id, name, tier, description, pricing_model, price_per_student, flat_price, billing_cycle,
			features, max_students, max_teachers, max_storage_mb, is_active, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
	`
	_, err = r.db.Exec(ctx, query,
		plan.ID, plan.Name, string(plan.Tier), plan.Description, string(plan.PricingModel),
		plan.PricePerStudent, plan.FlatPrice, string(plan.BillingCycle), featuresJSON,
		plan.MaxStudents, plan.MaxTeachers, plan.MaxStorageMB, plan.IsActive, plan.CreatedAt, plan.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert subscription plan: %w", err)
	}
	return nil
}

const planColumns = `
	id, name, tier, COALESCE(description, ''), pricing_model, price_per_student, flat_price,
	billing_cycle, features, max_students, max_teachers, max_storage_mb, is_active, created_at, updated_at
`

func (r *PostgresBillingRepository) scanPlan(row pgx.Row) (*domain.SubscriptionPlan, error) {
	var p domain.SubscriptionPlan
	var tier, pricingModel, billingCycle string
	var featuresJSON []byte
	err := row.Scan(
		&p.ID, &p.Name, &tier, &p.Description, &pricingModel, &p.PricePerStudent, &p.FlatPrice,
		&billingCycle, &featuresJSON, &p.MaxStudents, &p.MaxTeachers, &p.MaxStorageMB, &p.IsActive,
		&p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	p.Tier = domain.PlanTier(tier)
	p.PricingModel = domain.PricingModel(pricingModel)
	p.BillingCycle = domain.BillingCycle(billingCycle)
	_ = json.Unmarshal(featuresJSON, &p.Features)
	return &p, nil
}

func (r *PostgresBillingRepository) GetPlan(ctx context.Context, id string) (*domain.SubscriptionPlan, error) {
	query := `SELECT ` + planColumns + ` FROM subscription_plans WHERE id = $1`
	p, err := r.scanPlan(r.db.QueryRow(ctx, query, id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrPlanNotFound
		}
		return nil, fmt.Errorf("failed to get subscription plan: %w", err)
	}
	return p, nil
}

func (r *PostgresBillingRepository) ListPlans(ctx context.Context, activeOnly bool) ([]*domain.SubscriptionPlan, error) {
	query := `SELECT ` + planColumns + ` FROM subscription_plans WHERE (is_active = TRUE OR $1 = FALSE) ORDER BY flat_price ASC, price_per_student ASC`
	rows, err := r.db.Query(ctx, query, activeOnly)
	if err != nil {
		return nil, fmt.Errorf("failed to list subscription plans: %w", err)
	}
	defer rows.Close()

	var list []*domain.SubscriptionPlan
	for rows.Next() {
		p, err := r.scanPlan(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

func (r *PostgresBillingRepository) UpdatePlan(ctx context.Context, plan *domain.SubscriptionPlan) error {
	featuresJSON, err := json.Marshal(plan.Features)
	if err != nil {
		return fmt.Errorf("failed to marshal plan features: %w", err)
	}
	query := `
		UPDATE subscription_plans
		SET name = $2, tier = $3, description = $4, pricing_model = $5, price_per_student = $6,
		    flat_price = $7, billing_cycle = $8, features = $9, max_students = $10, max_teachers = $11,
		    max_storage_mb = $12, is_active = $13, updated_at = NOW()
		WHERE id = $1
	`
	tag, err := r.db.Exec(ctx, query,
		plan.ID, plan.Name, string(plan.Tier), plan.Description, string(plan.PricingModel),
		plan.PricePerStudent, plan.FlatPrice, string(plan.BillingCycle), featuresJSON,
		plan.MaxStudents, plan.MaxTeachers, plan.MaxStorageMB, plan.IsActive,
	)
	if err != nil {
		return fmt.Errorf("failed to update subscription plan: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrPlanNotFound
	}
	return nil
}

func (r *PostgresBillingRepository) DeletePlan(ctx context.Context, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM subscription_plans WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("failed to delete subscription plan: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrPlanNotFound
	}
	return nil
}

// -------------------------------------------------------------
// Coupons
// -------------------------------------------------------------

func (r *PostgresBillingRepository) CreateCoupon(ctx context.Context, coupon *domain.Coupon) error {
	query := `
		INSERT INTO coupons (id, code, description, type, value, expires_at, max_redemptions, redemption_count, is_active, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
	`
	_, err := r.db.Exec(ctx, query,
		coupon.ID, coupon.Code, coupon.Description, string(coupon.Type), coupon.Value,
		coupon.ExpiresAt, coupon.MaxRedemptions, coupon.RedemptionCount, coupon.IsActive,
		coupon.CreatedAt, coupon.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert coupon: %w", err)
	}
	return nil
}

const couponColumns = `
	id, code, COALESCE(description, ''), type, value, expires_at, max_redemptions, redemption_count,
	is_active, created_at, updated_at
`

func (r *PostgresBillingRepository) scanCoupon(row pgx.Row) (*domain.Coupon, error) {
	var c domain.Coupon
	var couponType string
	err := row.Scan(
		&c.ID, &c.Code, &c.Description, &couponType, &c.Value, &c.ExpiresAt,
		&c.MaxRedemptions, &c.RedemptionCount, &c.IsActive, &c.CreatedAt, &c.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	c.Type = domain.CouponType(couponType)
	return &c, nil
}

func (r *PostgresBillingRepository) GetCoupon(ctx context.Context, id string) (*domain.Coupon, error) {
	query := `SELECT ` + couponColumns + ` FROM coupons WHERE id = $1`
	c, err := r.scanCoupon(r.db.QueryRow(ctx, query, id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrCouponNotFound
		}
		return nil, fmt.Errorf("failed to get coupon: %w", err)
	}
	return c, nil
}

func (r *PostgresBillingRepository) GetCouponByCode(ctx context.Context, code string) (*domain.Coupon, error) {
	query := `SELECT ` + couponColumns + ` FROM coupons WHERE code = $1`
	c, err := r.scanCoupon(r.db.QueryRow(ctx, query, code))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrCouponNotFound
		}
		return nil, fmt.Errorf("failed to get coupon by code: %w", err)
	}
	return c, nil
}

func (r *PostgresBillingRepository) ListCoupons(ctx context.Context, activeOnly bool) ([]*domain.Coupon, error) {
	query := `SELECT ` + couponColumns + ` FROM coupons WHERE (is_active = TRUE OR $1 = FALSE) ORDER BY created_at DESC`
	rows, err := r.db.Query(ctx, query, activeOnly)
	if err != nil {
		return nil, fmt.Errorf("failed to list coupons: %w", err)
	}
	defer rows.Close()

	var list []*domain.Coupon
	for rows.Next() {
		c, err := r.scanCoupon(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

func (r *PostgresBillingRepository) UpdateCoupon(ctx context.Context, coupon *domain.Coupon) error {
	query := `
		UPDATE coupons
		SET description = $2, type = $3, value = $4, expires_at = $5, max_redemptions = $6, is_active = $7, updated_at = NOW()
		WHERE id = $1
	`
	tag, err := r.db.Exec(ctx, query, coupon.ID, coupon.Description, string(coupon.Type), coupon.Value, coupon.ExpiresAt, coupon.MaxRedemptions, coupon.IsActive)
	if err != nil {
		return fmt.Errorf("failed to update coupon: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrCouponNotFound
	}
	return nil
}

func (r *PostgresBillingRepository) IncrementCouponRedemption(ctx context.Context, id string) error {
	tag, err := r.db.Exec(ctx, `UPDATE coupons SET redemption_count = redemption_count + 1, updated_at = NOW() WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("failed to increment coupon redemption count: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrCouponNotFound
	}
	return nil
}

func (r *PostgresBillingRepository) DeleteCoupon(ctx context.Context, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM coupons WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("failed to delete coupon: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrCouponNotFound
	}
	return nil
}
