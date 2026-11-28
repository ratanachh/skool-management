package handler_test

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/config"
)

// TestADR004Case15_InternalTeacherScopeRoutesAreNotRouted: the teacher-scope internal routes
// (academic's teacher grants, member's staff by user) are service-to-service only. The gateway has
// no route for them, so a request from outside is 404 and never reaches a service (INC2-01 AC1,
// ADR-004 security test 15). The 401 without a service token is tested in internal/assessment.
func TestADR004Case15_InternalTeacherScopeRoutesAreNotRouted(t *testing.T) {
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
