package handler_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
)

// subdomainResolver is a fixed subdomain -> tenant ID table standing in for tenant-service.
type subdomainResolver map[string]string

func (r subdomainResolver) ResolveTenantID(_ context.Context, subdomain string) (string, bool) {
	id, ok := r[subdomain]
	return id, ok
}

// testTenants is the tenant database seen by newAssertingGateway.
var testTenants = subdomainResolver{"greenwood": "tenant-greenwood", "oakridge": "tenant-oakridge"}

// newAssertingGateway wires tenant resolution, the auth middleware and the proxy as the real
// gateway does, in front of a fake member-service that records the assertion it receives.
func newAssertingGateway(t *testing.T, claims *iamclaims.TokenClaims) (*fiber.App, *atomic.Value) {
	t.Helper()
	var received atomic.Value
	member := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Store(r.Header.Get(servicetoken.GatewayHeader))
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(member.Close)

	cfg := &config.Config{}
	cfg.Services.MemberService.URL = member.URL
	routing := service.NewRoutingService(cfg)
	app := fiber.New()
	app.Use(handler.TenantResolutionMiddleware(testTenants))
	api := app.Group("/api/v1")
	api.Use(handler.NewAuthMiddleware(service.NewAuthService(validator{claims: claims})))
	handler.RegisterProxyRoutes(api, routing, service.NewResilienceService(config.ProxyConfig{}, routing.Services(), nil), testIdentitySigner)
	return app, &received
}

func TestProxyForwardsSignedIdentity(t *testing.T) {
	verifier := servicetoken.NewVerifier(testServiceSecret, "member-service")
	teacher := &iamclaims.TokenClaims{
		UserID: "kc-sarah", Username: "Sarah", Email: "sarah@greenwood.edu",
		TenantID: "tenant-greenwood", TenantSubdomain: "greenwood",
		Roles: []string{"TEACHER"},
	}
	noTenantTeacher := &iamclaims.TokenClaims{UserID: "kc-drifter", Roles: []string{"TEACHER"}}
	superAdmin := &iamclaims.TokenClaims{UserID: "kc-root", Roles: []string{"SUPER_ADMIN"}}

	tests := []struct {
		name       string
		claims     *iamclaims.TokenClaims
		path       string
		headers    map[string]string
		wantUser   string
		wantTenant string
		wantNone   bool // no assertion forwarded
	}{
		{
			name:   "user's own tenant is asserted, not the one the client names",
			claims: teacher, path: "/api/v1/students",
			headers:  map[string]string{"Authorization": "Bearer x", "X-Tenant-ID": "tenant-other"},
			wantUser: "kc-sarah", wantTenant: "tenant-greenwood",
		},
		{
			name:   "a client-named tenant is dropped for a non-super-admin without one",
			claims: noTenantTeacher, path: "/api/v1/students",
			headers:  map[string]string{"Authorization": "Bearer x", "X-Tenant-ID": "tenant-other"},
			wantUser: "kc-drifter", wantTenant: "",
		},
		{
			name:   "a super admin may pick a tenant",
			claims: superAdmin, path: "/api/v1/students",
			headers:  map[string]string{"Authorization": "Bearer x", "X-Tenant-ID": "tenant-picked"},
			wantUser: "kc-root", wantTenant: "tenant-picked",
		},
		{
			name:   "a client-sent assertion is replaced",
			claims: teacher, path: "/api/v1/students",
			headers: map[string]string{"Authorization": "Bearer x", servicetoken.GatewayHeader: func() string {
				forged, _ := servicetoken.NewSigner(testServiceSecret, servicetoken.GatewaySubject).SignIdentity("member-service", servicetoken.Identity{UserID: "kc-sarah", TenantID: "tenant-other"})
				return forged
			}()},
			wantUser: "kc-sarah", wantTenant: "tenant-greenwood",
		},
		{
			name:   "a super admin may pick a tenant other than the subdomain's",
			claims: superAdmin, path: "/api/v1/students",
			headers:  map[string]string{"Authorization": "Bearer x", "X-Tenant-ID": "tenant-picked", "X-Tenant-Subdomain": "greenwood"},
			wantUser: "kc-root", wantTenant: "tenant-picked",
		},
		{
			name: "anonymous public request gets its subdomain's tenant",
			path: "/api/v1/admissions/public/apply", headers: map[string]string{"X-Tenant-Subdomain": "greenwood"},
			wantTenant: "tenant-greenwood",
		},
		{
			name:       "anonymous public request keeps a tenant ID that matches its subdomain",
			path:       "/api/v1/admissions/public/apply",
			headers:    map[string]string{"X-Tenant-ID": "tenant-greenwood", "X-Tenant-Subdomain": "greenwood"},
			wantTenant: "tenant-greenwood",
		},
		{
			name: "anonymous public request cannot name a tenant without a subdomain",
			path: "/api/v1/admissions/public/apply", headers: map[string]string{"X-Tenant-ID": "tenant-greenwood"},
			wantTenant: "",
		},
		{
			name:       "anonymous public request cannot name another subdomain's tenant",
			path:       "/api/v1/admissions/public/apply",
			headers:    map[string]string{"X-Tenant-ID": "tenant-oakridge", "X-Tenant-Subdomain": "greenwood"},
			wantTenant: "",
		},
		{
			name:       "anonymous public request cannot name a tenant on an unknown subdomain",
			path:       "/api/v1/admissions/public/apply",
			headers:    map[string]string{"X-Tenant-ID": "tenant-suspended", "X-Tenant-Subdomain": "closed-school"},
			wantTenant: "",
		},
		{
			name: "anonymous public request without a tenant only reports its address",
			path: "/api/v1/admissions/public/apply", headers: map[string]string{servicetoken.GatewayHeader: "forged"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, received := newAssertingGateway(t, tt.claims)
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			resp, err := app.Test(req, 5000)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d", resp.StatusCode)
			}
			raw, _ := received.Load().(string)
			if tt.wantNone {
				if raw != "" {
					t.Errorf("assertion forwarded: %q", raw)
				}
				return
			}
			claims, err := verifier.VerifyIdentity(raw)
			if err != nil {
				t.Fatalf("forwarded assertion does not verify for member-service: %v", err)
			}
			if claims.UserID != tt.wantUser || claims.TenantID != tt.wantTenant {
				t.Errorf("asserted user %q tenant %q, want %q %q", claims.UserID, claims.TenantID, tt.wantUser, tt.wantTenant)
			}
		})
	}
}

func TestProxyAssertsCustomPermissions(t *testing.T) {
	teacher := func(permissions ...string) *iamclaims.TokenClaims {
		return &iamclaims.TokenClaims{
			UserID: "kc-sarah", TenantID: "tenant-greenwood", CustomPermissions: permissions,
			Roles: []string{"TEACHER"},
		}
	}
	tests := []struct {
		name   string
		claims *iamclaims.TokenClaims
		want   []string
	}{
		{name: "grants reach the service", claims: teacher("audit:read", "member:write"), want: []string{"audit:read", "member:write"}},
		{name: "no grants", claims: teacher()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, received := newAssertingGateway(t, tt.claims)
			req := httptest.NewRequest(http.MethodGet, "/api/v1/students", nil)
			req.Header.Set("Authorization", "Bearer x")
			resp, err := app.Test(req, 5000)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			raw, _ := received.Load().(string)
			claims, err := servicetoken.NewVerifier(testServiceSecret, "member-service").VerifyIdentity(raw)
			if err != nil {
				t.Fatalf("assertion does not verify: %v", err)
			}
			if !slices.Equal(claims.Permissions, tt.want) {
				t.Errorf("asserted permissions = %v, want %v", claims.Permissions, tt.want)
			}
		})
	}
}

func TestProxyAssertsTheClientIP(t *testing.T) {
	app, received := newAssertingGateway(t, &iamclaims.TokenClaims{UserID: "kc-sarah", TenantID: "t1", Roles: []string{"TEACHER"}})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/students", nil)
	req.Header.Set("Authorization", "Bearer x")
	req.Header.Set("X-Forwarded-For", "198.51.100.9") // not from a trusted proxy here
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	raw, _ := received.Load().(string)
	claims, err := servicetoken.NewVerifier(testServiceSecret, "member-service").VerifyIdentity(raw)
	if err != nil {
		t.Fatal(err)
	}
	if claims.ClientIP != "0.0.0.0" {
		t.Errorf("asserted client IP = %q, want the connection's address", claims.ClientIP)
	}
}

func TestProxyFailsClosedWithoutSecret(t *testing.T) {
	member := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request reached the service without an identity assertion")
	}))
	t.Cleanup(member.Close)
	cfg := &config.Config{}
	cfg.Services.MemberService.URL = member.URL
	routing := service.NewRoutingService(cfg)
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error { c.Locals("user_id", "kc-sarah"); return c.Next() })
	handler.RegisterProxyRoutes(app.Group("/api/v1"), routing, service.NewResilienceService(config.ProxyConfig{}, routing.Services(), nil), servicetoken.NewSigner("", servicetoken.GatewaySubject))

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/students", nil), 5000)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", resp.StatusCode)
	}
}
