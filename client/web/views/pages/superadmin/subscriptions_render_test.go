package superadmin_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/views/components/navigation"
	"github.com/ratanachh/skool-management/client/web/views/pages/superadmin"
)

func TestSubscriptions_Render(t *testing.T) {
	user := navigation.NewSuperAdminUser("Super Admin", "en")
	now := time.Now()

	plans := []domain.SubscriptionPlan{
		{
			ID:              "plan-starter",
			Name:            "Starter Plan",
			Tier:            "STARTER",
			Description:     "Core academic module for small schools",
			FlatPrice:       499,
			BillingCycle:    "MONTHLY",
			MaxStudents:     300,
			MaxTeachers:     25,
			Features:        []string{"Academic", "Grading"},
			SubscriberCount: 5,
		},
		{
			ID:              "plan-growth",
			Name:            "Growth Plan",
			Tier:            "GROWTH",
			Description:     "Advanced portals and billing",
			FlatPrice:       1199,
			BillingCycle:    "MONTHLY",
			MaxStudents:     1000,
			MaxTeachers:     80,
			Features:        []string{"Portals", "Invoicing"},
			SubscriberCount: 8,
		},
		{
			ID:              "plan-public-free",
			Name:            "Public School Free",
			Tier:            "PUBLIC",
			Description:     "Core SIS for public schools",
			PricingModel:    "FREE",
			FlatPrice:       0,
			BillingCycle:    "MONTHLY",
			MaxStudents:     600,
			MaxTeachers:     40,
			Features:        []string{"SIS", "Attendance"},
			SubscriberCount: 12,
		},
		{
			ID:              "plan-public-pro",
			Name:            "Public School Pro",
			Tier:            "PUBLIC",
			Description:     "Subsidized public education tier",
			PricingModel:    "FLAT_FEE",
			FlatPrice:       149,
			BillingCycle:    "MONTHLY",
			MaxStudents:     2500,
			MaxTeachers:     150,
			Features:        []string{"SMS Alerts", "District Export"},
			SubscriberCount: 4,
		},
	}

	subs := []domain.TenantSubscription{
		{
			ID:                 "sub-1",
			TenantID:           "greenwood",
			SchoolName:         "Greenwood High",
			Subdomain:          "greenwood",
			PlanID:             "plan-growth",
			PlanName:           "Growth Plan",
			PlanTier:           "GROWTH",
			BillingCycle:       "MONTHLY",
			PriceFormatted:     "$1,199 / mo",
			CurrentPeriodStart: now.Add(-10 * 24 * time.Hour),
			CurrentPeriodEnd:   now.Add(20 * 24 * time.Hour),
			Status:             "ACTIVE",
		},
		{
			ID:                 "sub-2",
			TenantID:           "westlake",
			SchoolName:         "Westlake STEM",
			Subdomain:          "westlake",
			PlanID:             "plan-starter",
			PlanName:           "Starter Plan",
			PlanTier:           "STARTER",
			BillingCycle:       "MONTHLY",
			PriceFormatted:     "$499 / mo",
			CurrentPeriodStart: now.Add(-5 * 24 * time.Hour),
			CurrentPeriodEnd:   now.Add(9 * 24 * time.Hour),
			Status:             "TRIALING",
		},
		{
			ID:                 "sub-3",
			TenantID:           "angkorwat",
			SchoolName:         "Angkor Wat High",
			Subdomain:          "angkorwat",
			PlanID:             "plan-public-free",
			PlanName:           "Public School Free",
			PlanTier:           "PUBLIC",
			BillingCycle:       "MONTHLY",
			PriceFormatted:     "$0 / mo",
			CurrentPeriodStart: now.Add(-15 * 24 * time.Hour),
			CurrentPeriodEnd:   now.Add(15 * 24 * time.Hour),
			Status:             "ACTIVE",
		},
	}

	subsPage := domain.SubscriptionPage{
		Subscriptions: subs,
		Page:          1,
		PageSize:      10,
		Total:         2,
		TotalPages:    1,
	}

	stats := domain.SubscriptionStats{
		MRR:            "$14,888",
		MRRGrowth:      "+12.5% MoM",
		ARR:            "$178,656",
		ARRSubtext:     "Annualized run-rate",
		ActiveCount:    10,
		TrialingCount:  2,
		PastDueCount:   1,
		SuspendedCount: 0,
		TotalSchools:   13,
	}

	t.Run("Full Page Render", func(t *testing.T) {
		var buf bytes.Buffer
		err := superadmin.Subscriptions("en", stats, plans, subsPage, superadmin.LoadErrors{}, user).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render subscriptions full page: %v", err)
		}

		html := buf.String()
		expectedKeywords := []string{
			"SaaS Plans &amp; Billing",
			"$14,888",
			"$178,656",
			"Starter Plan",
			"Growth Plan",
			"Public School Free",
			"Public School Pro",
			"100% Free Public Tier",
			"Subsidized Public Option",
			"Greenwood High",
			"Westlake STEM",
			"Angkor Wat High",
			"subscriptions-table-container",
			"Change Subscription Plan",
		}
		for _, kw := range expectedKeywords {
			if !strings.Contains(html, kw) {
				t.Errorf("missing expected keyword %q in subscriptions render", kw)
			}
		}
	})

	t.Run("SubscriptionsTablePartial Render", func(t *testing.T) {
		var buf bytes.Buffer
		err := superadmin.SubscriptionsTablePartial("en", subsPage, plans, false).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render table partial: %v", err)
		}

		html := buf.String()
		if !strings.Contains(html, "Greenwood High") || !strings.Contains(html, "Westlake STEM") {
			t.Errorf("table partial missing school rows: %s", html)
		}
		if !strings.Contains(html, "Showing") || !strings.Contains(html, "schools") {
			t.Errorf("table partial missing pagination summary: %s", html)
		}
	})

	t.Run("Empty Subscriptions Page Render", func(t *testing.T) {
		emptyPage := domain.SubscriptionPage{
			Subscriptions: []domain.TenantSubscription{},
			Page:          1,
			PageSize:      10,
			Total:         0,
			TotalPages:    1,
		}

		var buf bytes.Buffer
		err := superadmin.SubscriptionsTablePartial("en", emptyPage, plans, false).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render empty subscriptions table partial: %v", err)
		}

		html := buf.String()
		if !strings.Contains(html, "No subscriptions yet") {
			t.Errorf("expected empty state message 'No subscriptions yet': %s", html)
		}
	})

	t.Run("SubscriptionsTablePartial Load Failed", func(t *testing.T) {
		var buf bytes.Buffer
		err := superadmin.SubscriptionsTablePartial("en", domain.SubscriptionPage{}, plans, true).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render table partial: %v", err)
		}

		html := buf.String()
		if !strings.Contains(html, `data-state="error"`) || !strings.Contains(html, "Something went wrong. Please try again.") {
			t.Errorf("expected error state in SubscriptionsTablePartial: %s", html)
		}
	})

	t.Run("Full Page Render with Load Errors", func(t *testing.T) {
		loadErrs := superadmin.LoadErrors{
			Stats: true,
			Plans: true,
			List:  true,
		}
		var buf bytes.Buffer
		err := superadmin.Subscriptions("en", stats, plans, subsPage, loadErrs, user).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render subscriptions with errors: %v", err)
		}

		html := buf.String()
		if !strings.Contains(html, "—") {
			t.Errorf("expected '—' for unavailable stats: %s", html)
		}
		if !strings.Contains(html, `data-state="error"`) {
			t.Errorf("expected data-state error in plans and table: %s", html)
		}
	})

	t.Run("Khmer (km) Full Page Render Localization", func(t *testing.T) {
		kmUser := navigation.NewSuperAdminUser("Super Admin", "km")
		var buf bytes.Buffer
		err := superadmin.Subscriptions("km", stats, plans, subsPage, superadmin.LoadErrors{}, kmUser).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render subscriptions full page in Khmer: %v", err)
		}

		html := buf.String()
		expectedKhmerKeywords := []string{
			"កញ្ចប់សេវា &amp; ការចេញវិក្កយបត្រ",
			"តារាងកញ្ចប់តម្លៃប្រព័ន្ធ",
			"សាលារដ្ឋ",
			"កញ្ចប់សាលារដ្ឋឥតគិតថ្លៃ ១០០%",
			"កញ្ចប់សាលារដ្ឋឧបត្ថម្ភធន",
			"ផ្លាស់ប្តូរកញ្ចប់សេវា",
			"ស្ថាប័ន &amp; ដែនរង",
			"កញ្ចប់បច្ចុប្បន្ន",
			"វដ្ត &amp; តម្លៃ",
			"ប្តូរកញ្ចប់សេវា",
		}
		for _, kw := range expectedKhmerKeywords {
			if !strings.Contains(html, kw) {
				t.Errorf("missing expected Khmer localized keyword %q in subscriptions render", kw)
			}
		}
	})
}
