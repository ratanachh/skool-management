package gateway_test

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/platformclient"
	"github.com/ratanachh/skool-management/pkg/response"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

// The real gateway reads the policy from a stand-in tenant-service that checks the service token as the
// real one does, so this covers the address, path and token as well as the rule.
func TestGateway_EnforcesPolicyReadFromTenantService(t *testing.T) {
	var reads atomic.Int32
	tenantService := fiber.New()
	internal := tenantService.Group("/api/v1/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("tenant-service", "api-gateway")))
	internal.Get("/platform/gateway-policy", func(c *fiber.Ctx) error {
		reads.Add(1)
		if middleware.ServiceCaller(c) != servicetoken.GatewaySubject {
			return c.SendStatus(fiber.StatusForbidden)
		}
		return response.Success(c, platformclient.GatewayPolicy{
			Maintenance: platformclient.MaintenanceState{IsActive: true, NoticeMessage: "Back at noon"},
		})
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = tenantService.Listener(listener) }()
	defer func() { _ = tenantService.Shutdown() }()

	cfg := &config.Config{}
	cfg.Services.TenantService.URL = "http://" + listener.Addr().String()
	cfg.Internal.ServiceTokenKey = servicetokentest.ServiceKey(servicetoken.GatewaySubject)
	app := gateway.NewGatewayServerWithStorage(cfg, nil).SetupRoutes()

	// Reads happen in the background, so the rule applies shortly after the first request.
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/admissions/public/anything", nil), 5000)
		if err != nil {
			t.Fatal(err)
		}
		status := resp.StatusCode
		var body struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&body)
		notice := resp.Header.Get("X-Platform-Notice")
		resp.Body.Close()
		if status == http.StatusServiceUnavailable && notice == "maintenance" {
			if !strings.Contains(body.Error, "Back at noon") {
				t.Errorf("error = %q", body.Error)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("maintenance never applied: status = %d, policy reads = %d", status, reads.Load())
		}
		time.Sleep(20 * time.Millisecond)
	}
}
