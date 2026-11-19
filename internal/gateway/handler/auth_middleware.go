package handler

import (
	"errors"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
	"go.uber.org/zap"
)

// NewAuthMiddleware verifies the bearer token on every non-public route and propagates the
// verified identity to handlers (c.Locals) and downstream services (forwarded X-* headers).
func NewAuthMiddleware(auth *service.AuthService) fiber.Handler {
	return func(c *fiber.Ctx) error {
		path := c.Path()
		if middleware.IsPublicRoute(path) {
			// No token vouches for an anonymous caller, so a client-named tenant ID is kept only
			// when it is the tenant of the request's subdomain. Otherwise the gateway would sign
			// any UUID into the identity assertion, skipping the existence check on the subdomain.
			if !tenantVerified(c) {
				dropClientTenantID(c)
			}
			return c.Next()
		}

		identity, err := auth.Authenticate(c.UserContext(), c.Get("Authorization"))
		if err != nil {
			if errors.Is(err, service.ErrMissingCredentials) {
				logger.Warn("Missing Authorization header: unauthorized access attempt", zap.String("path", path), zap.String("ip", c.IP()))
				return response.Error(c, fiber.StatusUnauthorized, "Unauthorized: invalid credentials.")
			}
			if errors.Is(err, service.ErrNoRole) {
				logger.Warn("Authenticated user has no recognized role", zap.Error(err), zap.String("path", path))
				return response.Error(c, fiber.StatusForbidden, "Your account has no role assigned")
			}
			logger.Warn("JWT token validation failed", zap.Error(err), zap.String("path", path))
			return response.Error(c, fiber.StatusUnauthorized, "Invalid or expired token")
		}

		// A user's tenant comes from their Zitadel metadata. Only a super admin, who belongs to no
		// school, may pick one per request (X-Tenant-ID or the subdomain, via tenant resolution);
		// for anyone else without a tenant of their own, a tenant named by the client is dropped.
		if identity.TenantID == "" && identity.Role != string(rbac.RoleSuperAdmin) {
			c.Locals(middleware.LocalTenantID, nil)
			c.Locals(middleware.LocalTenantSubdomain, nil)
			c.Request().Header.Del("X-Tenant-ID")
			c.Request().Header.Del("X-Tenant-Subdomain")
		}

		c.Locals(middleware.LocalUserID, identity.UserID)
		c.Locals(middleware.LocalUserEmail, identity.Email)
		c.Locals(middleware.LocalUserName, identity.Username)
		c.Locals(middleware.LocalUserRole, identity.Role)
		c.Locals(middleware.LocalUserRoles, identity.Roles)
		c.Locals(middleware.LocalCustomPermissions, identity.Permissions)
		if identity.TenantID != "" {
			c.Locals(middleware.LocalTenantID, identity.TenantID)
		}
		if identity.TenantSubdomain != "" {
			c.Locals(middleware.LocalTenantSubdomain, identity.TenantSubdomain)
		}
		for name, value := range identity.ForwardHeaders() {
			c.Request().Header.Set(name, value)
		}
		return c.Next()
	}
}
