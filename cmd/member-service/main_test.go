package main

import (
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/member/handler"
	payrollHandlerPkg "github.com/ratanachh/skool-management/internal/payroll/handler"
)

// Fiber serves a request with the first matching route, so a fixed path must be registered before
// a parameter route that also matches it.
func TestRegisterTenantRoutesServesFixedStaffPathsBeforeStaffByID(t *testing.T) {
	app := fiber.New()
	registerTenantRoutes(app.Group("/api/v1"), handler.NewMemberHTTPHandler(nil), handler.NewPortalHTTPHandler(nil),
		payrollHandlerPkg.NewSalaryHTTPHandler(nil), payrollHandlerPkg.NewPayrollHTTPHandler(nil))

	order := map[string]int{}
	for i, route := range app.GetRoutes(true) {
		if route.Method != fiber.MethodGet {
			continue
		}
		if _, seen := order[route.Path]; !seen {
			order[route.Path] = i
		}
	}
	tests := []struct {
		fixed string
		param string
	}{
		{fixed: "/api/v1/staff/payslips", param: "/api/v1/staff/:id"},
		{fixed: "/api/v1/staff/payslips/:id", param: "/api/v1/staff/:id/workload"},
	}
	for _, tt := range tests {
		fixed, ok := order[tt.fixed]
		if !ok {
			t.Fatalf("GET %s is not registered", tt.fixed)
		}
		param, ok := order[tt.param]
		if !ok {
			t.Fatalf("GET %s is not registered", tt.param)
		}
		if fixed > param {
			t.Errorf("GET %s is registered after GET %s, which takes its requests", tt.fixed, tt.param)
		}
	}
}
