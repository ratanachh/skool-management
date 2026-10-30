package middleware

import (
	"slices"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/pkg/response"
)

// resolveUserRoleAndPermissions reads the caller's role and custom permissions from the request
// context, where the gateway's auth middleware or UserIdentityMiddleware put them after verifying
// the bearer token. Raw headers and unverified tokens are never consulted.
func resolveUserRoleAndPermissions(c *fiber.Ctx) (domain.Role, []string) {
	userRole, _ := c.Locals("user_role").(string)

	var customPerms []string
	if perms, ok := c.Locals("custom_permissions").([]string); ok {
		customPerms = perms
	}

	effectivePerms := append([]string{}, domain.DefaultRolePermissions[domain.Role(userRole)]...)
	effectivePerms = append(effectivePerms, customPerms...)

	return domain.Role(userRole), effectivePerms
}

// RequireRole creates a middleware that restricts route access to specified RBAC roles
func RequireRole(allowedRoles ...domain.Role) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if userID, _ := c.Locals("user_id").(string); userID == "" {
			return response.Error(c, fiber.StatusUnauthorized, "Authentication required")
		}

		userRole, _ := resolveUserRoleAndPermissions(c)

		// SuperAdmin bypasses role-specific gates unless explicitly restricted
		if userRole == domain.RoleSuperAdmin {
			return c.Next()
		}

		if slices.Contains(allowedRoles, userRole) {
			return c.Next()
		}

		return response.Error(c, fiber.StatusForbidden, "Forbidden: insufficient role privileges")
	}
}

// RequirePermission creates a declarative middleware restricting access by granular RBAC permission
func RequirePermission(requiredPermission string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if userID, _ := c.Locals("user_id").(string); userID == "" {
			return response.Error(c, fiber.StatusUnauthorized, "Authentication required")
		}

		userRole, effectivePerms := resolveUserRoleAndPermissions(c)

		// SuperAdmin bypasses all permission gates
		if userRole == domain.RoleSuperAdmin {
			return c.Next()
		}

		for _, p := range effectivePerms {
			if strings.EqualFold(p, requiredPermission) {
				return c.Next()
			}
		}

		return response.Error(c, fiber.StatusForbidden, "Forbidden: insufficient permissions for requested resource")
	}
}

// RequireAnyPermission creates a middleware that allows access if user holds AT LEAST ONE of the listed permissions
func RequireAnyPermission(requiredPermissions ...string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if userID, _ := c.Locals("user_id").(string); userID == "" {
			return response.Error(c, fiber.StatusUnauthorized, "Authentication required")
		}

		userRole, effectivePerms := resolveUserRoleAndPermissions(c)

		if userRole == domain.RoleSuperAdmin {
			return c.Next()
		}

		for _, req := range requiredPermissions {
			for _, p := range effectivePerms {
				if strings.EqualFold(p, req) {
					return c.Next()
				}
			}
		}

		return response.Error(c, fiber.StatusForbidden, "Forbidden: insufficient permissions")
	}
}
