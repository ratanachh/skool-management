package tenant_test

import (
	"context"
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
