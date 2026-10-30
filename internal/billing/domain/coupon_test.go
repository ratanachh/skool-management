package domain_test

import (
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/billing/domain"
)

func TestCoupon_CheckRedeemable(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 9, 24, 0, 0, 0, 0, time.UTC)
	future := now.AddDate(0, 1, 0)
	past := now.AddDate(0, -1, 0)

	tests := []struct {
		name    string
		coupon  domain.Coupon
		wantErr error
	}{
		{
			name:    "inactive coupon",
			coupon:  domain.Coupon{IsActive: false},
			wantErr: domain.ErrCouponInactive,
		},
		{
			name:    "expired coupon",
			coupon:  domain.Coupon{IsActive: true, ExpiresAt: &past},
			wantErr: domain.ErrCouponExpired,
		},
		{
			name:    "unexpired coupon is fine",
			coupon:  domain.Coupon{IsActive: true, ExpiresAt: &future},
			wantErr: nil,
		},
		{
			name:    "no expiry is fine",
			coupon:  domain.Coupon{IsActive: true},
			wantErr: nil,
		},
		{
			name:    "redemption limit reached",
			coupon:  domain.Coupon{IsActive: true, MaxRedemptions: 5, RedemptionCount: 5},
			wantErr: domain.ErrCouponRedemptionLimitReached,
		},
		{
			name:    "under redemption limit is fine",
			coupon:  domain.Coupon{IsActive: true, MaxRedemptions: 5, RedemptionCount: 4},
			wantErr: nil,
		},
		{
			name:    "unlimited redemptions (zero) is fine regardless of count",
			coupon:  domain.Coupon{IsActive: true, MaxRedemptions: 0, RedemptionCount: 10000},
			wantErr: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := tt.coupon.CheckRedeemable(now)
			if err != tt.wantErr {
				t.Errorf("CheckRedeemable() = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestCoupon_ComputeDiscount(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		coupon domain.Coupon
		amount float64
		want   float64
	}{
		{"percentage discount", domain.Coupon{Type: domain.CouponTypePercentage, Value: 20}, 500, 100},
		{"fixed discount within amount", domain.Coupon{Type: domain.CouponTypeFixed, Value: 50}, 500, 50},
		{"fixed discount clamped to amount", domain.Coupon{Type: domain.CouponTypeFixed, Value: 5000}, 500, 500},
		{"100 percent discount", domain.Coupon{Type: domain.CouponTypePercentage, Value: 100}, 500, 500},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.coupon.ComputeDiscount(tt.amount); got != tt.want {
				t.Errorf("ComputeDiscount(%v) = %v, want %v", tt.amount, got, tt.want)
			}
		})
	}
}

func TestCoupon_Validate(t *testing.T) {
	t.Parallel()

	t.Run("code is normalized to uppercase", func(t *testing.T) {
		c := domain.Coupon{Code: "  back2school  ", Type: domain.CouponTypeFixed, Value: 10}
		if err := c.Validate(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if c.Code != "BACK2SCHOOL" {
			t.Errorf("expected code normalized to BACK2SCHOOL, got %q", c.Code)
		}
	})

	t.Run("percentage over 100 is rejected", func(t *testing.T) {
		c := domain.Coupon{Code: "X", Type: domain.CouponTypePercentage, Value: 150}
		if err := c.Validate(); err != domain.ErrInvalidCouponValue {
			t.Errorf("expected ErrInvalidCouponValue, got %v", err)
		}
	})
}
