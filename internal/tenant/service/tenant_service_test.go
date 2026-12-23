package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	// billingAt is each school's billing_status_at.
	billingAt map[string]time.Time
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

func (m *mockTenantRepository) MarkBillingStatusAt(ctx context.Context, id string, at time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.tenants[id]; !exists {
		return false, domain.ErrTenantNotFound
	}
	if last, ok := m.billingAt[id]; ok && !last.Before(at) {
		return false, nil
	}
	if m.billingAt == nil {
		m.billingAt = map[string]time.Time{}
	}
	m.billingAt[id] = at
	return true, nil
}

func (m *mockTenantRepository) UpdateStatus(ctx context.Context, id string, status domain.TenantStatus) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, exists := m.tenants[id]
	if !exists {
		return domain.ErrTenantNotFound
	}
	t.Status = status
	return nil
}

func (m *mockTenantRepository) Delete(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.tenants, id)
	return nil
}

func (m *mockTenantRepository) ExistsByCustomDomain(ctx context.Context, customDomain string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	customDomain = strings.ToLower(strings.TrimSpace(customDomain))
	for _, t := range m.tenants {
		if t.CustomDomain != "" && strings.ToLower(t.CustomDomain) == customDomain {
			return true, nil
		}
	}
	return false, nil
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

// Billing's subscription changes move the school's status: suspended when dunning gives up,
// active again when it is paid, and an unknown school is an error.
func TestSchoolStatusFollowsSubscription(t *testing.T) {
	repo := newMockTenantRepository()
	svc := newTenantServiceForTest(repo)
	ctx := context.Background()
	tenantID := "tenant-greenwood-uuid-001"

	tests := []struct {
		name    string
		change  func(ctx context.Context, tenantID string) error
		school  string
		want    domain.TenantStatus
		wantErr bool
	}{
		{name: "dunning suspends the school", change: svc.SuspendSchool, school: tenantID, want: domain.StatusSuspended},
		{name: "a payment activates it again", change: svc.ActivateSchool, school: tenantID, want: domain.StatusActive},
		{name: "an unknown school is an error", change: svc.ActivateSchool, school: "no-such-school", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.change(ctx, tt.school)
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			got, err := svc.GetTenantByID(ctx, tt.school)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != tt.want {
				t.Errorf("status = %s, want %s", got.Status, tt.want)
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
	// No file exists until the school uploads one, so a new school names no logo.
	if tenant.Branding.LogoURL != "" {
		t.Errorf("a new school names logo %q, which nothing serves", tenant.Branding.LogoURL)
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

// schoolA is the school the onboarding tests seed (same ID as in handler/http_handler_test.go).
const schoolA = "tenant-school-a"

// countingTenantRepository counts writes so a test can assert a rejected or no-op step touches
// nothing.
type countingTenantRepository struct {
	*mockTenantRepository
	updates int
}

func (r *countingTenantRepository) Update(ctx context.Context, tenant *domain.SchoolTenant) error {
	r.updates++
	return r.mockTenantRepository.Update(ctx, tenant)
}

func newOnboardingFixture(step domain.OnboardingStep, status domain.TenantStatus) (*service.TenantService, *countingTenantRepository, *mockOutboxAppender) {
	repo := &countingTenantRepository{mockTenantRepository: newMockTenantRepository()}
	repo.tenants[schoolA] = &domain.SchoolTenant{ID: schoolA, Subdomain: "school-a", Status: status, OnboardingStep: step}
	outbox := &mockOutboxAppender{}
	return service.NewTenantService(repo, &mockTxRunner{repo: repo}, outbox), repo, outbox
}

func TestCompleteOnboardingStep_CompletionOnlyFromStepFour(t *testing.T) {
	for current := domain.OnboardingStep(0); current <= domain.StepClassesAndGrades; current++ {
		t.Run(fmt.Sprintf("from_step_%d", current), func(t *testing.T) {
			svc, repo, outbox := newOnboardingFixture(current, domain.StatusTrial)
			_, err := svc.CompleteOnboardingStep(context.Background(), schoolA, domain.StepCompleted)
			if !errors.Is(err, domain.ErrOnboardingStepOutOfOrder) {
				t.Fatalf("err = %v, want ErrOnboardingStepOutOfOrder", err)
			}
			got := repo.tenants[schoolA]
			if got.Status != domain.StatusTrial || got.OnboardingStep != current {
				t.Errorf("tenant changed: step %d status %s", got.OnboardingStep, got.Status)
			}
			if repo.updates != 0 || len(outbox.appended) != 0 {
				t.Errorf("updates = %d, events = %d, want none", repo.updates, len(outbox.appended))
			}
		})
	}

	svc, repo, outbox := newOnboardingFixture(domain.StepAdminCredentials, domain.StatusTrial)
	updated, err := svc.CompleteOnboardingStep(context.Background(), schoolA, domain.StepCompleted)
	if err != nil {
		t.Fatalf("from step 4: err = %v", err)
	}
	if updated.Status != domain.StatusActive || updated.OnboardingStep != domain.StepCompleted {
		t.Errorf("from step 4: step %d status %s, want 5 ACTIVE", updated.OnboardingStep, updated.Status)
	}
	if repo.updates != 1 || len(outbox.appended) != 1 || outbox.appended[0].Type != domain.EventTenantOnboardingSteps {
		t.Errorf("updates = %d, events = %+v, want one update and one onboarding event", repo.updates, outbox.appended)
	}
}

func TestCompleteOnboardingStep_ResaveDoesNotLowerStep(t *testing.T) {
	for _, step := range []domain.OnboardingStep{domain.StepBrandingAndInfo, domain.StepAcademicCalendar, domain.StepClassesAndGrades} {
		t.Run(fmt.Sprintf("resave_%d", step), func(t *testing.T) {
			svc, repo, outbox := newOnboardingFixture(domain.StepClassesAndGrades, domain.StatusTrial)
			updated, err := svc.CompleteOnboardingStep(context.Background(), schoolA, step)
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if updated.OnboardingStep != domain.StepClassesAndGrades || repo.tenants[schoolA].OnboardingStep != domain.StepClassesAndGrades {
				t.Errorf("stored step = %d, want 3", repo.tenants[schoolA].OnboardingStep)
			}
			if repo.updates != 0 || len(outbox.appended) != 0 {
				t.Errorf("updates = %d, events = %d, want none for a re-save", repo.updates, len(outbox.appended))
			}
		})
	}
}

func TestCompleteOnboardingStep_UnknownTenant(t *testing.T) {
	svc, _, _ := newOnboardingFixture(1, domain.StatusTrial)
	if _, err := svc.CompleteOnboardingStep(context.Background(), "missing", domain.StepAcademicCalendar); !errors.Is(err, domain.ErrTenantNotFound) {
		t.Errorf("err = %v, want ErrTenantNotFound", err)
	}
}

// TestCompleteOnboardingStep_StepOrderMatrix covers each (current 0-5, requested 1-5) pair at the
// service layer: requested <= current is a re-save (no updates, no events), requested == current+1
// advances (1 update, 1 event; step 5 moves TRIAL to ACTIVE), any other requested step fails with
// ErrOnboardingStepOutOfOrder (no updates, no events).
func TestCompleteOnboardingStep_StepOrderMatrix(t *testing.T) {
	for current := domain.OnboardingStep(0); current <= domain.StepCompleted; current++ {
		for requested := domain.StepBrandingAndInfo; requested <= domain.StepCompleted; requested++ {
			var (
				wantErr     error
				wantStep    = current
				wantStatus  = domain.StatusTrial
				wantUpdates = 0
				wantEvents  = 0
			)
			switch {
			case requested <= current:
				// re-save: stored step and status are kept
			case requested == current+1:
				wantStep = requested
				wantUpdates = 1
				wantEvents = 1
				if requested == domain.StepCompleted {
					wantStatus = domain.StatusActive
				}
			default:
				wantErr = domain.ErrOnboardingStepOutOfOrder
			}

			t.Run(fmt.Sprintf("current_%d_requested_%d", current, requested), func(t *testing.T) {
				svc, repo, outbox := newOnboardingFixture(current, domain.StatusTrial)
				updated, err := svc.CompleteOnboardingStep(context.Background(), schoolA, requested)
				if !errors.Is(err, wantErr) {
					t.Fatalf("err = %v, want %v", err, wantErr)
				}
				got := repo.tenants[schoolA]
				if got.OnboardingStep != wantStep {
					t.Errorf("stored step = %d, want %d", got.OnboardingStep, wantStep)
				}
				if got.Status != wantStatus {
					t.Errorf("status = %s, want %s", got.Status, wantStatus)
				}
				if repo.updates != wantUpdates {
					t.Errorf("updates = %d, want %d", repo.updates, wantUpdates)
				}
				if len(outbox.appended) != wantEvents {
					t.Errorf("events = %d, want %d", len(outbox.appended), wantEvents)
				}
				if wantErr == nil && updated != nil {
					if updated.OnboardingStep != wantStep || updated.Status != wantStatus {
						t.Errorf("returned tenant step %d status %s, want %d %s", updated.OnboardingStep, updated.Status, wantStep, wantStatus)
					}
				}
			})
		}
	}
}

// pagingRecorder records the window the service asks the repository for.
type pagingRecorder struct {
	*mockTenantRepository
	offset, limit int
	status        domain.TenantStatus
}

func (r *pagingRecorder) List(ctx context.Context, status domain.TenantStatus, offset int, limit int) ([]*domain.SchoolTenant, int64, error) {
	r.offset, r.limit, r.status = offset, limit, status
	return r.mockTenantRepository.List(ctx, status, offset, limit)
}

func TestListTenants_ClampsPaging(t *testing.T) {
	tests := []struct {
		name                  string
		page, pageSize        int
		wantOffset, wantLimit int
	}{
		{name: "first page", page: 1, pageSize: 20, wantOffset: 0, wantLimit: 20},
		{name: "third page", page: 3, pageSize: 10, wantOffset: 20, wantLimit: 10},
		{name: "page zero is the first page", page: 0, pageSize: 10, wantOffset: 0, wantLimit: 10},
		{name: "negative page is the first page", page: -4, pageSize: 10, wantOffset: 0, wantLimit: 10},
		{name: "zero page size uses the default", page: 2, pageSize: 0, wantOffset: 20, wantLimit: 20},
		{name: "page size above the cap uses the default", page: 1, pageSize: 101, wantOffset: 0, wantLimit: 20},
		{name: "page size at the cap is kept", page: 2, pageSize: 100, wantOffset: 100, wantLimit: 100},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &pagingRecorder{mockTenantRepository: newMockTenantRepository()}
			list, total, err := newTenantServiceForTest(repo).ListTenants(context.Background(), domain.StatusActive, tt.page, tt.pageSize)
			if err != nil {
				t.Fatal(err)
			}
			if repo.offset != tt.wantOffset || repo.limit != tt.wantLimit || repo.status != domain.StatusActive {
				t.Errorf("List(%s, offset %d, limit %d), want offset %d, limit %d", repo.status, repo.offset, repo.limit, tt.wantOffset, tt.wantLimit)
			}
			if len(list) != 1 || total != 1 {
				t.Errorf("got %d schools, total %d, want the one active school", len(list), total)
			}
		})
	}
}

func TestGetTenantBySubdomain(t *testing.T) {
	svc := newTenantServiceForTest(newMockTenantRepository())
	got, err := svc.GetTenantBySubdomain(context.Background(), "Greenwood")
	if err != nil || got.ID != "tenant-greenwood-uuid-001" {
		t.Errorf("GetTenantBySubdomain = %v, %v, want greenwood", got, err)
	}
	if _, err := svc.GetTenantBySubdomain(context.Background(), "nowhere"); !errors.Is(err, domain.ErrTenantNotFound) {
		t.Errorf("err = %v, want ErrTenantNotFound", err)
	}
}

func TestUpdateSettings_UnknownTenantAndInvalidChange(t *testing.T) {
	repo := newMockTenantRepository()
	repo.tenants["tenant-greenwood-uuid-001"].Email = "office@greenwood.edu"
	outbox := &mockOutboxAppender{}
	svc := service.NewTenantService(repo, &mockTxRunner{repo: repo}, outbox)
	bad := "red"
	if _, err := svc.UpdateSettings(context.Background(), "no-such-school", domain.TenantSettingsUpdate{}); !errors.Is(err, domain.ErrTenantNotFound) {
		t.Errorf("unknown school err = %v, want ErrTenantNotFound", err)
	}
	var validation *domain.ValidationError
	if _, err := svc.UpdateSettings(context.Background(), "tenant-greenwood-uuid-001", domain.TenantSettingsUpdate{PrimaryColor: &bad}); !errors.As(err, &validation) {
		t.Errorf("invalid color err = %v, want a ValidationError", err)
	}
	if len(outbox.appended) != 0 {
		t.Errorf("%d events published for rejected changes", len(outbox.appended))
	}
}

func TestRegisterTenant_EveryNameBelongsToOneSchool(t *testing.T) {
	tests := []struct {
		name         string
		subdomain    string
		customDomain string
		wantErr      error
		wantStored   string
	}{
		{name: "custom domain stored trimmed and lower case", subdomain: "gamma", customDomain: "  Portal.Gamma.EDU. ", wantStored: "portal.gamma.edu"},
		{name: "no custom domain", subdomain: "gamma"},
		{name: "custom domain another school uses, in another case", subdomain: "gamma", customDomain: "PORTAL.greenwood.edu", wantErr: domain.ErrCustomDomainTaken},
		{name: "custom domain another school uses, with a trailing dot", subdomain: "gamma", customDomain: "portal.greenwood.edu.", wantErr: domain.ErrCustomDomainTaken},
		{name: "custom domain that is another school's subdomain", subdomain: "gamma", customDomain: "greenwood", wantErr: domain.ErrInvalidCustomDomain},
		{name: "custom domain that is not a host name", subdomain: "gamma", customDomain: "portal gamma.edu", wantErr: domain.ErrInvalidCustomDomain},
		{name: "subdomain another school uses", subdomain: "Greenwood", wantErr: domain.ErrSubdomainAlreadyTaken},
		{name: "subdomain that is a school's stored custom domain", subdomain: "legacy", wantErr: domain.ErrSubdomainAlreadyTaken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newMockTenantRepository()
			repo.tenants["tenant-greenwood-uuid-001"].CustomDomain = "portal.greenwood.edu"
			// A one-label custom domain from before custom domains were checked.
			repo.tenants["tenant-legacy"] = &domain.SchoolTenant{ID: "tenant-legacy", Subdomain: "old-school", CustomDomain: "legacy", Status: domain.StatusActive}
			before := len(repo.tenants)

			got, err := newTenantServiceForTest(repo).RegisterTenant(context.Background(), service.RegisterTenantDTO{
				SchoolName: "Gamma", Subdomain: tt.subdomain, AdminEmail: "office@gamma.edu", CustomDomain: tt.customDomain,
			})
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("RegisterTenant = %v, %v, want %v", got, err, tt.wantErr)
				}
				if len(repo.tenants) != before {
					t.Error("a refused registration stored a school")
				}
				return
			}
			if err != nil {
				t.Fatalf("RegisterTenant failed: %v", err)
			}
			if stored := repo.tenants[got.ID].CustomDomain; stored != tt.wantStored {
				t.Errorf("stored custom domain = %q, want %q", stored, tt.wantStored)
			}
		})
	}
}

func TestSchoolOutOfService_NotFoundByNameAndCannotChangeItself(t *testing.T) {
	const greenwood = "tenant-greenwood-uuid-001"
	for _, status := range []domain.TenantStatus{domain.StatusSuspended, domain.StatusDeactivated} {
		t.Run(string(status), func(t *testing.T) {
			ctx := context.Background()
			repo := newMockTenantRepository()
			repo.tenants[greenwood].Email = "office@greenwood.edu"
			repo.tenants[greenwood].OnboardingStep = domain.StepBrandingAndInfo
			repo.tenants[greenwood].Regional = domain.TenantRegional{Country: "KH", Currency: "USD", Timezone: "Asia/Phnom_Penh", DefaultLanguage: "km"}
			outbox := &mockOutboxAppender{}
			svc := service.NewTenantService(repo, &mockTxRunner{repo: repo}, outbox)

			if _, err := svc.UpdateTenantStatus(ctx, greenwood, status); err != nil {
				t.Fatalf("UpdateTenantStatus(%s) failed: %v", status, err)
			}
			if _, err := svc.GetTenantBySubdomain(ctx, "greenwood"); !errors.Is(err, domain.ErrTenantNotFound) {
				t.Errorf("lookup by name = %v, want ErrTenantNotFound", err)
			}
			name := "Renamed"
			if _, err := svc.UpdateSettings(ctx, greenwood, domain.TenantSettingsUpdate{Name: &name}); !errors.Is(err, domain.ErrSchoolSuspended) {
				t.Errorf("UpdateSettings = %v, want ErrSchoolSuspended", err)
			}
			if _, err := svc.CompleteOnboardingStep(ctx, greenwood, domain.StepAcademicCalendar); !errors.Is(err, domain.ErrSchoolSuspended) {
				t.Errorf("CompleteOnboardingStep = %v, want ErrSchoolSuspended", err)
			}
			if got := repo.tenants[greenwood]; got.Name == name || got.OnboardingStep != domain.StepBrandingAndInfo {
				t.Errorf("a school out of service changed itself: %+v", got)
			}
			if got, err := svc.GetTenantByID(ctx, greenwood); err != nil || got.Status != status {
				t.Errorf("the platform can't read the school by ID: %v, %v", got, err)
			}

			// The status change names the school, so caches keyed by name can drop it.
			last := outbox.appended[len(outbox.appended)-1]
			var payload domain.TenantStatusChangedPayload
			if err := json.Unmarshal(last.Payload, &payload); err != nil || last.Type != domain.EventTenantStatusChanged ||
				payload.TenantID != greenwood || payload.Subdomain != "greenwood" || payload.NewStatus != string(status) {
				t.Errorf("status event = %s %s (%v), want it to name greenwood", last.Type, last.Payload, err)
			}

			if _, err := svc.UpdateTenantStatus(ctx, greenwood, domain.StatusActive); err != nil {
				t.Fatalf("reactivate: %v", err)
			}
			if got, err := svc.GetTenantBySubdomain(ctx, "greenwood"); err != nil || got.ID != greenwood {
				t.Errorf("after reactivation lookup = %v, %v, want greenwood", got, err)
			}
			if _, err := svc.UpdateSettings(ctx, greenwood, domain.TenantSettingsUpdate{Name: &name}); err != nil {
				t.Errorf("after reactivation UpdateSettings = %v", err)
			}
		})
	}
}
