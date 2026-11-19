package handler

import (
	"context"
	"net"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/pkg/middleware"
)

// ExtractSubdomain extracts the tenant subdomain from a host header, e.g. "greenwood" from
// "greenwood.skoolsaas.com:8000". IP addresses, bare domains and "www" name no tenant, so they
// return "" and never reach the tenant lookup.
func ExtractSubdomain(hostname string) string {
	host := strings.ToLower(hostname)
	if withoutPort, _, err := net.SplitHostPort(host); err == nil {
		host = withoutPort
	}
	host = strings.TrimRight(strings.Trim(host, "[]"), ".")
	if net.ParseIP(host) != nil {
		return ""
	}
	subparts := strings.Split(host, ".")
	if len(subparts) < 3 || subparts[0] == "www" {
		return ""
	}
	return subparts[0]
}

// TenantIDResolver maps a school subdomain to its tenant ID. The gateway implementation serves
// from an in-memory cache and reloads from the tenant database when an entry is missing/expired.
type TenantIDResolver interface {
	ResolveTenantID(ctx context.Context, subdomain string) (string, bool)
}

// localTenantVerified marks a tenant ID the gateway confirmed against the tenant database (it is
// the subdomain's tenant), as opposed to one the client merely named in X-Tenant-ID.
const localTenantVerified = "gateway_tenant_verified"

// TenantResolutionMiddleware resolves the tenant from an explicit X-Tenant-ID header or, failing
// that, from the request subdomain via the supplied resolver (nil disables subdomain lookup).
//
// An explicit X-Tenant-ID is only a claim. It is marked verified when it matches the tenant its
// subdomain resolves to; NewAuthMiddleware drops an unverified one on public routes, where no
// token vouches for the caller (see tenantVerified).
func TenantResolutionMiddleware(resolver TenantIDResolver) fiber.Handler {
	return func(c *fiber.Ctx) error {
		explicitID := c.Get("X-Tenant-ID")
		subdomain := c.Get("X-Tenant-Subdomain")

		if subdomain == "" {
			subdomain = ExtractSubdomain(c.Hostname())
		}

		resolvedID := ""
		if subdomain != "" && resolver != nil {
			if id, found := resolver.ResolveTenantID(c.UserContext(), subdomain); found {
				resolvedID = id
			}
		}

		tenantID := explicitID
		if tenantID == "" {
			tenantID = resolvedID
		}
		c.Locals(localTenantVerified, resolvedID != "" && tenantID == resolvedID)

		if tenantID != "" {
			c.Locals(middleware.LocalTenantID, tenantID)
			c.Request().Header.Set("X-Tenant-ID", tenantID)
		}
		if subdomain != "" {
			c.Locals(middleware.LocalTenantSubdomain, subdomain)
			c.Request().Header.Set("X-Tenant-Subdomain", subdomain)
		}

		return c.Next()
	}
}

// tenantVerified reports whether TenantResolutionMiddleware confirmed the request's tenant ID
// against its subdomain.
func tenantVerified(c *fiber.Ctx) bool {
	verified, _ := c.Locals(localTenantVerified).(bool)
	return verified
}

// dropClientTenantID removes a tenant ID the client named but nothing verified, so it is neither
// signed into the identity assertion nor forwarded.
func dropClientTenantID(c *fiber.Ctx) {
	c.Locals(middleware.LocalTenantID, nil)
	c.Request().Header.Del("X-Tenant-ID")
}
