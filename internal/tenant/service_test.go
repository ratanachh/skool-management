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
	"github.com/ratanachh/skool-management/pkg/config"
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

func (o *mockOutboxAppender) events() []eventbus.Event {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]eventbus.Event, len(o.appended))
	copy(out, o.appended)
	return out
}

// newTenantServiceForTest wires a TenantService against an in-memory repo with no-frills
// tx/outbox mocks, for tests that only care about repository-visible side effects.
func newTenantServiceForTest(cfg *config.Config, repo domain.TenantRepository) *service.TenantService {
	return service.NewTenantService(cfg, repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{})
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
	cfg := &config.Config{}
	repo := newMockTenantRepository()
	svc := newTenantServiceForTest(cfg, repo)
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
	cfg := &config.Config{}
	repo := newMockTenantRepository()
	svc := newTenantServiceForTest(cfg, repo)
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
	cfg := &config.Config{}
	repo := newMockTenantRepository()
	svc := newTenantServiceForTest(cfg, repo)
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
	cfg := &config.Config{}
	repo := &mockTenantRepository{tenants: make(map[string]*domain.SchoolTenant)}
	svc := newTenantServiceForTest(cfg, repo)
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
