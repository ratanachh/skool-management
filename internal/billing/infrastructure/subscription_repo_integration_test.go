package infrastructure_test

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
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

// updateSchoolJoinGolden rewrites testdata/subscription_school_join.golden from the current code.
var updateSchoolJoinGolden = flag.Bool("update-golden", false, "rewrite testdata/subscription_school_join.golden")

var goldenTimestamp = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})`)

// addSchool records a school's name and subdomain where the database keeps them: billing-service's
// schools read model, or, in tenant-service's database (develop, where the golden was recorded),
// the tenants table.
func addSchool(t *testing.T, pool *pgxpool.Pool, id string, name string, subdomain string) {
	t.Helper()
	ctx := context.Background()
	var readModel bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.schools') IS NOT NULL`).Scan(&readModel); err != nil {
		t.Fatal(err)
	}
	var err error
	if readModel {
		_, err = pool.Exec(ctx, `INSERT INTO schools (tenant_id, name, subdomain, source_event_at) VALUES ($1, $2, $3, NOW())`, id, name, subdomain)
	} else {
		_, err = pool.Exec(ctx, `INSERT INTO tenants (id, name, subdomain, email, trial_ends_at) VALUES ($1, $2, $3, $4, NOW())`, id, name, subdomain, "admin@"+subdomain+".edu")
	}
	if err != nil {
		t.Fatal(err)
	}
}

// Subscriptions answer with their school's name and subdomain, and without them for a school the
// database doesn't know, exactly as they did on develop when the query joined tenant-service's
// tenants table (testdata/subscription_school_join.golden, recorded there).
func TestPostgresBillingRepository_SubscriptionsAnswerTheirSchoolAsBefore(t *testing.T) {
	repo, pool := newTestRepositoryAndPool(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	plan := &domain.SubscriptionPlan{ID: "plan-golden", Name: "Golden", Tier: domain.PlanTierGrowth, PricingModel: domain.PricingModelFlatFee, FlatPrice: 1199, BillingCycle: domain.BillingCycleMonthly, Features: []string{}, IsActive: true, CreatedAt: at, UpdatedAt: at}
	if err := repo.CreatePlan(ctx, plan); err != nil {
		t.Fatal(err)
	}
	addSchool(t, pool, "school-known", "Greenwood Academy", "greenwood")
	for _, sub := range []*domain.TenantSubscription{
		{ID: "sub-known", TenantID: "school-known", PlanID: plan.ID, BillingCycle: domain.BillingCycleMonthly, CurrentPeriodStart: at.AddDate(0, -1, 0), CurrentPeriodEnd: at.AddDate(0, 0, -1), Status: domain.SubscriptionStatusActive, CreatedAt: at, UpdatedAt: at},
		{ID: "sub-unknown", TenantID: "school-not-yet-known", PlanID: plan.ID, BillingCycle: domain.BillingCycleMonthly, CurrentPeriodStart: at, CurrentPeriodEnd: at.AddDate(0, 1, 0), Status: domain.SubscriptionStatusPastDue, CreatedAt: at.Add(time.Hour), UpdatedAt: at},
	} {
		if err := repo.CreateSubscription(ctx, sub); err != nil {
			t.Fatal(err)
		}
	}

	var got strings.Builder
	record := func(name string, v any, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&got, "### %s\n%s\n\n", name, goldenTimestamp.ReplaceAllString(string(raw), "<time>"))
	}
	known, err := repo.GetSubscription(ctx, "sub-known")
	record("GetSubscription known school", known, err)
	unknown, err := repo.GetSubscription(ctx, "sub-unknown")
	record("GetSubscription unknown school", unknown, err)
	active, err := repo.GetActiveSubscriptionByTenant(ctx, "school-known")
	record("GetActiveSubscriptionByTenant", active, err)
	list, err := repo.ListSubscriptions(ctx, "", "")
	record("ListSubscriptions", list, err)
	due, err := repo.ListSubscriptionsDueForRenewal(ctx, at)
	record("ListSubscriptionsDueForRenewal", due, err)
	pastDue, err := repo.ListPastDueSubscriptions(ctx, at)
	record("ListPastDueSubscriptions", pastDue, err)

	golden := filepath.Join("testdata", "subscription_school_join.golden")
	if *updateSchoolJoinGolden {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, []byte(got.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read %s (recorded on develop with -update-golden): %v", golden, err)
	}
	if got.String() != string(want) {
		t.Errorf("subscription answers changed:\nwant:\n%s\ngot:\n%s", want, got.String())
	}
}
