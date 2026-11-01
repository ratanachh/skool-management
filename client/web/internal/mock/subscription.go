package mock

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

var (
	subLock             sync.RWMutex
	mockPlansCatalog    []domain.SubscriptionPlan
	mockTenantSubsList  []domain.TenantSubscription
)

func init() {
	now := time.Now()

	mockPlansCatalog = []domain.SubscriptionPlan{
		{
			ID:              "plan-starter-monthly",
			Name:            "Starter Plan",
			Tier:            "STARTER",
			Description:     "Ideal for growing schools establishing their digital student records.",
			PricingModel:    "FLAT_FEE",
			FlatPrice:       499,
			BillingCycle:    "MONTHLY",
			Features:        []string{"Core Academic Module", "Attendance Tracking", "Gradebook & Report Cards", "Standard Email Support"},
			MaxStudents:     300,
			MaxTeachers:     25,
			MaxStorageMB:    25600,
			IsActive:        true,
			SubscriberCount: 3,
			CreatedAt:       now.Add(-180 * 24 * time.Hour),
		},
		{
			ID:              "plan-growth-monthly",
			Name:            "Growth Plan",
			Tier:            "GROWTH",
			Description:     "Full-featured platform for mid-sized institutions with parent engagement.",
			PricingModel:    "FLAT_FEE",
			FlatPrice:       1199,
			BillingCycle:    "MONTHLY",
			Features:        []string{"Parent & Student Portals", "Tuition Fee Invoicing", "Fee Collection & Receipts", "Priority Live Chat Support", "SMS Alerts"},
			MaxStudents:     1000,
			MaxTeachers:     80,
			MaxStorageMB:    102400,
			IsActive:        true,
			SubscriberCount: 4,
			CreatedAt:       now.Add(-180 * 24 * time.Hour),
		},
		{
			ID:              "plan-enterprise-monthly",
			Name:            "Enterprise Tier",
			Tier:            "ENTERPRISE",
			Description:     "Dedicated cluster deployment for multi-campus networks and large academies.",
			PricingModel:    "FLAT_FEE",
			FlatPrice:       2499,
			BillingCycle:    "MONTHLY",
			Features:        []string{"Unlimited Students & Staff", "Custom Domain & Whitelabel", "Multi-Campus Aggregation", "Dedicated DB Shard", "24/7 SLA Hotline"},
			MaxStudents:     0,
			MaxTeachers:     0,
			MaxStorageMB:    0,
			IsActive:        true,
			SubscriberCount: 1,
			CreatedAt:       now.Add(-180 * 24 * time.Hour),
		},
		{
			ID:              "plan-public-free",
			Name:            "Public School Free",
			Tier:            domain.PlanTierPublic,
			Description:     "Government & community sponsored 100% free plan for public K-12 schools.",
			PricingModel:    domain.PricingModelFree,
			FlatPrice:       0,
			BillingCycle:    "MONTHLY",
			Features:        []string{"Core SIS & Student Records", "Daily Attendance & Truancy Tracking", "MoEYS Curriculum Standard Grading", "Teacher Gradebook & Report Cards", "Community Forum Support"},
			MaxStudents:     600,
			MaxTeachers:     40,
			MaxStorageMB:    20480,
			IsActive:        true,
			SubscriberCount: 6,
			CreatedAt:       now.Add(-120 * 24 * time.Hour),
		},
		{
			ID:              "plan-public-pro",
			Name:            "Public School Pro",
			Tier:            domain.PlanTierPublic,
			Description:     "Subsidized institutional tier with automated parent notifications and district census reporting.",
			PricingModel:    domain.PricingModelFlatFee,
			FlatPrice:       149,
			BillingCycle:    "MONTHLY",
			Features:        []string{"Everything in Public School Free", "Parent SMS & Telegram Notifications", "Multi-Section Master Timetable", "Advanced GPA & Ranking Analytics", "District Ministry Data Export", "Priority Education Support"},
			MaxStudents:     2500,
			MaxTeachers:     150,
			MaxStorageMB:    102400,
			IsActive:        true,
			SubscriberCount: 3,
			CreatedAt:       now.Add(-120 * 24 * time.Hour),
		},
		{
			ID:              "plan-public-flex",
			Name:            "Public School Flex",
			Tier:            domain.PlanTierPublic,
			Description:     "Dynamic enrollment pricing for municipal school districts charged per active enrolled student.",
			PricingModel:    domain.PricingModelPerStudent,
			PricePerStudent: 0.35,
			FlatPrice:       0,
			BillingCycle:    "MONTHLY",
			Features:        []string{"Everything in Public School Free", "Dynamic Student Enrollment Quotas", "Automated Monthly Census Auditing", "District Multi-Campus Rollup", "Offline-First Sync Engine"},
			MaxStudents:     0,
			MaxTeachers:     0,
			MaxStorageMB:    204800,
			IsActive:        true,
			SubscriberCount: 2,
			CreatedAt:       now.Add(-120 * 24 * time.Hour),
		},
	}

	mockTenantSubsList = []domain.TenantSubscription{
		{
			ID:                    "sub-101",
			TenantID:              "greenwood",
			SchoolName:            "Greenwood High School",
			Subdomain:             "greenwood",
			PlanID:                "plan-growth-monthly",
			PlanName:              "Growth Plan",
			PlanTier:              "GROWTH",
			BillingCycle:          "MONTHLY",
			PriceFormatted:        "$1,199 / mo",
			CurrentPeriodStart:    now.Add(-15 * 24 * time.Hour),
			CurrentPeriodEnd:      now.Add(15 * 24 * time.Hour),
			Status:                "ACTIVE",
			CancelAtPeriodEnd:     false,
			FailedPaymentAttempts: 0,
			CreditBalance:         0,
			CreatedAt:             now.Add(-120 * 24 * time.Hour),
			UpdatedAt:             now.Add(-15 * 24 * time.Hour),
		},
		{
			ID:                    "sub-102",
			TenantID:              "oakridge",
			SchoolName:            "Oakridge International Academy",
			Subdomain:             "oakridge",
			PlanID:                "plan-starter-monthly",
			PlanName:              "Starter Plan",
			PlanTier:              "STARTER",
			BillingCycle:          "MONTHLY",
			PriceFormatted:        "$499 / mo",
			CurrentPeriodStart:    now.Add(-20 * 24 * time.Hour),
			CurrentPeriodEnd:      now.Add(10 * 24 * time.Hour),
			Status:                "ACTIVE",
			CancelAtPeriodEnd:     false,
			FailedPaymentAttempts: 0,
			CreditBalance:         0,
			CreatedAt:             now.Add(-90 * 24 * time.Hour),
			UpdatedAt:             now.Add(-20 * 24 * time.Hour),
		},
		{
			ID:                    "sub-103",
			TenantID:              "horizon",
			SchoolName:            "Horizon Global Institute",
			Subdomain:             "horizon",
			PlanID:                "plan-enterprise-monthly",
			PlanName:              "Enterprise Tier",
			PlanTier:              "ENTERPRISE",
			BillingCycle:          "MONTHLY",
			PriceFormatted:        "$2,499 / mo",
			CurrentPeriodStart:    now.Add(-5 * 24 * time.Hour),
			CurrentPeriodEnd:      now.Add(25 * 24 * time.Hour),
			Status:                "ACTIVE",
			CancelAtPeriodEnd:     false,
			FailedPaymentAttempts: 0,
			CreditBalance:         0,
			CreatedAt:             now.Add(-60 * 24 * time.Hour),
			UpdatedAt:             now.Add(-5 * 24 * time.Hour),
		},
		{
			ID:                    "sub-104",
			TenantID:              "westlake",
			SchoolName:            "Westlake STEM Academy",
			Subdomain:             "westlake",
			PlanID:                "plan-growth-monthly",
			PlanName:              "Growth Plan",
			PlanTier:              "GROWTH",
			BillingCycle:          "MONTHLY",
			PriceFormatted:        "$1,199 / mo",
			CurrentPeriodStart:    now.Add(-7 * 24 * time.Hour),
			CurrentPeriodEnd:      now.Add(7 * 24 * time.Hour),
			Status:                "TRIALING",
			CancelAtPeriodEnd:     false,
			FailedPaymentAttempts: 0,
			CreditBalance:         0,
			CreatedAt:             now.Add(-7 * 24 * time.Hour),
			UpdatedAt:             now.Add(-7 * 24 * time.Hour),
		},
		{
			ID:                    "sub-105",
			TenantID:              "stjude",
			SchoolName:            "St. Jude Heritage College",
			Subdomain:             "stjude",
			PlanID:                "plan-starter-monthly",
			PlanName:              "Starter Plan",
			PlanTier:              "STARTER",
			BillingCycle:          "MONTHLY",
			PriceFormatted:        "$499 / mo",
			CurrentPeriodStart:    now.Add(-32 * 24 * time.Hour),
			CurrentPeriodEnd:      now.Add(-2 * 24 * time.Hour),
			Status:                "PAST_DUE",
			CancelAtPeriodEnd:     false,
			FailedPaymentAttempts: 2,
			CreditBalance:         0,
			CreatedAt:             now.Add(-65 * 24 * time.Hour),
			UpdatedAt:             now.Add(-2 * 24 * time.Hour),
		},
		{
			ID:                    "sub-106",
			TenantID:              "summit",
			SchoolName:            "Summit International School",
			Subdomain:             "summit",
			PlanID:                "plan-growth-monthly",
			PlanName:              "Growth Plan",
			PlanTier:              "GROWTH",
			BillingCycle:          "MONTHLY",
			PriceFormatted:        "$1,199 / mo",
			CurrentPeriodStart:    now.Add(-45 * 24 * time.Hour),
			CurrentPeriodEnd:      now.Add(-15 * 24 * time.Hour),
			Status:                "SUSPENDED",
			CancelAtPeriodEnd:     true,
			FailedPaymentAttempts: 4,
			CreditBalance:         0,
			CreatedAt:             now.Add(-100 * 24 * time.Hour),
			UpdatedAt:             now.Add(-15 * 24 * time.Hour),
		},
		{
			ID:                    "sub-107",
			TenantID:              "beacon",
			SchoolName:            "Beacon Hill Montessori",
			Subdomain:             "beacon",
			PlanID:                "plan-starter-monthly",
			PlanName:              "Starter Plan",
			PlanTier:              "STARTER",
			BillingCycle:          "MONTHLY",
			PriceFormatted:        "$499 / mo",
			CurrentPeriodStart:    now.Add(-10 * 24 * time.Hour),
			CurrentPeriodEnd:      now.Add(20 * 24 * time.Hour),
			Status:                "ACTIVE",
			CancelAtPeriodEnd:     false,
			FailedPaymentAttempts: 0,
			CreditBalance:         0,
			CreatedAt:             now.Add(-40 * 24 * time.Hour),
			UpdatedAt:             now.Add(-10 * 24 * time.Hour),
		},
		{
			ID:                    "sub-108",
			TenantID:              "pinecrest",
			SchoolName:            "Pinecrest Preparatory",
			Subdomain:             "pinecrest",
			PlanID:                "plan-growth-monthly",
			PlanName:              "Growth Plan",
			PlanTier:              "GROWTH",
			BillingCycle:          "MONTHLY",
			PriceFormatted:        "$1,199 / mo",
			CurrentPeriodStart:    now.Add(-12 * 24 * time.Hour),
			CurrentPeriodEnd:      now.Add(18 * 24 * time.Hour),
			Status:                "ACTIVE",
			CancelAtPeriodEnd:     false,
			FailedPaymentAttempts: 0,
			CreditBalance:         0,
			CreatedAt:             now.Add(-80 * 24 * time.Hour),
			UpdatedAt:             now.Add(-12 * 24 * time.Hour),
		},
		{
			ID:                    "sub-109",
			TenantID:              "angkorwat",
			SchoolName:            "Angkor Wat Public High School",
			Subdomain:             "angkorwat",
			PlanID:                "plan-public-free",
			PlanName:              "Public School Free",
			PlanTier:              domain.PlanTierPublic,
			BillingCycle:          "MONTHLY",
			PriceFormatted:        "$0 / mo",
			CurrentPeriodStart:    now.Add(-10 * 24 * time.Hour),
			CurrentPeriodEnd:      now.Add(20 * 24 * time.Hour),
			Status:                "ACTIVE",
			CancelAtPeriodEnd:     false,
			FailedPaymentAttempts: 0,
			CreditBalance:         0,
			CreatedAt:             now.Add(-150 * 24 * time.Hour),
			UpdatedAt:             now.Add(-10 * 24 * time.Hour),
		},
		{
			ID:                    "sub-110",
			TenantID:              "ppmodel",
			SchoolName:            "Phnom Penh Model Public School",
			Subdomain:             "ppmodel",
			PlanID:                "plan-public-pro",
			PlanName:              "Public School Pro",
			PlanTier:              domain.PlanTierPublic,
			BillingCycle:          "MONTHLY",
			PriceFormatted:        "$149 / mo",
			CurrentPeriodStart:    now.Add(-8 * 24 * time.Hour),
			CurrentPeriodEnd:      now.Add(22 * 24 * time.Hour),
			Status:                "ACTIVE",
			CancelAtPeriodEnd:     false,
			FailedPaymentAttempts: 0,
			CreditBalance:         0,
			CreatedAt:             now.Add(-110 * 24 * time.Hour),
			UpdatedAt:             now.Add(-8 * 24 * time.Hour),
		},
		{
			ID:                    "sub-111",
			TenantID:              "battambang",
			SchoolName:            "Battambang Municipal High School",
			Subdomain:             "battambang",
			PlanID:                "plan-public-flex",
			PlanName:              "Public School Flex",
			PlanTier:              domain.PlanTierPublic,
			BillingCycle:          "MONTHLY",
			PriceFormatted:        "$0.35 / student / mo",
			CurrentPeriodStart:    now.Add(-5 * 24 * time.Hour),
			CurrentPeriodEnd:      now.Add(25 * 24 * time.Hour),
			Status:                "ACTIVE",
			CancelAtPeriodEnd:     false,
			FailedPaymentAttempts: 0,
			CreditBalance:         0,
			CreatedAt:             now.Add(-70 * 24 * time.Hour),
			UpdatedAt:             now.Add(-5 * 24 * time.Hour),
		},
	}
}

// GetMockSubscriptionPlans returns the available SaaS pricing tiers.
func GetMockSubscriptionPlans() []domain.SubscriptionPlan {
	subLock.RLock()
	defer subLock.RUnlock()
	plans := make([]domain.SubscriptionPlan, len(mockPlansCatalog))
	copy(plans, mockPlansCatalog)
	return plans
}

// GetMockTenantSubscriptions filters and paginates tenant subscriptions.
func GetMockTenantSubscriptions(filter domain.SubscriptionFilter) *domain.SubscriptionPage {
	subLock.RLock()
	defer subLock.RUnlock()

	var filtered []domain.TenantSubscription
	q := strings.ToLower(strings.TrimSpace(filter.Search))
	status := strings.ToUpper(strings.TrimSpace(filter.Status))
	planID := strings.TrimSpace(filter.PlanID)

	for _, s := range mockTenantSubsList {
		// Filter Status
		if status != "" && status != "ALL" {
			if strings.ToUpper(s.Status) != status {
				continue
			}
		}
		// Filter PlanID
		if planID != "" && planID != "all" {
			if !strings.EqualFold(s.PlanID, planID) {
				continue
			}
		}
		// Filter Search Query
		if q != "" {
			match := strings.Contains(strings.ToLower(s.SchoolName), q) ||
				strings.Contains(strings.ToLower(s.Subdomain), q) ||
				strings.Contains(strings.ToLower(s.PlanName), q) ||
				strings.Contains(strings.ToLower(s.TenantID), q)
			if !match {
				continue
			}
		}
		filtered = append(filtered, s)
	}

	page := filter.Page
	if page < 1 {
		page = 1
	}
	pageSize := filter.PageSize
	if pageSize < 1 {
		pageSize = 10
	}

	total := len(filtered)
	totalPages := (total + pageSize - 1) / pageSize
	if totalPages < 1 {
		totalPages = 1
	}

	start := (page - 1) * pageSize
	if start >= total {
		return &domain.SubscriptionPage{
			Subscriptions: []domain.TenantSubscription{},
			Page:          page,
			PageSize:      pageSize,
			Total:         total,
			TotalPages:    totalPages,
		}
	}

	end := start + pageSize
	if end > total {
		end = total
	}

	return &domain.SubscriptionPage{
		Subscriptions: filtered[start:end],
		Page:          page,
		PageSize:      pageSize,
		Total:         total,
		TotalPages:    totalPages,
	}
}

// GetMockSubscriptionStats computes MRR, ARR, and health indicators across subscriptions.
func GetMockSubscriptionStats() domain.SubscriptionStats {
	subLock.RLock()
	defer subLock.RUnlock()

	var totalMRR float64
	var active, trialing, pastDue, suspended int

	for _, s := range mockTenantSubsList {
		switch strings.ToUpper(s.Status) {
		case "ACTIVE":
			active++
			switch s.PlanTier {
			case "STARTER":
				totalMRR += 499
			case "GROWTH":
				totalMRR += 1199
			case "ENTERPRISE":
				totalMRR += 2499
			case "PUBLIC":
				if strings.Contains(s.PlanID, "pro") {
					totalMRR += 149
				} else if strings.Contains(s.PlanID, "flex") {
					totalMRR += 175 // ~500 students * $0.35
				}
				// Free contributes $0
			}
		case "TRIALING":
			trialing++
		case "PAST_DUE":
			pastDue++
		case "SUSPENDED":
			suspended++
		}
	}

	arr := totalMRR * 12

	return domain.SubscriptionStats{
		MRR:            fmt.Sprintf("$%s", formatPriceComma(int64(totalMRR))),
		MRRGrowth:      "+12.8% MoM growth",
		ARR:            fmt.Sprintf("$%s", formatPriceComma(int64(arr))),
		ARRSubtext:     "Based on 12-month run-rate",
		ActiveCount:    active,
		TrialingCount:  trialing,
		PastDueCount:   pastDue,
		SuspendedCount: suspended,
		TotalSchools:   len(mockTenantSubsList),
	}
}

// ChangeMockSubscriptionPlan updates a tenant's plan.
func ChangeMockSubscriptionPlan(subID string, newPlanID string) (*domain.TenantSubscription, error) {
	subLock.Lock()
	defer subLock.Unlock()

	var targetPlan *domain.SubscriptionPlan
	for i := range mockPlansCatalog {
		if mockPlansCatalog[i].ID == newPlanID {
			targetPlan = &mockPlansCatalog[i]
			break
		}
	}
	if targetPlan == nil {
		return nil, fmt.Errorf("plan not found: %s", newPlanID)
	}

	for i := range mockTenantSubsList {
		if mockTenantSubsList[i].ID == subID || mockTenantSubsList[i].TenantID == subID {
			mockTenantSubsList[i].PlanID = targetPlan.ID
			mockTenantSubsList[i].PlanName = targetPlan.Name
			mockTenantSubsList[i].PlanTier = targetPlan.Tier
			if targetPlan.FlatPrice > 0 {
				mockTenantSubsList[i].PriceFormatted = fmt.Sprintf("$%d / mo", int(targetPlan.FlatPrice))
			} else if targetPlan.PricePerStudent > 0 {
				mockTenantSubsList[i].PriceFormatted = fmt.Sprintf("$%.2f / student / mo", targetPlan.PricePerStudent)
			} else {
				mockTenantSubsList[i].PriceFormatted = "$0 / mo"
			}
			mockTenantSubsList[i].UpdatedAt = time.Now()
			updated := mockTenantSubsList[i]
			return &updated, nil
		}
	}
	return nil, fmt.Errorf("subscription not found: %s", subID)
}

// CancelMockSubscription marks a subscription as cancelled.
func CancelMockSubscription(subID string) error {
	subLock.Lock()
	defer subLock.Unlock()

	for i := range mockTenantSubsList {
		if mockTenantSubsList[i].ID == subID || mockTenantSubsList[i].TenantID == subID {
			mockTenantSubsList[i].Status = "CANCELLED"
			mockTenantSubsList[i].CancelAtPeriodEnd = true
			mockTenantSubsList[i].UpdatedAt = time.Now()
			return nil
		}
	}
	return fmt.Errorf("subscription not found: %s", subID)
}

func formatPriceComma(n int64) string {
	in := fmt.Sprintf("%d", n)
	out := make([]byte, len(in)+(len(in)-1)/3)
	for i, j, k := len(in)-1, len(out)-1, 0; i >= 0; i, j, k = i-1, j-1, k+1 {
		if k > 0 && k%3 == 0 {
			out[j] = ','
			j--
		}
		out[j] = in[i]
	}
	return string(out)
}

