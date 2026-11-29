package handler_test

import (
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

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
