package middleware

import (
	"net"
	"net/url"
	"strings"

	"github.com/gofiber/fiber/v2"
)

// ValidateOrigin protects state-changing endpoints against cross-subdomain and cross-origin CSRF (C-15, DR-8).
func ValidateOrigin() fiber.Handler {
	return func(c *fiber.Ctx) error {
		method := c.Method()
		// Safe methods are not blocked
		if method == fiber.MethodGet || method == fiber.MethodHead || method == fiber.MethodOptions {
			return c.Next()
		}

		// 1. If Sec-Fetch-Site is present, only same-origin or none (browser address bar navigation) is allowed.
		secFetchSite := strings.ToLower(strings.TrimSpace(c.Get("Sec-Fetch-Site")))
		if secFetchSite != "" && secFetchSite != "same-origin" && secFetchSite != "none" {
			return c.Status(fiber.StatusForbidden).SendString("Forbidden: cross-origin request rejected")
		}

		reqHost := c.Hostname()
		if h, _, err := net.SplitHostPort(reqHost); err == nil {
			reqHost = h
		}

		// 2. Check Origin header
		origin := strings.TrimSpace(c.Get("Origin"))
		if origin != "" {
			u, err := url.Parse(origin)
			if err != nil || u.Hostname() == "" || !strings.EqualFold(u.Hostname(), reqHost) {
				return c.Status(fiber.StatusForbidden).SendString("Forbidden: origin mismatch")
			}
			return c.Next()
		}

		// 3. If Origin is absent, check Referer header
		referer := strings.TrimSpace(c.Get("Referer"))
		if referer != "" {
			u, err := url.Parse(referer)
			if err != nil || u.Hostname() == "" || !strings.EqualFold(u.Hostname(), reqHost) {
				return c.Status(fiber.StatusForbidden).SendString("Forbidden: referer mismatch")
			}
			return c.Next()
		}

		// 4. Both Origin and Referer are absent on a state-changing request
		return c.Status(fiber.StatusForbidden).SendString("Forbidden: missing origin and referer")
	}
}
