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
		{"percentage of a cent amount is rounded once to the cent", domain.Coupon{Type: domain.CouponTypePercentage, Value: 15}, 19.99, 3.00},
		{"half a cent of percentage rounds away from zero", domain.Coupon{Type: domain.CouponTypePercentage, Value: 10}, 10.05, 1.01},
		{"fractional percentage is rounded once to the cent", domain.Coupon{Type: domain.CouponTypePercentage, Value: 12.5}, 99.99, 12.50},
		{"percentage below half a cent rounds down", domain.Coupon{Type: domain.CouponTypePercentage, Value: 33.33}, 0.01, 0},
		{"fixed cent discount on a cent amount is exact", domain.Coupon{Type: domain.CouponTypeFixed, Value: 0.1}, 0.3, 0.1},
		{"fixed discount clamped to a cent amount", domain.Coupon{Type: domain.CouponTypeFixed, Value: 10}, 0.35 * 3, 1.05},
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

func TestIsValidCouponType(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		couponType domain.CouponType
		want       bool
	}{
		{"percentage is valid", domain.CouponTypePercentage, true},
		{"fixed is valid", domain.CouponTypeFixed, true},
		{"empty type is invalid", "", false},
		{"lowercase type is invalid", "percentage", false},
		{"unknown type is invalid", "BOGO", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := domain.IsValidCouponType(tt.couponType); got != tt.want {
				t.Errorf("IsValidCouponType(%q) = %v, want %v", tt.couponType, got, tt.want)
			}
		})
	}
}

func TestCoupon_Validate(t *testing.T) {
	t.Parallel()

	t.Run("code is normalized to uppercase", func(t *testing.T) {
		t.Parallel()
		c := domain.Coupon{Code: "  back2school  ", Type: domain.CouponTypeFixed, Value: 10}
		if err := c.Validate(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if c.Code != "BACK2SCHOOL" {
			t.Errorf("expected code normalized to BACK2SCHOOL, got %q", c.Code)
		}
	})

	tests := []struct {
		name      string
		coupon    domain.Coupon
		wantErr   error
		wantAnErr bool // an error without a shared sentinel
	}{
		{"valid percentage coupon", domain.Coupon{Code: "SAVE20", Type: domain.CouponTypePercentage, Value: 20}, nil, false},
		{"percentage of exactly 100 is allowed", domain.Coupon{Code: "FREE", Type: domain.CouponTypePercentage, Value: 100}, nil, false},
		{"fixed amount above 100 is allowed", domain.Coupon{Code: "BIG", Type: domain.CouponTypeFixed, Value: 1500}, nil, false},
		{"unlimited redemptions are allowed", domain.Coupon{Code: "ANY", Type: domain.CouponTypeFixed, Value: 5, MaxRedemptions: 0}, nil, false},
		{"empty code is rejected", domain.Coupon{Code: "", Type: domain.CouponTypeFixed, Value: 10}, domain.ErrInvalidCoupon, false},
		{"blank code is rejected", domain.Coupon{Code: "   ", Type: domain.CouponTypeFixed, Value: 10}, domain.ErrInvalidCoupon, false},
		{"unknown type is rejected", domain.Coupon{Code: "X", Type: "BOGO", Value: 10}, domain.ErrInvalidCouponType, false},
		{"missing type is rejected", domain.Coupon{Code: "X", Value: 10}, domain.ErrInvalidCouponType, false},
		{"zero value is rejected", domain.Coupon{Code: "X", Type: domain.CouponTypeFixed, Value: 0}, domain.ErrInvalidCouponValue, false},
		{"a value below half a cent is rejected", domain.Coupon{Code: "X", Type: domain.CouponTypeFixed, Value: 0.004}, domain.ErrInvalidCouponValue, false},
		{"a percentage below half a hundredth is rejected", domain.Coupon{Code: "X", Type: domain.CouponTypePercentage, Value: 0.004}, domain.ErrInvalidCouponValue, false},
		{"negative value is rejected", domain.Coupon{Code: "X", Type: domain.CouponTypeFixed, Value: -5}, domain.ErrInvalidCouponValue, false},
		{"percentage over 100 is rejected", domain.Coupon{Code: "X", Type: domain.CouponTypePercentage, Value: 150}, domain.ErrInvalidCouponValue, false},
		{"negative max redemptions are rejected", domain.Coupon{Code: "X", Type: domain.CouponTypeFixed, Value: 5, MaxRedemptions: -1}, nil, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := tt.coupon.Validate()
			switch {
			case tt.wantAnErr:
				if err == nil {
					t.Error("Validate() = nil, want an error")
				}
			case err != tt.wantErr:
				t.Errorf("Validate() = %v, want %v", err, tt.wantErr)
			}
		})
	}
}
