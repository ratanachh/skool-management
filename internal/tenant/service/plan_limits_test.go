package service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/internal/tenant/service"
)

// fakePlanLimits stands in for billing's subscription plans.
type fakePlanLimits struct {
	plans map[string]service.PlanLimits
	err   error
	asked []string
}

func (f *fakePlanLimits) PlanLimits(_ context.Context, planID string) (*service.PlanLimits, error) {
	f.asked = append(f.asked, planID)
	if f.err != nil {
		return nil, f.err
	}
	limits, ok := f.plans[planID]
	if !ok {
		return nil, domain.ErrUnknownPlan
	}
	return &limits, nil
}

func TestRegisterTenant_QuotaComesFromThePlan(t *testing.T) {
	plans := map[string]service.PlanLimits{
		domain.PlanStarterMonthly:    {MaxStudents: 300, MaxTeachers: 25, MaxStorageMB: 25600},
		domain.PlanGrowthMonthly:     {MaxStudents: 1000, MaxTeachers: 80, MaxStorageMB: 102400},
		domain.PlanEnterpriseMonthly: {}, // 0 = unlimited
	}
	defaults := service.NewSchoolDefaults{PlanID: "starter", MaxStudents: 80, MaxTeachers: 9, MaxStorageMB: 1234}
	defaultQuota := domain.TenantQuota{MaxStudents: 80, MaxTeachers: 9, MaxStorageMB: 1234}

	tests := []struct {
		name      string
		plans     *fakePlanLimits
		dto       service.RegisterTenantDTO
		wantPlan  string
		wantQuota domain.TenantQuota
		wantErr   error
	}{
		{
			name: "default plan's limits", plans: &fakePlanLimits{plans: plans},
			wantPlan: domain.PlanStarterMonthly, wantQuota: domain.TenantQuota{MaxStudents: 300, MaxTeachers: 25, MaxStorageMB: 25600},
		},
		{
			name: "chosen plan's limits, legacy tier name", plans: &fakePlanLimits{plans: plans}, dto: service.RegisterTenantDTO{PlanTier: "growth_monthly"},
			wantPlan: domain.PlanGrowthMonthly, wantQuota: domain.TenantQuota{MaxStudents: 1000, MaxTeachers: 80, MaxStorageMB: 102400},
		},
		{
			name: "unlimited plan stays unlimited", plans: &fakePlanLimits{plans: plans}, dto: service.RegisterTenantDTO{PlanTier: domain.PlanEnterpriseMonthly},
			wantPlan: domain.PlanEnterpriseMonthly, wantQuota: domain.TenantQuota{},
		},
		{
			name: "limits in the registration win over the plan's", plans: &fakePlanLimits{plans: plans},
			dto:      service.RegisterTenantDTO{PlanTier: "growth", MaxStudents: 42, MaxTeachers: 7},
			wantPlan: domain.PlanGrowthMonthly, wantQuota: domain.TenantQuota{MaxStudents: 42, MaxTeachers: 7, MaxStorageMB: 102400},
		},
		{
			name: "unknown plan is refused", plans: &fakePlanLimits{plans: plans}, dto: service.RegisterTenantDTO{PlanTier: "platinum"},
			wantErr: domain.ErrUnknownPlan,
		},
		{
			name: "plans that can't be read fall back to the default quota", plans: &fakePlanLimits{err: errors.New("db down")},
			dto:      service.RegisterTenantDTO{PlanTier: "growth"},
			wantPlan: domain.PlanGrowthMonthly, wantQuota: defaultQuota,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newMockTenantRepository()
			svc := newTenantServiceForTest(repo)
			svc.UseNewSchoolDefaults(fakeSchoolDefaults{defaults: defaults})
			svc.UsePlanLimits(tt.plans)
			dto := tt.dto
			dto.SchoolName, dto.Subdomain, dto.AdminEmail = "Plan School", "plan-school", "a@plan.edu"

			tenant, err := svc.RegisterTenant(context.Background(), dto)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				if exists, _ := repo.ExistsBySubdomain(context.Background(), "plan-school"); exists {
					t.Error("a school was saved despite the error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tenant.PlanID != tt.wantPlan || tenant.Quota != tt.wantQuota {
				t.Errorf("plan = %q, quota = %+v, want %q, %+v", tenant.PlanID, tenant.Quota, tt.wantPlan, tt.wantQuota)
			}
			if len(tt.plans.asked) != 1 || tt.plans.asked[0] != tt.wantPlan {
				t.Errorf("plan limits asked for %v, want just %q", tt.plans.asked, tt.wantPlan)
			}
		})
	}
}
