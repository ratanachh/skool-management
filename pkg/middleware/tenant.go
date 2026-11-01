package middleware

import (
	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/pkg/response"
)

// RequireTenant rejects requests with no resolved tenant on tenant-scoped services, so a valid token
// without a school can't reach their data. That includes a super admin who hasn't named a school
// (X-Tenant-ID or subdomain at the gateway). Public routes pass through: an anonymous caller without
// a tenant simply finds nothing.
func RequireTenant() fiber.Handler {
	return func(c *fiber.Ctx) error {
		if IsPublicRoute(c.Path()) {
			return c.Next()
		}
		if TenantID(c) == "" {
			return response.Error(c, fiber.StatusForbidden, "Tenant context is required")
		}
		return c.Next()
	}
}

func setTenantLocals(c *fiber.Ctx, tenantID string, subdomain string) {
	if tenantID != "" {
		c.Locals(LocalTenantID, tenantID)
	}
	if subdomain != "" {
		c.Locals(LocalTenantSubdomain, subdomain)
	}
}
