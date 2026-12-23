package main

import (
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/member/handler"
)

// Payroll is served by payroll-service (ADR-007): member-service registers none of its routes.
func TestRegisterTenantRoutesServesNoPayrollRoute(t *testing.T) {
	app := fiber.New()
	registerTenantRoutes(app.Group("/api/v1"), handler.NewMemberHTTPHandler(nil), handler.NewPortalHTTPHandler(nil))

	payrollPrefixes := []string{"/api/v1/salary-structures", "/api/v1/payroll-runs", "/api/v1/payslips", "/api/v1/staff/payslips"}
	routes := app.GetRoutes(true)
	if len(routes) == 0 {
		t.Fatal("no tenant route registered")
	}
	for _, route := range routes {
		for _, prefix := range payrollPrefixes {
			if route.Path == prefix || strings.HasPrefix(route.Path, prefix+"/") {
				t.Errorf("member-service registers payroll route %s %s", route.Method, route.Path)
			}
		}
	}
}
