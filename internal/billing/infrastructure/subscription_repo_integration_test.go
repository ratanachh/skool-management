package infrastructure_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/ratanachh/skool-management/internal/billing/domain"
)

func TestPostgresBillingRepository_Subscriptions(t *testing.T) {
	repo := newTestRepository(t)
	ctx := context.Background()
	plan := createPlan(t, repo, "Starter", 99.5)

	subA := createSubscription(t, repo, tenantA, plan.ID, domain.SubscriptionStatusActive, day(10))
	subB := createSubscription(t, repo, tenantB, plan.ID, domain.SubscriptionStatusPastDue, day(-3))

	t.Run("a subscription round-trips with its plan joined in", func(t *testing.T) {
		grace := day(7)
		subA.CreditBalance, subA.FailedPaymentAttempts, subA.GracePeriodEndsAt = 12.34, 1, &grace
		if err := repo.UpdateSubscription(ctx, subA); err != nil {
			t.Fatal(err)
		}
		got, err := repo.GetSubscription(ctx, subA.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.TenantID != tenantA || got.PlanID != plan.ID || got.PlanName != "Starter" || got.Status != domain.SubscriptionStatusActive ||
			!sameCents(got.CreditBalance, 12.34) || got.FailedPaymentAttempts != 1 || got.GracePeriodEndsAt == nil || !got.GracePeriodEndsAt.Equal(grace) {
			t.Errorf("subscription = %+v", got)
		}
	})

	t.Run("the active subscription lookup is scoped to the tenant", func(t *testing.T) {
		gotA, err := repo.GetActiveSubscriptionByTenant(ctx, tenantA)
		if err != nil || gotA.ID != subA.ID {
			t.Errorf("tenant A = %+v, %v; want %s", gotA, err, subA.ID)
		}
		gotB, err := repo.GetActiveSubscriptionByTenant(ctx, tenantB)
		if err != nil || gotB.ID != subB.ID {
			t.Errorf("tenant B = %+v, %v; want %s", gotB, err, subB.ID)
		}
		if _, err := repo.GetActiveSubscriptionByTenant(ctx, "tenant-unknown"); !errors.Is(err, domain.ErrSubscriptionNotFound) {
			t.Errorf("unknown tenant = %v, want ErrSubscriptionNotFound", err)
		}
	})

	t.Run("a tenant cannot hold two live subscriptions", func(t *testing.T) {
		sub := &domain.TenantSubscription{ID: "dup-" + subA.ID, TenantID: tenantA, PlanID: plan.ID, BillingCycle: domain.BillingCycleMonthly, CurrentPeriodStart: day(0), CurrentPeriodEnd: day(30), Status: domain.SubscriptionStatusTrialing, CreatedAt: time.Now(), UpdatedAt: time.Now()}
		if err := repo.CreateSubscription(ctx, sub); err == nil {
			t.Error("second live subscription stored, want the unique-index violation")
		}
	})

	t.Run("lists filter by tenant and by status", func(t *testing.T) {
		tests := []struct {
			name, tenant, status string
			want                 []string
		}{
			{"tenant A sees only its own", tenantA, "", []string{subA.ID}},
			{"tenant B sees only its own", tenantB, "", []string{subB.ID}},
			{"status filter", "", string(domain.SubscriptionStatusPastDue), []string{subB.ID}},
			{"tenant and status that do not match", tenantA, string(domain.SubscriptionStatusPastDue), nil},
			{"no filter", "", "", []string{subA.ID, subB.ID}},
		}
		for _, tt := range tests {
			list, err := repo.ListSubscriptions(ctx, tt.tenant, tt.status)
			if err != nil {
				t.Fatal(err)
			}
			if !sameIDs(subscriptionIDs(list), tt.want) {
				t.Errorf("%s: ids = %v, want %v", tt.name, subscriptionIDs(list), tt.want)
			}
		}
	})

	t.Run("renewal picks ended trialing and active periods, cancel-at-period-end included", func(t *testing.T) {
		const tenantC, tenantD, tenantE = "tenant-c-billing-it", "tenant-d-billing-it", "tenant-e-billing-it"
		endedActive := createSubscription(t, repo, tenantC, plan.ID, domain.SubscriptionStatusActive, day(-1))
		endedTrial := createSubscription(t, repo, tenantD, plan.ID, domain.SubscriptionStatusTrialing, day(-2))
		endedTrial.CancelAtPeriodEnd = true
		if err := repo.UpdateSubscription(ctx, endedTrial); err != nil {
			t.Fatal(err)
		}
		createSubscription(t, repo, tenantE, plan.ID, domain.SubscriptionStatusCancelled, day(-5))

		due, err := repo.ListSubscriptionsDueForRenewal(ctx, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if !sameIDs(subscriptionIDs(due), []string{endedActive.ID, endedTrial.ID}) {
			t.Errorf("due = %v, want the ended ACTIVE and TRIALING ones only", subscriptionIDs(due))
		}

		pastDue, err := repo.ListPastDueSubscriptions(ctx, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if !sameIDs(subscriptionIDs(pastDue), []string{subB.ID}) {
			t.Errorf("past due = %v, want %s", subscriptionIDs(pastDue), subB.ID)
		}
	})

	t.Run("the price label shows cents only when needed, thousands separators and the subscription's own cycle", func(t *testing.T) {
		tests := []struct {
			name  string
			plan  domain.SubscriptionPlan
			cycle domain.BillingCycle
			want  string
		}{
			{"whole flat fee per month", domain.SubscriptionPlan{PricingModel: domain.PricingModelFlatFee, FlatPrice: 1199}, domain.BillingCycleMonthly, "$1,199 / mo"},
			{"flat fee with cents per year", domain.SubscriptionPlan{PricingModel: domain.PricingModelFlatFee, FlatPrice: 1199.5}, domain.BillingCycleYearly, "$1,199.50 / yr"},
			{"per-student price per year", domain.SubscriptionPlan{PricingModel: domain.PricingModelPerStudent, PricePerStudent: 0.35}, domain.BillingCycleYearly, "$0.35 / student / yr"},
			{"free plan per month", domain.SubscriptionPlan{PricingModel: domain.PricingModelFree}, domain.BillingCycleMonthly, "$0 / mo"},
		}
		for i, tt := range tests {
			now := time.Now().UTC().Truncate(time.Microsecond)
			plan := tt.plan
			plan.ID, plan.Name, plan.Tier, plan.BillingCycle = uuid.New().String(), "Label "+tt.name, domain.PlanTierCustom, domain.BillingCycleMonthly
			plan.Features, plan.IsActive, plan.CreatedAt, plan.UpdatedAt = []string{}, true, now, now
			if err := repo.CreatePlan(ctx, &plan); err != nil {
				t.Fatal(err)
			}
			sub := &domain.TenantSubscription{
				ID: uuid.New().String(), TenantID: fmt.Sprintf("tenant-label-%d", i), PlanID: plan.ID, BillingCycle: tt.cycle,
				CurrentPeriodStart: now, CurrentPeriodEnd: now.AddDate(1, 0, 0), Status: domain.SubscriptionStatusActive,
				CreatedAt: now, UpdatedAt: now,
			}
			if err := repo.CreateSubscription(ctx, sub); err != nil {
				t.Fatal(err)
			}
			got, err := repo.GetSubscription(ctx, sub.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.PriceFormatted != tt.want {
				t.Errorf("%s: PriceFormatted = %q, want %q", tt.name, got.PriceFormatted, tt.want)
			}
		}
	})

	t.Run("unknown subscriptions are not found", func(t *testing.T) {
		if _, err := repo.GetSubscription(ctx, "missing"); !errors.Is(err, domain.ErrSubscriptionNotFound) {
			t.Errorf("GetSubscription = %v", err)
		}
		if err := repo.UpdateSubscription(ctx, &domain.TenantSubscription{ID: "missing", PlanID: plan.ID, BillingCycle: domain.BillingCycleMonthly}); !errors.Is(err, domain.ErrSubscriptionNotFound) {
			t.Errorf("UpdateSubscription = %v", err)
		}
	})
}

func subscriptionIDs(list []*domain.TenantSubscription) []string {
	ids := make([]string, 0, len(list))
	for _, s := range list {
		ids = append(ids, s.ID)
	}
	return ids
}

// sameIDs reports whether got and want hold the same ids in any order.
func sameIDs(got []string, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	seen := make(map[string]int, len(want))
	for _, id := range want {
		seen[id]++
	}
	for _, id := range got {
		if seen[id] == 0 {
			return false
		}
		seen[id]--
	}
	return true
}
