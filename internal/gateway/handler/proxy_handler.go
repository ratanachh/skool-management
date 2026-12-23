package handler

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/proxy"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/response"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/valyala/fasthttp"
	"go.uber.org/zap"
)

// RegisterProxyRoutes mounts every entry of the routing table as a reverse-proxy forwarder guarded
// by the per-request timeout and per-service circuit breaker from resilience. signer (holding the
// gateway's private Ed25519 key) signs the identity assertion sent with each forwarded request.
func RegisterProxyRoutes(router fiber.Router, routing *service.RoutingService, resilience *service.ResilienceService, signer *servicetoken.IdentitySigner) {
	for _, route := range routing.Routes() {
		router.Use(route.Prefix, forward(routing, resilience, signer, route))
	}
}

// identityAssertion signs what the gateway verified about this request (the user from the auth
// middleware, the tenant from tenant resolution, the client's address) for the one service it is
// forwarded to. It returns "" for an anonymous request with no tenant when it can't sign.
func identityAssertion(c *fiber.Ctx, signer *servicetoken.IdentitySigner, audience string) (string, error) {
	id := servicetoken.Identity{
		UserID: middleware.UserID(c), Email: middleware.UserEmail(c), Name: middleware.UserName(c),
		TenantID: middleware.TenantID(c), TenantSubdomain: middleware.TenantSubdomain(c),
		Permissions: middleware.CustomPermissions(c),
		ClientIP:    c.IP(),
	}
	token, err := signer.SignIdentity(audience, id)
	if err != nil && id.UserID == "" && id.TenantID == "" {
		// Only a client IP to report, which isn't worth refusing an anonymous request over.
		return "", nil
	}
	return token, err
}

// mountedAt reports whether path is under the route mounted at mount: equal to it, or below it as
// a whole segment, with the same case. Fiber's Use matches any raw prefix, ignoring case unless the
// app is case-sensitive, so this is the one exact check before a request leaves the gateway.
func mountedAt(mount string, path string) bool {
	rest, ok := strings.CutPrefix(path, mount)
	return ok && (rest == "" || rest[0] == '/')
}

// mountedAtInAnyCase is mountedAt ignoring case. Only the asset routes match so: the gateway served
// them itself before asset-service, and its router matches any case, as asset-service's does.
func mountedAtInAnyCase(mount string, path string) bool {
	if len(path) < len(mount) || !strings.EqualFold(path[:len(mount)], mount) {
		return false
	}
	rest := path[len(mount):]
	return rest == "" || rest[0] == '/'
}

func forward(routing *service.RoutingService, resilience *service.ResilienceService, signer *servicetoken.IdentitySigner, route service.Route) fiber.Handler {
	return func(c *fiber.Ctx) error {
		// The path is routed and forwarded as received (NewPathGuard has refused any form that could
		// resolve elsewhere), so the service gets exactly the path this decision was made on.
		path := c.Path()
		if !mountedAt(c.Route().Path, path) && (route.Service != service.ServiceAsset || !mountedAtInAnyCase(c.Route().Path, path)) {
			// A case variant or look-alike of the prefix ("/EXAMS", "/examsx") is not this route.
			return c.Next()
		}
		name := routing.ServiceFor(route, path)
		targetBaseURL := routing.BaseURL(name)
		breaker := resilience.Breaker(name)

		// Service tokens and identity assertions are minted only inside the platform; ones
		// arriving from outside are never forwarded.
		c.Request().Header.Del(servicetoken.Header)
		c.Request().Header.Del(servicetoken.GatewayHeader)
		assertion, err := identityAssertion(c, signer, name.Audience())
		if err != nil {
			logger.Error("Gateway could not sign the identity assertion", zap.String("service", string(name)), zap.Error(err))
			return response.Error(c, fiber.StatusInternalServerError, "Gateway is misconfigured: cannot authenticate the request to downstream services")
		}
		if assertion != "" {
			c.Request().Header.Set(servicetoken.GatewayHeader, assertion)
		}

		// Fail fast while the service's breaker is open instead of waiting on a dependency that
		// has just failed repeatedly.
		done, err := breaker.Allow()
		if err != nil {
			c.Set(fiber.HeaderRetryAfter, strconv.Itoa(int(math.Ceil(breaker.OpenTimeout().Seconds()))))
			return response.Error(c, fiber.StatusServiceUnavailable, fmt.Sprintf("Service %s is temporarily unavailable, please retry shortly", name))
		}
		// done only honours its first call, so this records a failure solely if a panic skips the
		// explicit result below — otherwise a half-open trial slot would leak and wedge the breaker.
		defer done(false)

		destURL := targetBaseURL + path
		if query := c.Request().URI().QueryString(); len(query) > 0 {
			destURL += "?" + string(query)
		}
		timeout := resilience.Timeout()
		if name == service.ServiceAsset {
			timeout = assetTimeout(c, timeout)
			err = forwardAsset(c, destURL, timeout)
		} else {
			err = proxy.DoTimeout(c, destURL, timeout)
		}
		if err != nil {
			done(false)
			logger.Error("Gateway proxy request failed",
				zap.String("service", string(name)),
				zap.String("target_url", destURL),
				zap.String("path", path),
				zap.Error(err),
			)
			if errors.Is(err, fasthttp.ErrTimeout) {
				return response.Error(c, fiber.StatusGatewayTimeout, fmt.Sprintf("Service %s did not respond within %s", name, timeout))
			}
			return response.Error(c, fiber.StatusBadGateway, fmt.Sprintf("Service %s is unreachable", name))
		}

		done(answeredHealthy(name, c.Response().StatusCode()))
		return nil
	}
}

// answeredHealthy reports whether an answer counts as a success for the service's breaker. asset-service
// answers 503 only when too many files are being sent at once: it is up, so that answer must not open
// the breaker, or a burst of downloads would cut everyone off from every file route.
func answeredHealthy(name service.ServiceName, status int) bool {
	if name == service.ServiceAsset && status == fiber.StatusServiceUnavailable {
		return true
	}
	return !service.IsUnhealthyResponse(status)
}
