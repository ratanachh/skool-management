package handler_test

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

// TestInternalRoutesAreNotReachableThroughPathVariants sends raw request lines (so no client
// normalises the path) for the teacher-scope internal routes through the real gateway proxy to a
// Fiber backend mounted like academic- and member-service (/api/v1/internal behind
// RequireServiceToken). Case variants, look-alike prefixes, a double slash, and dot-segment or
// percent-encoded traversals behind a routed prefix must never run an internal handler
// (INC2-01 AC1, ADR-004 security case 15; cf. SEC-51-01, QA-51-02).
//
// Note: the gateway forwards dot-segment paths raw (it routes on Fiber's raw path and proxies
// c.OriginalURL()); the internal handlers stay unreachable because the downstream Fiber service
// also routes on the raw path, and the internal router requires a service token the gateway never
// forwards. See docs/security/review-50.md SEC-50-01.
func TestInternalRoutesAreNotReachableThroughPathVariants(t *testing.T) {
	var internalHits atomic.Int32
	backend := fiber.New()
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
	handler.RegisterProxyRoutes(gateway.Group("/api/v1"), routing, service.NewResilienceService(config.ProxyConfig{}, routing.Services(), nil), testIdentitySigner)
	gatewayLn := listen(t, gateway)

	notRouted := []string{
		"/api/v1/internal/teachers/by-user/usr-1/assignments",
		"/api/v1/INTERNAL/teachers/by-user/usr-1/assignments",
		"/api/v1/Internal/staff/by-user/usr-1",
		"/API/V1/internal/staff/by-user/usr-1",
		"/api/v1/internalx/teachers/by-user/usr-1/assignments",
		"/api/v1/internal-x/staff/by-user/usr-1",
		"/api/v1//internal/staff/by-user/usr-1",
	}
	for _, path := range notRouted {
		if status := rawGet(t, gatewayLn, path); status != http.StatusNotFound {
			t.Errorf("GET %s at the gateway = %d, want 404 (not routed)", path, status)
		}
	}

	// Routed by prefix, but must not resolve to the internal router downstream.
	traversals := []string{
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
		"/api/v1/staff/by-user/usr-1",
		"/api/v1/academic/teachers/by-user/usr-1/assignments",
		"/api/v1/academic/internal/teachers/by-user/usr-1/assignments",
	}
	for _, path := range traversals {
		if status := rawGet(t, gatewayLn, path); status == http.StatusOK {
			t.Errorf("GET %s through the gateway = 200, want it refused", path)
		}
	}
	if n := internalHits.Load(); n != 0 {
		t.Errorf("an internal handler ran %d times for a request from outside", n)
	}
}

// A valid service token from outside must not help a caller reach the staff lookup through the gateway.
func TestStaffExistsIsNotReachableThroughTheGateway(t *testing.T) {
	var hits atomic.Int32
	backend := fiber.New()
	internal := backend.Group("/api/v1/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("member-service", "academic-service")))
	internal.Post("/staff/exists", func(c *fiber.Ctx) error {
		hits.Add(1)
		return c.SendString("internal")
	})
	backendLn := listen(t, backend)
	cfg := &config.Config{}
	cfg.Services.MemberService.URL = "http://" + backendLn
	cfg.Services.AcademicService.URL = "http://" + backendLn
	routing := service.NewRoutingService(cfg)
	gateway := fiber.New()
	handler.RegisterProxyRoutes(gateway.Group("/api/v1"), routing, service.NewResilienceService(config.ProxyConfig{}, routing.Services(), nil), testIdentitySigner)
	gatewayLn := listen(t, gateway)

	token, err := servicetokentest.ServiceSigner("academic-service").Sign("member-service", "school-a")
	if err != nil {
		t.Fatal(err)
	}
	header := "X-Service-Token: " + token + "\r\nContent-Length: 0\r\n"
	for _, prefix := range []string{"", "academic/../", "staff/../", "students/../", "staff/%2e%2e/", "staff/..%2f", "staff/./../", "/"} {
		for _, path := range []string{"internal/staff/exists", "INTERNAL/staff/exists", "internal/staff/exists/", "internal%2fstaff/exists"} {
			if status := rawRequest(t, gatewayLn, "POST", "/api/v1/"+prefix+path, header); status != http.StatusNotFound {
				t.Errorf("POST /api/v1/%s%s = %d, want 404", prefix, path, status)
			}
		}
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("the staff lookup ran %d times for a request from outside", n)
	}
	// The same request sent past the gateway does reach it, so the refusals above are the gateway's.
	if status := rawRequest(t, backendLn, "POST", "/api/v1/internal/staff/exists", header); status != http.StatusOK {
		t.Errorf("direct request = %d, want 200", status)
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
	_ = resp.Body.Close()
	return resp.StatusCode
}
