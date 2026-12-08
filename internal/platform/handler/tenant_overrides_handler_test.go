package handler_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/platform/domain"
	"github.com/ratanachh/skool-management/internal/platform/handler"
	"github.com/ratanachh/skool-management/internal/platform/service"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

// overrideApp serves the platform routes, taking the identity the real middleware would have verified from test headers.
func overrideApp(t *testing.T, svc *service.PlatformService) *fiber.App {
	t.Helper()
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		if role := c.Get("X-Test-Role"); role != "" {
			c.Locals("user_id", "user-1")
			c.Locals("user_role", role)
			c.Locals("tenant_id", c.Get("X-Test-Tenant"))
		}
		return c.Next()
	})
	handler.NewPlatformHandler(svc).RegisterRoutes(app.Group("/api/v1"))
	return app
}

func TestTenantOverrideRoutes(t *testing.T) {
	const superAdmin, schoolAdmin = string(rbac.RoleSuperAdmin), string(rbac.RoleSchoolAdmin)
	validFlags := `{"feature_flags":{"a":true}}`
	tests := []struct {
		name       string
		method     string
		path       string
		body       string
		role       string
		wantStatus int
	}{
		{name: "super admin reads", method: http.MethodGet, path: "/platform/tenants/tenant-a/settings", role: superAdmin, wantStatus: 200},
		{name: "super admin updates", method: http.MethodPut, path: "/platform/tenants/tenant-a/settings", body: validFlags, role: superAdmin, wantStatus: 200},
		{name: "super admin resets", method: http.MethodDelete, path: "/platform/tenants/tenant-a/settings/smtp", role: superAdmin, wantStatus: 200},
		{name: "school admin can't read", method: http.MethodGet, path: "/platform/tenants/tenant-a/settings", role: schoolAdmin, wantStatus: 403},
		{name: "school admin can't update", method: http.MethodPut, path: "/platform/tenants/tenant-a/settings", body: validFlags, role: schoolAdmin, wantStatus: 403},
		{name: "school admin can't reset", method: http.MethodDelete, path: "/platform/tenants/tenant-a/settings/smtp", role: schoolAdmin, wantStatus: 403},
		{name: "anonymous can't read", method: http.MethodGet, path: "/platform/tenants/tenant-a/settings", wantStatus: 401},
		{name: "unknown school on read", method: http.MethodGet, path: "/platform/tenants/nope/settings", role: superAdmin, wantStatus: 404},
		{name: "unknown school on update", method: http.MethodPut, path: "/platform/tenants/nope/settings", body: validFlags, role: superAdmin, wantStatus: 404},
		{name: "a section that can't be overridden is rejected", method: http.MethodPut, path: "/platform/tenants/tenant-a/settings", body: `{"maintenance":{"is_active":true}}`, role: superAdmin, wantStatus: 400},
		{name: "a section that can't be reset is rejected", method: http.MethodDelete, path: "/platform/tenants/tenant-a/settings/maintenance", role: superAdmin, wantStatus: 400},
		{name: "malformed JSON is rejected", method: http.MethodPut, path: "/platform/tenants/tenant-a/settings", body: `{`, role: superAdmin, wantStatus: 400},
		{name: "an empty update is rejected", method: http.MethodPut, path: "/platform/tenants/tenant-a/settings", body: `{}`, role: superAdmin, wantStatus: 400},
		{name: "teacher can't read effective settings", method: http.MethodGet, path: "/platform/settings/effective", role: string(rbac.RoleTeacher), wantStatus: 403},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, _, _ := overrideFixture(t)
			req := httptest.NewRequest(tt.method, "/api/v1"+tt.path, strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			if tt.role != "" {
				req.Header.Set("X-Test-Role", tt.role)
			}
			resp, err := overrideApp(t, svc).Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tt.wantStatus {
				body, _ := io.ReadAll(resp.Body)
				t.Errorf("status = %d, want %d: %s", resp.StatusCode, tt.wantStatus, body)
			}
		})
	}
}

func TestEffectiveSettingsRoute(t *testing.T) {
	svc, _, _ := overrideFixture(t)
	ctx := context.Background()
	for tenant, enabled := range map[string]bool{schoolA: true, schoolB: false} {
		update := domain.TenantSettingsOverrides{FeatureFlags: map[string]bool{"school_flag": enabled}, SMTP: schoolSMTP(schoolSMTPPassword)}
		if _, err := svc.UpdateTenantOverrides(ctx, tenant, update, "u1", "Root"); err != nil {
			t.Fatal(err)
		}
	}
	app := overrideApp(t, svc)

	request := func(t *testing.T, tenant string, query string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/platform/settings/effective"+query, nil)
		req.Header.Set("X-Test-Role", string(rbac.RoleSchoolAdmin))
		req.Header.Set("X-Test-Tenant", tenant)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != 200 {
			t.Fatalf("status = %d: %s", resp.StatusCode, body)
		}
		return string(body)
	}

	t.Run("the tenant comes from the verified identity", func(t *testing.T) {
		if body := request(t, schoolA, "?tenant_id="+schoolB); !strings.Contains(body, `"school_flag":true`) {
			t.Errorf("school A got: %s", body)
		}
		if body := request(t, schoolB, ""); !strings.Contains(body, `"school_flag":false`) {
			t.Errorf("school B got: %s", body)
		}
	})
	t.Run("it reveals no mail or SMS settings", func(t *testing.T) {
		body := request(t, schoolA, "")
		for _, leak := range []string{`"smtp"`, `"sms"`, "mail.school.edu", schoolSMTPPassword, globalSMTPPassword} {
			if strings.Contains(body, leak) {
				t.Errorf("response contains %q: %s", leak, body)
			}
		}
	})
	t.Run("an account with no school is refused", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/platform/settings/effective", nil)
		req.Header.Set("X-Test-Role", string(rbac.RoleSchoolAdmin))
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 400 {
			t.Errorf("status = %d", resp.StatusCode)
		}
	})
}

func TestSchoolSMTPRoutes(t *testing.T) {
	const schoolAdmin = string(rbac.RoleSchoolAdmin)
	validBody := `{"host":"mail.school.edu","port":587,"username":"u","password":"p","from_email":"a@school.edu","encryption":"TLS","is_enabled":true}`
	tests := []struct {
		name         string
		method       string
		body         string
		role         string
		tenant       string
		wantStatus   int
		wantContains string
	}{
		{name: "a school admin reads", method: http.MethodGet, role: schoolAdmin, tenant: schoolA, wantStatus: 200, wantContains: `"source":"global"`},
		{name: "a school admin saves", method: http.MethodPut, body: validBody, role: schoolAdmin, tenant: schoolA, wantStatus: 200, wantContains: `"source":"school"`},
		{name: "a school admin resets", method: http.MethodDelete, role: schoolAdmin, tenant: schoolA, wantStatus: 200},
		{name: "a teacher can't read", method: http.MethodGet, role: string(rbac.RoleTeacher), tenant: schoolA, wantStatus: 403},
		{name: "a teacher can't save", method: http.MethodPut, body: validBody, role: string(rbac.RoleTeacher), tenant: schoolA, wantStatus: 403},
		{name: "a parent can't reset", method: http.MethodDelete, role: string(rbac.RoleParent), tenant: schoolA, wantStatus: 403},
		{name: "anonymous can't save", method: http.MethodPut, body: validBody, wantStatus: 401},
		{name: "an internal server is refused with its reason", method: http.MethodPut, body: strings.Replace(validBody, "mail.school.edu", "10.0.0.5", 1), role: schoolAdmin, tenant: schoolA, wantStatus: 400, wantContains: "public host"},
		{name: "unknown fields are refused", method: http.MethodPut, body: `{"host":"mail.school.edu","tenant_id":"tenant-b"}`, role: schoolAdmin, tenant: schoolA, wantStatus: 400},
		{name: "a platform account has no school", method: http.MethodGet, role: string(rbac.RoleSuperAdmin), tenant: rbac.PlatformTenantID, wantStatus: 404},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, _, _ := schoolSMTPFixture(t)
			req := httptest.NewRequest(tt.method, "/api/v1/platform/settings/smtp", strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			if tt.role != "" {
				req.Header.Set("X-Test-Role", tt.role)
				req.Header.Set("X-Test-Tenant", tt.tenant)
			}
			resp, err := overrideApp(t, svc).Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tt.wantStatus {
				t.Errorf("status = %d, want %d: %s", resp.StatusCode, tt.wantStatus, body)
			}
			if !strings.Contains(string(body), tt.wantContains) {
				t.Errorf("body is missing %q: %s", tt.wantContains, body)
			}
		})
	}
}

func TestSchoolSMTPRoutes_OnlyEverTheCallersSchool(t *testing.T) {
	svc, repo, _ := schoolSMTPFixture(t)
	body := `{"host":"mail.school.edu","port":587,"from_email":"a@school.edu","encryption":"TLS","is_enabled":true}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/platform/settings/smtp?tenant_id="+schoolB, strings.NewReader(body))
	req.Header.Set("X-Test-Role", string(rbac.RoleSchoolAdmin))
	req.Header.Set("X-Test-Tenant", schoolA)
	req.Header.Set("X-Tenant-ID", schoolB)
	resp, err := overrideApp(t, svc).Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if repo.tenants[schoolA].SMTP == nil || repo.tenants[schoolB].SMTP != nil {
		t.Errorf("school A = %+v, school B = %+v", repo.tenants[schoolA].SMTP, repo.tenants[schoolB].SMTP)
	}
}
