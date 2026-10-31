package tenant_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/internal/tenant/infrastructure"
	"github.com/ratanachh/skool-management/internal/tenant/service"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestPostgresTenantIntegration_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	repo, err := infrastructure.NewPostgresTenantRepository(ctx, pool)
	if err != nil {
		t.Fatalf("Failed to initialize PostgresTenantRepository: %v", err)
	}
	cfg := &config.Config{}
	svc := service.NewTenantService(cfg, repo, repo, outbox.NewStore())

	// 1. Register a new tenant
	tenant, err := svc.RegisterTenant(ctx, service.RegisterTenantDTO{
		SchoolName: "Springfield High",
		Subdomain:  "springfield",
		AdminEmail: "principal@springfield.edu",
		PlanTier:   "growth_monthly",
	})
	if err != nil {
		t.Fatalf("RegisterTenant() failed on real postgres: %v", err)
	}

	if tenant.ID == "" || tenant.Subdomain != "springfield" {
		t.Errorf("Unexpected tenant created: %+v", tenant)
	}

	// 2. Duplicate Subdomain Rejection on real PostgreSQL Unique Index
	_, err = svc.RegisterTenant(ctx, service.RegisterTenantDTO{
		SchoolName: "Springfield Duplicate",
		Subdomain:  "springfield",
		AdminEmail: "other@springfield.edu",
	})
	if err == nil {
		t.Errorf("Expected duplicate subdomain rejection on real PostgreSQL, got nil")
	}

	// 3. Complete Onboarding Wizard Stages
	steps := []domain.OnboardingStep{
		domain.StepAcademicCalendar,
		domain.StepClassesAndGrades,
		domain.StepAdminCredentials,
		domain.StepCompleted,
	}

	for _, step := range steps {
		updated, err := svc.CompleteOnboardingStep(ctx, tenant.ID, step)
		if err != nil {
			t.Fatalf("CompleteOnboardingStep(%d) failed on real postgres: %v", step, err)
		}
		if updated.OnboardingStep != step {
			t.Errorf("Expected step %d, got %d", step, updated.OnboardingStep)
		}
		if step == domain.StepCompleted && updated.Status != domain.StatusActive {
			t.Errorf("Expected ACTIVE status upon wizard completion, got %s", updated.Status)
		}
	}

	// 4. Verify FindByID and ExistsBySubdomain
	found, err := repo.FindByID(ctx, tenant.ID)
	if err != nil || found == nil {
		t.Fatalf("FindByID failed on real postgres: %v", err)
	}
	if found.Name != "Springfield High" {
		t.Errorf("Expected school name Springfield High, got %s", found.Name)
	}

	exists, err := repo.ExistsBySubdomain(ctx, "springfield")
	if err != nil || !exists {
		t.Errorf("Expected ExistsBySubdomain to return true on real postgres")
	}

	// 5. Update Status Transitions
	suspended, err := svc.UpdateTenantStatus(ctx, tenant.ID, domain.StatusSuspended)
	if err != nil || suspended.Status != domain.StatusSuspended {
		t.Errorf("Expected status SUSPENDED on real postgres: %v", err)
	}
}

func TestPostgresTenantSettings_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	repo, err := infrastructure.NewPostgresTenantRepository(ctx, pool)
	if err != nil {
		t.Fatalf("Failed to initialize PostgresTenantRepository: %v", err)
	}
	svc := service.NewTenantService(&config.Config{}, repo, repo, outbox.NewStore())

	schoolA, err := svc.RegisterTenant(ctx, service.RegisterTenantDTO{SchoolName: "School A", Subdomain: "school-a", AdminEmail: "a@school.edu", PlanTier: "growth"})
	if err != nil {
		t.Fatalf("RegisterTenant(A) failed: %v", err)
	}
	schoolB, err := svc.RegisterTenant(ctx, service.RegisterTenantDTO{SchoolName: "School B", Subdomain: "school-b", AdminEmail: "b@school.edu"})
	if err != nil {
		t.Fatalf("RegisterTenant(B) failed: %v", err)
	}

	// Migration defaults come back for a school that never saved settings.
	if schoolA, err = svc.GetTenantByID(ctx, schoolA.ID); err != nil {
		t.Fatalf("GetTenantByID failed: %v", err)
	}
	if schoolA.Regional.DefaultLanguage != "en" || schoolA.Regional.Timezone != "UTC" || schoolA.Policies.RequireStaff2FA {
		t.Errorf("unexpected defaults: %+v %+v", schoolA.Regional, schoolA.Policies)
	}

	// A platform change made after this request read the row must survive the settings save.
	if _, err := svc.UpdateTenantStatus(ctx, schoolA.ID, domain.StatusSuspended); err != nil {
		t.Fatalf("UpdateTenantStatus failed: %v", err)
	}

	name, phone, color, zone, currency, enabled := "School A Renamed", "+855 12 000 000", "#112233", "Asia/Phnom_Penh", "KHR", true
	if _, err := svc.UpdateSettings(ctx, schoolA.ID, domain.TenantSettingsUpdate{
		Name: &name, Phone: &phone, PrimaryColor: &color, Timezone: &zone, Currency: &currency, RequireStaff2FA: &enabled,
	}); err != nil {
		t.Fatalf("UpdateSettings failed: %v", err)
	}

	got, err := svc.GetTenantByID(ctx, schoolA.ID)
	if err != nil {
		t.Fatalf("GetTenantByID failed: %v", err)
	}
	if got.Name != name || got.Phone != phone || got.Branding.PrimaryColor != color || got.Regional.Timezone != zone || got.Regional.Currency != currency || !got.Policies.RequireStaff2FA {
		t.Errorf("settings weren't persisted: %+v", got)
	}
	if got.Status != domain.StatusSuspended || got.PlanID != "growth" || got.Subdomain != "school-a" || got.Quota.MaxStudents != schoolA.Quota.MaxStudents {
		t.Errorf("platform fields changed by a settings save: %+v", got)
	}
	if got.Branding.AccentColor != schoolA.Branding.AccentColor {
		t.Errorf("partial update lost the accent color: %q", got.Branding.AccentColor)
	}

	// The other school is untouched.
	other, err := svc.GetTenantByID(ctx, schoolB.ID)
	if err != nil {
		t.Fatalf("GetTenantByID(B) failed: %v", err)
	}
	if other.Name != "School B" || other.Policies.RequireStaff2FA {
		t.Errorf("another school changed: %+v", other)
	}

	// A rejected change writes nothing.
	bad := "not-a-color"
	if _, err := svc.UpdateSettings(ctx, schoolA.ID, domain.TenantSettingsUpdate{Name: &bad, AccentColor: &bad}); !errors.Is(err, domain.ErrInvalidColor) {
		t.Fatalf("error = %v, want ErrInvalidColor", err)
	}
	if got, _ := svc.GetTenantByID(ctx, schoolA.ID); got.Name != name {
		t.Errorf("rejected change was written: %q", got.Name)
	}
}
