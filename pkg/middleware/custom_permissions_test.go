package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
)

func TestCustomPermissions_ComeOnlyFromTheSignedAssertion(t *testing.T) {
	const required = rbac.PermAuditRead // not in a teacher's default permissions
	app := fiber.New()
	app.Use(middleware.UserIdentityMiddleware(hmacVerifier{}, servicetoken.NewVerifier(identityTestSecret, "member-service")))
	app.Get("/api/v1/things", middleware.RequirePermission(required), func(c *fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) })

	gateway := servicetoken.NewSigner(identityTestSecret, servicetoken.GatewaySubject)
	assertion := func(t *testing.T, signer *servicetoken.Signer, userID string, permissions ...string) string {
		t.Helper()
		token, err := signer.SignIdentity("member-service", servicetoken.Identity{UserID: userID, TenantID: "t1", Permissions: permissions})
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	token := zitadelLikeToken("kc-sarah", rbac.RoleTeacher)

	tests := []struct {
		name       string
		headers    func(t *testing.T) map[string]string
		wantStatus int
	}{
		{
			name: "a grant in the assertion passes the route",
			headers: func(t *testing.T) map[string]string {
				return map[string]string{"Authorization": token, servicetoken.GatewayHeader: assertion(t, gateway, "kc-sarah", required)}
			},
			wantStatus: 200,
		},
		{
			name: "a grant is matched case-insensitively, like role permissions",
			headers: func(t *testing.T) map[string]string {
				return map[string]string{"Authorization": token, servicetoken.GatewayHeader: assertion(t, gateway, "kc-sarah", "AUDIT:READ")}
			},
			wantStatus: 200,
		},
		{
			name: "another grant doesn't pass the route",
			headers: func(t *testing.T) map[string]string {
				return map[string]string{"Authorization": token, servicetoken.GatewayHeader: assertion(t, gateway, "kc-sarah", rbac.PermSettingsWrite)}
			},
			wantStatus: 403,
		},
		{
			name: "no grants",
			headers: func(t *testing.T) map[string]string {
				return map[string]string{"Authorization": token, servicetoken.GatewayHeader: assertion(t, gateway, "kc-sarah")}
			},
			wantStatus: 403,
		},
		{
			name: "no assertion means no grants",
			headers: func(t *testing.T) map[string]string {
				return map[string]string{"Authorization": token}
			},
			wantStatus: 403,
		},
		{
			name: "headers can't claim a grant",
			headers: func(t *testing.T) map[string]string {
				return map[string]string{"Authorization": token, "X-Custom-Permissions": required, "custom_permissions": required, "X-Permissions": required}
			},
			wantStatus: 403,
		},
		{
			name: "a grant for another user is refused",
			headers: func(t *testing.T) map[string]string {
				return map[string]string{"Authorization": token, servicetoken.GatewayHeader: assertion(t, gateway, "kc-root", required)}
			},
			wantStatus: 401,
		},
		{
			name: "a grant signed by another service is refused",
			headers: func(t *testing.T) map[string]string {
				return map[string]string{"Authorization": token, servicetoken.GatewayHeader: assertion(t, servicetoken.NewSigner(identityTestSecret, "finance-service"), "kc-sarah", required)}
			},
			wantStatus: 401,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/things", nil)
			for k, v := range tt.headers(t) {
				req.Header.Set(k, v)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tt.wantStatus {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
		})
	}
}

func TestHasPermission(t *testing.T) {
	tests := []struct {
		name       string
		role       string
		custom     []string
		permission string
		want       bool
	}{
		{name: "from the role", role: "TEACHER", permission: rbac.PermGradesWrite, want: true},
		{name: "not held", role: "TEACHER", permission: rbac.PermAuditRead},
		{name: "from a custom grant", role: "TEACHER", custom: []string{rbac.PermAuditRead}, permission: rbac.PermAuditRead, want: true},
		{name: "super admin holds everything", role: "SUPER_ADMIN", permission: "anything:at-all", want: true},
		{name: "no role", permission: rbac.PermGradesRead},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := fiber.New()
			var got bool
			app.Get("/", func(c *fiber.Ctx) error {
				c.Locals("user_role", tt.role)
				c.Locals("custom_permissions", tt.custom)
				got = middleware.HasPermission(c, tt.permission)
				return nil
			})
			resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/", nil))
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if got != tt.want {
				t.Errorf("HasPermission = %v, want %v", got, tt.want)
			}
		})
	}
}
