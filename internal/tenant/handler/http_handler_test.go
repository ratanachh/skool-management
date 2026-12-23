package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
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
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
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
			Status: domain.StatusActive, PlanID: "growth", Quota: domain.TenantQuota{MaxStudents: 500},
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
		`{"name":"Renamed","subdomain":"stolen","status":"TRIAL","plan_id":"enterprise","quota":{"max_students":99999},"require_staff_2fa":true}`))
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
	if got.Subdomain != "school-a" || got.Status != domain.StatusActive || got.PlanID != "growth" || got.Quota.MaxStudents != 500 {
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
	repo.tenants[schoolA].Status = domain.StatusSuspended
	repo.tenants[schoolA].OnboardingStep = domain.StepAdminCredentials
	req := httptest.NewRequest("POST", "/api/v1/tenants/"+schoolA+"/onboarding", strings.NewReader(`{"step":5}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-Tenant", schoolA)
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %v, err = %v, want 403: a suspended school can't change itself", resp.StatusCode, err)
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

// MarkBillingStatusAt: these tests send no billing events, so every event is the newest.
func (m *mockTenantRepository) MarkBillingStatusAt(ctx context.Context, id string, at time.Time) (bool, error) {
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

// setupTenantRoleApp seeds the two schools of setupTenantApp behind an app that sets no identity
// unless the request names one, so "no token" can be tested.
func setupTenantRoleApp(t *testing.T) (*fiber.App, *mockTenantRepository) {
	t.Helper()
	_, repo := setupTenantApp(t)
	return newTenantSecurityApp(newTenantServiceForTest(repo)), repo
}

func TestTenantRoutes_RoleMatrix(t *testing.T) {
	const noToken = ""
	roles := []string{"SUPER_ADMIN", "SCHOOL_ADMIN", "TEACHER", "STUDENT", "PARENT", noToken}
	only := func(ok int, allowed ...string) map[string]int {
		want := map[string]int{noToken: http.StatusUnauthorized}
		for _, role := range roles[:5] {
			want[role] = http.StatusForbidden
		}
		for _, role := range allowed {
			want[role] = ok
		}
		return want
	}
	registration := `{"school_name":"Gamma","subdomain":"gamma","admin_email":"office@gamma.edu"}`
	routes := []struct {
		method, path, body string
		want               map[string]int
	}{
		{"GET", "/api/v1/tenants/public/school-a", "", map[string]int{"SUPER_ADMIN": 200, "SCHOOL_ADMIN": 200, "TEACHER": 200, "STUDENT": 200, "PARENT": 200, noToken: 200}},
		{"POST", "/api/v1/tenants", registration, only(http.StatusCreated, "SUPER_ADMIN")},
		{"GET", "/api/v1/tenants", "", only(http.StatusOK, "SUPER_ADMIN")},
		{"PATCH", "/api/v1/tenants/" + schoolA + "/status", `{"status":"SUSPENDED"}`, only(http.StatusOK, "SUPER_ADMIN")},
		{"GET", "/api/v1/tenants/me", "", only(http.StatusOK, "SUPER_ADMIN", "SCHOOL_ADMIN")},
		{"PATCH", "/api/v1/tenants/me", `{"name":"Renamed"}`, only(http.StatusOK, "SUPER_ADMIN", "SCHOOL_ADMIN")},
		// The currency route serves school members only, so it refuses a super admin itself.
		{"GET", "/api/v1/tenants/me/currency", "", only(http.StatusOK, "SCHOOL_ADMIN", "TEACHER", "STUDENT", "PARENT")},
		{"GET", "/api/v1/tenants/" + schoolA, "", only(http.StatusOK, "SUPER_ADMIN", "SCHOOL_ADMIN")},
		{"POST", "/api/v1/tenants/" + schoolA + "/onboarding", `{"step":1}`, only(http.StatusOK, "SUPER_ADMIN", "SCHOOL_ADMIN")},
	}
	for _, route := range routes {
		for _, role := range roles {
			name := role
			if name == noToken {
				name = "no token"
			}
			t.Run(route.method+" "+route.path+" as "+name, func(t *testing.T) {
				app, _ := setupTenantRoleApp(t)
				tenant := schoolA
				if role == noToken {
					tenant = ""
				}
				status, body := tenantCall(t, app, route.method, route.path, role, tenant, route.body)
				if status != route.want[role] {
					t.Errorf("status = %d, want %d (body: %s)", status, route.want[role], body)
				}
			})
		}
	}
}

// decodeAPIError reads the message of an error response.
func decodeAPIError(t *testing.T, raw []byte) string {
	t.Helper()
	var body struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		Error   any    `json:"error"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	if body.Success {
		t.Errorf("error response says success: %s", raw)
	}
	return string(raw)
}

func TestRegisterTenantRoute(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		want     int
		contains string
	}{
		{name: "valid registration", body: `{"school_name":"Gamma","subdomain":" Gamma ","admin_email":"office@gamma.edu"}`, want: http.StatusCreated, contains: `"subdomain":"gamma"`},
		{name: "malformed JSON", body: `{"school_name":`, want: http.StatusBadRequest, contains: "Invalid request payload"},
		{name: "missing school name", body: `{"subdomain":"gamma","admin_email":"office@gamma.edu"}`, want: http.StatusBadRequest, contains: "school name is required"},
		{name: "missing admin email", body: `{"school_name":"Gamma","subdomain":"gamma"}`, want: http.StatusBadRequest, contains: "official admin email is required"},
		{name: "subdomain with a dot", body: `{"school_name":"Gamma","subdomain":"gamma.evil","admin_email":"office@gamma.edu"}`, want: http.StatusBadRequest, contains: "subdomain must be"},
		{name: "subdomain with a leading hyphen", body: `{"school_name":"Gamma","subdomain":"-gamma","admin_email":"office@gamma.edu"}`, want: http.StatusBadRequest, contains: "subdomain must be"},
		{name: "subdomain already taken", body: `{"school_name":"Copy","subdomain":"SCHOOL-A","admin_email":"office@copy.edu"}`, want: http.StatusConflict, contains: "subdomain is already registered"},
		{name: "invalid admin email", body: `{"school_name":"Gamma","subdomain":"gamma","admin_email":"not-an-email"}`, want: http.StatusBadRequest},
		{name: "invalid primary color", body: `{"school_name":"Gamma","subdomain":"gamma","admin_email":"office@gamma.edu","primary_color":"red;}"}`, want: http.StatusBadRequest},
		{name: "custom domain that is another school's subdomain", body: `{"school_name":"Gamma","subdomain":"gamma","admin_email":"office@gamma.edu","custom_domain":"school-b"}`, want: http.StatusBadRequest, contains: "custom domain must be"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, repo := setupTenantRoleApp(t)
			before := len(repo.tenants)
			status, raw := tenantCall(t, app, "POST", "/api/v1/tenants", "SUPER_ADMIN", "", tt.body)
			if status != tt.want {
				t.Fatalf("status = %d, want %d (body: %s)", status, tt.want, raw)
			}
			if !strings.Contains(string(raw), tt.contains) {
				t.Errorf("body %s doesn't contain %q", raw, tt.contains)
			}
			if tt.want != http.StatusCreated && len(repo.tenants) != before {
				t.Errorf("a rejected registration was stored")
			}
		})
	}
}

func TestListTenantsRoute(t *testing.T) {
	type listBody struct {
		Data []domain.SchoolTenant `json:"data"`
		Meta struct {
			Total    int64 `json:"total"`
			Page     int   `json:"page"`
			PageSize int   `json:"page_size"`
		} `json:"meta"`
	}
	tests := []struct {
		name         string
		query        string
		wantCount    int
		wantPage     int
		wantPageSize int
	}{
		{name: "defaults", query: "", wantCount: 3, wantPage: 1, wantPageSize: 20},
		{name: "status filter", query: "?status=SUSPENDED", wantCount: 2, wantPage: 1, wantPageSize: 20},
		{name: "unknown status matches none", query: "?status=NOPE", wantCount: 0, wantPage: 1, wantPageSize: 20},
		{name: "non-numeric paging falls back", query: "?page=abc&page_size=xyz", wantCount: 3, wantPage: 1, wantPageSize: 20},
		{name: "oversized page size is reported as used", query: "?page_size=1000", wantCount: 3, wantPage: 1, wantPageSize: 20},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, repo := setupTenantRoleApp(t)
			repo.tenants[schoolA].Status = domain.StatusSuspended
			repo.tenants[schoolB].Status = domain.StatusSuspended
			status, raw := tenantCall(t, app, "GET", "/api/v1/tenants"+tt.query, "SUPER_ADMIN", "", "")
			if status != http.StatusOK {
				t.Fatalf("status = %d (body: %s)", status, raw)
			}
			var body listBody
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if len(body.Data) != tt.wantCount || body.Meta.Total != int64(tt.wantCount) {
				t.Errorf("got %d schools, total %d, want %d", len(body.Data), body.Meta.Total, tt.wantCount)
			}
			if body.Meta.Page != tt.wantPage || body.Meta.PageSize != tt.wantPageSize {
				t.Errorf("meta page = %d, page_size = %d, want %d and %d", body.Meta.Page, body.Meta.PageSize, tt.wantPage, tt.wantPageSize)
			}
		})
	}
}

func TestUpdateStatusRoute(t *testing.T) {
	tests := []struct {
		name       string
		target     string
		body       string
		want       int
		wantStatus domain.TenantStatus
	}{
		{name: "suspended school is reactivated", target: schoolA, body: `{"status":"ACTIVE"}`, want: 200, wantStatus: domain.StatusActive},
		{name: "suspended school is deactivated", target: schoolA, body: `{"status":"DEACTIVATED"}`, want: 200, wantStatus: domain.StatusDeactivated},
		{name: "missing status", target: schoolA, body: `{}`, want: 400, wantStatus: domain.StatusSuspended},
		{name: "malformed JSON", target: schoolA, body: `{"status":`, want: 400, wantStatus: domain.StatusSuspended},
		{name: "unknown status value", target: schoolA, body: `{"status":"PAUSED"}`, want: 400, wantStatus: domain.StatusSuspended},
		{name: "transition the lifecycle forbids", target: schoolA, body: `{"status":"TRIAL"}`, want: 409, wantStatus: domain.StatusSuspended},
		{name: "unknown school", target: "no-such-school", body: `{"status":"ACTIVE"}`, want: 404},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, repo := setupTenantRoleApp(t)
			repo.tenants[schoolA].Status = domain.StatusSuspended
			repo.tenants[schoolB].Status = domain.StatusSuspended
			status, raw := tenantCall(t, app, "PATCH", "/api/v1/tenants/"+tt.target+"/status", "SUPER_ADMIN", "", tt.body)
			if status != tt.want {
				t.Fatalf("status = %d, want %d (body: %s)", status, tt.want, raw)
			}
			if tt.wantStatus != "" {
				if got := repo.tenants[tt.target].Status; got != tt.wantStatus {
					t.Errorf("stored status = %s, want %s", got, tt.wantStatus)
				}
			}
			if repo.tenants[schoolB].Status != domain.StatusSuspended {
				t.Errorf("another school's status changed to %s", repo.tenants[schoolB].Status)
			}
		})
	}
}

func TestGetPublicTenantRoute(t *testing.T) {
	tests := []struct {
		name      string
		subdomain string
		status    domain.TenantStatus
		want      int
	}{
		{name: "active school resolves", subdomain: "school-a", status: domain.StatusActive, want: 200},
		{name: "subdomain is case insensitive", subdomain: "SCHOOL-A", status: domain.StatusActive, want: 200},
		{name: "unknown subdomain", subdomain: "nowhere", status: domain.StatusActive, want: 404},
		{name: "suspended school does not resolve", subdomain: "school-a", status: domain.StatusSuspended, want: 404},
		{name: "deactivated school does not resolve", subdomain: "school-a", status: domain.StatusDeactivated, want: 404},
		{name: "trial school resolves", subdomain: "school-a", status: domain.StatusTrial, want: 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, repo := setupTenantRoleApp(t)
			repo.tenants[schoolA].Status = tt.status
			status, raw := tenantCall(t, app, "GET", "/api/v1/tenants/public/"+tt.subdomain, "", "", "")
			if status != tt.want {
				t.Errorf("status = %d, want %d (body: %s)", status, tt.want, raw)
			}
			if status == 200 && !strings.Contains(string(raw), `"id":"`+schoolA+`"`) {
				t.Errorf("resolved the wrong school: %s", raw)
			}
		})
	}
}

func TestInternalTenantStatusRoute(t *testing.T) {
	_, repo := setupTenantApp(t)
	repo.tenants[schoolB].Status = domain.StatusSuspended
	app := fiber.New()
	internal := app.Group("/api/v1/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("tenant-service", "auth-service", "api-gateway", "asset-service")))
	handler.NewTenantHandler(newTenantServiceForTest(repo)).RegisterInternalRoutes(internal)

	tests := []struct {
		name     string
		caller   string
		tenantID string
		want     int
		contains string
	}{
		{name: "asset-service may read no school data", caller: "asset-service", tenantID: schoolA, want: 403, contains: "This service may not read school data"},
		{name: "a school in service", caller: "api-gateway", tenantID: schoolA, want: 200, contains: `"id":"` + schoolA + `","status":"ACTIVE","in_service":true`},
		{name: "a suspended school is still answered, as out of service", caller: "auth-service", tenantID: schoolB, want: 200, contains: `"id":"` + schoolB + `","status":"SUSPENDED","in_service":false`},
		{name: "an unknown school", caller: "api-gateway", tenantID: "no-such-school", want: 404},
		{name: "a caller tenant-service does not trust", caller: "finance-service", tenantID: schoolA, want: 401},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			token, err := servicetokentest.ServiceSigner(tt.caller).Sign("tenant-service", tt.tenantID)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest("GET", "/api/v1/internal/tenant/status", nil)
			req.Header.Set(servicetoken.Header, token)
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.want || !strings.Contains(string(raw), tt.contains) {
				t.Errorf("status = %d, body = %s, want %d containing %s", resp.StatusCode, raw, tt.want, tt.contains)
			}
		})
	}
}

// asset-service holds a tenant-service caller key only for the platform upload settings: every
// school-data route refuses it, while the callers that read school data are still let in.
func TestInternalSchoolDataRoutesRefuseAssetService(t *testing.T) {
	_, repo := setupTenantApp(t)
	app := fiber.New()
	internal := app.Group("/api/v1/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("tenant-service", "asset-service", "api-gateway")))
	handler.NewTenantHandler(newTenantServiceForTest(repo)).RegisterInternalRoutes(internal)
	for _, path := range []string{"/api/v1/internal/tenant/policies", "/api/v1/internal/tenant/status", "/api/v1/internal/tenant/regional"} {
		for caller, want := range map[string]int{"asset-service": 403, "api-gateway": 200} {
			t.Run(caller+path, func(t *testing.T) {
				token, err := servicetokentest.ServiceSigner(caller).Sign("tenant-service", schoolA)
				if err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequest("GET", path, nil)
				req.Header.Set(servicetoken.Header, token)
				resp, err := app.Test(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				raw, _ := io.ReadAll(resp.Body)
				if resp.StatusCode != want {
					t.Errorf("status = %d, want %d (body %s)", resp.StatusCode, want, raw)
				}
				if want == 403 && strings.Contains(string(raw), schoolA) {
					t.Errorf("a refusal names the school: %s", raw)
				}
			})
		}
	}
}

func TestInternalTenantRegionalRouteAnswersOnlyTheSavedZone(t *testing.T) {
	_, repo := setupTenantApp(t)
	// Round-trip through the stored fields, as the repository does: schoolA saved a zone,
	// schoolB saved none and so reads the code default UTC in Regional.
	repo.tenants[schoolA].Regional = domain.TenantRegional{Timezone: "Asia/Bangkok"}
	repo.tenants[schoolB].Regional = domain.TenantRegional{}
	for _, id := range []string{schoolA, schoolB} {
		fields, err := repo.tenants[id].ConfigFields()
		if err != nil {
			t.Fatal(err)
		}
		if err := repo.tenants[id].ApplyConfigFields(fields); err != nil {
			t.Fatal(err)
		}
	}
	app := fiber.New()
	internal := app.Group("/api/v1/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("tenant-service", "assessment-service")))
	handler.NewTenantHandler(newTenantServiceForTest(repo)).RegisterInternalRoutes(internal)

	tests := []struct {
		name     string
		caller   string
		tenantID string
		want     int
		contains string
	}{
		{name: "a school's saved zone", caller: "assessment-service", tenantID: schoolA, want: 200, contains: `"data":{"timezone":"Asia/Bangkok"}`},
		{name: "a school with no saved zone answers empty, never the UTC default", caller: "assessment-service", tenantID: schoolB, want: 200, contains: `"data":{"timezone":""}`},
		{name: "an unknown school", caller: "assessment-service", tenantID: "no-such-school", want: 404},
		{name: "a caller tenant-service does not trust", caller: "finance-service", tenantID: schoolA, want: 401},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			token, err := servicetokentest.ServiceSigner(tt.caller).Sign("tenant-service", tt.tenantID)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest("GET", "/api/v1/internal/tenant/regional", nil)
			req.Header.Set(servicetoken.Header, token)
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.want || !strings.Contains(string(raw), tt.contains) {
				t.Errorf("status = %d, body = %s, want %d containing %s", resp.StatusCode, raw, tt.want, tt.contains)
			}
		})
	}
}

func TestInternalTenantPoliciesRoute(t *testing.T) {
	_, repo := setupTenantApp(t)
	repo.tenants[schoolA].Policies = domain.TenantPolicies{RequireStaff2FA: true}
	repo.tenants[schoolB].Policies = domain.TenantPolicies{ParentSelfRegistration: true}
	app := fiber.New()
	internal := app.Group("/api/v1/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("tenant-service", "auth-service", "api-gateway")))
	handler.NewTenantHandler(newTenantServiceForTest(repo)).RegisterInternalRoutes(internal)

	call := func(t *testing.T, token string, userRole string) (int, string) {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/v1/internal/tenant/policies", nil)
		if token != "" {
			req.Header.Set(servicetoken.Header, token)
		}
		if userRole != "" {
			req.Header.Set("X-Test-Role", userRole)
			req.Header.Set("X-Test-Tenant", schoolB)
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}
	sign := func(t *testing.T, signer *servicetoken.Signer, tenantID string) string {
		t.Helper()
		token, err := signer.Sign("tenant-service", tenantID)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}

	t.Run("returns only the policies of the school in the token", func(t *testing.T) {
		status, body := call(t, sign(t, servicetokentest.ServiceSigner("auth-service"), schoolA), "")
		if status != 200 || !strings.Contains(body, `"require_staff_2fa":true`) || !strings.Contains(body, `"parent_self_registration":false`) {
			t.Errorf("status = %d, body = %s, want school A's policies", status, body)
		}
	})
	t.Run("no service token", func(t *testing.T) {
		if status, body := call(t, "", ""); status != http.StatusUnauthorized {
			t.Errorf("status = %d, want 401 (%s)", status, body)
		}
	})
	t.Run("a user identity is not a service token", func(t *testing.T) {
		if status, body := call(t, "", "SUPER_ADMIN"); status != http.StatusUnauthorized {
			t.Errorf("status = %d, want 401 (%s)", status, body)
		}
	})
	t.Run("token from a service the tenant service does not trust", func(t *testing.T) {
		if status, body := call(t, sign(t, servicetokentest.ServiceSigner("finance-service"), schoolA), ""); status != http.StatusUnauthorized {
			t.Errorf("status = %d, want 401 (%s)", status, body)
		}
	})
	t.Run("token signed with the wrong key", func(t *testing.T) {
		if status, body := call(t, sign(t, servicetokentest.ImpostorSigner("auth-service"), schoolA), ""); status != http.StatusUnauthorized {
			t.Errorf("status = %d, want 401 (%s)", status, body)
		}
	})
	t.Run("token for an unknown school", func(t *testing.T) {
		if status, body := call(t, sign(t, servicetokentest.ServiceSigner("auth-service"), "no-such-school"), ""); status != http.StatusNotFound {
			t.Errorf("status = %d, want 404 (%s)", status, body)
		}
	})
}

// failingTenantRepository fails every call with a storage error whose text must never reach a client.
type failingTenantRepository struct {
	*mockTenantRepository
	err error
}

func (r *failingTenantRepository) List(context.Context, domain.TenantStatus, int, int) ([]*domain.SchoolTenant, int64, error) {
	return nil, 0, r.err
}
func (r *failingTenantRepository) Save(context.Context, *domain.SchoolTenant) error { return r.err }
func (r *failingTenantRepository) Update(context.Context, *domain.SchoolTenant) error {
	return r.err
}
func (r *failingTenantRepository) UpdateSettings(context.Context, *domain.SchoolTenant) error {
	return r.err
}
func (r *failingTenantRepository) UpdateStatus(context.Context, string, domain.TenantStatus) error {
	return r.err
}
func (r *failingTenantRepository) ExistsBySubdomain(context.Context, string) (bool, error) {
	return false, nil
}
func (r *failingTenantRepository) ExistsByCustomDomain(context.Context, string) (bool, error) {
	return false, nil
}

func TestTenantRoutes_StorageFailuresCarryNoInternalDetail(t *testing.T) {
	const detail = `pq: relation "tenants" password=hunter2 at 10.0.0.7`
	_, seeded := setupTenantApp(t)
	repo := &failingTenantRepository{mockTenantRepository: seeded, err: errors.New(detail)}
	app := newTenantSecurityApp(newTenantServiceForTest(repo))
	tests := []struct {
		name, method, path, role, tenant, body string
		want                                   int
	}{
		{"list schools", "GET", "/api/v1/tenants", "SUPER_ADMIN", "", "", http.StatusInternalServerError},
		{"register school", "POST", "/api/v1/tenants", "SUPER_ADMIN", "", `{"school_name":"Gamma","subdomain":"gamma","admin_email":"office@gamma.edu"}`, http.StatusInternalServerError},
		{"change status", "PATCH", "/api/v1/tenants/" + schoolB + "/status", "SUPER_ADMIN", "", `{"status":"SUSPENDED"}`, http.StatusInternalServerError},
		{"save own settings", "PATCH", "/api/v1/tenants/me", "SCHOOL_ADMIN", schoolA, `{"name":"Renamed"}`, http.StatusInternalServerError},
		{"advance onboarding", "POST", "/api/v1/tenants/" + schoolA + "/onboarding", "SCHOOL_ADMIN", schoolA, `{"step":1}`, http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, raw := tenantCall(t, app, tt.method, tt.path, tt.role, tt.tenant, tt.body)
			decodeAPIError(t, raw)
			if status != tt.want {
				t.Errorf("status = %d, want %d (body: %s)", status, tt.want, raw)
			}
			for _, leak := range []string{"pq:", "hunter2", "10.0.0.7", "relation"} {
				if strings.Contains(string(raw), leak) {
					t.Errorf("response leaks %q: %s", leak, raw)
				}
			}
		})
	}
}
