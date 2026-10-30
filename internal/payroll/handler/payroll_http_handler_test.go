package handler_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/payroll/handler"
	"github.com/ratanachh/skool-management/internal/payroll/service"
)

// RBAC rejections happen at the routing layer before any service call, so nil-backed services
// are sufficient to prove which roles can reach each route group.
//
// The stand-in middleware below plays the part of middleware.UserIdentityMiddleware, which puts
// the verified caller's identity in c.Locals; the RBAC guards read it only from there.
func newApp() *fiber.App {
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		for header, local := range map[string]string{"X-User-ID": "user_id", "X-User-Role": "user_role", "X-Tenant-ID": "tenant_id"} {
			if v := c.Get(header); v != "" {
				c.Locals(local, v)
			}
		}
		return c.Next()
	})
	api := app.Group("/api/v1")
	handler.NewSalaryHTTPHandler(service.NewSalaryService(nil, nil, nil, nil, nil)).RegisterRoutes(api)
	handler.NewPayrollHTTPHandler(service.NewPayrollService(nil, nil, nil, nil, nil)).RegisterRoutes(api)
	return app
}

func TestPayrollRoutes_RBAC(t *testing.T) {
	app := newApp()
	tests := []struct {
		name, method, path, role string
		want                     int
	}{
		{"teacher cannot list runs", http.MethodGet, "/api/v1/payroll-runs", "TEACHER", http.StatusForbidden},
		{"parent cannot create salary", http.MethodPost, "/api/v1/salary-structures", "PARENT", http.StatusForbidden},
		{"student cannot approve", http.MethodPost, "/api/v1/payroll-runs/x/approve", "STUDENT", http.StatusForbidden},
		{"school admin cannot use staff self-service", http.MethodGet, "/api/v1/staff/payslips", "SCHOOL_ADMIN", http.StatusForbidden},
		{"student cannot use staff self-service", http.MethodGet, "/api/v1/staff/payslips", "STUDENT", http.StatusForbidden},
		{"teacher cannot read admin payslip", http.MethodGet, "/api/v1/payslips/x", "TEACHER", http.StatusForbidden},
		{"unauthenticated rejected", http.MethodGet, "/api/v1/payroll-runs", "", http.StatusUnauthorized},
	}
	for _, tt := range tests {
		req := httptest.NewRequest(tt.method, tt.path, nil)
		if tt.role != "" {
			req.Header.Set("X-User-ID", "u-1")
			req.Header.Set("X-User-Role", tt.role)
			req.Header.Set("X-Tenant-ID", "school-1")
		}
		resp, err := app.Test(req, 2000)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if resp.StatusCode != tt.want {
			t.Errorf("%s: got %d want %d", tt.name, resp.StatusCode, tt.want)
		}
	}
}
