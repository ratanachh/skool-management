package service_test

import (
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/config"
)

// TestRoutingService_SchoolCurrencyGoesToTenantService mounts the routing table the way
// handler.RegisterProxyRoutes does (router.Use per prefix, first match wins) and checks that the
// INC1-02 currency read reaches tenant-service, the same service as the other /tenants/me routes.
func TestRoutingService_SchoolCurrencyGoesToTenantService(t *testing.T) {
	t.Parallel()
	routing := service.NewRoutingService(&config.Config{})

	app := fiber.New()
	api := app.Group("/api/v1")
	for _, route := range routing.Routes() {
		api.Use(route.Prefix, func(c *fiber.Ctx) error {
			return c.SendString(routing.TargetFor(route, c.Path()))
		})
	}

	for _, path := range []string{"/api/v1/tenants/me/currency", "/api/v1/tenants/me"} {
		resp, err := app.Test(httptest.NewRequest("GET", path, nil))
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		buf := make([]byte, 128)
		n, _ := resp.Body.Read(buf)
		_ = resp.Body.Close()
		if got, want := string(buf[:n]), routing.BaseURL(service.ServiceTenant); got != want {
			t.Errorf("%s forwarded to %q, want tenant-service %q", path, got, want)
		}
	}
}
