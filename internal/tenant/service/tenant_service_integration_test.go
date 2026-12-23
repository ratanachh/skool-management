package service_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/internal/tenant/infrastructure"
	"github.com/ratanachh/skool-management/internal/tenant/service"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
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
	svc := service.NewTenantService(repo, repo, outbox.NewStore())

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
	svc := service.NewTenantService(repo, repo, outbox.NewStore())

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
	if _, err := svc.UpdateTenantStatus(ctx, schoolA.ID, domain.StatusActive); err != nil {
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
	if got.Status != domain.StatusActive || got.PlanID != domain.PlanGrowthMonthly || got.Subdomain != "school-a" || got.Quota.MaxStudents != schoolA.Quota.MaxStudents {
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

// newPostgresTenantService starts a database and a service on it.
func newPostgresTenantService(t *testing.T) (*infrastructure.PostgresTenantRepository, *service.TenantService, *pgxpool.Pool, func()) {
	t.Helper()
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	repo, err := infrastructure.NewPostgresTenantRepository(context.Background(), pool)
	if err != nil {
		cleanup()
		t.Fatal(err)
	}
	return repo, service.NewTenantService(repo, repo, outbox.NewStore()), pool, cleanup
}

// readHookRepository runs afterRead once, right after the first FindByID, so a test can slip a
// competing write between a read and the write based on it.
type readHookRepository struct {
	domain.TenantRepository
	once      sync.Once
	afterRead func()
}

func (r *readHookRepository) FindByID(ctx context.Context, id string) (*domain.SchoolTenant, error) {
	tenant, err := r.TenantRepository.FindByID(ctx, id)
	r.once.Do(r.afterRead)
	return tenant, err
}

// txStartHook runs beforeTx once, just before the first transaction begins: after anything the
// service read outside a transaction, before anything it reads inside one.
type txStartHook struct {
	service.TxRunner
	once     sync.Once
	beforeTx func()
}

func (h *txStartHook) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.TenantRepository, tx pgx.Tx) error) error {
	h.once.Do(h.beforeTx)
	return h.TxRunner.RunInTx(ctx, fn)
}

// A status change must not write back what it read before a concurrent rename or onboarding step.
// The competing writes land after any read the status change does outside its transaction and
// before its transaction starts, which is where a stale read would undo them.
func TestUpdateTenantStatus_KeepsAConcurrentSchoolChange(t *testing.T) {
	repo, svc, _, cleanup := newPostgresTenantService(t)
	defer cleanup()
	ctx := context.Background()
	school, err := svc.RegisterTenant(ctx, service.RegisterTenantDTO{SchoolName: "Original", Subdomain: "lost-update", AdminEmail: "a@lost.edu"})
	if err != nil {
		t.Fatal(err)
	}

	concurrentChange := func() {
		renamed := "Renamed while suspending"
		if _, err := svc.UpdateSettings(ctx, school.ID, domain.TenantSettingsUpdate{Name: &renamed}); err != nil {
			t.Errorf("UpdateSettings: %v", err)
		}
		if _, err := svc.CompleteOnboardingStep(ctx, school.ID, domain.StepAcademicCalendar); err != nil {
			t.Errorf("CompleteOnboardingStep: %v", err)
		}
	}
	var changed sync.Once
	change := func() { changed.Do(concurrentChange) }
	hookedRepo := &readHookRepository{TenantRepository: repo, afterRead: change}
	hookedTx := &txStartHook{TxRunner: repo, beforeTx: change}
	statusSvc := service.NewTenantService(hookedRepo, hookedTx, outbox.NewStore())
	updated, err := statusSvc.UpdateTenantStatus(ctx, school.ID, domain.StatusSuspended)
	if err != nil {
		t.Fatal(err)
	}

	got, err := repo.FindByID(ctx, school.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.StatusSuspended {
		t.Errorf("status = %s, want SUSPENDED", got.Status)
	}
	t.Run("name saved in between survives", func(t *testing.T) {
		if got.Name != "Renamed while suspending" {
			t.Errorf("name = %q, the concurrent rename was lost", got.Name)
		}
	})
	t.Run("onboarding step saved in between survives", func(t *testing.T) {
		if got.OnboardingStep != domain.StepAcademicCalendar {
			t.Errorf("onboarding step = %d, the concurrent step was lost", got.OnboardingStep)
		}
	})
	t.Run("the answer shows the school as stored", func(t *testing.T) {
		if updated.Name != got.Name || updated.OnboardingStep != got.OnboardingStep || updated.Status != got.Status {
			t.Errorf("answer = %q step %d %s, stored = %q step %d %s",
				updated.Name, updated.OnboardingStep, updated.Status, got.Name, got.OnboardingStep, got.Status)
		}
	})
}

// A super admin's status change is stored with its time, so on real Postgres a billing event dated
// before it, delivered after it, leaves the school as the admin set it; a later event still applies.
func TestUpdateTenantStatus_LateBillingEventCannotUndoIt(t *testing.T) {
	_, svc, pool, cleanup := newPostgresTenantService(t)
	defer cleanup()
	ctx := context.Background()
	school, err := svc.RegisterTenant(ctx, service.RegisterTenantDTO{SchoolName: "Late Event", Subdomain: "late-event", AdminEmail: "a@late.edu"})
	if err != nil {
		t.Fatal(err)
	}
	beforeChange := time.Now().Add(-time.Second)
	if _, err := svc.UpdateTenantStatus(ctx, school.ID, domain.StatusDeactivated); err != nil {
		t.Fatal(err)
	}
	var stamped *time.Time
	if err := pool.QueryRow(ctx, "SELECT billing_status_at FROM tenants WHERE id = $1", school.ID).Scan(&stamped); err != nil {
		t.Fatal(err)
	}
	if stamped == nil || !stamped.After(beforeChange) {
		t.Fatalf("billing_status_at = %v, want the time of the manual change (after %v)", stamped, beforeChange)
	}

	steps := []struct {
		name string
		at   time.Time
		want domain.TenantStatus
	}{
		{"an event dated before the change is ignored", beforeChange, domain.StatusDeactivated},
		{"an event dated after the change applies", time.Now().Add(time.Second), domain.StatusActive},
	}
	for _, step := range steps {
		if err := svc.HandleBillingEvent(ctx, billingEvent(t, domain.EventBillingSubscriptionCreated, school.ID, "", step.at)); err != nil {
			t.Fatalf("%s: HandleBillingEvent() = %v", step.name, err)
		}
		got, err := svc.GetTenantByID(ctx, school.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != step.want {
			t.Fatalf("%s: status = %s, want %s", step.name, got.Status, step.want)
		}
	}
}

// subdomainBarrier holds every availability check until parties callers are inside it, so all of
// them see the subdomain as free.
type subdomainBarrier struct {
	domain.TenantRepository
	arrived sync.WaitGroup
}

func (r *subdomainBarrier) ExistsBySubdomain(ctx context.Context, subdomain string) (bool, error) {
	exists, err := r.TenantRepository.ExistsBySubdomain(ctx, subdomain)
	r.arrived.Done()
	r.arrived.Wait()
	return exists, err
}

func TestRegisterTenant_SameSubdomainInParallel(t *testing.T) {
	repo, _, pool, cleanup := newPostgresTenantService(t)
	defer cleanup()
	ctx := context.Background()
	const parties = 2
	barrier := &subdomainBarrier{TenantRepository: repo}
	barrier.arrived.Add(parties)
	svc := service.NewTenantService(barrier, repo, outbox.NewStore())

	errs := make([]error, parties)
	var wg sync.WaitGroup
	for i := range parties {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = svc.RegisterTenant(ctx, service.RegisterTenantDTO{
				SchoolName: fmt.Sprintf("Racer %d", i), Subdomain: "race", AdminEmail: fmt.Sprintf("a%d@race.edu", i),
			})
		}(i)
	}
	wg.Wait()

	var loser error
	succeeded := 0
	for _, err := range errs {
		if err == nil {
			succeeded++
		} else {
			loser = err
		}
	}
	if succeeded != 1 {
		t.Fatalf("%d registrations succeeded, want exactly 1: %v", succeeded, errs)
	}
	var rows int
	if err := pool.QueryRow(ctx, "SELECT COUNT(*) FROM tenants WHERE subdomain = 'race'").Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("schools with the subdomain = %d (%v), want 1", rows, err)
	}
	t.Run("the losing registration is told the subdomain is taken", func(t *testing.T) {
		if !errors.Is(loser, domain.ErrSubdomainAlreadyTaken) {
			t.Errorf("err = %v, want ErrSubdomainAlreadyTaken", loser)
		}
	})
}

func TestUpdateSettings_ParallelSavesKeepEveryField(t *testing.T) {
	repo, svc, _, cleanup := newPostgresTenantService(t)
	defer cleanup()
	ctx := context.Background()
	school, err := svc.RegisterTenant(ctx, service.RegisterTenantDTO{SchoolName: "Parallel", Subdomain: "parallel", AdminEmail: "a@parallel.edu"})
	if err != nil {
		t.Fatal(err)
	}
	str := func(value string) *string { return &value }
	yes := true
	updates := []domain.TenantSettingsUpdate{
		{Name: str("Parallel School")},
		{Phone: str("+855 23 000")},
		{Address: str("Street 7")},
		{SchoolMotto: str("Learn")},
		{Currency: str("KHR")},
		{Timezone: str("Asia/Phnom_Penh")},
		{Country: str("KH")},
		{PrimaryColor: str("#111111")},
		{RequireStaff2FA: &yes},
	}
	var wg sync.WaitGroup
	for _, update := range updates {
		wg.Add(1)
		go func(update domain.TenantSettingsUpdate) {
			defer wg.Done()
			if _, err := svc.UpdateSettings(ctx, school.ID, update); err != nil {
				t.Errorf("UpdateSettings: %v", err)
			}
		}(update)
	}
	wg.Wait()

	got, err := repo.FindByID(ctx, school.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Parallel School" || got.Phone != "+855 23 000" || got.Address != "Street 7" || got.Branding.SchoolMotto != "Learn" ||
		got.Regional.Currency != "KHR" || got.Regional.Timezone != "Asia/Phnom_Penh" || got.Regional.Country != "KH" ||
		got.Branding.PrimaryColor != "#111111" || !got.Policies.RequireStaff2FA {
		t.Errorf("a parallel save was lost: %+v", got)
	}
}
