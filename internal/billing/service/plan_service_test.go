package service_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/billing/domain"
	billingService "github.com/ratanachh/skool-management/internal/billing/service"
)

func newTestPlanService(t *testing.T) (*billingService.PlanService, *mockBillingRepository, *mockOutboxAppender) {
	t.Helper()
	repo := newMockBillingRepository()
	outboxStore := &mockOutboxAppender{}
	return billingService.NewPlanService(repo, &mockBillingTxRunner{repo: repo}, outboxStore), repo, outboxStore
}

func TestPlanService_CreatePlan(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		dto       billingService.CreatePlanDTO
		wantErr   error
		wantPrice float64
	}{
		{name: "a flat-fee plan is stored active", dto: billingService.CreatePlanDTO{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 99.5, BillingCycle: domain.BillingCycleMonthly}, wantPrice: 99.5},
		{name: "a per-student plan is stored", dto: billingService.CreatePlanDTO{Name: "Growth", PricingModel: domain.PricingModelPerStudent, PricePerStudent: 2.75, BillingCycle: domain.BillingCycleYearly}, wantPrice: 0},
		{name: "a free plan is stored at zero", dto: billingService.CreatePlanDTO{Name: "Community", PricingModel: domain.PricingModelFree, FlatPrice: 40}, wantPrice: 0},
		{name: "a blank name is rejected", dto: billingService.CreatePlanDTO{Name: " ", FlatPrice: 10}, wantErr: domain.ErrInvalidPlan},
		{name: "a per-student plan without a price is rejected", dto: billingService.CreatePlanDTO{Name: "X", PricingModel: domain.PricingModelPerStudent}, wantErr: domain.ErrInvalidPlanPrice},
		{name: "a negative flat price is rejected", dto: billingService.CreatePlanDTO{Name: "X", PricingModel: domain.PricingModelFlatFee, FlatPrice: -1}, wantErr: domain.ErrInvalidPlanPrice},
		{name: "an unknown billing cycle is rejected", dto: billingService.CreatePlanDTO{Name: "X", FlatPrice: 10, BillingCycle: "WEEKLY"}, wantErr: domain.ErrInvalidBillingCycle},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			svc, repo, outboxStore := newTestPlanService(t)

			plan, err := svc.CreatePlan(context.Background(), tt.dto)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("CreatePlan() error = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				if stored, _ := repo.ListPlans(context.Background(), false); len(stored) != 0 {
					t.Errorf("a rejected plan was stored: %+v", stored)
				}
				if got := outboxStore.eventTypes(); len(got) != 0 {
					t.Errorf("a rejected plan emitted events %v", got)
				}
				return
			}
			if !plan.IsActive {
				t.Error("a new plan must start active")
			}
			if plan.FlatPrice != tt.wantPrice {
				t.Errorf("FlatPrice = %v, want %v", plan.FlatPrice, tt.wantPrice)
			}
			if tt.dto.PricingModel == domain.PricingModelPerStudent && plan.PricePerStudent != tt.dto.PricePerStudent {
				t.Errorf("PricePerStudent = %v, want %v", plan.PricePerStudent, tt.dto.PricePerStudent)
			}
			if _, err := repo.GetPlan(context.Background(), plan.ID); err != nil {
				t.Errorf("created plan is not stored: %v", err)
			}
			if got := outboxStore.eventTypes(); !slices.Equal(got, []string{domain.EventPlanCreated}) {
				t.Errorf("events = %v, want [%s]", got, domain.EventPlanCreated)
			}
		})
	}

	t.Run("the plan is not stored when its event cannot be written", func(t *testing.T) {
		t.Parallel()
		repo := newMockBillingRepository()
		svc := billingService.NewPlanService(repo, &mockBillingTxRunner{repo: repo}, failingOutboxAppender{})
		if _, err := svc.CreatePlan(context.Background(), billingService.CreatePlanDTO{Name: "Starter", FlatPrice: 10}); err == nil {
			t.Fatal("CreatePlan() = nil error, want the outbox failure")
		}
		if stored, _ := repo.ListPlans(context.Background(), false); len(stored) != 0 {
			t.Errorf("plan was stored despite the failed transaction: %+v", stored)
		}
	})
}

func TestPlanService_GetAndListPlans(t *testing.T) {
	t.Parallel()
	svc, repo, _ := newTestPlanService(t)
	ctx := context.Background()

	active := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Active", FlatPrice: 10})
	retired := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Retired", FlatPrice: 20})
	retired.IsActive = false
	if err := repo.UpdatePlan(ctx, retired); err != nil {
		t.Fatalf("failed to retire plan: %v", err)
	}

	t.Run("an existing plan is returned", func(t *testing.T) {
		got, err := svc.GetPlan(ctx, active.ID)
		if err != nil || got.Name != "Active" {
			t.Fatalf("GetPlan() = %+v, %v", got, err)
		}
	})
	t.Run("an unknown plan is not found", func(t *testing.T) {
		if _, err := svc.GetPlan(ctx, "missing"); !errors.Is(err, domain.ErrPlanNotFound) {
			t.Fatalf("GetPlan() error = %v, want ErrPlanNotFound", err)
		}
	})

	tests := []struct {
		name       string
		activeOnly bool
		want       int
	}{
		{"active only hides retired plans", true, 1},
		{"all plans include retired ones", false, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list, err := svc.ListPlans(ctx, tt.activeOnly)
			if err != nil || len(list) != tt.want {
				t.Fatalf("ListPlans(%v) = %d plans (err %v), want %d", tt.activeOnly, len(list), err, tt.want)
			}
		})
	}
}

func TestPlanService_UpdatePlan(t *testing.T) {
	t.Parallel()

	inactive := false
	tests := []struct {
		name          string
		id            string
		dto           billingService.UpdatePlanDTO
		wantErr       error
		wantActive    bool
		wantFlat      float64
		wantUnchanged bool
	}{
		{name: "new price and name are saved, active flag kept when omitted", dto: billingService.UpdatePlanDTO{Name: "Starter Plus", FlatPrice: 149.99}, wantActive: true, wantFlat: 149.99},
		{name: "the plan can be deactivated", dto: billingService.UpdatePlanDTO{Name: "Starter", FlatPrice: 100, IsActive: &inactive}, wantActive: false, wantFlat: 100},
		{name: "switching to per-student needs a price", dto: billingService.UpdatePlanDTO{Name: "Starter", PricingModel: domain.PricingModelPerStudent}, wantErr: domain.ErrInvalidPlanPrice, wantUnchanged: true},
		{name: "a blank name is rejected", dto: billingService.UpdatePlanDTO{Name: "", FlatPrice: 100}, wantErr: domain.ErrInvalidPlan, wantUnchanged: true},
		{name: "an unknown plan is not found", id: "missing", dto: billingService.UpdatePlanDTO{Name: "X", FlatPrice: 1}, wantErr: domain.ErrPlanNotFound, wantUnchanged: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			svc, repo, outboxStore := newTestPlanService(t)
			ctx := context.Background()
			plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", FlatPrice: 100})
			id := plan.ID
			if tt.id != "" {
				id = tt.id
			}

			got, err := svc.UpdatePlan(ctx, id, tt.dto)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("UpdatePlan() error = %v, want %v", err, tt.wantErr)
			}
			stored, _ := repo.GetPlan(ctx, plan.ID)
			if tt.wantUnchanged {
				if stored.Name != "Starter" || stored.FlatPrice != 100 || stored.PricingModel != domain.PricingModelFlatFee {
					t.Errorf("stored plan changed on a rejected update: %+v", stored)
				}
				if got := outboxStore.eventTypes(); len(got) != 0 {
					t.Errorf("a rejected update emitted events %v", got)
				}
				return
			}
			if got.FlatPrice != tt.wantFlat || stored.FlatPrice != tt.wantFlat {
				t.Errorf("FlatPrice returned %v, stored %v, want %v", got.FlatPrice, stored.FlatPrice, tt.wantFlat)
			}
			if stored.IsActive != tt.wantActive {
				t.Errorf("IsActive = %v, want %v", stored.IsActive, tt.wantActive)
			}
			if got := outboxStore.eventTypes(); !slices.Equal(got, []string{domain.EventPlanUpdated}) {
				t.Errorf("events = %v, want [%s]", got, domain.EventPlanUpdated)
			}
		})
	}
}

func TestPlanService_DeletePlan(t *testing.T) {
	t.Parallel()

	t.Run("an existing plan is removed and the deletion published", func(t *testing.T) {
		t.Parallel()
		svc, repo, outboxStore := newTestPlanService(t)
		plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", FlatPrice: 100})
		if err := svc.DeletePlan(context.Background(), plan.ID); err != nil {
			t.Fatalf("DeletePlan() = %v", err)
		}
		if _, err := repo.GetPlan(context.Background(), plan.ID); !errors.Is(err, domain.ErrPlanNotFound) {
			t.Errorf("plan still stored after delete (err %v)", err)
		}
		if got := outboxStore.eventTypes(); !slices.Equal(got, []string{domain.EventPlanDeleted}) {
			t.Errorf("events = %v, want [%s]", got, domain.EventPlanDeleted)
		}
	})

	t.Run("an unknown plan is not found and nothing is published", func(t *testing.T) {
		t.Parallel()
		svc, _, outboxStore := newTestPlanService(t)
		if err := svc.DeletePlan(context.Background(), "missing"); !errors.Is(err, domain.ErrPlanNotFound) {
			t.Fatalf("DeletePlan() = %v, want ErrPlanNotFound", err)
		}
		if got := outboxStore.eventTypes(); len(got) != 0 {
			t.Errorf("events = %v, want none", got)
		}
	})
}

func TestPlanService_Coupons(t *testing.T) {
	t.Parallel()

	createTests := []struct {
		name    string
		dto     billingService.CreateCouponDTO
		wantErr error
	}{
		{name: "a percentage coupon is stored with an upper-case code", dto: billingService.CreateCouponDTO{Code: "welcome20", Type: domain.CouponTypePercentage, Value: 20}},
		{name: "a fixed coupon with cents is stored", dto: billingService.CreateCouponDTO{Code: "FIVE", Type: domain.CouponTypeFixed, Value: 5.25}},
		{name: "a percentage above 100 is rejected", dto: billingService.CreateCouponDTO{Code: "TOO", Type: domain.CouponTypePercentage, Value: 100.01}, wantErr: domain.ErrInvalidCouponValue},
		{name: "a zero value is rejected", dto: billingService.CreateCouponDTO{Code: "ZERO", Type: domain.CouponTypeFixed, Value: 0}, wantErr: domain.ErrInvalidCouponValue},
		{name: "a negative value is rejected", dto: billingService.CreateCouponDTO{Code: "NEG", Type: domain.CouponTypeFixed, Value: -5}, wantErr: domain.ErrInvalidCouponValue},
		{name: "an unknown type is rejected", dto: billingService.CreateCouponDTO{Code: "BOGO", Type: "BOGO", Value: 1}, wantErr: domain.ErrInvalidCouponType},
	}
	for _, tt := range createTests {
		t.Run("create: "+tt.name, func(t *testing.T) {
			t.Parallel()
			svc, repo, outboxStore := newTestPlanService(t)
			coupon, err := svc.CreateCoupon(context.Background(), tt.dto)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("CreateCoupon() error = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				if list, _ := repo.ListCoupons(context.Background(), false); len(list) != 0 {
					t.Errorf("a rejected coupon was stored: %+v", list)
				}
				return
			}
			if !coupon.IsActive || coupon.Value != tt.dto.Value {
				t.Errorf("coupon = %+v, want active with value %v", coupon, tt.dto.Value)
			}
			if coupon.Code != strings.ToUpper(tt.dto.Code) {
				t.Errorf("Code = %q, want %q", coupon.Code, strings.ToUpper(tt.dto.Code))
			}
			byCode, err := svc.GetCouponByCode(context.Background(), coupon.Code)
			if err != nil || byCode.ID != coupon.ID {
				t.Errorf("GetCouponByCode(%q) = %+v, %v", coupon.Code, byCode, err)
			}
			if got := outboxStore.eventTypes(); !slices.Equal(got, []string{domain.EventCouponCreated}) {
				t.Errorf("events = %v, want [%s]", got, domain.EventCouponCreated)
			}
		})
	}

	t.Run("an unknown code is not found", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := newTestPlanService(t)
		if _, err := svc.GetCouponByCode(context.Background(), "NOPE"); !errors.Is(err, domain.ErrCouponNotFound) {
			t.Fatalf("GetCouponByCode() = %v, want ErrCouponNotFound", err)
		}
	})

	inactive := false
	updateTests := []struct {
		name       string
		missing    bool
		dto        billingService.UpdateCouponDTO
		wantErr    error
		wantValue  float64
		wantActive bool
	}{
		{name: "the value changes and the coupon stays active", dto: billingService.UpdateCouponDTO{Value: 15}, wantValue: 15, wantActive: true},
		{name: "the coupon can be deactivated", dto: billingService.UpdateCouponDTO{Value: 10, IsActive: &inactive}, wantValue: 10, wantActive: false},
		{name: "a percentage above 100 is rejected and nothing changes", dto: billingService.UpdateCouponDTO{Value: 150}, wantErr: domain.ErrInvalidCouponValue, wantValue: 10, wantActive: true},
		{name: "an unknown coupon is not found", missing: true, dto: billingService.UpdateCouponDTO{Value: 5}, wantErr: domain.ErrCouponNotFound, wantValue: 10, wantActive: true},
	}
	for _, tt := range updateTests {
		t.Run("update: "+tt.name, func(t *testing.T) {
			t.Parallel()
			svc, repo, _ := newTestPlanService(t)
			ctx := context.Background()
			coupon, err := svc.CreateCoupon(ctx, billingService.CreateCouponDTO{Code: "SAVE10", Type: domain.CouponTypePercentage, Value: 10})
			if err != nil {
				t.Fatalf("seed coupon: %v", err)
			}
			id := coupon.ID
			if tt.missing {
				id = "missing"
			}
			if _, err := svc.UpdateCoupon(ctx, id, tt.dto); !errors.Is(err, tt.wantErr) {
				t.Fatalf("UpdateCoupon() error = %v, want %v", err, tt.wantErr)
			}
			stored, _ := repo.GetCoupon(ctx, coupon.ID)
			if stored.Value != tt.wantValue || stored.IsActive != tt.wantActive {
				t.Errorf("stored coupon value %v active %v, want %v %v", stored.Value, stored.IsActive, tt.wantValue, tt.wantActive)
			}
			activeOnly, _ := svc.ListCoupons(ctx, true)
			if wantListed := tt.wantActive; (len(activeOnly) == 1) != wantListed {
				t.Errorf("ListCoupons(active only) = %d coupons, want listed=%v", len(activeOnly), wantListed)
			}
		})
	}

	t.Run("delete removes the coupon; deleting an unknown coupon is not found", func(t *testing.T) {
		t.Parallel()
		svc, repo, outboxStore := newTestPlanService(t)
		ctx := context.Background()
		coupon, err := svc.CreateCoupon(ctx, billingService.CreateCouponDTO{Code: "BYE", Type: domain.CouponTypeFixed, Value: 1})
		if err != nil {
			t.Fatalf("seed coupon: %v", err)
		}
		if err := svc.DeleteCoupon(ctx, coupon.ID); err != nil {
			t.Fatalf("DeleteCoupon() = %v", err)
		}
		if _, err := repo.GetCoupon(ctx, coupon.ID); !errors.Is(err, domain.ErrCouponNotFound) {
			t.Errorf("coupon still stored after delete (err %v)", err)
		}
		if err := svc.DeleteCoupon(ctx, coupon.ID); !errors.Is(err, domain.ErrCouponNotFound) {
			t.Errorf("second DeleteCoupon() = %v, want ErrCouponNotFound", err)
		}
		if got := outboxStore.eventTypes(); !slices.Equal(got, []string{domain.EventCouponCreated, domain.EventCouponDeleted}) {
			t.Errorf("events = %v", got)
		}
	})
}

// PlanLimits gives a joinable plan's quotas; a missing plan and an inactive one are both
// ErrPlanNotFound, so tenant-service refuses either as an unknown plan.
func TestPlanService_PlanLimits(t *testing.T) {
	t.Parallel()
	svc, repo, _ := newTestPlanService(t)
	ctx := context.Background()
	active := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 100, MaxStudents: 300, MaxTeachers: 25, MaxStorageMB: 25600})
	retired := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Old", PricingModel: domain.PricingModelFlatFee, FlatPrice: 10})
	retired.IsActive = false
	if err := repo.UpdatePlan(ctx, retired); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		planID  string
		want    *domain.PlanLimits
		wantErr error
	}{
		{name: "active plan", planID: active.ID, want: &domain.PlanLimits{MaxStudents: 300, MaxTeachers: 25, MaxStorageMB: 25600}},
		{name: "inactive plan", planID: retired.ID, wantErr: domain.ErrPlanNotFound},
		{name: "missing plan", planID: "plan-nope", wantErr: domain.ErrPlanNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := svc.PlanLimits(ctx, tt.planID)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("error = %v, want %v", err, tt.wantErr)
			}
			if tt.want != nil && *got != *tt.want {
				t.Errorf("limits = %+v, want %+v", *got, *tt.want)
			}
		})
	}
}
