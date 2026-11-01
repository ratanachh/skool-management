package middleware

import (
	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

// Request-context keys for the identity verified by UserIdentityMiddleware or the gateway's auth
// middleware. Read them through the accessors below rather than with c.Locals.
const (
	LocalUserID            = "user_id"
	LocalUserRole          = "user_role"
	LocalUserRoles         = "user_roles"
	LocalUserEmail         = "user_email"
	LocalUserName          = "user_name"
	LocalTenantID          = "tenant_id"
	LocalTenantSubdomain   = "tenant_subdomain"
	LocalCustomPermissions = "custom_permissions"
	LocalClientIP          = "client_ip"
	LocalServiceCaller     = "service_caller"
)

func localString(c *fiber.Ctx, key string) string {
	value, _ := c.Locals(key).(string)
	return value
}

// UserID returns the verified caller's ID, or "" for an anonymous request.
func UserID(c *fiber.Ctx) string { return localString(c, LocalUserID) }

// UserRole returns the verified caller's role, or "" for an anonymous request.
func UserRole(c *fiber.Ctx) rbac.Role { return rbac.Role(localString(c, LocalUserRole)) }

// UserEmail returns the verified caller's email, or "" if unknown.
func UserEmail(c *fiber.Ctx) string { return localString(c, LocalUserEmail) }

// UserName returns the verified caller's display name, or "" if unknown.
func UserName(c *fiber.Ctx) string { return localString(c, LocalUserName) }

// TenantID returns the tenant the request is scoped to, or "" if it has none.
func TenantID(c *fiber.Ctx) string { return localString(c, LocalTenantID) }

// TenantSubdomain returns the subdomain of the tenant the request is scoped to, or "" if unknown.
func TenantSubdomain(c *fiber.Ctx) string { return localString(c, LocalTenantSubdomain) }

// ClientIP returns the address the request really came from, as asserted by the gateway. Behind the
// gateway c.IP() is only ever the gateway itself, so use this for anything recorded about the caller.
func ClientIP(c *fiber.Ctx) string {
	if ip := localString(c, LocalClientIP); ip != "" {
		return ip
	}
	return c.IP()
}

// ServiceCaller returns the service that called an internal route, from its verified service token.
func ServiceCaller(c *fiber.Ctx) string { return localString(c, LocalServiceCaller) }

// CustomPermissions returns the permissions granted to the caller beyond their role.
func CustomPermissions(c *fiber.Ctx) []string {
	permissions, _ := c.Locals(LocalCustomPermissions).([]string)
	return permissions
}
