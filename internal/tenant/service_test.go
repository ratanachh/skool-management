package tenant_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/internal/tenant/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
)

// mockTxRunner runs fn directly against the wrapped mockTenantRepository with a nil pgx.Tx —
// the mock has no real transaction, and mockOutboxAppender below never dereferences the tx it's
// given, so this is safe for these in-memory unit tests.
type mockTxRunner struct {
	repo domain.TenantRepository
}

func (r *mockTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.TenantRepository, tx pgx.Tx) error) error {
	return fn(ctx, r.repo, nil)
}

// mockOutboxAppender records every event a service method appends.
type mockOutboxAppender struct {
	mu       sync.Mutex
	appended []eventbus.Event
}

func (o *mockOutboxAppender) Append(_ context.Context, _ pgx.Tx, evt eventbus.Event) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.appended = append(o.appended, evt)
	return nil
}

// newTenantServiceForTest wires a TenantService against an in-memory repo with no-frills
// tx/outbox mocks, for tests that only care about repository-visible side effects.
func newTenantServiceForTest(repo domain.TenantRepository) *service.TenantService {
	return service.NewTenantService(repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{})
}

// mockTenantRepository is a lightweight mock for unit testing
type mockTenantRepository struct {
	mu      sync.RWMutex
	tenants map[string]*domain.SchoolTenant
}

func newMockTenantRepository() *mockTenantRepository {
	r := &mockTenantRepository{tenants: make(map[string]*domain.SchoolTenant)}
	r.tenants["tenant-greenwood-uuid-001"] = &domain.SchoolTenant{
		ID:          "tenant-greenwood-uuid-001",
		Name:        "Greenwood International School",
		Subdomain:   "greenwood",
		Status:      domain.StatusActive,
		PlanID:      "growth_monthly",
		TrialEndsAt: time.Now().Add(30 * 24 * time.Hour),
	}
	return r
}

func (m *mockTenantRepository) Save(ctx context.Context, tenant *domain.SchoolTenant) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tenants[tenant.ID] = tenant
	return nil
}

func (m *mockTenantRepository) FindByID(ctx context.Context, id string) (*domain.SchoolTenant, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, exists := m.tenants[id]
	if !exists {
		return nil, domain.ErrTenantNotFound
	}
	return t, nil
}

func (m *mockTenantRepository) FindByIDForUpdate(ctx context.Context, id string) (*domain.SchoolTenant, error) {
	return m.FindByID(ctx, id)
}

func (m *mockTenantRepository) UpdateSettings(ctx context.Context, tenant *domain.SchoolTenant) error {
	return m.Update(ctx, tenant)
}

func (m *mockTenantRepository) FindBySubdomain(ctx context.Context, subdomain string) (*domain.SchoolTenant, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	subdomain = strings.ToLower(subdomain)
	for _, t := range m.tenants {
		if t.Subdomain == subdomain {
			return t, nil
		}
	}
	return nil, domain.ErrTenantNotFound
}

func (m *mockTenantRepository) List(ctx context.Context, status domain.TenantStatus, offset, limit int) ([]*domain.SchoolTenant, int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.SchoolTenant
	for _, t := range m.tenants {
		if status == "" || t.Status == status {
			list = append(list, t)
		}
	}
	return list, int64(len(list)), nil
}

func (m *mockTenantRepository) Update(ctx context.Context, tenant *domain.SchoolTenant) error {
	return m.Save(ctx, tenant)
}

func (m *mockTenantRepository) Delete(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.tenants, id)
	return nil
}

func (m *mockTenantRepository) ExistsBySubdomain(ctx context.Context, subdomain string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	subdomain = strings.ToLower(subdomain)
	for _, t := range m.tenants {
		if t.Subdomain == subdomain {
			return true, nil
		}
	}
	return false, nil
}

func TestTenantRegistration(t *testing.T) {
	repo := newMockTenantRepository()
	svc := newTenantServiceForTest(repo)
	ctx := context.Background()

	tests := []struct {
		name      string
		dto       service.RegisterTenantDTO
		wantErr   bool
		errTarget error
	}{
		{
			name: "successful tenant registration with valid subdomain",
			dto: service.RegisterTenantDTO{
				SchoolName:   "Springfield High",
				Subdomain:    "springfield",
				AdminEmail:   "admin@springfield.edu",
				ContactPhone: "+1-555-0101",
				PlanTier:     "STARTER",
			},
			wantErr: false,
		},
		{
			name: "duplicate subdomain rejection",
			dto: service.RegisterTenantDTO{
				SchoolName: "Greenwood Duplicate",
				Subdomain:  "greenwood",
				AdminEmail: "duplicate@greenwood.edu",
			},
			wantErr:   true,
			errTarget: domain.ErrSubdomainAlreadyTaken,
		},
		{
			name: "invalid subdomain format with special characters",
			dto: service.RegisterTenantDTO{
				SchoolName: "Invalid School",
				Subdomain:  "invalid_subdomain!",
				AdminEmail: "admin@invalid.edu",
			},
			wantErr:   true,
			errTarget: domain.ErrInvalidSubdomain,
		},
		{
			name: "successful tenant registration with complete custom quotas",
			dto: service.RegisterTenantDTO{
				SchoolName:   "Starlight High School",
				Subdomain:    "starlight",
				AdminEmail:   "principal@starlight.edu",
				ContactPhone: "+1-555-0199",
				PlanTier:     "STARTER",
				MaxStudents:  500,
				MaxTeachers:  50,
			},
			wantErr: false,
		},
		{
			name: "missing school name validation",
			dto: service.RegisterTenantDTO{
				SchoolName: "",
				Subdomain:  "noname",
				AdminEmail: "admin@noname.edu",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tenant, err := svc.RegisterTenant(ctx, tt.dto)
			if (err != nil) != tt.wantErr {
				t.Fatalf("RegisterTenant() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && tenant != nil {
				if tenant.Status != domain.StatusTrial {
					t.Errorf("Expected initial status TRIAL, got %s", tenant.Status)
				}
				if tenant.Quota.MaxStudents != 500 {
					t.Errorf("Expected default quota 500 students, got %d", tenant.Quota.MaxStudents)
				}
			}
		})
	}
}

func TestTenantStatusTransitions(t *testing.T) {
	repo := newMockTenantRepository()
	svc := newTenantServiceForTest(repo)
	ctx := context.Background()

	tenantID := "tenant-greenwood-uuid-001"

	tests := []struct {
		name       string
		nextStatus domain.TenantStatus
		wantErr    bool
	}{
		{
			name:       "valid transition from ACTIVE to SUSPENDED",
			nextStatus: domain.StatusSuspended,
			wantErr:    false,
		},
		{
			name:       "valid transition from SUSPENDED to ACTIVE",
			nextStatus: domain.StatusActive,
			wantErr:    false,
		},
		{
			name:       "valid transition from ACTIVE to DEACTIVATED",
			nextStatus: domain.StatusDeactivated,
			wantErr:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			updated, err := svc.UpdateTenantStatus(ctx, tenantID, tt.nextStatus)
			if (err != nil) != tt.wantErr {
				t.Fatalf("UpdateTenantStatus() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && updated.Status != tt.nextStatus {
				t.Errorf("Expected status %s, got %s", tt.nextStatus, updated.Status)
			}
		})
	}
}

func TestStudentQuotaEnforcement(t *testing.T) {
	tenant := &domain.SchoolTenant{
		Quota: domain.TenantQuota{
			MaxStudents: 500,
		},
	}

	tests := []struct {
		name          string
		currentCount  int
		expectedError bool
	}{
		{"under limit", 499, false},
		{"at exact limit", 500, true},
		{"over limit", 501, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tenant.CheckStudentQuota(tt.currentCount)
			if (err != nil) != tt.expectedError {
				t.Errorf("CheckStudentQuota(%d) error = %v, expectedError %v", tt.currentCount, err, tt.expectedError)
			}
		})
	}
}

func TestOnboardingWizardFlow(t *testing.T) {
	repo := newMockTenantRepository()
	svc := newTenantServiceForTest(repo)
	ctx := context.Background()

	tenant, err := svc.RegisterTenant(ctx, service.RegisterTenantDTO{
		SchoolName: "Horizon Academy",
		Subdomain:  "horizon",
		AdminEmail: "principal@horizon.edu",
		PlanTier:   "growth_monthly",
	})
	if err != nil {
		t.Fatalf("RegisterTenant() failed: %v", err)
	}

	if tenant.OnboardingStep != domain.StepBrandingAndInfo {
		t.Errorf("Expected initial step StepBrandingAndInfo, got %d", tenant.OnboardingStep)
	}

	// Progress through steps
	steps := []domain.OnboardingStep{
		domain.StepAcademicCalendar,
		domain.StepClassesAndGrades,
		domain.StepAdminCredentials,
		domain.StepCompleted,
	}

	for _, step := range steps {
		updated, err := svc.CompleteOnboardingStep(ctx, tenant.ID, step)
		if err != nil {
			t.Fatalf("CompleteOnboardingStep(%d) failed: %v", step, err)
		}
		if updated.OnboardingStep != step {
			t.Errorf("Expected onboarding step %d, got %d", step, updated.OnboardingStep)
		}
		if step == domain.StepCompleted && updated.Status != domain.StatusActive {
			t.Errorf("Expected tenant status ACTIVE upon wizard completion, got %s", updated.Status)
		}
	}

	// Unhappy Flow: Rejection of invalid onboarding steps (e.g. 6, 0, -1, 99)
	invalidSteps := []domain.OnboardingStep{0, 6, 7, -1, 99}
	for _, inv := range invalidSteps {
		_, err := svc.CompleteOnboardingStep(ctx, tenant.ID, inv)
		if !errors.Is(err, domain.ErrInvalidOnboardingStep) {
			t.Errorf("Expected ErrInvalidOnboardingStep for step %d, got %v", inv, err)
		}
	}
}

func TestSyncInitialTenantsFromJSON(t *testing.T) {
	repo := &mockTenantRepository{tenants: make(map[string]*domain.SchoolTenant)}
	svc := newTenantServiceForTest(repo)
	ctx := context.Background()

	sampleJSON := []byte(`[
		{
			"id": "tenant-greenwood-uuid-001",
			"name": "Greenwood International School",
			"subdomain": "greenwood",
			"status": "ACTIVE"
		},
		{
			"id": "tenant-oakridge-uuid-002",
			"name": "Oakridge STEM Academy",
			"subdomain": "oakridge",
			"status": "ACTIVE"
		}
	]`)

	if err := svc.SyncInitialTenants(ctx, sampleJSON); err != nil {
		t.Fatalf("SyncInitialTenants() failed: %v", err)
	}

	// Verify Greenwood and Oakridge are loaded
	greenwood, err := repo.FindBySubdomain(ctx, "greenwood")
	if err != nil || greenwood == nil {
		t.Errorf("Expected greenwood tenant to be synced from seeds JSON")
	} else if greenwood.Name != "Greenwood International School" {
		t.Errorf("Expected Greenwood International School, got %s", greenwood.Name)
	}

	oakridge, err := repo.FindBySubdomain(ctx, "oakridge")
	if err != nil || oakridge == nil {
		t.Errorf("Expected oakridge tenant to be synced from seeds JSON")
	} else if oakridge.Name != "Oakridge STEM Academy" {
		t.Errorf("Expected Oakridge STEM Academy, got %s", oakridge.Name)
	}
}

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
