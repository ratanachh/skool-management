package handler_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/internal/tenant/handler"
	"github.com/ratanachh/skool-management/internal/tenant/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
)

const (
	schoolA = "tenant-school-a"
	schoolB = "tenant-school-b"
)

// setupTenantApp seeds two schools and identifies the caller from test headers.
func setupTenantApp(t *testing.T) (*fiber.App, *mockTenantRepository) {
	t.Helper()
	repo := newMockTenantRepository()
	for id, subdomain := range map[string]string{schoolA: "school-a", schoolB: "school-b"} {
		repo.tenants[id] = &domain.SchoolTenant{
			ID: id, Name: subdomain, Subdomain: subdomain, Email: "office@" + subdomain + ".edu", Phone: "+855 12 345 678",
			Status: domain.StatusSuspended, PlanID: "growth", Quota: domain.TenantQuota{MaxStudents: 500},
			Branding:    domain.TenantBranding{PrimaryColor: "#2563EB", AccentColor: "#3B82F6"},
			Regional:    domain.TenantRegional{Country: "KH", Currency: "USD", Timezone: "Asia/Phnom_Penh", DefaultLanguage: "km"},
			TrialEndsAt: time.Now().Add(time.Hour),
		}
	}

	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		if tenantID := c.Get("X-Test-Tenant"); tenantID != "" {
			c.Locals("tenant_id", tenantID)
		}
		c.Locals("user_id", "usr-1")
		c.Locals("user_role", c.Get("X-Test-Role", "SCHOOL_ADMIN"))
		return c.Next()
	})
	handler.NewTenantHandler(newTenantServiceForTest(repo)).RegisterRoutes(app.Group("/api/v1"))
	return app, repo
}

func TestTenantRoutes_Access(t *testing.T) {
	tests := []struct {
		name   string
		method string
		path   string
		tenant string
		role   string
		body   string
		want   int
	}{
		{name: "school admin reads own tenant by ID", method: "GET", path: "/api/v1/tenants/" + schoolA, tenant: schoolA, want: 200},
		{name: "school admin can't read another tenant", method: "GET", path: "/api/v1/tenants/" + schoolB, tenant: schoolA, want: 404},
		{name: "school admin can't advance another tenant's onboarding", method: "POST", path: "/api/v1/tenants/" + schoolB + "/onboarding", tenant: schoolA, body: `{"step":5}`, want: 404},
		{name: "super admin reads any tenant", method: "GET", path: "/api/v1/tenants/" + schoolB, role: "SUPER_ADMIN", want: 200},
		{name: "me returns own school", method: "GET", path: "/api/v1/tenants/me", tenant: schoolA, want: 200},
		{name: "me without a tenant is forbidden", method: "GET", path: "/api/v1/tenants/me", want: 403},
		{name: "teacher can't read school settings", method: "GET", path: "/api/v1/tenants/me", tenant: schoolA, role: "TEACHER", want: 403},
		{name: "teacher can't change school settings", method: "PATCH", path: "/api/v1/tenants/me", tenant: schoolA, role: "TEACHER", body: `{"name":"Nope"}`, want: 403},
		{name: "invalid color is a bad request", method: "PATCH", path: "/api/v1/tenants/me", tenant: schoolA, body: `{"primary_color":"red;}"}`, want: 400},
		{name: "valid change succeeds", method: "PATCH", path: "/api/v1/tenants/me", tenant: schoolA, body: `{"name":"New Name"}`, want: 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, _ := setupTenantApp(t)
			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Test-Tenant", tt.tenant)
			if tt.role != "" {
				req.Header.Set("X-Test-Role", tt.role)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			if resp.StatusCode != tt.want {
				body, _ := io.ReadAll(resp.Body)
				t.Errorf("status = %d, want %d (body: %s)", resp.StatusCode, tt.want, body)
			}
		})
	}
}

func TestUpdateMyTenant_CannotChangePlatformFields(t *testing.T) {
	app, repo := setupTenantApp(t)
	req := httptest.NewRequest("PATCH", "/api/v1/tenants/me", strings.NewReader(
		`{"name":"Renamed","subdomain":"stolen","status":"ACTIVE","plan_id":"enterprise","quota":{"max_students":99999},"require_staff_2fa":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-Tenant", schoolA)
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("status = %v, err = %v", resp.StatusCode, err)
	}

	got := repo.tenants[schoolA]
	if got.Name != "Renamed" || !got.Policies.RequireStaff2FA {
		t.Errorf("school fields weren't applied: %+v", got)
	}
	if got.Subdomain != "school-a" || got.Status != domain.StatusSuspended || got.PlanID != "growth" || got.Quota.MaxStudents != 500 {
		t.Errorf("platform fields changed: %+v", got)
	}
	if repo.tenants[schoolB].Name != "school-b" {
		t.Errorf("another school was changed: %+v", repo.tenants[schoolB])
	}
}

func TestGetPublicTenant_ExposesOnlyPublicFields(t *testing.T) {
	app, _ := setupTenantApp(t)
	resp, err := app.Test(httptest.NewRequest("GET", "/api/v1/tenants/public/school-a", nil))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("status = %v, err = %v", resp.StatusCode, err)
	}
	var body struct {
		Data map[string]any `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, hidden := range []string{"email", "phone", "address", "quota", "plan_id", "policies", "regional"} {
		if _, found := body.Data[hidden]; found {
			t.Errorf("public response exposes %q", hidden)
		}
	}
	for _, needed := range []string{"id", "name", "subdomain", "status", "branding"} {
		if _, found := body.Data[needed]; !found {
			t.Errorf("public response is missing %q, which the tenant resolver needs", needed)
		}
	}
}

func TestOnboardingCompletion_DoesNotReactivateSuspendedSchool(t *testing.T) {
	app, repo := setupTenantApp(t)
	repo.tenants[schoolA].OnboardingStep = domain.StepAdminCredentials
	req := httptest.NewRequest("POST", "/api/v1/tenants/"+schoolA+"/onboarding", strings.NewReader(`{"step":5}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-Tenant", schoolA)
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("status = %v, err = %v", resp.StatusCode, err)
	}
	if got := repo.tenants[schoolA].Status; got != domain.StatusSuspended {
		t.Errorf("status = %s, want it to stay SUSPENDED", got)
	}
}

func TestCompleteOnboardingRoute(t *testing.T) {
	tests := []struct {
		name     string
		target   string
		tenant   string
		role     string
		seedStep domain.OnboardingStep
		body     string
		want     int
		wantBody string
		wantStep domain.OnboardingStep
	}{
		{name: "school admin advances own school", target: schoolA, tenant: schoolA, seedStep: 1, body: `{"step":2}`, want: 200, wantStep: 2},
		{name: "school admin re-saves an earlier step", target: schoolA, tenant: schoolA, seedStep: 3, body: `{"step":1}`, want: 200, wantStep: 3},
		{name: "skipping a step is a bad request", target: schoolA, tenant: schoolA, seedStep: 1, body: `{"step":3}`, want: 400, wantBody: "complete the previous onboarding step first", wantStep: 1},
		{name: "completion from step 3 is a bad request", target: schoolA, tenant: schoolA, seedStep: 3, body: `{"step":5}`, want: 400, wantBody: "complete the previous onboarding step first", wantStep: 3},
		{name: "admin of school A can't advance school B", target: schoolB, tenant: schoolA, seedStep: 4, body: `{"step":5}`, want: 404, wantStep: 4},
		{name: "super admin advances any school", target: schoolB, role: "SUPER_ADMIN", seedStep: 4, body: `{"step":5}`, want: 200, wantStep: 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, repo := setupTenantApp(t)
			repo.tenants[tt.target].OnboardingStep = tt.seedStep
			req := httptest.NewRequest("POST", "/api/v1/tenants/"+tt.target+"/onboarding", strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Test-Tenant", tt.tenant)
			if tt.role != "" {
				req.Header.Set("X-Test-Role", tt.role)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.want {
				t.Errorf("status = %d, want %d (body: %s)", resp.StatusCode, tt.want, body)
			}
			if tt.wantBody != "" && !strings.Contains(string(body), tt.wantBody) {
				t.Errorf("body = %s, want it to contain %q", body, tt.wantBody)
			}
			if got := repo.tenants[tt.target].OnboardingStep; got != tt.wantStep {
				t.Errorf("stored step = %d, want %d", got, tt.wantStep)
			}
		})
	}
}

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
