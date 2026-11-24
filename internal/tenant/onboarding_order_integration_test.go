package tenant_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/internal/tenant/infrastructure"
	"github.com/ratanachh/skool-management/internal/tenant/service"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestOnboardingOrder_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	repo, err := infrastructure.NewPostgresTenantRepository(ctx, pool)
	if err != nil {
		t.Fatalf("NewPostgresTenantRepository: %v", err)
	}
	svc := service.NewTenantService(repo, repo, outbox.NewStore())
	register := func(t *testing.T, subdomain string) *domain.SchoolTenant {
		t.Helper()
		tenant, err := svc.RegisterTenant(ctx, service.RegisterTenantDTO{
			SchoolName: subdomain, Subdomain: subdomain, AdminEmail: "office@" + subdomain + ".edu", PlanTier: "growth_monthly",
		})
		if err != nil {
			t.Fatalf("RegisterTenant(%s): %v", subdomain, err)
		}
		return tenant
	}

	t.Run("FindByIDForUpdate reads the tenant and reports an unknown one", func(t *testing.T) {
		tenant := register(t, "lockread")
		err := repo.RunInTx(ctx, func(ctx context.Context, txRepo domain.TenantRepository, _ pgx.Tx) error {
			got, err := txRepo.FindByIDForUpdate(ctx, tenant.ID)
			if err != nil {
				return err
			}
			if got.ID != tenant.ID || got.OnboardingStep != domain.StepBrandingAndInfo || got.Status != tenant.Status {
				t.Errorf("FindByIDForUpdate = %+v", got)
			}
			if _, err := txRepo.FindByIDForUpdate(ctx, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, domain.ErrTenantNotFound) {
				t.Errorf("unknown tenant: err = %v, want ErrTenantNotFound", err)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("RunInTx: %v", err)
		}
	})

	t.Run("a skip is rejected and the stored row is unchanged", func(t *testing.T) {
		tenant := register(t, "skipper")
		if _, err := svc.CompleteOnboardingStep(ctx, tenant.ID, domain.StepCompleted); !errors.Is(err, domain.ErrOnboardingStepOutOfOrder) {
			t.Fatalf("err = %v, want ErrOnboardingStepOutOfOrder", err)
		}
		if _, err := svc.CompleteOnboardingStep(ctx, tenant.ID, domain.StepAcademicCalendar); err != nil {
			t.Fatalf("step 2: %v", err)
		}
		if _, err := svc.CompleteOnboardingStep(ctx, tenant.ID, domain.StepBrandingAndInfo); err != nil {
			t.Fatalf("re-save step 1: %v", err)
		}
		got, err := repo.FindByID(ctx, tenant.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.OnboardingStep != domain.StepAcademicCalendar || got.Status != domain.StatusTrial {
			t.Errorf("stored step %d status %s, want 2 TRIAL", got.OnboardingStep, got.Status)
		}
	})

	t.Run("a step waits for a concurrent lock holder and sees its committed step", func(t *testing.T) {
		tenant := register(t, "racer")
		locked := make(chan struct{})
		release := make(chan struct{})
		holder := make(chan error, 1)
		go func() {
			holder <- repo.RunInTx(ctx, func(ctx context.Context, txRepo domain.TenantRepository, _ pgx.Tx) error {
				current, err := txRepo.FindByIDForUpdate(ctx, tenant.ID)
				if err != nil {
					close(locked)
					return err
				}
				if err := current.AdvanceOnboarding(domain.StepAcademicCalendar); err != nil {
					close(locked)
					return err
				}
				if err := txRepo.Update(ctx, current); err != nil {
					close(locked)
					return err
				}
				close(locked)
				<-release
				return nil
			})
		}()
		<-locked

		// Step 3 is valid only after the holder's step 2 commits. Without the row lock the read
		// would see the committed step 1 and reject step 3 as a skip.
		result := make(chan error, 1)
		go func() {
			_, err := svc.CompleteOnboardingStep(ctx, tenant.ID, domain.StepClassesAndGrades)
			result <- err
		}()
		select {
		case err := <-result:
			t.Fatalf("CompleteOnboardingStep returned while the row was locked: %v", err)
		case <-time.After(300 * time.Millisecond):
		}
		close(release)
		if err := <-holder; err != nil {
			t.Fatalf("lock holder: %v", err)
		}
		if err := <-result; err != nil {
			t.Fatalf("CompleteOnboardingStep after the lock: %v", err)
		}
		got, err := repo.FindByID(ctx, tenant.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.OnboardingStep != domain.StepClassesAndGrades {
			t.Errorf("stored step = %d, want 3", got.OnboardingStep)
		}
	})

	t.Run("advancing tenant A does not affect tenant B", func(t *testing.T) {
		tenantA := register(t, "school-iso-a")
		tenantB := register(t, "school-iso-b")

		if _, err := svc.CompleteOnboardingStep(ctx, tenantA.ID, domain.StepAcademicCalendar); err != nil {
			t.Fatalf("CompleteOnboardingStep tenantA: %v", err)
		}

		gotA, err := repo.FindByID(ctx, tenantA.ID)
		if err != nil {
			t.Fatalf("FindByID tenantA: %v", err)
		}
		gotB, err := repo.FindByID(ctx, tenantB.ID)
		if err != nil {
			t.Fatalf("FindByID tenantB: %v", err)
		}

		if gotA.OnboardingStep != domain.StepAcademicCalendar {
			t.Errorf("tenantA step = %d, want 2", gotA.OnboardingStep)
		}
		if gotB.OnboardingStep != domain.StepBrandingAndInfo {
			t.Errorf("tenantB step = %d, want 1 (unchanged)", gotB.OnboardingStep)
		}
	})
}
