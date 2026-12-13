package middleware

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/url"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
)

const (
	permissionsPolicyValue = "camera=(), microphone=(), geolocation=()"
	referrerPolicyValue    = "strict-origin-when-cross-origin"
	hstsValue              = "max-age=31536000; includeSubDomains"
)

// SecurityHeaders sets strict browser security headers, a per-request CSP nonce in context,
// and HSTS when the configured PublicOrigin is HTTPS (INC2-11).
func SecurityHeaders(cfg *config.Config) fiber.Handler {
	return func(c *fiber.Ctx) error {
		nonce := newCSPNonce()
		c.SetUserContext(i18n.WithCSPNonce(c.UserContext(), nonce))

		c.Set(fiber.HeaderXContentTypeOptions, "nosniff")
		c.Set("Referrer-Policy", referrerPolicyValue)
		c.Set("Permissions-Policy", permissionsPolicyValue)

		csp := fmt.Sprintf(
			"default-src 'self'; script-src 'self' 'unsafe-eval' 'nonce-%s'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self'; connect-src 'self'; worker-src 'self'; manifest-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'",
			nonce,
		)
		if cfg != nil && cfg.CSPEnforce {
			c.Set("Content-Security-Policy", csp)
		} else {
			c.Set("Content-Security-Policy-Report-Only", csp)
		}

		if isHTTPSOrigin(cfg) {
			c.Set(fiber.HeaderStrictTransportSecurity, hstsValue)
		}

		return c.Next()
	}
}

func newCSPNonce() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return base64.StdEncoding.EncodeToString(b[:])
}

func isHTTPSOrigin(cfg *config.Config) bool {
	if cfg == nil {
		return false
	}
	raw := strings.TrimSpace(cfg.PublicOrigin)
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host != "" && host != "localhost" && host != "127.0.0.1" && host != "::1"
}
