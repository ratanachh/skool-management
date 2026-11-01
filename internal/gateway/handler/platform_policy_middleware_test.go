package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/platformclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

type policySource struct {
	policy platformclient.GatewayPolicy
	flags  map[string]bool
}

func (s policySource) GetGatewayPolicy(context.Context) (*platformclient.GatewayPolicy, error) {
	return &s.policy, nil
}

func (s policySource) GetFeatureFlags(context.Context, string) (map[string]bool, error) {
	return s.flags, nil
}

// policyApp answers 200 behind middleware, with the identity authentication would have set.
func policyApp(role rbac.Role, tenantID string, trustedProxy bool, mw fiber.Handler) *fiber.App {
	cfg := fiber.Config{}
	if trustedProxy {
		cfg = fiber.Config{ProxyHeader: fiber.HeaderXForwardedFor, EnableTrustedProxyCheck: true, TrustedProxies: []string{"0.0.0.0/0"}}
	}
	app := fiber.New(cfg)
	app.Use(func(c *fiber.Ctx) error {
		if role != "" {
			c.Locals(middleware.LocalUserRole, string(role))
		}
		if tenantID != "" {
			c.Locals(middleware.LocalTenantID, tenantID)
		}
		return c.Next()
	})
	app.Use(mw)
	app.Use(func(c *fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) })
	return app
}

func TestMaintenanceMiddleware(t *testing.T) {
	policies := service.NewPlatformPolicyService(policySource{policy: platformclient.GatewayPolicy{Maintenance: platformclient.MaintenanceState{
		IsActive: true, NoticeMessage: "Back at noon", AllowedIPs: []string{"203.0.113.7"},
	}}})
	if err := policies.RefreshPolicy(context.Background()); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		role rbac.Role
		path string
		ip   string
		want int
	}{
		{name: "school user is stopped", role: rbac.RoleTeacher, path: "/api/v1/academic/classes", want: fiber.StatusServiceUnavailable},
		{name: "school admin is stopped", role: rbac.RoleSchoolAdmin, path: "/api/v1/auth/me", want: fiber.StatusServiceUnavailable},
		{name: "public form is stopped", path: "/api/v1/admissions/public/apply", want: fiber.StatusServiceUnavailable},
		{name: "password reset is stopped", path: "/api/v1/auth/reset-password", want: fiber.StatusServiceUnavailable},
		{name: "super admin passes", role: rbac.RoleSuperAdmin, path: "/api/v1/platform/maintenance", want: fiber.StatusOK},
		{name: "allowed address passes", role: rbac.RoleTeacher, path: "/api/v1/academic/classes", ip: "203.0.113.7", want: fiber.StatusOK},
		{name: "sign-in stays open", path: "/api/v1/auth/login", want: fiber.StatusOK},
		{name: "2FA sign-in stays open", path: "/api/v1/auth/login/mfa", want: fiber.StatusOK},
		{name: "refresh stays open", path: "/api/v1/auth/refresh", want: fiber.StatusOK},
		{name: "status stays open", path: "/api/v1/platform/maintenance/status", want: fiber.StatusOK},
		{name: "platform info stays open", path: "/api/v1/platform/info", want: fiber.StatusOK},
		{name: "school lookup stays open", path: "/api/v1/tenants/public/lookup", want: fiber.StatusOK},
		{name: "health stays open", path: "/api/v1/health", want: fiber.StatusOK},
		{name: "a route only named like an open one is stopped", path: "/api/v1/auth/login-hint", want: fiber.StatusServiceUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := policyApp(tt.role, "", true, handler.NewMaintenanceMiddleware(policies))
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			if tt.ip != "" {
				req.Header.Set("X-Forwarded-For", tt.ip)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tt.want {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.want)
			}
			if tt.want != fiber.StatusServiceUnavailable {
				return
			}
			if resp.Header.Get("X-Platform-Notice") != "maintenance" {
				t.Error("the web client needs the notice header to show the maintenance page")
			}
			var body struct {
				Error string `json:"error"`
				Code  string `json:"code"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body.Error != "Back at noon" || body.Code != handler.MaintenanceCode {
				t.Errorf("body = %+v", body)
			}
		})
	}
}

func TestMaintenanceMiddleware_ForgedAddressFromUntrustedClient(t *testing.T) {
	policies := service.NewPlatformPolicyService(policySource{policy: platformclient.GatewayPolicy{Maintenance: platformclient.MaintenanceState{
		IsActive: true, AllowedIPs: []string{"203.0.113.7"},
	}}})
	if err := policies.RefreshPolicy(context.Background()); err != nil {
		t.Fatal(err)
	}
	app := policyApp(rbac.RoleTeacher, "", false, handler.NewMaintenanceMiddleware(policies))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/academic/classes", nil)
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != fiber.StatusServiceUnavailable {
		t.Errorf("status = %d: a client that isn't a trusted proxy got through by naming an allowed address", resp.StatusCode)
	}
}

func TestMaintenanceMiddleware_OffLetsEveryoneThrough(t *testing.T) {
	policies := service.NewPlatformPolicyService(policySource{})
	if err := policies.RefreshPolicy(context.Background()); err != nil {
		t.Fatal(err)
	}
	app := policyApp(rbac.RoleTeacher, "", false, handler.NewMaintenanceMiddleware(policies))
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/academic/classes", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != fiber.StatusOK {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

func TestParentPortalMiddleware(t *testing.T) {
	off := map[string]bool{platformclient.FeatureParentPortal: false}
	tests := []struct {
		name  string
		flags map[string]bool
		role  rbac.Role
		path  string
		want  int
	}{
		{name: "parent is refused when off", flags: off, role: rbac.RoleParent, path: "/api/v1/parent/children", want: fiber.StatusForbidden},
		{name: "parent is refused on other services too", flags: off, role: rbac.RoleParent, path: "/api/v1/finance/invoices", want: fiber.StatusForbidden},
		{name: "parent can still reach their account", flags: off, role: rbac.RoleParent, path: "/api/v1/auth/me", want: fiber.StatusOK},
		{name: "other roles are unaffected", flags: off, role: rbac.RoleTeacher, path: "/api/v1/parent/children", want: fiber.StatusOK},
		{name: "on", flags: map[string]bool{platformclient.FeatureParentPortal: true}, role: rbac.RoleParent, path: "/api/v1/parent/children", want: fiber.StatusOK},
		{name: "unset counts as on", flags: map[string]bool{}, role: rbac.RoleParent, path: "/api/v1/parent/children", want: fiber.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			policies := service.NewPlatformPolicyService(policySource{flags: tt.flags})
			if err := policies.RefreshFeatureFlags(context.Background(), "school"); err != nil {
				t.Fatal(err)
			}
			app := policyApp(tt.role, "school", false, handler.NewParentPortalMiddleware(policies))
			resp, err := app.Test(httptest.NewRequest(http.MethodGet, tt.path, nil))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tt.want {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.want)
			}
		})
	}
}
