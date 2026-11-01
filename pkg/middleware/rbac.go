// Package middleware holds the Fiber middleware services share: verified identity (UserIdentityMiddleware),
// role and permission checks, tenant requirements and service-token authentication.
package middleware

import (
	"slices"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
)

// resolveUserRoleAndPermissions reads the caller's role and custom permissions from the request
// context, where the gateway's auth middleware or UserIdentityMiddleware put them after verifying
// the bearer token. Raw headers and unverified tokens are never consulted.
func resolveUserRoleAndPermissions(c *fiber.Ctx) (rbac.Role, []string) {
	userRole := UserRole(c)
	effectivePerms := append([]string{}, rbac.DefaultRolePermissions[userRole]...)
	effectivePerms = append(effectivePerms, CustomPermissions(c)...)
	return userRole, effectivePerms
}

// HasPermission reports whether the caller holds permission, through their role or a custom grant.
// Use it for decisions inside a handler; RequirePermission guards a whole route.
func HasPermission(c *fiber.Ctx, permission string) bool {
	userRole, effectivePerms := resolveUserRoleAndPermissions(c)
	if userRole == rbac.RoleSuperAdmin {
		return true
	}
	return slices.ContainsFunc(effectivePerms, func(p string) bool {
		return strings.EqualFold(p, permission)
	})
}

// RequireRole creates a middleware that restricts route access to specified RBAC roles
func RequireRole(allowedRoles ...rbac.Role) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if UserID(c) == "" {
			return response.Error(c, fiber.StatusUnauthorized, "Authentication required")
		}

		userRole, _ := resolveUserRoleAndPermissions(c)

		// SuperAdmin bypasses role-specific gates unless explicitly restricted
		if userRole == rbac.RoleSuperAdmin {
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
		if UserID(c) == "" {
			return response.Error(c, fiber.StatusUnauthorized, "Authentication required")
		}

		userRole, effectivePerms := resolveUserRoleAndPermissions(c)

		// SuperAdmin bypasses all permission gates
		if userRole == rbac.RoleSuperAdmin {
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
