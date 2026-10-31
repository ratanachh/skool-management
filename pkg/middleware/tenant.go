package middleware

import (
	"context"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/response"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
)

// PublicRoutes contains endpoints that bypass JWT verification
var PublicRoutes = []string{
	"/api/v1/auth/login",
	"/api/v1/auth/refresh",
	"/api/v1/auth/forgot-password",
	"/api/v1/auth/reset-password",
	"/api/v1/auth/login-hint",
	"/api/v1/auth/parent-registration",
	"/api/v1/tenants/public",
	"/api/v1/admissions/public",
	"/api/v1/bulletins/public",
	"/api/v1/platform/maintenance/status",
	"/api/v1/assets/public",
	"/api/v1/health",
	"/api/v1/ready",
	"/storage",
	"/health",
	"/docs",
	"/swagger.json",
	"/openapi.json",
}

// IsPublicRoute checks if a request path should bypass JWT authentication
func IsPublicRoute(path string) bool {
	for _, publicPath := range PublicRoutes {
		if path == publicPath || strings.HasPrefix(path, publicPath+"/") {
			return true
		}
	}
	return false
}

// ExtractSubdomain extracts the tenant subdomain from host headers
func ExtractSubdomain(hostname string) string {
	parts := strings.Split(hostname, ":")
	host := parts[0]
	subparts := strings.Split(host, ".")
	if len(subparts) >= 3 {
		return subparts[0] // e.g. "greenwood" from "greenwood.skoolsaas.com"
	}
	return ""
}

// TenantIDResolver maps a school subdomain to its tenant ID. The gateway implementation serves
// from an in-memory cache and reloads from the tenant database when an entry is missing/expired.
type TenantIDResolver interface {
	ResolveTenantID(ctx context.Context, subdomain string) (string, bool)
}

// TenantResolutionMiddleware resolves the tenant from an explicit X-Tenant-ID header or, failing
// that, from the request subdomain via the supplied resolver (nil disables subdomain lookup).
func TenantResolutionMiddleware(resolver TenantIDResolver) fiber.Handler {
	return func(c *fiber.Ctx) error {
		// Check X-Tenant-ID header first (explicit)
		tenantID := c.Get("X-Tenant-ID")
		subdomain := c.Get("X-Tenant-Subdomain")

		if subdomain == "" {
			subdomain = ExtractSubdomain(c.Hostname())
		}

		if tenantID == "" && subdomain != "" && resolver != nil {
			if resolvedID, found := resolver.ResolveTenantID(c.UserContext(), subdomain); found {
				tenantID = resolvedID
			}
		}

		if tenantID != "" {
			c.Locals("tenant_id", tenantID)
			c.Request().Header.Set("X-Tenant-ID", tenantID)
		}
		if subdomain != "" {
			c.Locals("tenant_subdomain", subdomain)
			c.Request().Header.Set("X-Tenant-Subdomain", subdomain)
		}

		return c.Next()
	}
}

// TokenVerifier verifies a bearer token's signature, issuer and expiry and returns its claims.
// Satisfied by *zitadel.TokenVerifier.
type TokenVerifier interface {
	Verify(ctx context.Context, tokenString string) (*iamclaims.TokenClaims, error)
}

// identityVerifyTimeout bounds token verification, which may fetch the IdP's signing keys.
const identityVerifyTimeout = 5 * time.Second

// GatewayIdentityVerifier checks the API gateway's signed identity assertion (see
// pkg/servicetoken). Satisfied by *servicetoken.Verifier.
type GatewayIdentityVerifier interface {
	VerifyIdentity(token string) (*servicetoken.Claims, error)
}

// UserIdentityMiddleware resolves the caller's identity for a downstream service. Raw identity
// headers (X-Tenant-ID, X-User-*) are never trusted:
//   - user ID and role come only from the verified bearer token;
//   - tenant, subdomain, email and name come from the gateway's signed identity assertion
//     (servicetoken.GatewayHeader), which the gateway builds from Zitadel metadata because
//     access tokens don't carry them, falling back to the token's own claims.
//
// On a protected route, the request gets 401 when its token is invalid, when its assertion is
// invalid, when the assertion names a different user than the token, or when it claims a user
// (in X-User-ID or an assertion) without a valid token. Without an assertion, a valid token
// still identifies the user but carries no tenant, so tenant-scoped queries find nothing.
//
// On public routes (see PublicRoutes) none of this blocks the request: anything that doesn't
// check out is ignored and the caller is anonymous, with only a gateway-asserted tenant.
func UserIdentityMiddleware(verifier TokenVerifier, gateway GatewayIdentityVerifier) fiber.Handler {
	return func(c *fiber.Ctx) error {
		public := IsPublicRoute(c.Path())
		unauthorized := func(message string) error {
			return response.Error(c, fiber.StatusUnauthorized, message)
		}

		var asserted *servicetoken.Claims
		if raw := c.Get(servicetoken.GatewayHeader); raw != "" {
			if gateway != nil {
				if verified, err := gateway.VerifyIdentity(raw); err == nil {
					asserted = verified
				}
			}
			if asserted == nil && !public {
				return unauthorized("Invalid gateway identity assertion")
			}
		}

		var claims *iamclaims.TokenClaims
		if authHeader := c.Get("Authorization"); authHeader != "" {
			ctx, cancel := context.WithTimeout(c.Context(), identityVerifyTimeout)
			verified, err := verifier.Verify(ctx, authHeader)
			cancel()
			switch {
			case err == nil:
				claims = verified
			case !public:
				return unauthorized("Invalid or expired token")
			}
		}

		if claims == nil {
			claimsUser := c.Get("X-User-ID") != "" || (asserted != nil && asserted.UserID != "")
			if claimsUser && !public {
				return unauthorized("Authentication required: user identity must come with a valid bearer token")
			}
			// Anonymous: only a tenant the gateway resolved and signed for an anonymous request.
			if asserted != nil && asserted.UserID == "" {
				setTenantLocals(c, asserted.TenantID, asserted.TenantSubdomain)
			}
			return c.Next()
		}

		if headerUserID := c.Get("X-User-ID"); headerUserID != "" && headerUserID != claims.UserID {
			if !public {
				return unauthorized("Token does not match the forwarded user identity")
			}
			return c.Next()
		}
		if asserted != nil && asserted.UserID != claims.UserID {
			if !public {
				return unauthorized("Token does not match the gateway's identity assertion")
			}
			return c.Next()
		}

		c.Locals("user_id", claims.UserID)
		c.Locals("user_role", claims.PrimaryRole())
		email, name := claims.Email, claims.Username
		tenantID, subdomain := claims.TenantID, claims.TenantSubdomain
		if asserted != nil {
			email, name = firstNonEmpty(asserted.Email, email), firstNonEmpty(asserted.Name, name)
			tenantID, subdomain = asserted.TenantID, asserted.TenantSubdomain
		}
		if email != "" {
			c.Locals("user_email", email)
		}
		if name != "" {
			c.Locals("user_name", name)
		}
		setTenantLocals(c, tenantID, subdomain)
		return c.Next()
	}
}

// RequireTenant rejects requests with no resolved tenant on tenant-scoped services, so a valid token
// without a school can't reach their data. That includes a super admin who hasn't named a school
// (X-Tenant-ID or subdomain at the gateway). Public routes pass through: an anonymous caller without
// a tenant simply finds nothing.
func RequireTenant() fiber.Handler {
	return func(c *fiber.Ctx) error {
		if IsPublicRoute(c.Path()) {
			return c.Next()
		}
		if tenantID, _ := c.Locals("tenant_id").(string); tenantID == "" {
			return response.Error(c, fiber.StatusForbidden, "Tenant context is required")
		}
		return c.Next()
	}
}

func setTenantLocals(c *fiber.Ctx, tenantID string, subdomain string) {
	if tenantID != "" {
		c.Locals("tenant_id", tenantID)
	}
	if subdomain != "" {
		c.Locals("tenant_subdomain", subdomain)
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
