package domain

import "strings"

// Plan IDs of the platform's subscription plans (subscription_plans.id, seeded by tenant migration
// 000010). A school's PlanID must name one of the plans in that table.
const (
	PlanStarterMonthly    = "plan-starter-monthly"
	PlanGrowthMonthly     = "plan-growth-monthly"
	PlanEnterpriseMonthly = "plan-enterprise-monthly"

	// DefaultPlanID is the plan a new school gets when neither its registration nor the platform
	// settings choose one.
	DefaultPlanID = PlanStarterMonthly
)

// legacyPlanIDs maps the tier names used before the plans had real IDs (the old tenants.plan_id
// default, registration tiers, platform settings) to the plan each now means.
var legacyPlanIDs = map[string]string{
	"standard":           PlanStarterMonthly,
	"starter":            PlanStarterMonthly,
	"starter_monthly":    PlanStarterMonthly,
	"growth":             PlanGrowthMonthly,
	"growth_monthly":     PlanGrowthMonthly,
	"professional":       PlanGrowthMonthly,
	"enterprise":         PlanEnterpriseMonthly,
	"enterprise_monthly": PlanEnterpriseMonthly,
}

// NormalizePlanID turns a plan as callers and settings may name it into a plan ID: legacy tier
// names become the real plan they mean, matched case-insensitively. Anything else, including a real
// plan ID, comes back trimmed and lower-cased; "" stays "".
func NormalizePlanID(plan string) string {
	clean := strings.ToLower(strings.TrimSpace(plan))
	if id, ok := legacyPlanIDs[clean]; ok {
		return id
	}
	return clean
}
