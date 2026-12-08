package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/internal/tenant/service"
)

type fakeSchoolDefaults struct {
	defaults service.NewSchoolDefaults
	err      error
}

func (f fakeSchoolDefaults) NewSchoolDefaults(context.Context) (*service.NewSchoolDefaults, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &f.defaults, nil
}

func TestRegisterTenant_StartsFromPlatformSettings(t *testing.T) {
	saved := service.NewSchoolDefaults{
		TrialDays: 7, PlanID: "starter", MaxStudents: 80, MaxTeachers: 9, MaxStorageMB: 1234,
		Regional: domain.TenantRegional{Currency: "KHR", Timezone: "Asia/Phnom_Penh", DefaultLanguage: "km"},
	}
	builtin := domain.TenantQuota{MaxStudents: 500, MaxTeachers: 50, MaxStorageMB: 10000}
	tests := []struct {
		name         string
		source       service.NewSchoolDefaultsSource
		dto          service.RegisterTenantDTO
		wantTrial    int
		wantPlan     string
		wantQuota    domain.TenantQuota
		wantCurrency string
	}{
		{name: "saved values", source: fakeSchoolDefaults{defaults: saved}, wantTrial: 7, wantPlan: domain.PlanStarterMonthly,
			wantQuota: domain.TenantQuota{MaxStudents: 80, MaxTeachers: 9, MaxStorageMB: 1234}, wantCurrency: "KHR"},
		{name: "a default plan is used only when none is chosen", source: fakeSchoolDefaults{defaults: service.NewSchoolDefaults{PlanID: "custom"}},
			wantTrial: 30, wantPlan: "custom", wantQuota: builtin, wantCurrency: "USD"},
		{name: "without plan limits a chosen plan keeps the default quota", source: fakeSchoolDefaults{defaults: saved}, dto: service.RegisterTenantDTO{PlanTier: "growth"}, wantTrial: 7, wantPlan: domain.PlanGrowthMonthly,
			wantQuota: domain.TenantQuota{MaxStudents: 80, MaxTeachers: 9, MaxStorageMB: 1234}, wantCurrency: "KHR"},
		{name: "limits in the registration win", source: fakeSchoolDefaults{defaults: saved}, dto: service.RegisterTenantDTO{MaxStudents: 42}, wantTrial: 7, wantPlan: domain.PlanStarterMonthly,
			wantQuota: domain.TenantQuota{MaxStudents: 42, MaxTeachers: 9, MaxStorageMB: 1234}, wantCurrency: "KHR"},
		{name: "a failed read doesn't stop registration", source: fakeSchoolDefaults{err: errors.New("down")}, wantTrial: 30, wantPlan: domain.PlanStarterMonthly, wantQuota: builtin, wantCurrency: "USD"},
		{name: "no source", wantTrial: 30, wantPlan: domain.PlanStarterMonthly, wantQuota: builtin, wantCurrency: "USD"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := newTenantServiceForTest(newMockTenantRepository())
			if tt.source != nil {
				svc.UseNewSchoolDefaults(tt.source)
			}
			dto := tt.dto
			dto.SchoolName, dto.Subdomain, dto.AdminEmail = "Defaults School", "defaults-school", "a@defaults.edu"
			before := time.Now()
			tenant, err := svc.RegisterTenant(context.Background(), dto)
			if err != nil {
				t.Fatal(err)
			}
			if tenant.PlanID != tt.wantPlan || tenant.Quota != tt.wantQuota {
				t.Errorf("plan = %q, quota = %+v, want %q, %+v", tenant.PlanID, tenant.Quota, tt.wantPlan, tt.wantQuota)
			}
			days := tenant.TrialEndsAt.Sub(before).Hours() / 24
			if days < float64(tt.wantTrial)-0.01 || days > float64(tt.wantTrial)+0.01 {
				t.Errorf("trial = %.2f days, want %d", days, tt.wantTrial)
			}
			fields, err := tenant.ConfigFields()
			if err != nil {
				t.Fatal(err)
			}
			reread := &domain.SchoolTenant{}
			if err := reread.ApplyConfigFields(fields); err != nil {
				t.Fatal(err)
			}
			if reread.Regional.Currency != tt.wantCurrency {
				t.Errorf("currency = %q, want %q", reread.Regional.Currency, tt.wantCurrency)
			}
		})
	}
}

func TestSyncInitialTenants_TrialFollowsPlatformSettings(t *testing.T) {
	ctx := context.Background()
	repo := newMockTenantRepository()
	svc := newTenantServiceForTest(repo)
	svc.UseNewSchoolDefaults(fakeSchoolDefaults{defaults: service.NewSchoolDefaults{TrialDays: 7}})
	seed := []byte(`[
		{"id": "no-date", "name": "No Date", "subdomain": "no-date", "status": "TRIAL"},
		{"id": "has-date", "name": "Has Date", "subdomain": "has-date", "status": "TRIAL", "trial_ends_at": "2040-01-02T00:00:00Z"}
	]`)
	before := time.Now()
	if err := svc.SyncInitialTenants(ctx, seed); err != nil {
		t.Fatal(err)
	}
	noDate, err := repo.FindBySubdomain(ctx, "no-date")
	if err != nil {
		t.Fatal(err)
	}
	if days := noDate.TrialEndsAt.Sub(before).Hours() / 24; days < 6.99 || days > 7.01 {
		t.Errorf("trial = %.2f days, want 7", days)
	}
	hasDate, err := repo.FindBySubdomain(ctx, "has-date")
	if err != nil {
		t.Fatal(err)
	}
	if hasDate.TrialEndsAt.Year() != 2040 {
		t.Errorf("a date in the seed must be kept: %v", hasDate.TrialEndsAt)
	}
}
