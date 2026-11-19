package middleware

import (
	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/pkg/response"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
)

// ServiceTokenVerifier checks a token sent by another internal service (see pkg/servicetoken).
type ServiceTokenVerifier interface {
	Verify(token string) (*servicetoken.Claims, error)
}

// RequireServiceToken guards routes meant only for other internal services. The request must
// carry a valid servicetoken.Header; a user's bearer token, or no token, gets 401. The tenant is
// taken from the signed token and overrides anything UserIdentityMiddleware set from the
// X-Tenant-ID header, and the user identity Locals are cleared so handlers can't mistake the
// call for a user's.
func RequireServiceToken(verifier ServiceTokenVerifier) fiber.Handler {
	return func(c *fiber.Ctx) error {
		claims, err := verifier.Verify(c.Get(servicetoken.Header))
		if err != nil {
			return response.Error(c, fiber.StatusUnauthorized, "Unauthorized: valid service token required")
		}
		for _, key := range []string{
			LocalUserID, LocalUserRole, LocalUserRoles, LocalUserEmail, LocalUserName,
			LocalCustomPermissions, LocalTenantSubdomain,
		} {
			c.Locals(key, nil)
		}
		c.Locals(LocalTenantID, claims.TenantID)
		c.Locals(LocalServiceCaller, claims.Subject)
		return c.Next()
	}
}
