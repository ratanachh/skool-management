package domain

import (
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrCouponNotFound               = apperr.New("coupon not found")
	ErrInvalidCoupon                = apperr.New("coupon code and value are required")
	ErrInvalidCouponType            = apperr.New("invalid coupon type: must be PERCENTAGE or FIXED")
	ErrInvalidCouponValue           = apperr.New("coupon value must be greater than 0 (and <= 100 for PERCENTAGE)")
	ErrCouponExpired                = apperr.New("coupon has expired")
	ErrCouponInactive               = apperr.New("coupon is not active")
	ErrCouponRedemptionLimitReached = apperr.New("coupon has reached its maximum redemption limit")
)

// CouponType defines whether a coupon discounts by a percentage or a fixed currency amount.
type CouponType string

const (
	CouponTypePercentage CouponType = "PERCENTAGE"
	CouponTypeFixed      CouponType = "FIXED"
)

func IsValidCouponType(t CouponType) bool {
	switch t {
	case CouponTypePercentage, CouponTypeFixed:
		return true
	default:
		return false
	}
}

// Coupon represents a promotional code redeemable against a subscription's billing amount.
type Coupon struct {
	ID              string     `json:"id"`
	Code            string     `json:"code"` // normalized uppercase, unique
	Description     string     `json:"description,omitempty"`
	Type            CouponType `json:"type"`
	Value           float64    `json:"value"` // percentage (0-100) or fixed currency amount
	ExpiresAt       *time.Time `json:"expires_at,omitempty"`
	MaxRedemptions  int        `json:"max_redemptions,omitempty"` // 0 = unlimited
	RedemptionCount int        `json:"redemption_count"`
	IsActive        bool       `json:"is_active"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

func (c *Coupon) Validate() error {
	c.Code = strings.ToUpper(strings.TrimSpace(c.Code))
	if c.Code == "" {
		return ErrInvalidCoupon
	}
	if !IsValidCouponType(c.Type) {
		return ErrInvalidCouponType
	}
	if c.Value <= 0 || (c.Type == CouponTypePercentage && c.Value > 100) {
		return ErrInvalidCouponValue
	}
	if c.MaxRedemptions < 0 {
		return apperr.New("max_redemptions cannot be negative")
	}
	return nil
}

// CheckRedeemable verifies the coupon can currently be applied (active, unexpired, under its
// redemption cap) as of asOf.
func (c *Coupon) CheckRedeemable(asOf time.Time) error {
	if !c.IsActive {
		return ErrCouponInactive
	}
	if c.ExpiresAt != nil && asOf.After(*c.ExpiresAt) {
		return ErrCouponExpired
	}
	if c.MaxRedemptions > 0 && c.RedemptionCount >= c.MaxRedemptions {
		return ErrCouponRedemptionLimitReached
	}
	return nil
}

// ComputeDiscount returns the discount amount in currency for a given billing amount, clamped so
// it never exceeds the amount itself.
func (c *Coupon) ComputeDiscount(amount float64) float64 {
	var discount float64
	if c.Type == CouponTypePercentage {
		discount = amount * c.Value / 100.0
	} else {
		discount = c.Value
	}
	if discount > amount {
		return amount
	}
	return discount
}
