package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/billing/domain"
)

func TestTenantSubscription_CanTransitionTo(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		from domain.SubscriptionStatus
		to   domain.SubscriptionStatus
		want bool
	}{
		{"trialing to active", domain.SubscriptionStatusTrialing, domain.SubscriptionStatusActive, true},
		{"trialing to cancelled", domain.SubscriptionStatusTrialing, domain.SubscriptionStatusCancelled, true},
		{"trialing to suspended is invalid", domain.SubscriptionStatusTrialing, domain.SubscriptionStatusSuspended, false},
		{"active to past_due", domain.SubscriptionStatusActive, domain.SubscriptionStatusPastDue, true},
		{"active to suspended directly is invalid", domain.SubscriptionStatusActive, domain.SubscriptionStatusSuspended, false},
		{"past_due to active (payment resolved)", domain.SubscriptionStatusPastDue, domain.SubscriptionStatusActive, true},
		{"past_due to suspended (grace lapsed)", domain.SubscriptionStatusPastDue, domain.SubscriptionStatusSuspended, true},
		{"suspended to active (reactivated)", domain.SubscriptionStatusSuspended, domain.SubscriptionStatusActive, true},
		{"cancelled is terminal", domain.SubscriptionStatusCancelled, domain.SubscriptionStatusActive, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			sub := &domain.TenantSubscription{Status: tt.from}
			if got := sub.CanTransitionTo(tt.to); got != tt.want {
				t.Errorf("CanTransitionTo(%s -> %s) = %v, want %v", tt.from, tt.to, got, tt.want)
			}
		})
	}
}

func TestTenantSubscription_IsUsable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		status domain.SubscriptionStatus
		want   bool
	}{
		{domain.SubscriptionStatusTrialing, true},
		{domain.SubscriptionStatusActive, true},
		{domain.SubscriptionStatusPastDue, true}, // still usable during the grace period
		{domain.SubscriptionStatusSuspended, false},
		{domain.SubscriptionStatusCancelled, false},
	}
	for _, tt := range tests {
		sub := &domain.TenantSubscription{Status: tt.status}
		if got := sub.IsUsable(); got != tt.want {
			t.Errorf("IsUsable() for %s = %v, want %v", tt.status, got, tt.want)
		}
	}
}

func TestComputeProration(t *testing.T) {
	t.Parallel()

	periodStart := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	periodEnd := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC) // 30-day monthly period

	tests := []struct {
		name       string
		asOf       time.Time
		oldPrice   float64
		newPrice   float64
		wantNetPos bool // true = net charge, false = net credit
	}{
		{
			name:       "upgrade halfway through the period charges the price difference",
			asOf:       time.Date(2026, 9, 16, 0, 0, 0, 0, time.UTC), // 15 days remaining
			oldPrice:   100,
			newPrice:   200,
			wantNetPos: true,
		},
		{
			name:       "downgrade halfway through the period credits the price difference",
			asOf:       time.Date(2026, 9, 16, 0, 0, 0, 0, time.UTC),
			oldPrice:   200,
			newPrice:   100,
			wantNetPos: false,
		},
		{
			name:       "same price never charges or credits",
			asOf:       time.Date(2026, 9, 16, 0, 0, 0, 0, time.UTC),
			oldPrice:   150,
			newPrice:   150,
			wantNetPos: false, // net is exactly 0
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			result := domain.ComputeProration(domain.BillingCycleMonthly, periodStart, periodEnd, tt.oldPrice, tt.newPrice, tt.asOf)
			if tt.wantNetPos && result.NetAmount <= 0 {
				t.Errorf("expected a positive net charge, got %v", result.NetAmount)
			}
			if !tt.wantNetPos && result.NetAmount > 0 {
				t.Errorf("expected a non-positive net amount, got %v", result.NetAmount)
			}
		})
	}

	t.Run("remaining days are clamped to the cycle length even if asOf is before periodStart", func(t *testing.T) {
		t.Parallel()
		result := domain.ComputeProration(domain.BillingCycleMonthly, periodStart, periodEnd, 100, 200, periodStart.AddDate(0, 0, -5))
		if result.RemainingDays != 30 {
			t.Errorf("expected remaining days clamped to 30, got %d", result.RemainingDays)
		}
	})

	t.Run("remaining days floor at 0 once the period has fully elapsed", func(t *testing.T) {
		t.Parallel()
		result := domain.ComputeProration(domain.BillingCycleMonthly, periodStart, periodEnd, 100, 200, periodEnd.AddDate(0, 0, 5))
		if result.RemainingDays != 0 || result.NetAmount != 0 {
			t.Errorf("expected zero remaining days and net amount once elapsed, got days=%d net=%v", result.RemainingDays, result.NetAmount)
		}
	})
}

func TestComputeProrationIsExactToTheCent(t *testing.T) {
	t.Parallel()

	periodStart := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	periodEnd := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name       string
		cycle      domain.BillingCycle
		end        time.Time
		asOf       time.Time
		oldPrice   float64
		newPrice   float64
		wantCredit float64
		wantCharge float64
		wantNet    float64
	}{
		{
			name: "a third of a period rounds each side once to the cent", cycle: domain.BillingCycleMonthly, end: periodEnd,
			asOf: time.Date(2026, 9, 21, 0, 0, 0, 0, time.UTC), oldPrice: 100, newPrice: 300, // 10 of 30 days
			wantCredit: 33.33, wantCharge: 100, wantNet: 66.67,
		},
		{
			name: "half a cent rounds away from zero", cycle: domain.BillingCycleMonthly, end: periodEnd,
			asOf: time.Date(2026, 9, 16, 0, 0, 0, 0, time.UTC), oldPrice: 0.03, newPrice: 0.05, // 15 of 30 days
			wantCredit: 0.02, wantCharge: 0.03, wantNet: 0.01,
		},
		{
			name: "a downgrade credits an exact cent amount", cycle: domain.BillingCycleMonthly, end: periodEnd,
			asOf: time.Date(2026, 9, 24, 0, 0, 0, 0, time.UTC), oldPrice: 199.99, newPrice: 49.99, // 7 of 30 days
			wantCredit: 46.66, wantCharge: 11.66, wantNet: -35.00,
		},
		{
			name: "a yearly cycle prorates over 365 days", cycle: domain.BillingCycleYearly, end: time.Date(2027, 9, 1, 0, 0, 0, 0, time.UTC),
			asOf: time.Date(2027, 8, 2, 0, 0, 0, 0, time.UTC), oldPrice: 1199, newPrice: 2499, // 30 of 365 days
			wantCredit: 98.55, wantCharge: 205.40, wantNet: 106.85,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := domain.ComputeProration(tt.cycle, periodStart, tt.end, tt.oldPrice, tt.newPrice, tt.asOf)
			if got.CreditForOldPlan != tt.wantCredit || got.ChargeForNewPlan != tt.wantCharge || got.NetAmount != tt.wantNet {
				t.Errorf("ComputeProration() = credit %v, charge %v, net %v; want %v, %v, %v",
					got.CreditForOldPlan, got.ChargeForNewPlan, got.NetAmount, tt.wantCredit, tt.wantCharge, tt.wantNet)
			}
		})
	}
}

func TestSubscriptionPlan_ComputePriceIsExactToTheCent(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		plan     domain.SubscriptionPlan
		students int
		want     float64
	}{
		{"cent price per student times a count", domain.SubscriptionPlan{PricingModel: domain.PricingModelPerStudent, PricePerStudent: 0.35}, 3, 1.05},
		{"tenth of a dollar per student", domain.SubscriptionPlan{PricingModel: domain.PricingModelPerStudent, PricePerStudent: 0.1}, 3, 0.30},
		{"large count at a cent price", domain.SubscriptionPlan{PricingModel: domain.PricingModelPerStudent, PricePerStudent: 1.15}, 1000, 1150},
		{"flat fee keeps its cents", domain.SubscriptionPlan{PricingModel: domain.PricingModelFlatFee, FlatPrice: 1199.5}, 10, 1199.5},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.plan.ComputePrice(tt.students); got != tt.want {
				t.Errorf("ComputePrice(%d) = %v, want %v", tt.students, got, tt.want)
			}
		})
	}
}

func TestSubscriptionPlan_PriceLabel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		plan  domain.SubscriptionPlan
		cycle domain.BillingCycle
		want  string
	}{
		{"whole flat fee per month", domain.SubscriptionPlan{PricingModel: domain.PricingModelFlatFee, FlatPrice: 1199}, domain.BillingCycleMonthly, "$1,199 / mo"},
		{"flat fee with cents per month", domain.SubscriptionPlan{PricingModel: domain.PricingModelFlatFee, FlatPrice: 99.5}, domain.BillingCycleMonthly, "$99.50 / mo"},
		{"flat fee per year", domain.SubscriptionPlan{PricingModel: domain.PricingModelFlatFee, FlatPrice: 11990}, domain.BillingCycleYearly, "$11,990 / yr"},
		{"zero flat fee", domain.SubscriptionPlan{PricingModel: domain.PricingModelFlatFee}, domain.BillingCycleMonthly, "$0 / mo"},
		{"per-student cents per month", domain.SubscriptionPlan{PricingModel: domain.PricingModelPerStudent, PricePerStudent: 0.35}, domain.BillingCycleMonthly, "$0.35 / student / mo"},
		{"whole per-student price per year", domain.SubscriptionPlan{PricingModel: domain.PricingModelPerStudent, PricePerStudent: 2}, domain.BillingCycleYearly, "$2 / student / yr"},
		{"per-student plan ignores a stray flat price", domain.SubscriptionPlan{PricingModel: domain.PricingModelPerStudent, PricePerStudent: 1.5, FlatPrice: 500}, domain.BillingCycleMonthly, "$1.50 / student / mo"},
		{"free plan per year", domain.SubscriptionPlan{PricingModel: domain.PricingModelFree, FlatPrice: 10}, domain.BillingCycleYearly, "$0 / yr"},
		{"unknown cycle is quoted per month", domain.SubscriptionPlan{PricingModel: domain.PricingModelFlatFee, FlatPrice: 5}, "", "$5 / mo"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.plan.PriceLabel(tt.cycle); got != tt.want {
				t.Errorf("PriceLabel(%q) = %q, want %q", tt.cycle, got, tt.want)
			}
		})
	}
}

func TestSubscriptionPlan_ComputePrice(t *testing.T) {
	t.Parallel()

	perStudent := &domain.SubscriptionPlan{PricingModel: domain.PricingModelPerStudent, PricePerStudent: 5}
	if got := perStudent.ComputePrice(120); got != 600 {
		t.Errorf("expected per-student price of 600 for 120 students, got %v", got)
	}

	flat := &domain.SubscriptionPlan{PricingModel: domain.PricingModelFlatFee, FlatPrice: 999}
	if got := flat.ComputePrice(9999); got != 999 {
		t.Errorf("expected flat price of 999 regardless of student count, got %v", got)
	}

	free := &domain.SubscriptionPlan{PricingModel: domain.PricingModelFree, Tier: domain.PlanTierPublic}
	if got := free.ComputePrice(500); got != 0 {
		t.Errorf("expected free plan price of 0, got %v", got)
	}
}

func TestSubscriptionPlan_Validate(t *testing.T) {
	t.Parallel()

	t.Run("public school free plan validates successfully", func(t *testing.T) {
		t.Parallel()
		p := &domain.SubscriptionPlan{
			Name:         "Public School Free",
			Tier:         domain.PlanTierPublic,
			PricingModel: domain.PricingModelFree,
			BillingCycle: domain.BillingCycleMonthly,
		}
		if err := p.Validate(); err != nil {
			t.Errorf("expected free public plan to validate, got error: %v", err)
		}
		if p.FlatPrice != 0 || p.PricePerStudent != 0 {
			t.Errorf("expected 0 prices for free plan, got flat=%v, student=%v", p.FlatPrice, p.PricePerStudent)
		}
	})

	t.Run("public school subsidized flat fee plan validates", func(t *testing.T) {
		t.Parallel()
		p := &domain.SubscriptionPlan{
			Name:         "Public School Pro",
			Tier:         domain.PlanTierPublic,
			PricingModel: domain.PricingModelFlatFee,
			FlatPrice:    149,
			BillingCycle: domain.BillingCycleMonthly,
		}
		if err := p.Validate(); err != nil {
			t.Errorf("expected subsidized plan to validate, got error: %v", err)
		}
	})

	t.Run("negative price fails validation", func(t *testing.T) {
		t.Parallel()
		p := &domain.SubscriptionPlan{
			Name:         "Invalid Plan",
			PricingModel: domain.PricingModelFlatFee,
			FlatPrice:    -10,
		}
		if err := p.Validate(); err == nil {
			t.Error("expected error for negative flat price, got nil")
		}
	})
}

func TestSubscriptionPlan_ValidateRules(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		plan    domain.SubscriptionPlan
		wantErr error
		check   func(t *testing.T, p *domain.SubscriptionPlan)
	}{
		{
			name: "missing tier, pricing model, cycle and features get their defaults",
			plan: domain.SubscriptionPlan{Name: "Basic", FlatPrice: 50},
			check: func(t *testing.T, p *domain.SubscriptionPlan) {
				if p.Tier != domain.PlanTierCustom || p.PricingModel != domain.PricingModelFlatFee || p.BillingCycle != domain.BillingCycleMonthly {
					t.Errorf("defaults = tier %s, model %s, cycle %s; want CUSTOM, FLAT_FEE, MONTHLY", p.Tier, p.PricingModel, p.BillingCycle)
				}
				if p.Features == nil || len(p.Features) != 0 {
					t.Errorf("Features = %#v, want an empty non-nil slice", p.Features)
				}
			},
		},
		{
			name: "a free plan discards any price it was given",
			plan: domain.SubscriptionPlan{Name: "Community", PricingModel: domain.PricingModelFree, FlatPrice: 99, PricePerStudent: 3},
			check: func(t *testing.T, p *domain.SubscriptionPlan) {
				if p.FlatPrice != 0 || p.PricePerStudent != 0 {
					t.Errorf("prices = flat %v, per-student %v; want both 0", p.FlatPrice, p.PricePerStudent)
				}
			},
		},
		{name: "a per-student price below half a cent is rejected", plan: domain.SubscriptionPlan{Name: "Tiny", PricingModel: domain.PricingModelPerStudent, PricePerStudent: 0.004}, wantErr: domain.ErrInvalidPlanPrice},
		{name: "a yearly per-student plan with a fractional price is valid", plan: domain.SubscriptionPlan{Name: "Growth", PricingModel: domain.PricingModelPerStudent, PricePerStudent: 0.25, BillingCycle: domain.BillingCycleYearly}},
		{name: "a blank name is rejected", plan: domain.SubscriptionPlan{Name: "   ", FlatPrice: 10}, wantErr: domain.ErrInvalidPlan},
		{name: "an unknown pricing model is rejected", plan: domain.SubscriptionPlan{Name: "X", PricingModel: "PER_TEACHER"}, wantErr: domain.ErrInvalidPricingModel},
		{name: "an unknown billing cycle is rejected", plan: domain.SubscriptionPlan{Name: "X", FlatPrice: 10, BillingCycle: "WEEKLY"}, wantErr: domain.ErrInvalidBillingCycle},
		{name: "a per-student plan priced at zero is rejected", plan: domain.SubscriptionPlan{Name: "X", PricingModel: domain.PricingModelPerStudent}, wantErr: domain.ErrInvalidPlanPrice},
		{name: "a per-student plan with a negative price is rejected", plan: domain.SubscriptionPlan{Name: "X", PricingModel: domain.PricingModelPerStudent, PricePerStudent: -1}, wantErr: domain.ErrInvalidPlanPrice},
		{name: "a flat-fee plan with a negative price is rejected", plan: domain.SubscriptionPlan{Name: "X", PricingModel: domain.PricingModelFlatFee, FlatPrice: -0.01}, wantErr: domain.ErrInvalidPlanPrice},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := tt.plan
			err := p.Validate()
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Validate() = %v, want %v", err, tt.wantErr)
			}
			if tt.check != nil {
				tt.check(t, &p)
			}
		})
	}
}

func TestSubscriptionPlan_ComputePriceEdgeCases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		plan     domain.SubscriptionPlan
		students int
		want     float64
	}{
		{"per-student plan with no students costs nothing", domain.SubscriptionPlan{PricingModel: domain.PricingModelPerStudent, PricePerStudent: 5}, 0, 0},
		{"per-student plan with a fractional price", domain.SubscriptionPlan{PricingModel: domain.PricingModelPerStudent, PricePerStudent: 2.5}, 3, 7.5},
		{"free plan ignores a stored price", domain.SubscriptionPlan{PricingModel: domain.PricingModelFree, FlatPrice: 100, PricePerStudent: 5}, 40, 0},
		{"flat plan with no students still costs the flat price", domain.SubscriptionPlan{PricingModel: domain.PricingModelFlatFee, FlatPrice: 120, PricePerStudent: 5}, 0, 120},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.plan.ComputePrice(tt.students); got != tt.want {
				t.Errorf("ComputePrice(%d) = %v, want %v", tt.students, got, tt.want)
			}
		})
	}
}

func TestBillingCycle_DaysInCycle(t *testing.T) {
	t.Parallel()

	tests := []struct {
		cycle domain.BillingCycle
		want  int
	}{
		{domain.BillingCycleMonthly, 30},
		{domain.BillingCycleYearly, 365},
	}
	for _, tt := range tests {
		if got := tt.cycle.DaysInCycle(); got != tt.want {
			t.Errorf("%s.DaysInCycle() = %d, want %d", tt.cycle, got, tt.want)
		}
	}
}

func TestTenantSubscription_Validate(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	valid := func() *domain.TenantSubscription {
		return &domain.TenantSubscription{
			TenantID: "tenant-a", PlanID: "plan-a", BillingCycle: domain.BillingCycleMonthly,
			CurrentPeriodStart: start, CurrentPeriodEnd: start.AddDate(0, 1, 0),
		}
	}

	tests := []struct {
		name       string
		mutate     func(s *domain.TenantSubscription)
		wantErr    error
		wantAnyErr bool
		wantStatus domain.SubscriptionStatus
	}{
		{name: "a complete subscription defaults to TRIALING", mutate: func(*domain.TenantSubscription) {}, wantStatus: domain.SubscriptionStatusTrialing},
		{name: "an explicit status is kept", mutate: func(s *domain.TenantSubscription) { s.Status = domain.SubscriptionStatusActive }, wantStatus: domain.SubscriptionStatusActive},
		{name: "a blank tenant is rejected", mutate: func(s *domain.TenantSubscription) { s.TenantID = " " }, wantErr: domain.ErrInvalidSubscription},
		{name: "a blank plan is rejected", mutate: func(s *domain.TenantSubscription) { s.PlanID = "" }, wantErr: domain.ErrInvalidSubscription},
		{name: "an unknown billing cycle is rejected", mutate: func(s *domain.TenantSubscription) { s.BillingCycle = "DAILY" }, wantErr: domain.ErrInvalidBillingCycle},
		{name: "a period ending before it starts is rejected", mutate: func(s *domain.TenantSubscription) { s.CurrentPeriodEnd = start.Add(-time.Second) }, wantAnyErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := valid()
			tt.mutate(s)
			err := s.Validate()
			switch {
			case tt.wantErr != nil:
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("Validate() = %v, want %v", err, tt.wantErr)
				}
			case tt.wantAnyErr:
				if err == nil {
					t.Fatal("Validate() = nil, want an error")
				}
			default:
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				if s.Status != tt.wantStatus {
					t.Errorf("Status = %v, want %v", s.Status, tt.wantStatus)
				}
			}
		})
	}
}

func TestSubscriptionPlan_HasFeature(t *testing.T) {
	t.Parallel()
	plan := &domain.SubscriptionPlan{Features: []string{"academics.basic", "finance.invoicing"}}
	if !plan.HasFeature("finance.invoicing") {
		t.Error("expected HasFeature to find an entitled feature")
	}
	if plan.HasFeature("academics.advanced") {
		t.Error("expected HasFeature to reject a non-entitled feature")
	}
}
