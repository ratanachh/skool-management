package handler

import (
	"errors"
	"fmt"

	"github.com/gofiber/fiber/v2"
	authDomain "github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	pkgLogger "github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/response"
	"go.uber.org/zap"
)

// NewAuthMiddleware verifies the bearer token on every non-public route and propagates the
// verified identity to handlers (c.Locals) and downstream services (forwarded X-* headers).
func NewAuthMiddleware(auth *service.AuthService) fiber.Handler {
	return func(c *fiber.Ctx) error {
		path := c.Path()
		if middleware.IsPublicRoute(path) {
			return c.Next()
		}

		identity, err := auth.Authenticate(c.Context(), c.Get("Authorization"))
		if err != nil {
			if errors.Is(err, service.ErrMissingCredentials) {
				pkgLogger.Warn("Missing Authorization header: unauthorized access attempt", zap.String("path", path), zap.String("ip", c.IP()))
				return response.Error(c, fiber.StatusUnauthorized, "Unauthorized: invalid credentials.")
			}
			pkgLogger.Warn("JWT token validation failed", zap.Error(err), zap.String("path", path))
			return response.Error(c, fiber.StatusUnauthorized, fmt.Sprintf("Invalid or expired token: %s", err.Error()))
		}

		// A user's tenant comes from their Zitadel metadata. Only a super admin, who belongs to no
		// school, may pick one per request (X-Tenant-ID or the subdomain, via tenant resolution);
		// for anyone else without a tenant of their own, a tenant named by the client is dropped.
		if identity.TenantID == "" && identity.Role != string(authDomain.RoleSuperAdmin) {
			c.Locals("tenant_id", nil)
			c.Locals("tenant_subdomain", nil)
			c.Request().Header.Del("X-Tenant-ID")
			c.Request().Header.Del("X-Tenant-Subdomain")
		}

		c.Locals("user_id", identity.UserID)
		c.Locals("user_email", identity.Email)
		c.Locals("user_name", identity.Username)
		c.Locals("user_role", identity.Role)
		c.Locals("user_roles", identity.Roles)
		if identity.TenantID != "" {
			c.Locals("tenant_id", identity.TenantID)
		}
		if identity.TenantSubdomain != "" {
			c.Locals("tenant_subdomain", identity.TenantSubdomain)
		}
		for name, value := range identity.ForwardHeaders() {
			c.Request().Header.Set(name, value)
		}
		return c.Next()
	}
}
