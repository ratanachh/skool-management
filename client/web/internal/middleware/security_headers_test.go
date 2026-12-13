package middleware_test

import (
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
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
	// frame-ancestors is not applied while the CSP is only reported, so framing is refused here.
	if got := res.Header.Get(fiber.HeaderXFrameOptions); got != "DENY" {
		t.Errorf("X-Frame-Options = %q in report-only mode, want DENY", got)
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
	if got := res.Header.Get(fiber.HeaderXFrameOptions); got != "DENY" {
		t.Errorf("X-Frame-Options = %q in enforce mode, want DENY", got)
	}
}

func TestSecurityHeaders_NonceIsFreshPerResponseAndMatchesContext(t *testing.T) {
	app := fiber.New()
	app.Use(middleware.SecurityHeaders(&config.Config{CSPEnforce: true}))
	app.Get("/", func(c *fiber.Ctx) error {
		return c.SendString(i18n.CSPNonceFromContext(c.UserContext()))
	})

	seen := map[string]bool{}
	for i := 0; i < 20; i++ {
		res, err := app.Test(httptest.NewRequest(http.MethodGet, "/", nil))
		if err != nil {
			t.Fatalf("GET /: %v", err)
		}
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		nonce := string(body)
		if len(nonce) < 22 {
			t.Fatalf("nonce %q is too short", nonce)
		}
		if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "'nonce-"+nonce+"'") {
			t.Fatalf("CSP %q does not carry the nonce given to templates (%q)", csp, nonce)
		}
		if seen[nonce] {
			t.Fatalf("nonce %q reused across responses", nonce)
		}
		seen[nonce] = true
	}
}

func TestSecurityHeaders_ScriptSrcHasNoUnsafeInline(t *testing.T) {
	app := fiber.New()
	app.Use(middleware.SecurityHeaders(&config.Config{CSPEnforce: true}))
	app.Get("/", func(c *fiber.Ctx) error { return c.SendString("ok") })

	res, err := app.Test(httptest.NewRequest(http.MethodGet, "/", nil))
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	for _, directive := range strings.Split(res.Header.Get("Content-Security-Policy"), ";") {
		directive = strings.TrimSpace(directive)
		if strings.HasPrefix(directive, "script-src") && strings.Contains(directive, "'unsafe-inline'") {
			t.Errorf("script-src allows inline scripts: %q", directive)
		}
	}
}

func TestSecurityHeaders_HSTSOnlyForHostedHTTPSOrigin(t *testing.T) {
	tests := []struct {
		name     string
		cfg      *config.Config
		wantHSTS bool
	}{
		{name: "nil config", cfg: nil, wantHSTS: false},
		{name: "empty origin", cfg: &config.Config{}, wantHSTS: false},
		{name: "http hosted origin", cfg: &config.Config{PublicOrigin: "http://app.skool.example"}, wantHSTS: false},
		{name: "https localhost", cfg: &config.Config{PublicOrigin: "https://localhost:3000"}, wantHSTS: false},
		{name: "https loopback ip", cfg: &config.Config{PublicOrigin: "https://127.0.0.1"}, wantHSTS: false},
		{name: "https ipv6 loopback", cfg: &config.Config{PublicOrigin: "https://[::1]:8443"}, wantHSTS: false},
		{name: "malformed origin", cfg: &config.Config{PublicOrigin: "https://%zz"}, wantHSTS: false},
		{name: "https hosted origin", cfg: &config.Config{PublicOrigin: "https://app.skool.example"}, wantHSTS: true},
		{name: "upper-case scheme with spaces", cfg: &config.Config{PublicOrigin: "  HTTPS://App.Skool.Example  "}, wantHSTS: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := fiber.New()
			app.Use(middleware.SecurityHeaders(tt.cfg))
			app.Get("/", func(c *fiber.Ctx) error { return c.SendString("ok") })

			res, err := app.Test(httptest.NewRequest(http.MethodGet, "/", nil))
			if err != nil {
				t.Fatalf("GET /: %v", err)
			}
			got := res.Header.Get(fiber.HeaderStrictTransportSecurity) != ""
			if got != tt.wantHSTS {
				t.Errorf("HSTS sent = %v, want %v", got, tt.wantHSTS)
			}
			if res.Header.Get("Content-Security-Policy-Report-Only") == "" && (tt.cfg == nil || !tt.cfg.CSPEnforce) {
				t.Errorf("report-only CSP missing for %s", tt.name)
			}
		})
	}
}

// The CSP has no 'unsafe-hashes', so an inline event handler such as onclick= never runs. Views name
// their behaviour in data-* attributes that static/js/app.js listens for, or use Alpine directives.
func TestViews_HaveNoInlineEventHandlers(t *testing.T) {
	handler := regexp.MustCompile(`(?i)(^|[\s"'])on[a-z]+\s*=`)
	views := filepath.Join("..", "..", "views")
	checked := 0
	err := filepath.WalkDir(views, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".templ" {
			return err
		}
		checked++
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(src), "\n") {
			if handler.MatchString(line) {
				t.Errorf("%s:%d has an inline event handler: %s", path, i+1, strings.TrimSpace(line))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no templ views found")
	}
}
