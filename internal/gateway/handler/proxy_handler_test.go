package handler_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/circuitbreaker"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestProxyRoutesDispatchToOwningService(t *testing.T) {
	backend := func(name string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(name + ":" + r.URL.Path))
		}))
	}
	member, assessment, finance, billing := backend("member"), backend("assessment"), backend("finance"), backend("billing")
	defer member.Close()
	defer assessment.Close()
	defer finance.Close()
	defer billing.Close()
	member, assessment, finance, payroll := backend("member"), backend("assessment"), backend("finance"), backend("payroll")
	defer member.Close()
	defer assessment.Close()
	defer finance.Close()
	defer payroll.Close()

	cfg := &config.Config{}
	cfg.Services.MemberService.URL = member.URL
	cfg.Services.AssessmentService.URL = assessment.URL
	cfg.Services.FinanceService.URL = finance.URL
	cfg.Services.BillingService.URL = billing.URL
	cfg.Services.PayrollService.URL = payroll.URL
	app := fiber.New()
	routing := service.NewRoutingService(cfg)
	handler.RegisterProxyRoutes(app.Group("/api/v1"), routing, service.NewResilienceService(config.ProxyConfig{}, routing.Services(), nil), testIdentitySigner)

	tests := map[string]string{
		"/api/v1/payroll-runs/r1":                   "payroll:/api/v1/payroll-runs/r1",
		"/api/v1/salary-structures":                 "payroll:/api/v1/salary-structures",
		"/api/v1/payslips/p1/adjustments":           "payroll:/api/v1/payslips/p1/adjustments",
		"/api/v1/staff/payslips":                    "payroll:/api/v1/staff/payslips",
		"/api/v1/staff/payslips/p1":                 "payroll:/api/v1/staff/payslips/p1",
		"/api/v1/staff/payslipsx":                   "member:/api/v1/staff/payslipsx",
		"/api/v1/staff/st-1":                        "member:/api/v1/staff/st-1",
		"/api/v1/staff":                             "member:/api/v1/staff",
		"/api/v1/parent/children/s1/attendance":     "assessment:/api/v1/parent/children/s1/attendance",
		"/api/v1/parent/children/s1/invoices":       "finance:/api/v1/parent/children/s1/invoices",
		"/api/v1/parent/children/s1/leave-requests": "member:/api/v1/parent/children/s1/leave-requests",
		"/api/v1/student/invoices":                  "finance:/api/v1/student/invoices",
		"/api/v1/plans/p1":                          "billing:/api/v1/plans/p1",
		"/api/v1/coupons":                           "billing:/api/v1/coupons",
		"/api/v1/subscriptions/s1":                  "billing:/api/v1/subscriptions/s1",
		"/api/v1/billing/invoices/i1/payments":      "billing:/api/v1/billing/invoices/i1/payments",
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

var testIdentitySigner = servicetokentest.Signer()

// fakeBackend counts hits and answers with whatever status/delay the test currently wants.
type fakeBackend struct {
	srv    *httptest.Server
	hits   atomic.Int32
	status atomic.Int32
	delay  atomic.Int64
}

func newFakeBackend(t *testing.T) *fakeBackend {
	t.Helper()
	b := &fakeBackend{}
	b.status.Store(http.StatusOK)
	b.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.hits.Add(1)
		if d := time.Duration(b.delay.Load()); d > 0 {
			select {
			case <-time.After(d):
			case <-r.Context().Done():
				return
			}
		}
		w.WriteHeader(int(b.status.Load()))
	}))
	t.Cleanup(b.srv.Close)
	return b
}

func newResilientProxy(t *testing.T, proxyCfg config.ProxyConfig, member *fakeBackend, finance *fakeBackend) (*fiber.App, *service.ResilienceService) {
	t.Helper()
	cfg := &config.Config{}
	cfg.Services.MemberService.URL = member.srv.URL
	if finance != nil {
		cfg.Services.FinanceService.URL = finance.srv.URL
	}
	routing := service.NewRoutingService(cfg)
	resilience := service.NewResilienceService(proxyCfg, routing.Services(), nil)
	app := fiber.New()
	handler.RegisterProxyRoutes(app.Group("/api/v1"), routing, resilience, testIdentitySigner)
	return app, resilience
}

func proxyGet(t *testing.T, app *fiber.App, path string) *http.Response {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), 5000)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	return resp
}

func TestProxyTimeoutReturnsGatewayTimeout(t *testing.T) {
	// The service would answer only after a minute, so only the 100ms proxy timeout can produce an
	// answer within proxyGet's 5 s, and that answer must be the 504.
	member := newFakeBackend(t)
	member.delay.Store(int64(time.Minute))
	app, _ := newResilientProxy(t, config.ProxyConfig{Timeout: 100 * time.Millisecond}, member, nil)

	if resp := proxyGet(t, app, "/api/v1/students"); resp.StatusCode != fiber.StatusGatewayTimeout {
		t.Fatalf("status = %d, want 504", resp.StatusCode)
	}
}

func TestProxyCircuitBreaker(t *testing.T) {
	const threshold = 3
	proxyCfg := config.ProxyConfig{
		Timeout:                 time.Second,
		BreakerFailureThreshold: threshold,
		BreakerOpenTimeout:      200 * time.Millisecond,
	}

	t.Run("trips on unhealthy responses then fails fast without calling the service", func(t *testing.T) {
		member := newFakeBackend(t)
		member.status.Store(http.StatusServiceUnavailable)
		app, resilience := newResilientProxy(t, proxyCfg, member, nil)

		for i := range threshold {
			if resp := proxyGet(t, app, "/api/v1/students"); resp.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("call %d: status %d, want downstream 503 passed through", i, resp.StatusCode)
			}
		}
		if got := resilience.Breaker(service.ServiceMember).State(); got != circuitbreaker.StateOpen {
			t.Fatalf("breaker state = %v, want open", got)
		}

		hitsBefore := member.hits.Load()
		resp := proxyGet(t, app, "/api/v1/students")
		if resp.StatusCode != fiber.StatusServiceUnavailable {
			t.Fatalf("open breaker status = %d, want 503", resp.StatusCode)
		}
		if resp.Header.Get(fiber.HeaderRetryAfter) != "1" {
			t.Errorf("Retry-After = %q, want 1 (200ms rounded up)", resp.Header.Get(fiber.HeaderRetryAfter))
		}
		if member.hits.Load() != hitsBefore {
			t.Errorf("open breaker still forwarded to the service")
		}
	})

	t.Run("recovers through half-open once the service is healthy", func(t *testing.T) {
		member := newFakeBackend(t)
		member.status.Store(http.StatusBadGateway)
		app, resilience := newResilientProxy(t, proxyCfg, member, nil)
		for range threshold {
			proxyGet(t, app, "/api/v1/students")
		}

		member.status.Store(http.StatusOK)
		time.Sleep(250 * time.Millisecond) // > BreakerOpenTimeout

		if resp := proxyGet(t, app, "/api/v1/students"); resp.StatusCode != http.StatusOK {
			t.Fatalf("trial request status = %d, want 200", resp.StatusCode)
		}
		if got := resilience.Breaker(service.ServiceMember).State(); got != circuitbreaker.StateClosed {
			t.Errorf("breaker state after successful trial = %v, want closed", got)
		}
	})

	t.Run("unreachable service trips the breaker", func(t *testing.T) {
		member := newFakeBackend(t)
		member.srv.Close()
		app, resilience := newResilientProxy(t, proxyCfg, member, nil)
		for i := range threshold {
			if resp := proxyGet(t, app, "/api/v1/students"); resp.StatusCode != fiber.StatusBadGateway {
				t.Fatalf("call %d: status %d, want 502", i, resp.StatusCode)
			}
		}
		if got := resilience.Breaker(service.ServiceMember).State(); got != circuitbreaker.StateOpen {
			t.Errorf("breaker state = %v, want open", got)
		}
	})

	t.Run("plain 500s and 4xx do not trip the breaker", func(t *testing.T) {
		for _, status := range []int{http.StatusInternalServerError, http.StatusNotFound, http.StatusForbidden} {
			member := newFakeBackend(t)
			member.status.Store(int32(status))
			app, resilience := newResilientProxy(t, proxyCfg, member, nil)
			for range threshold * 2 {
				if resp := proxyGet(t, app, "/api/v1/students"); resp.StatusCode != status {
					t.Fatalf("status %d not passed through: got %d", status, resp.StatusCode)
				}
			}
			if got := resilience.Breaker(service.ServiceMember).State(); got != circuitbreaker.StateClosed {
				t.Errorf("downstream %d tripped the breaker", status)
			}
		}
	})

	t.Run("one open breaker does not affect other services", func(t *testing.T) {
		member, finance := newFakeBackend(t), newFakeBackend(t)
		member.status.Store(http.StatusServiceUnavailable)
		app, _ := newResilientProxy(t, proxyCfg, member, finance)
		for range threshold {
			proxyGet(t, app, "/api/v1/students")
		}

		if resp := proxyGet(t, app, "/api/v1/invoices"); resp.StatusCode != http.StatusOK {
			t.Errorf("finance status = %d while member breaker is open, want 200", resp.StatusCode)
		}
		// Parent-portal paths resolve to their owning service's breaker, not a shared one.
		if resp := proxyGet(t, app, "/api/v1/parent/children/s1/invoices"); resp.StatusCode != http.StatusOK {
			t.Errorf("parent invoices (finance) status = %d, want 200", resp.StatusCode)
		}
		if resp := proxyGet(t, app, "/api/v1/parent/children/s1/leave-requests"); resp.StatusCode != fiber.StatusServiceUnavailable {
			t.Errorf("parent leave-requests (member) status = %d, want 503 fail-fast", resp.StatusCode)
		}
	})
}

func TestProxyDropsServiceTokenFromClients(t *testing.T) {
	var forwarded atomic.Value
	member := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded.Store(r.Header.Get(servicetoken.Header) + "|" + r.Header.Get("X-Request-Probe"))
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(member.Close)
	app, _ := newResilientProxy(t, config.ProxyConfig{}, &fakeBackend{srv: member}, nil)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/students", nil)
	req.Header.Set(servicetoken.Header, "forged")
	req.Header.Set("X-Request-Probe", "kept")
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got, _ := forwarded.Load().(string); got != "|kept" {
		t.Errorf("forwarded headers = %q, want the service token dropped and other headers kept", got)
	}
}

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
	verifier := servicetokentest.Verifier("member-service")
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
				forged, _ := servicetokentest.Signer().SignIdentity("member-service", servicetoken.Identity{UserID: "kc-sarah", TenantID: "tenant-other"})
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
			claims, err := servicetokentest.Verifier("member-service").VerifyIdentity(raw)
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
	claims, err := servicetokentest.Verifier("member-service").VerifyIdentity(raw)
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
	handler.RegisterProxyRoutes(app.Group("/api/v1"), routing, service.NewResilienceService(config.ProxyConfig{}, routing.Services(), nil), servicetoken.NewIdentitySigner(nil))

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/students", nil), 5000)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", resp.StatusCode)
	}
}

// TestGateway_ExamAndAssignmentPrefixesReachAssessment runs requests on the /exams and
// /assignments prefixes through the real gateway proxy routes, with every service on its own
// backend, and checks that each one is forwarded to assessment-service with its path intact
// .
func TestGateway_ExamAndAssignmentPrefixesReachAssessment(t *testing.T) {
	var mu sync.Mutex
	hits := map[string][]string{}
	backend := func(name string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			hits[name] = append(hits[name], r.Method+" "+r.URL.Path)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(srv.Close)
		return srv
	}

	cfg := &config.Config{}
	endpoints := map[string]*config.ServiceEndpoint{
		"auth": &cfg.Services.AuthService, "tenant": &cfg.Services.TenantService,
		"academic": &cfg.Services.AcademicService, "member": &cfg.Services.MemberService,
		"assessment": &cfg.Services.AssessmentService, "notification": &cfg.Services.NotificationService,
		"finance": &cfg.Services.FinanceService,
	}
	for name, ep := range endpoints {
		ep.URL = backend(name).URL
	}
	routing := service.NewRoutingService(cfg)
	app := fiber.New()
	handler.RegisterProxyRoutes(app.Group("/api/v1"), routing, service.NewResilienceService(config.ProxyConfig{}, routing.Services(), nil), testIdentitySigner)

	tests := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/exams"},
		{http.MethodPost, "/api/v1/exams/exam-1/marksheet"},
		{http.MethodGet, "/api/v1/assignments"},
		{http.MethodPut, "/api/v1/assignments/submissions/sub-1/grade"},
	}
	for _, tt := range tests {
		resp, err := app.Test(httptest.NewRequest(tt.method, tt.path, nil), 3000)
		if err != nil {
			t.Fatalf("%s %s: %v", tt.method, tt.path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s %s at the gateway = %d, want 200 from assessment", tt.method, tt.path, resp.StatusCode)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if got := len(hits["assessment"]); got != len(tests) {
		t.Errorf("assessment received %d requests, want %d: %v", got, len(tests), hits["assessment"])
	}
	for i, tt := range tests {
		if i < len(hits["assessment"]) && hits["assessment"][i] != tt.method+" "+tt.path {
			t.Errorf("assessment request %d = %q, want %q", i, hits["assessment"][i], tt.method+" "+tt.path)
		}
	}
	for name, got := range hits {
		if name != "assessment" && len(got) > 0 {
			t.Errorf("%s received %v, want nothing", name, got)
		}
	}
}

// TestGateway_ExamAndAssignmentPrefixesAuthAndAccessLog runs the new /exams and /assignments
// prefixes through the gateway chain in production order (path guard, access log, auth, proxy):
// without a token they answer 401 and reach no service; with one they reach assessment only; a
// case variant ("/EXAMS", "/Assignments") or a look-alike segment ("/examsx", "/assignments-x") is
// not routed (404) and reaches no service; and every covered request, refused or forwarded,
// writes an access-log line with the caller's verified identity.
func TestGateway_ExamAndAssignmentPrefixesAuthAndAccessLog(t *testing.T) {
	var mu sync.Mutex
	hits := map[string][]string{}
	cfg := &config.Config{}
	endpoints := map[string]*config.ServiceEndpoint{
		"auth": &cfg.Services.AuthService, "tenant": &cfg.Services.TenantService,
		"academic": &cfg.Services.AcademicService, "member": &cfg.Services.MemberService,
		"assessment": &cfg.Services.AssessmentService, "notification": &cfg.Services.NotificationService,
		"finance": &cfg.Services.FinanceService,
	}
	for name, ep := range endpoints {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			hits[name] = append(hits[name], r.Method+" "+r.URL.Path)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(srv.Close)
		ep.URL = srv.URL
	}
	routing := service.NewRoutingService(cfg)

	core, logs := observer.New(zap.InfoLevel)
	auth := service.NewAuthService(validator{claims: &iamclaims.TokenClaims{UserID: "usr-t1", TenantID: "school-a", Roles: []string{"TEACHER"}}})
	app := fiber.New()
	app.Use(handler.NewPathGuard())
	api := app.Group("/api/v1")
	api.Use(handler.NewAccessLogMiddleware(zap.New(core)))
	api.Use(handler.NewAuthMiddleware(auth))
	handler.RegisterProxyRoutes(api, routing, service.NewResilienceService(config.ProxyConfig{}, routing.Services(), nil), testIdentitySigner)

	do := func(method string, path string, token bool) int {
		req := httptest.NewRequest(method, path, nil)
		if token {
			req.Header.Set("Authorization", "Bearer valid")
		}
		resp, err := app.Test(req, 3000)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	reset := func() {
		mu.Lock()
		hits = map[string][]string{}
		mu.Unlock()
		logs.TakeAll()
	}
	accessLines := func() []map[string]any {
		var out []map[string]any
		for _, e := range logs.FilterMessage(handler.AccessLogMessage).All() {
			out = append(out, e.ContextMap())
		}
		return out
	}

	paths := []string{"/api/v1/exams", "/api/v1/exams/ex-1/marksheet", "/api/v1/assignments", "/api/v1/assignments/submissions/sb-1/grade"}
	for _, p := range paths {
		t.Run("no token "+p, func(t *testing.T) {
			reset()
			if code := do(http.MethodGet, p, false); code != http.StatusUnauthorized {
				t.Errorf("GET %s without a token = %d, want 401", p, code)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(hits) != 0 {
				t.Errorf("GET %s without a token reached %v", p, hits)
			}
			lines := accessLines()
			if len(lines) != 1 || lines[0]["path"] != p || lines[0]["status"] != int64(http.StatusUnauthorized) {
				t.Errorf("access log for a refused %s = %v, want one line with status 401", p, lines)
			}
		})
		t.Run("token "+p, func(t *testing.T) {
			reset()
			if code := do(http.MethodGet, p, true); code != http.StatusOK {
				t.Errorf("GET %s with a token = %d, want 200 from assessment", p, code)
			}
			mu.Lock()
			if len(hits) != 1 || len(hits["assessment"]) != 1 {
				t.Errorf("GET %s reached %v, want assessment only", p, hits)
			}
			mu.Unlock()
			lines := accessLines()
			if len(lines) != 1 || lines[0]["path"] != p || lines[0]["user_id"] != "usr-t1" || lines[0]["tenant_id"] != "school-a" || lines[0]["role"] != "TEACHER" {
				t.Errorf("access log for %s = %v, want one line with the verified identity", p, lines)
			}
		})
	}

	// Fiber's Use matches a raw prefix and ignores case, so the proxy itself must refuse a case
	// variant or a look-alike: it still needs a token, reaches no service, and a case variant of a
	// covered segment is still access-logged.
	variants := []struct {
		path   string
		logged bool
	}{
		{"/api/v1/EXAMS/ex-1/marksheet", true},
		{"/api/v1/Exams", true},
		{"/api/v1/Assignments/as-1/submissions", true},
		{"/api/v1/ASSIGNMENTS/submissions/sb-1/grade", true},
		{"/API/V1/exams/ex-1/marksheet", true},
		{"/api/v1/examsx", false},
		{"/api/v1/assignments-x", false},
		{"/api/v1/assignmentsfoo/1", false},
		{"/api/v1/EXAMSX/1", false},
	}
	for _, v := range variants {
		t.Run("not routed "+v.path, func(t *testing.T) {
			reset()
			if code := do(http.MethodGet, v.path, false); code != http.StatusUnauthorized {
				t.Errorf("%s without a token = %d, want 401", v.path, code)
			}
			if code := do(http.MethodGet, v.path, true); code != http.StatusNotFound {
				t.Errorf("%s with a token = %d, want 404 (not routed)", v.path, code)
			}
			mu.Lock()
			if len(hits) != 0 {
				t.Errorf("%s reached %v, want no service", v.path, hits)
			}
			mu.Unlock()
			lines := accessLines()
			if !v.logged {
				if len(lines) != 0 {
					t.Errorf("access log for %s = %v, want none", v.path, lines)
				}
				return
			}
			if len(lines) != 2 || lines[0]["path"] != v.path || lines[0]["status"] != int64(http.StatusUnauthorized) ||
				lines[1]["status"] != int64(http.StatusNotFound) || lines[1]["user_id"] != "usr-t1" {
				t.Errorf("access log for %s = %v, want a 401 line and a 404 line with the verified identity", v.path, lines)
			}
		})
	}

	// A trailing slash is the same route, forwarded and logged as such.
	t.Run("trailing slash", func(t *testing.T) {
		reset()
		if code := do(http.MethodGet, "/api/v1/exams/", true); code != http.StatusOK {
			t.Errorf("GET /api/v1/exams/ = %d, want 200 from assessment", code)
		}
		mu.Lock()
		if len(hits["assessment"]) != 1 {
			t.Errorf("GET /api/v1/exams/ reached %v, want assessment", hits)
		}
		mu.Unlock()
		if lines := accessLines(); len(lines) != 1 {
			t.Errorf("access log for /api/v1/exams/ = %v, want one line", lines)
		}
	})
}

// The proxy forwards exactly the path it routed on, with the query string as sent.
func TestProxyForwardsThePathAndQueryItRoutedOn(t *testing.T) {
	var mu sync.Mutex
	var got []string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r.RequestURI)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(backend.Close)
	cfg := &config.Config{}
	cfg.Services.MemberService.URL = backend.URL
	cfg.Services.AssessmentService.URL = backend.URL
	routing := service.NewRoutingService(cfg)
	app := fiber.New()
	app.Use(handler.NewPathGuard())
	handler.RegisterProxyRoutes(app.Group("/api/v1"), routing, service.NewResilienceService(config.ProxyConfig{}, routing.Services(), nil), testIdentitySigner)
	addr := listen(t, app)

	for _, uri := range []string{
		"/api/v1/students",
		"/api/v1/students/STD-1/guardians",
		"/api/v1/students?page=2&page_size=20",
		"/api/v1/exams/ex-1/marksheet?term=t%2F1&q=a+b",
		"/api/v1/people/search/Jane%20Doe",
		"/api/v1/exams/",
	} {
		mu.Lock()
		got = nil
		mu.Unlock()
		if status := rawGet(t, addr, uri); status != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", uri, status)
			continue
		}
		mu.Lock()
		if len(got) != 1 || got[0] != uri {
			t.Errorf("GET %s reached the service as %v, want %s", uri, got, uri)
		}
		mu.Unlock()
	}
}

// TestInternalRoutesAreNotReachableThroughPathVariants sends raw request lines (so no client
// normalises the path) for the teacher-scope internal routes through the gateway's path guard and
// proxy to a Fiber backend mounted like academic- and member-service (/api/v1/internal behind
// RequireServiceToken). Case variants, look-alike prefixes and unrouted paths get 404; a double
// slash, a backslash, and dot-segment, percent-encoded or double-encoded traversals behind a routed
// prefix get 400. None of them reaches the backend at all, so no internal handler can run.
func TestInternalRoutesAreNotReachableThroughPathVariants(t *testing.T) {
	var internalHits, backendHits atomic.Int32
	backend := fiber.New()
	backend.Use(func(c *fiber.Ctx) error {
		backendHits.Add(1)
		return c.Next()
	})
	api := backend.Group("/api/v1")
	internal := api.Group("/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("academic-service", "assessment-service")))
	internal.Get("/teachers/by-user/:userId/assignments", func(c *fiber.Ctx) error {
		internalHits.Add(1)
		return c.SendString("internal")
	})
	internal.Get("/staff/by-user/:userId", func(c *fiber.Ctx) error {
		internalHits.Add(1)
		return c.SendString("internal")
	})
	backendLn := listen(t, backend)

	cfg := &config.Config{}
	for _, svc := range []*config.ServiceEndpoint{
		&cfg.Services.AuthService, &cfg.Services.TenantService, &cfg.Services.AcademicService, &cfg.Services.MemberService,
		&cfg.Services.AssessmentService, &cfg.Services.NotificationService, &cfg.Services.FinanceService,
	} {
		svc.URL = "http://" + backendLn
	}
	routing := service.NewRoutingService(cfg)
	gateway := fiber.New()
	gateway.Use(handler.NewPathGuard())
	handler.RegisterProxyRoutes(gateway.Group("/api/v1"), routing, service.NewResilienceService(config.ProxyConfig{}, routing.Services(), nil), testIdentitySigner)
	gatewayLn := listen(t, gateway)

	notRouted := []string{
		"/api/v1/internal/teachers/by-user/usr-1/assignments",
		"/api/v1/INTERNAL/teachers/by-user/usr-1/assignments",
		"/api/v1/Internal/staff/by-user/usr-1",
		"/API/V1/internal/staff/by-user/usr-1",
		"/api/v1/internalx/teachers/by-user/usr-1/assignments",
		"/api/v1/internal-x/staff/by-user/usr-1",
		"/api/v1/ACADEMIC/teachers/by-user/usr-1/assignments",
		"/api/v1/Staff/by-user/usr-1",
		"/api/v1/academicx/teachers/by-user/usr-1/assignments",
		"/api/v1/staff-x/by-user/usr-1",
	}
	for _, path := range notRouted {
		if status := rawGet(t, gatewayLn, path); status != http.StatusNotFound {
			t.Errorf("GET %s at the gateway = %d, want 404 (not routed)", path, status)
		}
	}
	if n := backendHits.Load(); n != 0 {
		t.Fatalf("unrouted paths reached the backend %d times, want 0", n)
	}

	// Routed to the owning service, which has no such public route and answers 404 itself.
	routedUnknown := []string{
		"/api/v1/staff/by-user/usr-1",
		"/api/v1/academic/teachers/by-user/usr-1/assignments",
		"/api/v1/academic/internal/teachers/by-user/usr-1/assignments",
	}
	for _, path := range routedUnknown {
		if status := rawGet(t, gatewayLn, path); status != http.StatusNotFound {
			t.Errorf("GET %s through the gateway = %d, want the service's 404", path, status)
		}
	}
	backendHits.Store(0)

	// Each would resolve elsewhere once a client or service normalised it: refused before routing.
	traversals := []string{
		"/api/v1//internal/staff/by-user/usr-1",
		"/api/v1/academic//internal/teachers/by-user/usr-1/assignments",
		"/api/v1/academic/../internal/teachers/by-user/usr-1/assignments",
		"/api/v1/ACADEMIC/../internal/teachers/by-user/usr-1/assignments",
		"/api/v1/academic/%2e%2e/internal/teachers/by-user/usr-1/assignments",
		"/api/v1/academic/%2E%2E/internal/teachers/by-user/usr-1/assignments",
		"/api/v1/academic/..%2finternal/teachers/by-user/usr-1/assignments",
		"/api/v1/academic/./../internal/teachers/by-user/usr-1/assignments",
		"/api/v1/academic/../../api/v1/internal/teachers/by-user/usr-1/assignments",
		"/api/v1/staff/../internal/staff/by-user/usr-1",
		"/api/v1/students/../internal/staff/by-user/usr-1",
		"/api/v1/exams/../internal/teachers/by-user/usr-1/assignments",
		"/api/v1/academic/.%2e/internal/teachers/by-user/usr-1/assignments",
		"/api/v1/academic/%2e%2e%2finternal/teachers/by-user/usr-1/assignments",
		"/api/v1/academic/..%2Finternal/teachers/by-user/usr-1/assignments",
		"/api/v1/academic/..%5cinternal/teachers/by-user/usr-1/assignments",
		"/api/v1/academic/..\\internal/teachers/by-user/usr-1/assignments",
		"/api/v1/academic/%252e%252e/internal/teachers/by-user/usr-1/assignments",
		"/api/v1/academic/..%252finternal/teachers/by-user/usr-1/assignments",
		"/api/v1/academic/%2e%2e/%2e%2e/api/v1/internal/teachers/by-user/usr-1/assignments",
		"/api/v1/%69nternal/teachers/by-user/usr-1/assignments",
		"/api/v1/staff/..",
		"/api/v1/staff/.",
	}
	for _, path := range traversals {
		if status := rawGet(t, gatewayLn, path); status != http.StatusBadRequest {
			t.Errorf("GET %s through the gateway = %d, want 400", path, status)
		}
	}
	if n := internalHits.Load(); n != 0 {
		t.Errorf("an internal handler ran %d times for a request from outside", n)
	}
	if n := backendHits.Load(); n != 0 {
		t.Errorf("refused paths reached the backend %d times, want 0", n)
	}
}

// A valid service token from outside must not help a caller reach member-service's staff lookups
// (staff exists, and payroll-service's payroll profiles and approved leaves) through the gateway.
func TestInternalStaffLookupsAreNotReachableThroughTheGateway(t *testing.T) {
	var hits atomic.Int32
	backend := fiber.New()
	internal := backend.Group("/api/v1/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("member-service", "academic-service", "payroll-service")))
	routes := []string{"staff/exists", "staff/payroll-profiles", "staff/approved-leaves"}
	for _, route := range routes {
		internal.Post("/"+route, func(c *fiber.Ctx) error {
			hits.Add(1)
			return c.SendString("internal")
		})
	}
	backendLn := listen(t, backend)
	cfg := &config.Config{}
	cfg.Services.MemberService.URL = "http://" + backendLn
	cfg.Services.AcademicService.URL = "http://" + backendLn
	routing := service.NewRoutingService(cfg)
	gateway := fiber.New()
	handler.RegisterProxyRoutes(gateway.Group("/api/v1"), routing, service.NewResilienceService(config.ProxyConfig{}, routing.Services(), nil), testIdentitySigner)
	gatewayLn := listen(t, gateway)

	token, err := servicetokentest.ServiceSigner("payroll-service").Sign("member-service", "school-a")
	if err != nil {
		t.Fatal(err)
	}
	header := "X-Service-Token: " + token + "\r\nContent-Length: 0\r\n"
	for _, route := range routes {
		for _, prefix := range []string{"", "academic/../", "staff/../", "students/../", "staff/%2e%2e/", "staff/..%2f", "staff/./../", "/"} {
			for _, path := range []string{"internal/" + route, "INTERNAL/" + route, "internal/" + route + "/", "internal%2f" + route} {
				if status := rawRequest(t, gatewayLn, "POST", "/api/v1/"+prefix+path, header); status != http.StatusNotFound {
					t.Errorf("POST /api/v1/%s%s = %d, want 404", prefix, path, status)
				}
			}
		}
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("a staff lookup ran %d times for a request from outside", n)
	}
	// The same requests sent past the gateway do reach them, so the refusals above are the gateway's.
	for _, route := range routes {
		if status := rawRequest(t, backendLn, "POST", "/api/v1/internal/"+route, header); status != http.StatusOK {
			t.Errorf("direct POST %s = %d, want 200", route, status)
		}
	}
}

// billing-service's plan-limit route answers tenant-service only, never a request through the
// gateway, whatever the path spelling (ADR-007 T2).
func TestInternalPlanLimitsAreNotReachableThroughTheGateway(t *testing.T) {
	var hits atomic.Int32
	backend := fiber.New()
	backend.Get("/api/v1/internal/plans/:id/limits", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("billing-service", "tenant-service")), func(c *fiber.Ctx) error {
		hits.Add(1)
		return c.SendString("internal")
	})
	backendLn := listen(t, backend)
	cfg := &config.Config{}
	cfg.Services.BillingService.URL = "http://" + backendLn
	cfg.Services.TenantService.URL = "http://" + backendLn
	routing := service.NewRoutingService(cfg)
	gateway := fiber.New()
	handler.RegisterProxyRoutes(gateway.Group("/api/v1"), routing, service.NewResilienceService(config.ProxyConfig{}, routing.Services(), nil), testIdentitySigner)
	gatewayLn := listen(t, gateway)

	token, err := servicetokentest.ServiceSigner("tenant-service").Sign("billing-service", "school-a")
	if err != nil {
		t.Fatal(err)
	}
	header := "X-Service-Token: " + token + "\r\n"
	for _, prefix := range []string{"", "plans/../", "billing/../", "subscriptions/%2e%2e/", "plans/..%2f", "/"} {
		for _, path := range []string{"internal/plans/p1/limits", "INTERNAL/plans/p1/limits", "internal%2fplans/p1/limits"} {
			if status := rawRequest(t, gatewayLn, "GET", "/api/v1/"+prefix+path, header); status != http.StatusNotFound {
				t.Errorf("GET /api/v1/%s%s = %d, want 404", prefix, path, status)
			}
		}
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("the plan-limit route ran %d times for a request from outside", n)
	}
	if status := rawRequest(t, backendLn, "GET", "/api/v1/internal/plans/p1/limits", header); status != http.StatusOK {
		t.Errorf("direct GET = %d, want 200", status)
	}
}

func listen(t *testing.T, app *fiber.App) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	t.Cleanup(func() { _ = app.Shutdown() })
	return ln.Addr().String()
}

// rawGet writes the request line as given, so neither Go's client nor curl normalises the path.
func rawGet(t *testing.T, addr string, path string) int {
	t.Helper()
	return rawRequest(t, addr, "GET", path, "")
}

// rawRequest is rawGet with a method and extra header lines, each ending in CRLF.
func rawRequest(t *testing.T, addr string, method string, path string, header string) int {
	t.Helper()
	status, _ := rawRequestBody(t, addr, method, path, header)
	return status
}

// rawGetBody is rawGet that also returns the answer's body.
func rawGetBody(t *testing.T, addr string, path string) (int, string) {
	t.Helper()
	return rawRequestBody(t, addr, "GET", path, "")
}

// rawRequestBody is rawRequest that also returns the answer's body.
func rawRequestBody(t *testing.T, addr string, method string, path string, header string) (int, string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := fmt.Fprintf(conn, "%s %s HTTP/1.1\r\nHost: school-a.example.test\r\nConnection: close\r\n%s\r\n", method, path, header); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return resp.StatusCode, string(body)
}

// TestInternalTeacherScopeRoutesAreNotRouted verifies that the teacher-scope internal routes
// (academic's teacher grants, member's staff by user) are service-to-service only. The gateway has
// no route for them, so a request from outside is 404 and never reaches a service.
// The 401 without a service token is tested in internal/assessment.
func TestInternalTeacherScopeRoutesAreNotRouted(t *testing.T) {
	var hits atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	cfg := &config.Config{}
	for _, svc := range []*config.ServiceEndpoint{
		&cfg.Services.AuthService, &cfg.Services.TenantService, &cfg.Services.AcademicService, &cfg.Services.MemberService,
		&cfg.Services.AssessmentService, &cfg.Services.NotificationService, &cfg.Services.FinanceService,
	} {
		svc.URL = backend.URL
	}
	routing := service.NewRoutingService(cfg)
	app := fiber.New()
	handler.RegisterProxyRoutes(app.Group("/api/v1"), routing, service.NewResilienceService(config.ProxyConfig{}, routing.Services(), nil), testIdentitySigner)

	for _, path := range []string{
		"/api/v1/internal/teachers/by-user/usr-1/assignments",
		"/api/v1/internal/staff/by-user/usr-1",
	} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			resp, err := app.Test(httptest.NewRequest(method, path, nil), 3000)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound {
				t.Errorf("%s %s at the gateway = %d, want 404", method, path, resp.StatusCode)
			}
		}
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("the gateway forwarded %d internal requests to a service", n)
	}

	// Control: a public academic route on the same gateway does reach the service.
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/academic/teachers/me/scope", nil), 3000)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || hits.Load() != 1 {
		t.Errorf("control route: status %d, %d hits; want it forwarded once", resp.StatusCode, hits.Load())
	}
}

// The term-dates lookup must not be reachable from outside either: not by its path, a case variant, a
// look-alike prefix, or a raw or encoded traversal behind a routed prefix.
func TestTermLookupIsNotReachableThroughTheGateway(t *testing.T) {
	var hits atomic.Int32
	backend := fiber.New()
	internal := backend.Group("/api/v1").Group("/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("academic-service", "assessment-service")))
	internal.Get("/terms", func(c *fiber.Ctx) error {
		hits.Add(1)
		return c.SendString("internal")
	})
	backendLn := listen(t, backend)

	cfg := &config.Config{}
	for _, svc := range []*config.ServiceEndpoint{
		&cfg.Services.AuthService, &cfg.Services.TenantService, &cfg.Services.AcademicService, &cfg.Services.MemberService,
		&cfg.Services.AssessmentService, &cfg.Services.NotificationService, &cfg.Services.FinanceService,
	} {
		svc.URL = "http://" + backendLn
	}
	routing := service.NewRoutingService(cfg)
	gateway := fiber.New()
	handler.RegisterProxyRoutes(gateway.Group("/api/v1"), routing, service.NewResilienceService(config.ProxyConfig{}, routing.Services(), nil), testIdentitySigner)
	gatewayLn := listen(t, gateway)

	const query = "?ids=t1,t2"
	for _, path := range []string{
		"/api/v1/internal/terms", "/api/v1/internal/terms/", "/api/v1/INTERNAL/terms", "/API/V1/Internal/Terms",
		"/api/v1/internalx/terms", "/api/v1//internal/terms", "/api/v1/./internal/terms",
		"/api/v1/%69nternal/terms", "/api/v1/internal%2fterms", "/internal/terms",
	} {
		if status := rawGet(t, gatewayLn, path+query); status != http.StatusNotFound {
			t.Errorf("GET %s at the gateway = %d, want 404 (not routed)", path, status)
		}
	}
	for _, prefix := range []string{"academic", "exams", "attendance"} {
		for _, hop := range []string{"/../internal", "/%2e%2e/internal", "/..%2finternal", "/..%5cinternal", "/..;/internal", "/internal"} {
			path := "/api/v1/" + prefix + hop + "/terms"
			if status := rawGet(t, gatewayLn, path+query); status == http.StatusOK {
				t.Errorf("GET %s through the gateway = 200, want it refused", path)
			}
		}
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("the internal handler ran %d times for a request from outside", n)
	}
}

// The period-slot lookup must not be reachable from outside: not by its path, a case variant, a
// look-alike prefix, or a raw or encoded traversal behind a routed prefix.
func TestPeriodSlotLookupIsNotReachableThroughTheGateway(t *testing.T) {
	var hits atomic.Int32
	backend := fiber.New()
	internal := backend.Group("/api/v1").Group("/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("academic-service", "assessment-service")))
	internal.Get("/timetable/period-slots", func(c *fiber.Ctx) error {
		hits.Add(1)
		return c.SendString("internal")
	})
	backendLn := listen(t, backend)

	cfg := &config.Config{}
	for _, svc := range []*config.ServiceEndpoint{
		&cfg.Services.AuthService, &cfg.Services.TenantService, &cfg.Services.AcademicService, &cfg.Services.MemberService,
		&cfg.Services.AssessmentService, &cfg.Services.NotificationService, &cfg.Services.FinanceService,
	} {
		svc.URL = "http://" + backendLn
	}
	routing := service.NewRoutingService(cfg)
	gateway := fiber.New()
	handler.RegisterProxyRoutes(gateway.Group("/api/v1"), routing, service.NewResilienceService(config.ProxyConfig{}, routing.Services(), nil), testIdentitySigner)
	gatewayLn := listen(t, gateway)

	const query = "?period_id=p1&class_id=c1&section_id=s1&date=2026-11-30"
	for _, path := range []string{
		"/api/v1/internal/timetable/period-slots", "/api/v1/internal/timetable/period-slots/",
		"/api/v1/INTERNAL/timetable/period-slots", "/API/V1/Internal/Timetable/Period-Slots",
		"/api/v1/internalx/timetable/period-slots", "/api/v1/internal-/timetable/period-slots",
		"/api/v1//internal/timetable/period-slots", "/api/v1/./internal/timetable/period-slots",
		"/api/v1/%69nternal/timetable/period-slots", "/api/v1/internal%2ftimetable/period-slots",
		"/internal/timetable/period-slots", "/api/v1/timetable/period-slots",
	} {
		if status := rawGet(t, gatewayLn, path+query); status != http.StatusNotFound {
			t.Errorf("GET %s at the gateway = %d, want 404 (not routed)", path, status)
		}
	}
	for _, prefix := range []string{"academic", "ACADEMIC", "attendance", "exams", "assignments", "students", "staff"} {
		for _, hop := range []string{"/../internal", "/%2e%2e/internal", "/%2E%2E/internal", "/..%2finternal", "/%2e%2e%2finternal", "/..%5cinternal", "/./../internal", "//../internal", "/..;/internal", "/%252e%252e/internal", "/internal", ""} {
			path := "/api/v1/" + prefix + hop + "/timetable/period-slots"
			if status := rawGet(t, gatewayLn, path+query); status == http.StatusOK {
				t.Errorf("GET %s through the gateway = 200, want it refused", path)
			}
		}
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("the internal handler ran %d times for a request from outside", n)
	}
}

// asset-service's busy answer (503) means it is up, so it never opens the breaker; every other
// unhealthy answer counts as for any service.
func TestAnsweredHealthy(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		svc    service.ServiceName
		status int
		want   bool
	}{
		{name: "asset busy", svc: service.ServiceAsset, status: 503, want: true},
		{name: "asset bad gateway", svc: service.ServiceAsset, status: 502, want: false},
		{name: "asset timeout", svc: service.ServiceAsset, status: 504, want: false},
		{name: "asset ok", svc: service.ServiceAsset, status: 200, want: true},
		{name: "member unavailable", svc: service.ServiceMember, status: 503, want: false},
		{name: "member not found", svc: service.ServiceMember, status: 404, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := handler.AnsweredHealthy(tt.svc, tt.status); got != tt.want {
				t.Errorf("AnsweredHealthy(%s, %d) = %v, want %v", tt.svc, tt.status, got, tt.want)
			}
		})
	}
}

func TestMountedAtInAnyCase(t *testing.T) {
	t.Parallel()
	tests := []struct {
		path string
		want bool
	}{
		{"/api/v1/assets", true},
		{"/api/v1/assets/public/x.png", true},
		{"/API/V1/Assets/upload", true},
		{"/api/v1/assetsx", false},
		{"/api/v1/asset", false},
		{"/api/v1/ASSETSX/a", false},
	}
	for _, tt := range tests {
		if got := handler.MountedAtInAnyCase("/api/v1/assets", tt.path); got != tt.want {
			t.Errorf("MountedAtInAnyCase(%q) = %v, want %v", tt.path, got, tt.want)
		}
	}
}
