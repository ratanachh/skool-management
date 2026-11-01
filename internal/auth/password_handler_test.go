package auth_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/auth/handler"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

// newPasswordApp mounts the auth routes behind a stand-in for UserIdentityMiddleware that copies
// X-* test headers into Locals, as the real middleware does with the gateway's forwarded headers.
func newPasswordApp(t *testing.T) (*fiber.App, *passwordFixture) {
	t.Helper()
	f := newPasswordFixture(t, nil)
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		for header, local := range map[string]string{
			"X-Tenant-ID": "tenant_id", "X-Tenant-Subdomain": "tenant_subdomain",
			"X-User-ID": "user_id", "X-User-Role": "user_role",
		} {
			if v := c.Get(header); v != "" {
				c.Locals(local, v)
			}
		}
		if v := c.Get("X-Test-Custom-Permissions"); v != "" {
			c.Locals("custom_permissions", strings.Split(v, ","))
		}
		return c.Next()
	})
	handler.NewAuthHandler(f.svc).RegisterRoutes(app.Group("/api/v1"))
	return app, f
}

func doJSON(t *testing.T, app *fiber.App, path string, body string, headers map[string]string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var decoded map[string]any
	_ = json.Unmarshal(raw, &decoded)
	return resp.StatusCode, decoded
}

func TestForgotPasswordHandler_SameResponseForKnownAndUnknownEmails(t *testing.T) {
	app, f := newPasswordApp(t)
	tenant := map[string]string{"X-Tenant-ID": greenwoodTenant}

	knownStatus, known := doJSON(t, app, "/api/v1/auth/forgot-password", `{"email":"principal@greenwood.edu"}`, tenant)
	unknownStatus, unknown := doJSON(t, app, "/api/v1/auth/forgot-password", `{"email":"ghost@greenwood.edu"}`, tenant)

	if knownStatus != fiber.StatusAccepted || unknownStatus != fiber.StatusAccepted {
		t.Fatalf("statuses = %d/%d, want 202/202", knownStatus, unknownStatus)
	}
	if fmt.Sprint(known) != fmt.Sprint(unknown) {
		t.Errorf("responses differ, which reveals whether the email exists:\n%v\n%v", known, unknown)
	}
	if len(f.idp.resets()) != 1 {
		t.Errorf("reset emails = %d, want 1 (known email only)", len(f.idp.resets()))
	}
}

func TestPasswordHandlers_StatusCodes(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		body       string
		headers    map[string]string
		setup      func(f *passwordFixture)
		wantStatus int
	}{
		{name: "forgot: malformed json", path: "/api/v1/auth/forgot-password", body: `{`, wantStatus: fiber.StatusBadRequest},
		{name: "forgot: missing email", path: "/api/v1/auth/forgot-password", body: `{}`, wantStatus: fiber.StatusBadRequest},

		{name: "reset: success", path: "/api/v1/auth/reset-password", body: `{"user_id":"kc-student-uuid-004","code":"ABC","new_password":"N3w-Passw0rd!"}`, headers: map[string]string{"X-Tenant-ID": greenwoodTenant}, wantStatus: fiber.StatusOK},
		{name: "reset: missing fields", path: "/api/v1/auth/reset-password", body: `{"user_id":"kc-student-uuid-004"}`, wantStatus: fiber.StatusBadRequest},
		{name: "reset: bad code", path: "/api/v1/auth/reset-password", body: `{"user_id":"kc-student-uuid-004","code":"BAD","new_password":"N3w-Passw0rd!"}`,
			setup: func(f *passwordFixture) {
				f.idp.setPasswordErr = fmt.Errorf("w: %w", iamclaims.ErrInvalidVerificationCode)
			}, wantStatus: fiber.StatusBadRequest},
		{name: "reset: weak password", path: "/api/v1/auth/reset-password", body: `{"user_id":"kc-student-uuid-004","code":"ABC","new_password":"weak"}`,
			setup: func(f *passwordFixture) {
				f.idp.setPasswordErr = fmt.Errorf("w: %w", iamclaims.ErrPasswordPolicyViolation)
			}, wantStatus: fiber.StatusBadRequest},
		{name: "reset: IdP outage is a 500", path: "/api/v1/auth/reset-password", body: `{"user_id":"kc-student-uuid-004","code":"ABC","new_password":"N3w-Passw0rd!"}`,
			setup: func(f *passwordFixture) { f.idp.setPasswordErr = fmt.Errorf("zitadel unreachable") }, wantStatus: fiber.StatusInternalServerError},

		{name: "change: unauthenticated", path: "/api/v1/auth/me/password", body: `{"current_password":"a","new_password":"b"}`, wantStatus: fiber.StatusUnauthorized},
		{name: "change: success", path: "/api/v1/auth/me/password", body: `{"current_password":"old","new_password":"N3w-Passw0rd!"}`, headers: map[string]string{"X-User-ID": "usr-greenwood-teacher-003"}, wantStatus: fiber.StatusOK},
		{name: "change: wrong current password", path: "/api/v1/auth/me/password", body: `{"current_password":"bad","new_password":"N3w-Passw0rd!"}`, headers: map[string]string{"X-User-ID": "usr-greenwood-teacher-003"},
			setup: func(f *passwordFixture) {
				f.idp.changePasswordErr = fmt.Errorf("w: %w", iamclaims.ErrInvalidCurrentPassword)
			}, wantStatus: fiber.StatusBadRequest},

		{name: "admin: no permission", path: "/api/v1/auth/users/usr-greenwood-teacher-003/password-reset", headers: map[string]string{"X-User-ID": "usr-greenwood-student-004", "X-User-Role": "STUDENT", "X-Tenant-ID": greenwoodTenant}, wantStatus: fiber.StatusForbidden},
		{name: "admin: same school", path: "/api/v1/auth/users/usr-greenwood-teacher-003/password-reset", headers: map[string]string{"X-User-ID": "usr-greenwood-admin-002", "X-User-Role": "SCHOOL_ADMIN", "X-Tenant-ID": greenwoodTenant}, wantStatus: fiber.StatusAccepted},
		{name: "admin: other school", path: "/api/v1/auth/users/usr-greenwood-teacher-003/password-reset", headers: map[string]string{"X-User-ID": "oak-admin", "X-User-Role": "SCHOOL_ADMIN", "X-Tenant-ID": "tenant-oakridge-uuid-002"}, wantStatus: fiber.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, f := newPasswordApp(t)
			if tt.setup != nil {
				tt.setup(f)
			}
			status, body := doJSON(t, app, tt.path, tt.body, tt.headers)
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %v)", status, tt.wantStatus, body)
			}
			if status == fiber.StatusInternalServerError && strings.Contains(fmt.Sprint(body), "zitadel") {
				t.Errorf("500 response leaks IdP details: %v", body)
			}
		})
	}
}

func getJSON(t *testing.T, app *fiber.App, path string, headers map[string]string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var decoded map[string]any
	_ = json.Unmarshal(raw, &decoded)
	return resp.StatusCode, decoded
}

func TestProvisionUser_ScopedToOperator(t *testing.T) {
	const schoolA = "tenant-school-a"
	admin := map[string]string{"X-User-ID": "usr-admin", "X-User-Role": "SCHOOL_ADMIN", "X-Tenant-ID": schoolA, "X-Tenant-Subdomain": "school-a"}

	tests := []struct {
		name       string
		headers    map[string]string
		body       string
		wantStatus int
		wantTenant string
	}{
		{name: "school admin can't create a super admin", headers: admin, body: `{"username":"evil","email":"evil@x.edu","role":"SUPER_ADMIN"}`, wantStatus: 403},
		{name: "another tenant in the body is ignored", headers: admin, body: `{"username":"t1","email":"t1@x.edu","first_name":"T","last_name":"One","role":"TEACHER","tenant_id":"tenant-school-b","subdomain":"school-b"}`, wantStatus: 201, wantTenant: schoolA},
		{name: "admin without a tenant is rejected", headers: map[string]string{"X-User-ID": "usr-admin", "X-User-Role": "SCHOOL_ADMIN"}, body: `{"username":"t2","email":"t2@x.edu","role":"TEACHER"}`, wantStatus: 403},
		{name: "teacher can't provision", headers: map[string]string{"X-User-ID": "usr-t", "X-User-Role": "TEACHER", "X-Tenant-ID": schoolA}, body: `{"username":"t3","email":"t3@x.edu","role":"TEACHER"}`, wantStatus: 403},
		{name: "teacher with a member:write grant can create a teacher", headers: map[string]string{"X-User-ID": "usr-t", "X-User-Role": "TEACHER", "X-Tenant-ID": schoolA, "X-Test-Custom-Permissions": "member:write"}, body: `{"username":"t5","email":"t5@x.edu","first_name":"T","last_name":"Five","role":"TEACHER"}`, wantStatus: 201, wantTenant: schoolA},
		{name: "teacher with a member:write grant can't create a school admin", headers: map[string]string{"X-User-ID": "usr-t", "X-User-Role": "TEACHER", "X-Tenant-ID": schoolA, "X-Test-Custom-Permissions": "member:write"}, body: `{"username":"evil2","email":"evil2@x.edu","first_name":"E","last_name":"Vil","password":"Str0ng!Passw0rd","role":"SCHOOL_ADMIN"}`, wantStatus: 403},
		{name: "school admin can create a school admin", headers: admin, body: `{"username":"a2","email":"a2@x.edu","first_name":"A","last_name":"Two","role":"SCHOOL_ADMIN"}`, wantStatus: 201, wantTenant: schoolA},
		{name: "super admin chooses the tenant", headers: map[string]string{"X-User-ID": "usr-root", "X-User-Role": "SUPER_ADMIN"}, body: `{"username":"t4","email":"t4@x.edu","first_name":"T","last_name":"Four","password":"Str0ng!Passw0rd","role":"SCHOOL_ADMIN","tenant_id":"tenant-school-b"}`, wantStatus: 201, wantTenant: "tenant-school-b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, _ := newPasswordApp(t)
			status, body := doJSON(t, app, "/api/v1/auth/users", tt.body, tt.headers)
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body: %v)", status, tt.wantStatus, body)
			}
			if tt.wantTenant != "" {
				data, _ := body["data"].(map[string]any)
				if data["tenant_id"] != tt.wantTenant {
					t.Errorf("tenant = %v, want %s", data["tenant_id"], tt.wantTenant)
				}
			}
		})
	}
}

func TestGrantPermissions_ScopedToOperator(t *testing.T) {
	const schoolA = "tenant-greenwood-uuid-001"
	admin := map[string]string{"X-User-ID": "usr-admin", "X-User-Role": "SCHOOL_ADMIN", "X-Tenant-ID": schoolA}
	other := map[string]string{"X-User-ID": "usr-admin", "X-User-Role": "SCHOOL_ADMIN", "X-Tenant-ID": "tenant-other"}
	teacher := map[string]string{"X-User-ID": "usr-t", "X-User-Role": "TEACHER", "X-Tenant-ID": schoolA, "X-Test-Custom-Permissions": "settings:write"}

	tests := []struct {
		name       string
		headers    map[string]string
		body       string
		wantStatus int
	}{
		{name: "permission a school admin holds", headers: admin, body: `{"permissions":["attendance:write"]}`, wantStatus: 200},
		{name: "platform permission is refused", headers: admin, body: `{"permissions":["tenant:delete"]}`, wantStatus: 403},
		{name: "user of another school is not found", headers: other, body: `{"permissions":["attendance:write"]}`, wantStatus: 404},
		{name: "teacher with a settings:write grant can pass on what they hold", headers: teacher, body: `{"permissions":["attendance:write","settings:write"]}`, wantStatus: 200},
		{name: "teacher with a settings:write grant can't grant what they lack", headers: teacher, body: `{"permissions":["member:write"]}`, wantStatus: 403},
		{name: "teacher with a settings:write grant can't grant a platform permission", headers: teacher, body: `{"permissions":["tenant:delete"]}`, wantStatus: 403},
		{name: "teacher without the grant can't reach the route", headers: map[string]string{"X-User-ID": "usr-t", "X-User-Role": "TEACHER", "X-Tenant-ID": schoolA}, body: `{"permissions":["attendance:write"]}`, wantStatus: 403},
		{name: "not even a super admin can grant a permission no route checks", headers: map[string]string{"X-User-ID": "usr-root", "X-User-Role": "SUPER_ADMIN"}, body: `{"permissions":["tenant:delete"]}`, wantStatus: 400},
		{name: "super admin can't grant an unknown permission", headers: map[string]string{"X-User-ID": "usr-root", "X-User-Role": "SUPER_ADMIN"}, body: `{"permissions":["wizard:fly"]}`, wantStatus: 400},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, f := newPasswordApp(t)
			if err := f.users.Save(context.Background(), &domain.UserAccount{ID: "usr-target", ExternalID: "ext-target", TenantID: schoolA, Username: "target", Email: "target@school.edu", Role: rbac.RoleTeacher}); err != nil {
				t.Fatalf("Save failed: %v", err)
			}
			status, body := doJSON(t, app, "/api/v1/auth/users/usr-target/permissions", tt.body, tt.headers)
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body: %v)", status, tt.wantStatus, body)
			}
		})
	}
}

func TestResetUserMFA_AdminsOnly(t *testing.T) {
	const schoolA = "tenant-greenwood-uuid-001"
	tests := []struct {
		name    string
		headers map[string]string
		// wantForbidden is whether the route refuses before reaching the handler.
		wantForbidden bool
	}{
		{name: "school admin", headers: map[string]string{"X-User-ID": "usr-admin", "X-User-Role": "SCHOOL_ADMIN", "X-Tenant-ID": schoolA}},
		{name: "super admin", headers: map[string]string{"X-User-ID": "usr-root", "X-User-Role": "SUPER_ADMIN"}},
		{name: "teacher with a member:write grant", headers: map[string]string{"X-User-ID": "usr-t", "X-User-Role": "TEACHER", "X-Tenant-ID": schoolA, "X-Test-Custom-Permissions": "member:write"}, wantForbidden: true},
		{name: "teacher", headers: map[string]string{"X-User-ID": "usr-t", "X-User-Role": "TEACHER", "X-Tenant-ID": schoolA}, wantForbidden: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, f := newPasswordApp(t)
			if err := f.users.Save(context.Background(), &domain.UserAccount{ID: "usr-target", ExternalID: "ext-target", TenantID: schoolA, Username: "target", Email: "target@school.edu", Role: rbac.RoleTeacher}); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodDelete, "/api/v1/auth/users/usr-target/mfa", nil)
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			resp, err := app.Test(req, 5000)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if got := resp.StatusCode == http.StatusForbidden; got != tt.wantForbidden {
				t.Errorf("status = %d, want forbidden %v", resp.StatusCode, tt.wantForbidden)
			}
		})
	}
}
