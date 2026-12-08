package infrastructure_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/ratanachh/skool-management/internal/billing/domain"
)

func TestPostgresBillingRepository_Plans(t *testing.T) {
	repo := newTestRepository(t)
	ctx := context.Background()

	t.Run("a plan round-trips with its prices, quotas and features", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Microsecond)
		plan := &domain.SubscriptionPlan{
			ID: uuid.New().String(), Name: "Growth", Tier: domain.PlanTierGrowth, Description: "mid tier",
			PricingModel: domain.PricingModelPerStudent, PricePerStudent: 2.75, BillingCycle: domain.BillingCycleYearly,
			Features: []string{"academics.basic", "finance.invoicing"}, MaxStudents: 500, MaxTeachers: 40, MaxStorageMB: 10240,
			IsActive: true, CreatedAt: now, UpdatedAt: now,
		}
		if err := repo.CreatePlan(ctx, plan); err != nil {
			t.Fatalf("CreatePlan() = %v", err)
		}
		got, err := repo.GetPlan(ctx, plan.ID)
		if err != nil {
			t.Fatalf("GetPlan() = %v", err)
		}
		if got.Name != plan.Name || got.Tier != plan.Tier || got.Description != plan.Description || got.PricingModel != plan.PricingModel ||
			got.PricePerStudent != 2.75 || got.BillingCycle != plan.BillingCycle || got.MaxStudents != 500 || got.MaxTeachers != 40 ||
			got.MaxStorageMB != 10240 || !got.IsActive || !slices.Equal(got.Features, plan.Features) {
			t.Errorf("round trip = %+v, want %+v", got, plan)
		}
	})

	t.Run("prices are stored to the cent", func(t *testing.T) {
		plan := createPlan(t, repo, "Rounded", 19.999)
		got, err := repo.GetPlan(ctx, plan.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.FlatPrice != 20 {
			t.Errorf("FlatPrice = %v, want 20 (NUMERIC(12,2))", got.FlatPrice)
		}
	})

	t.Run("an update changes the stored plan and deactivation hides it from the active list", func(t *testing.T) {
		plan := createPlan(t, repo, "Starter", 100)
		plan.Name, plan.FlatPrice, plan.IsActive, plan.Features = "Starter v2", 120.5, false, []string{"x"}
		if err := repo.UpdatePlan(ctx, plan); err != nil {
			t.Fatalf("UpdatePlan() = %v", err)
		}
		got, _ := repo.GetPlan(ctx, plan.ID)
		if got.Name != "Starter v2" || got.FlatPrice != 120.5 || got.IsActive || !slices.Equal(got.Features, []string{"x"}) {
			t.Errorf("updated plan = %+v", got)
		}
		active, err := repo.ListPlans(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		all, _ := repo.ListPlans(ctx, false)
		inList := func(list []*domain.SubscriptionPlan) bool {
			return slices.ContainsFunc(list, func(p *domain.SubscriptionPlan) bool { return p.ID == plan.ID })
		}
		if inList(active) || !inList(all) {
			t.Errorf("deactivated plan in active list = %v, in full list = %v; want false, true", inList(active), inList(all))
		}
		for _, p := range active {
			if !p.IsActive {
				t.Errorf("inactive plan %s in the active list", p.ID)
			}
		}
		for i := 1; i < len(all); i++ {
			if all[i-1].FlatPrice > all[i].FlatPrice {
				t.Errorf("plans not ordered by flat price: %v before %v", all[i-1].FlatPrice, all[i].FlatPrice)
			}
		}
	})

	t.Run("an unknown plan is not found for get, update and delete", func(t *testing.T) {
		if _, err := repo.GetPlan(ctx, "missing"); !errors.Is(err, domain.ErrPlanNotFound) {
			t.Errorf("GetPlan = %v", err)
		}
		if err := repo.UpdatePlan(ctx, &domain.SubscriptionPlan{ID: "missing", Name: "x", Features: []string{}}); !errors.Is(err, domain.ErrPlanNotFound) {
			t.Errorf("UpdatePlan = %v", err)
		}
		if err := repo.DeletePlan(ctx, "missing"); !errors.Is(err, domain.ErrPlanNotFound) {
			t.Errorf("DeletePlan = %v", err)
		}
	})

	t.Run("a deleted plan is gone", func(t *testing.T) {
		plan := createPlan(t, repo, "Doomed", 5)
		if err := repo.DeletePlan(ctx, plan.ID); err != nil {
			t.Fatalf("DeletePlan() = %v", err)
		}
		if _, err := repo.GetPlan(ctx, plan.ID); !errors.Is(err, domain.ErrPlanNotFound) {
			t.Errorf("GetPlan after delete = %v", err)
		}
	})

	t.Run("a plan with subscribers cannot be deleted", func(t *testing.T) {
		plan := createPlan(t, repo, "In use", 5)
		createSubscription(t, repo, tenantB, plan.ID, domain.SubscriptionStatusCancelled, day(5))
		if err := repo.DeletePlan(ctx, plan.ID); err == nil {
			t.Error("DeletePlan() of a referenced plan = nil, want the foreign-key error")
		}
	})
}

func TestPostgresBillingRepository_Coupons(t *testing.T) {
	repo := newTestRepository(t)
	ctx := context.Background()

	newCoupon := func(code string, active bool) *domain.Coupon {
		now := time.Now().UTC().Truncate(time.Microsecond)
		expires := now.AddDate(0, 1, 0)
		return &domain.Coupon{ID: uuid.New().String(), Code: code, Description: "promo", Type: domain.CouponTypeFixed, Value: 12.5, ExpiresAt: &expires, MaxRedemptions: 3, IsActive: active, CreatedAt: now, UpdatedAt: now}
	}

	live := newCoupon("LIVE10", true)
	if err := repo.CreateCoupon(ctx, live); err != nil {
		t.Fatalf("CreateCoupon() = %v", err)
	}
	retired := newCoupon("OLD5", false)
	if err := repo.CreateCoupon(ctx, retired); err != nil {
		t.Fatalf("CreateCoupon() = %v", err)
	}

	t.Run("a coupon round-trips by id and by code", func(t *testing.T) {
		byID, err := repo.GetCoupon(ctx, live.ID)
		if err != nil {
			t.Fatal(err)
		}
		byCode, err := repo.GetCouponByCode(ctx, "LIVE10")
		if err != nil {
			t.Fatal(err)
		}
		if byID.ID != byCode.ID || byID.Value != 12.5 || byID.Type != domain.CouponTypeFixed || byID.MaxRedemptions != 3 || byID.ExpiresAt == nil || byID.Description != "promo" {
			t.Errorf("coupon = %+v", byID)
		}
	})

	t.Run("a duplicate code is refused", func(t *testing.T) {
		if err := repo.CreateCoupon(ctx, newCoupon("LIVE10", true)); err == nil {
			t.Error("CreateCoupon() with a duplicate code = nil, want the unique violation")
		}
	})

	t.Run("redemptions are counted one at a time", func(t *testing.T) {
		for range 2 {
			if err := repo.IncrementCouponRedemption(ctx, live.ID); err != nil {
				t.Fatal(err)
			}
		}
		got, _ := repo.GetCoupon(ctx, live.ID)
		if got.RedemptionCount != 2 {
			t.Errorf("RedemptionCount = %d, want 2", got.RedemptionCount)
		}
	})

	t.Run("listing honours the active filter", func(t *testing.T) {
		active, _ := repo.ListCoupons(ctx, true)
		all, _ := repo.ListCoupons(ctx, false)
		if len(active) != 1 || active[0].ID != live.ID || len(all) != 2 {
			t.Errorf("active = %d, all = %d; want 1 (LIVE10) and 2", len(active), len(all))
		}
	})

	t.Run("an update is stored", func(t *testing.T) {
		live.Value, live.IsActive, live.ExpiresAt = 15, false, nil
		if err := repo.UpdateCoupon(ctx, live); err != nil {
			t.Fatal(err)
		}
		got, _ := repo.GetCoupon(ctx, live.ID)
		if got.Value != 15 || got.IsActive || got.ExpiresAt != nil {
			t.Errorf("updated coupon = %+v", got)
		}
	})

	t.Run("unknown coupons are not found", func(t *testing.T) {
		if _, err := repo.GetCoupon(ctx, "missing"); !errors.Is(err, domain.ErrCouponNotFound) {
			t.Errorf("GetCoupon = %v", err)
		}
		if _, err := repo.GetCouponByCode(ctx, "NOPE"); !errors.Is(err, domain.ErrCouponNotFound) {
			t.Errorf("GetCouponByCode = %v", err)
		}
		if err := repo.UpdateCoupon(ctx, &domain.Coupon{ID: "missing"}); !errors.Is(err, domain.ErrCouponNotFound) {
			t.Errorf("UpdateCoupon = %v", err)
		}
		if err := repo.IncrementCouponRedemption(ctx, "missing"); !errors.Is(err, domain.ErrCouponNotFound) {
			t.Errorf("IncrementCouponRedemption = %v", err)
		}
		if err := repo.DeleteCoupon(ctx, "missing"); !errors.Is(err, domain.ErrCouponNotFound) {
			t.Errorf("DeleteCoupon = %v", err)
		}
	})

	t.Run("a deleted coupon is gone", func(t *testing.T) {
		if err := repo.DeleteCoupon(ctx, retired.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.GetCoupon(ctx, retired.ID); !errors.Is(err, domain.ErrCouponNotFound) {
			t.Errorf("GetCoupon after delete = %v", err)
		}
	})
}
