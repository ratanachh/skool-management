package handler_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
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

func forgeJWT(claims map[string]any) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	payBytes, _ := json.Marshal(claims)
	pay := base64.RawURLEncoding.EncodeToString(payBytes)
	sig := base64.RawURLEncoding.EncodeToString([]byte("forged-signature"))
	return hdr + "." + pay + "." + sig
}

// TestGatewaySecurity_ForgedJWTAndAccessLog verifies that forged/unsigned JWTs and spoofed
// X-* headers fail at the gateway with 401 before reaching any backend, and that the access log
// records required fields for minors' record paths without query strings or bodies.
func TestGatewaySecurity_ForgedJWTAndAccessLog(t *testing.T) {
	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)

	cfg := &config.Config{}
	cfg.Services.MemberService.URL = upstream.URL
	cfg.Services.FinanceService.URL = upstream.URL
	cfg.Services.AssessmentService.URL = upstream.URL
	cfg.Services.TenantService.URL = upstream.URL
	routing := service.NewRoutingService(cfg)

	core, logs := observer.New(zap.InfoLevel)
	obsLogger := zap.New(core)

	// Rejecting validator models Zitadel signature verification failing on forged/unsigned tokens.
	rejectAuth := service.NewAuthService(validator{err: errors.New("invalid jwt signature")})

	app := fiber.New()
	app.Use(handler.NewRequestIDMiddleware())
	api := app.Group("/api/v1")
	api.Use(handler.NewAccessLogMiddleware(obsLogger))
	api.Use(handler.NewAuthMiddleware(rejectAuth))
	handler.RegisterProxyRoutes(api, routing, service.NewResilienceService(config.ProxyConfig{}, routing.Services(), nil), testIdentitySigner)

	forgedParentJWT := forgeJWT(map[string]any{
		"sub":       "forged-parent",
		"role":      "PARENT",
		"tenant_id": "school-a-isolation",
	})

	protectedPaths := []string{
		"/api/v1/parent/children?secret_query=leak",
		"/api/v1/student/me?token=leak",
		"/api/v1/students",
		"/api/v1/invoices",
		"/api/v1/tenants/me/currency",
	}

	for _, p := range protectedPaths {
		req := httptest.NewRequest(http.MethodGet, p, strings.NewReader(`{"body_secret":"do-not-log"}`))
		req.Header.Set("Authorization", "Bearer "+forgedParentJWT)
		req.Header.Set("X-User-ID", "spoofed-admin")
		req.Header.Set("X-User-Role", "SUPER_ADMIN")
		req.Header.Set("X-Tenant-ID", "school-a-isolation")
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatalf("GET %s: %v", p, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("forged JWT GET %s status = %d, want 401", p, resp.StatusCode)
		}
	}

	if hits := upstreamHits.Load(); hits != 0 {
		t.Fatalf("upstream received %d requests with forged JWTs, want 0", hits)
	}

	// Verify access log lines were emitted for the 4 minors' record paths (not /tenants/me/currency)
	// and contain no query params or body secrets.
	accessEntries := logs.FilterMessage(handler.AccessLogMessage).All()
	if len(accessEntries) != 4 {
		t.Fatalf("got %d access log entries, want 4", len(accessEntries))
	}
	for _, entry := range accessEntries {
		m := entry.ContextMap()
		for _, reqField := range []string{"time", "tenant_id", "user_id", "role", "method", "path", "status", "request_id"} {
			if _, ok := m[reqField]; !ok {
				t.Errorf("missing access log field %q in %v", reqField, m)
			}
		}
		pathStr, _ := m["path"].(string)
		if strings.Contains(pathStr, "?") || strings.Contains(pathStr, "leak") {
			t.Errorf("access log path leaked query string: %q", pathStr)
		}
		for _, f := range entry.Context {
			if strings.Contains(f.String, "do-not-log") || strings.Contains(f.String, "leak") {
				t.Errorf("access log field %s leaked secret: %q", f.Key, f.String)
			}
		}
	}

	// Verify valid authenticated request logs identity fields accurately.
	okAuth := service.NewAuthService(validator{claims: &iamclaims.TokenClaims{
		UserID: "usr-p1", TenantID: "school-a-isolation", Roles: []string{"PARENT"},
	}})
	appOK := fiber.New()
	appOK.Use(handler.NewRequestIDMiddleware())
	apiOK := appOK.Group("/api/v1")
	apiOK.Use(handler.NewAccessLogMiddleware(obsLogger))
	apiOK.Use(handler.NewAuthMiddleware(okAuth))
	handler.RegisterProxyRoutes(apiOK, routing, service.NewResilienceService(config.ProxyConfig{}, routing.Services(), nil), testIdentitySigner)

	reqOK := httptest.NewRequest(http.MethodGet, "/api/v1/parent/children/std-1/invoices?foo=secret_q", nil)
	reqOK.Header.Set("Authorization", "Bearer valid")
	respOK, err := appOK.Test(reqOK, 5000)
	if err != nil {
		t.Fatal(err)
	}
	_ = respOK.Body.Close()
	if respOK.StatusCode != http.StatusOK {
		t.Fatalf("valid gateway request status = %d, want 200", respOK.StatusCode)
	}
	allEntries := logs.FilterMessage(handler.AccessLogMessage).All()
	last := allEntries[len(allEntries)-1].ContextMap()
	if last["tenant_id"] != "school-a-isolation" || last["user_id"] != "usr-p1" || last["role"] != "PARENT" || last["path"] != "/api/v1/parent/children/std-1/invoices" {
		t.Errorf("unexpected access log identity fields: %v", last)
	}
}
