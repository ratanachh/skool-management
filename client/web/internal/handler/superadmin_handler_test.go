package handler_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
	"github.com/ratanachh/skool-management/client/web/internal/mock"
)

// mockSchoolNames are the schools only the mock API knows about; a real-gateway page must never
// show them.
var mockSchoolNames = []string{"Greenwood International School", "Oakridge STEM Academy"}

// superAdminApp wires the dashboard to a fake gateway, the same way cmd/web does: the mock API
// sits behind the gateway client and is used only when fallback kicks in.
func superAdminApp(t *testing.T, gateway http.HandlerFunc, fallback bool) *fiber.App {
	t.Helper()
	srv := httptest.NewServer(gateway)
	t.Cleanup(srv.Close)

	cfg := newTestConfig(srv.URL)
	cfg.MockFallback = fallback
	app := fiber.New()
	app.Use(middleware.I18n())
	handler.NewDashboardHandler(cfg, client.NewGatewayClient(cfg, mock.NewHandler(cfg))).SetupRoutes(app)
	return app
}

func failingGateway(status int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
	}
}

func TestSuperAdmin_GatewayFailures(t *testing.T) {
	token := makeHandlerTestJWT("superadmin", "superadmin", "Global Admin")

	tests := []struct {
		name       string
		fallback   bool
		gateway    int
		method     string
		path       string
		form       string
		wantStatus int
		wantMock   bool // whether the page should show the mock API's schools
	}{
		{name: "overview with a failing gateway shows no mock schools", gateway: 500, method: http.MethodGet, path: "/superadmin", wantStatus: 200},
		{name: "tenant list with a failing gateway shows no mock schools", gateway: 500, method: http.MethodGet, path: "/superadmin/tenants", wantStatus: 200},
		{name: "tenant table with a failing gateway shows no mock schools", gateway: 500, method: http.MethodGet, path: "/superadmin/tenants/table", wantStatus: 200},
		{name: "settings with a failing gateway is an error, not a blank form", gateway: 500, method: http.MethodGet, path: "/superadmin/settings", wantStatus: http.StatusBadGateway},
		{name: "creating a tenant with a failing gateway is an error", gateway: 500, method: http.MethodPost, path: "/superadmin/tenants",
			form: "school_name=Riverdale&subdomain=riverdale&admin_email=a@riverdale.edu", wantStatus: http.StatusInternalServerError},
		{name: "toggling maintenance with a failing gateway is an error", gateway: 500, method: http.MethodPatch, path: "/superadmin/maintenance",
			form: "is_active=true", wantStatus: http.StatusInternalServerError},
		{name: "an unavailable gateway falls back to the mock API when enabled", fallback: true, gateway: 503, method: http.MethodGet, path: "/superadmin/tenants", wantStatus: 200, wantMock: true},
		{name: "an unavailable gateway does not fall back when disabled", gateway: 503, method: http.MethodGet, path: "/superadmin/tenants", wantStatus: 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := superAdminApp(t, failingGateway(tt.gateway), tt.fallback)
			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.form))
			if tt.form != "" {
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			}
			req.AddCookie(&http.Cookie{Name: "access_token", Value: token})

			resp, err := app.Test(req, 10_000)
			if err != nil {
				t.Fatalf("request error: %v", err)
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d (%s)", resp.StatusCode, tt.wantStatus, body)
			}
			for _, name := range mockSchoolNames {
				if got := strings.Contains(string(body), name); got != tt.wantMock {
					t.Errorf("body contains %q = %v, want %v", name, got, tt.wantMock)
				}
			}
		})
	}
}

func TestSuperAdmin_UpdateTenantStatus_UnknownTenantRefreshes(t *testing.T) {
	gateway := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPatch:
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tenants":
			_ = json.NewEncoder(w).Encode(domain.TenantListResponse{Success: true, Data: []domain.SchoolTenant{{ID: "tenant-other", Name: "Other School"}}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}
	app := superAdminApp(t, gateway, false)

	req := httptest.NewRequest(http.MethodPatch, "/superadmin/tenants/tenant-missing/status", strings.NewReader("status=SUSPENDED"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("superadmin", "superadmin", "Global Admin")})

	resp, err := app.Test(req, 10_000)
	if err != nil {
		t.Fatalf("request error: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Refresh") != "true" {
		t.Fatalf("status = %d, HX-Refresh = %q, want 200 with a page refresh", resp.StatusCode, resp.Header.Get("HX-Refresh"))
	}
	if strings.Contains(string(body), "tenant-row-") {
		t.Errorf("rendered a made-up row for an unknown tenant: %s", body)
	}
}
