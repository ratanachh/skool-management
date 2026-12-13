package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
)

func TestSecurityHeaders_ReportOnlyAndLocalhostNoHSTS(t *testing.T) {
	cfg := &config.Config{PublicOrigin: "http://localhost:3000", CSPEnforce: false}
	app := fiber.New()
	app.Use(middleware.SecurityHeaders(cfg))
	app.Get("/", func(c *fiber.Ctx) error {
		return c.SendString(i18n.CSPNonceFromContext(c.UserContext()))
	})

	res, err := app.Test(httptest.NewRequest(http.MethodGet, "/", nil))
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}

	if got := res.Header.Get(fiber.HeaderXContentTypeOptions); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := res.Header.Get("Referrer-Policy"); got != "strict-origin-when-cross-origin" {
		t.Errorf("Referrer-Policy = %q", got)
	}
	if got := res.Header.Get("Permissions-Policy"); got != "camera=(), microphone=(), geolocation=()" {
		t.Errorf("Permissions-Policy = %q", got)
	}
	if got := res.Header.Get(fiber.HeaderStrictTransportSecurity); got != "" {
		t.Errorf("Strict-Transport-Security = %q on localhost, want empty", got)
	}
	ro := res.Header.Get("Content-Security-Policy-Report-Only")
	if !strings.Contains(ro, "default-src 'self'") || !strings.Contains(ro, "'nonce-") {
		t.Errorf("Content-Security-Policy-Report-Only = %q", ro)
	}
	if got := res.Header.Get("Content-Security-Policy"); got != "" {
		t.Errorf("unexpected enforcing CSP in report-only mode: %q", got)
	}
}

func TestSecurityHeaders_EnforceAndHTTPSOriginSendsHSTS(t *testing.T) {
	cfg := &config.Config{PublicOrigin: "https://app.skool.example", CSPEnforce: true}
	app := fiber.New()
	app.Use(middleware.SecurityHeaders(cfg))
	app.Get("/", func(c *fiber.Ctx) error {
		return c.SendString("ok")
	})

	res, err := app.Test(httptest.NewRequest(http.MethodGet, "/", nil))
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}

	if got := res.Header.Get(fiber.HeaderStrictTransportSecurity); !strings.Contains(got, "max-age=") {
		t.Errorf("Strict-Transport-Security = %q on HTTPS origin", got)
	}
	csp := res.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "frame-ancestors 'none'") || !strings.Contains(csp, "'nonce-") {
		t.Errorf("Content-Security-Policy = %q", csp)
	}
	if got := res.Header.Get("Content-Security-Policy-Report-Only"); got != "" {
		t.Errorf("unexpected Report-Only header in enforce mode: %q", got)
	}
}
