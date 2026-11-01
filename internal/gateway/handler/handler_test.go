package handler_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
)

type validator struct {
	claims *iamclaims.TokenClaims
	err    error
}

func (v validator) ValidateToken(context.Context, string) (*iamclaims.TokenClaims, error) {
	return v.claims, v.err
}

func TestAuthMiddleware(t *testing.T) {
	newApp := func(v validator) *fiber.App {
		app := fiber.New()
		app.Use(handler.NewAuthMiddleware(service.NewAuthService(v)))
		app.Get("/api/v1/secure", func(c *fiber.Ctx) error {
			return c.SendString(c.Locals("user_id").(string) + "|" + c.Get("X-Tenant-ID") + "|" + c.Get("X-User-ID"))
		})
		app.Get("/api/v1/auth/login", func(c *fiber.Ctx) error { return c.SendString("public") })
		return app
	}
	do := func(app *fiber.App, path, auth string) (int, string) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := app.Test(req, 2000)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	ok := newApp(validator{claims: &iamclaims.TokenClaims{UserID: "u1", TenantID: "t1", Roles: []string{"TEACHER"}}})
	if code, body := do(ok, "/api/v1/secure", "Bearer x"); code != 200 || body != "u1|t1|u1" {
		t.Errorf("authenticated: %d %q", code, body)
	}
	if code, _ := do(ok, "/api/v1/secure", ""); code != 401 {
		t.Errorf("missing token: %d", code)
	}
	if code, body := do(ok, "/api/v1/auth/login", ""); code != 200 || body != "public" {
		t.Errorf("public route must bypass auth: %d %q", code, body)
	}
	if code, _ := do(newApp(validator{err: errors.New("expired")}), "/api/v1/secure", "Bearer x"); code != 401 {
		t.Errorf("invalid token: %d", code)
	}

	noRole := newApp(validator{claims: &iamclaims.TokenClaims{UserID: "u2", TenantID: "t1"}})
	if code, _ := do(noRole, "/api/v1/secure", "Bearer x"); code != 403 {
		t.Errorf("valid token without a role: %d, want 403", code)
	}
	if code, body := do(noRole, "/api/v1/auth/login", "Bearer x"); code != 200 || body != "public" {
		t.Errorf("public route must stay open to a user without a role: %d %q", code, body)
	}
}

func TestProxyRoutesDispatchToOwningService(t *testing.T) {
	backend := func(name string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(name + ":" + r.URL.Path))
		}))
	}
	member, assessment, finance := backend("member"), backend("assessment"), backend("finance")
	defer member.Close()
	defer assessment.Close()
	defer finance.Close()

	cfg := &config.Config{}
	cfg.Services.MemberService.URL = member.URL
	cfg.Services.AssessmentService.URL = assessment.URL
	cfg.Services.FinanceService.URL = finance.URL
	app := fiber.New()
	routing := service.NewRoutingService(cfg)
	handler.RegisterProxyRoutes(app.Group("/api/v1"), routing, service.NewResilienceService(config.ProxyConfig{}, routing.Services(), nil), testIdentitySigner)

	tests := map[string]string{
		"/api/v1/payroll-runs/r1":                   "member:/api/v1/payroll-runs/r1",
		"/api/v1/parent/children/s1/attendance":     "assessment:/api/v1/parent/children/s1/attendance",
		"/api/v1/parent/children/s1/invoices":       "finance:/api/v1/parent/children/s1/invoices",
		"/api/v1/parent/children/s1/leave-requests": "member:/api/v1/parent/children/s1/leave-requests",
		"/api/v1/student/invoices":                  "finance:/api/v1/student/invoices",
	}
	for path, want := range tests {
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), 3000)
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := io.ReadAll(resp.Body); string(b) != want {
			t.Errorf("%s -> %q, want %q", path, b, want)
		}
	}

	dead := &config.Config{}
	dead.Services.MemberService.URL = "http://127.0.0.1:1"
	app2 := fiber.New()
	deadRouting := service.NewRoutingService(dead)
	handler.RegisterProxyRoutes(app2.Group("/api/v1"), deadRouting, service.NewResilienceService(config.ProxyConfig{}, deadRouting.Services(), nil), testIdentitySigner)
	resp, _ := app2.Test(httptest.NewRequest(http.MethodGet, "/api/v1/payslips", nil), 5000)
	if resp.StatusCode != http.StatusBadGateway {
		t.Errorf("unreachable downstream: %d, want 502", resp.StatusCode)
	}
}
