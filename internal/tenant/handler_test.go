package tenant_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/internal/tenant/handler"
	"github.com/ratanachh/skool-management/pkg/config"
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
	handler.NewTenantHandler(newTenantServiceForTest(&config.Config{}, repo)).RegisterRoutes(app.Group("/api/v1"))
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

func TestApplySettings_Validation(t *testing.T) {
	str := func(value string) *string { return &value }
	tests := []struct {
		name    string
		update  domain.TenantSettingsUpdate
		wantErr error
	}{
		{name: "no changes", update: domain.TenantSettingsUpdate{}},
		{name: "valid full change", update: domain.TenantSettingsUpdate{Name: str("A"), PrimaryColor: str("#000000"), LogoURL: str("/api/v1/assets/public/a/logo.png"), Timezone: str("UTC"), Currency: str("KHR"), Country: str("KH"), DefaultLanguage: str("en")}},
		{name: "https logo", update: domain.TenantSettingsUpdate{LogoURL: str("https://cdn.example.com/logo.png")}},
		{name: "cleared logo", update: domain.TenantSettingsUpdate{LogoURL: str("")}},
		{name: "css injection in color", update: domain.TenantSettingsUpdate{PrimaryColor: str("#000;}body{display:none")}, wantErr: domain.ErrInvalidColor},
		{name: "named color", update: domain.TenantSettingsUpdate{AccentColor: str("red")}, wantErr: domain.ErrInvalidColor},
		{name: "javascript logo", update: domain.TenantSettingsUpdate{LogoURL: str("javascript:alert(1)")}, wantErr: domain.ErrInvalidLogoURL},
		{name: "data logo", update: domain.TenantSettingsUpdate{LogoURL: str("data:text/html,x")}, wantErr: domain.ErrInvalidLogoURL},
		{name: "http logo", update: domain.TenantSettingsUpdate{LogoURL: str("http://evil.example/logo.png")}, wantErr: domain.ErrInvalidLogoURL},
		{name: "protocol-relative logo", update: domain.TenantSettingsUpdate{LogoURL: str("//evil.example/logo.png")}, wantErr: domain.ErrInvalidLogoURL},
		{name: "bad email", update: domain.TenantSettingsUpdate{Email: str("not-an-email")}, wantErr: domain.ErrInvalidEmail},
		{name: "unknown timezone", update: domain.TenantSettingsUpdate{Timezone: str("Mars/Olympus")}, wantErr: domain.ErrInvalidTimezone},
		{name: "empty timezone", update: domain.TenantSettingsUpdate{Timezone: str("")}, wantErr: domain.ErrInvalidTimezone},
		{name: "lowercase currency", update: domain.TenantSettingsUpdate{Currency: str("usd")}, wantErr: domain.ErrInvalidCurrency},
		{name: "long country", update: domain.TenantSettingsUpdate{Country: str("KHM")}, wantErr: domain.ErrInvalidCountry},
		{name: "unsupported language", update: domain.TenantSettingsUpdate{DefaultLanguage: str("fr")}, wantErr: domain.ErrInvalidLanguage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tenant := &domain.SchoolTenant{
				Name: "School", Subdomain: "school", Email: "office@school.edu",
				Regional: domain.TenantRegional{Country: "KH", Currency: "USD", Timezone: "UTC", DefaultLanguage: "en"},
			}
			err := tenant.ApplySettings(tt.update)
			if tt.wantErr == nil && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Fatalf("error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}
