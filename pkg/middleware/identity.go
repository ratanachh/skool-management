package middleware

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/response"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
)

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
//   - tenant, subdomain, email, name and custom permissions come from the gateway's signed identity assertion
//     (servicetoken.GatewayHeader), which the gateway builds from Zitadel metadata because
//     access tokens don't carry them, falling back to the token's own claims.
//
// On a protected route, the request gets 401 when its token is invalid, when its assertion is
// invalid, when the assertion names a different user than the token, or when it claims a user
// (in X-User-ID or an assertion) without a valid token. It gets 403 when a valid token carries no
// recognized role. Without an assertion, a valid token still identifies the user but carries no
// tenant, so tenant-scoped queries find nothing.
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

		if asserted != nil && asserted.ClientIP != "" {
			c.Locals(LocalClientIP, asserted.ClientIP)
		}

		var claims *iamclaims.TokenClaims
		if authHeader := c.Get("Authorization"); authHeader != "" {
			ctx, cancel := context.WithTimeout(c.UserContext(), identityVerifyTimeout)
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

		role := claims.PrimaryRole()
		if role == "" {
			if !public {
				return response.Error(c, fiber.StatusForbidden, "Your account has no role assigned")
			}
			return c.Next()
		}

		c.Locals(LocalUserID, claims.UserID)
		c.Locals(LocalUserRole, role)
		email, name := claims.Email, claims.Username
		tenantID, subdomain := claims.TenantID, claims.TenantSubdomain
		if asserted != nil {
			email, name = firstNonEmpty(asserted.Email, email), firstNonEmpty(asserted.Name, name)
			tenantID, subdomain = asserted.TenantID, asserted.TenantSubdomain
		}
		if email != "" {
			c.Locals(LocalUserEmail, email)
		}
		if name != "" {
			c.Locals(LocalUserName, name)
		}
		setTenantLocals(c, tenantID, subdomain)
		if asserted != nil && len(asserted.Permissions) > 0 {
			c.Locals(LocalCustomPermissions, asserted.Permissions)
		}
		return c.Next()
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
