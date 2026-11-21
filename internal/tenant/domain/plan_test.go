package domain_test

import (
	"testing"

	"github.com/ratanachh/skool-management/internal/tenant/domain"
)

func TestNormalizePlanID(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{in: "", want: ""},
		{in: "   ", want: ""},
		{in: "standard", want: domain.PlanStarterMonthly},
		{in: "starter", want: domain.PlanStarterMonthly},
		{in: "STARTER", want: domain.PlanStarterMonthly},
		{in: " starter_monthly ", want: domain.PlanStarterMonthly},
		{in: "growth", want: domain.PlanGrowthMonthly},
		{in: "growth_monthly", want: domain.PlanGrowthMonthly},
		{in: "professional", want: domain.PlanGrowthMonthly},
		{in: "enterprise", want: domain.PlanEnterpriseMonthly},
		{in: "enterprise_monthly", want: domain.PlanEnterpriseMonthly},
		{in: "plan-growth-monthly", want: domain.PlanGrowthMonthly},
		{in: "plan-public-free", want: "plan-public-free"},
		{in: " Plan-Public-Pro ", want: "plan-public-pro"},
	}
	for _, tt := range tests {
		if got := domain.NormalizePlanID(tt.in); got != tt.want {
			t.Errorf("NormalizePlanID(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
	if domain.DefaultPlanID != domain.PlanStarterMonthly {
		t.Errorf("DefaultPlanID = %q, want the starter plan", domain.DefaultPlanID)
	}
}
