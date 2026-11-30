package gateway_test

import (
	"encoding/json"
	"fmt"
	"io"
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
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

func TestGatewayDocsAndOpenAPIRoutes(t *testing.T) {
	cfg := &config.Config{
		Port: 8000,
	}
	server := gateway.NewGatewayServer(cfg)
	app := server.SetupRoutes()

	tests := []struct {
		name           string
		route          string
		expectedStatus int
		containsBody   string
	}{
		{
			name:           "Swagger Documentation UI",
			route:          "/docs",
			expectedStatus: 200,
			containsBody:   "SwaggerUIBundle",
		},
		{
			name:           "Unified OpenAPI JSON",
			route:          "/openapi.json",
			expectedStatus: 200,
			containsBody:   `"swagger"`,
		},
		{
			name:           "Auth Service OpenAPI JSON",
			route:          "/openapi/auth.json",
			expectedStatus: 200,
			containsBody:   `"swagger"`,
		},
		{
			name:           "Tenant Service OpenAPI JSON",
			route:          "/openapi/tenant.json",
			expectedStatus: 200,
			containsBody:   `"swagger"`,
		},
		{
			name:           "Academic Service OpenAPI JSON",
			route:          "/openapi/academic.json",
			expectedStatus: 200,
			containsBody:   `"swagger"`,
		},
		{
			name:           "Member Service OpenAPI JSON",
			route:          "/openapi/member.json",
			expectedStatus: 200,
			containsBody:   `"swagger"`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", tc.route, nil)
			resp, err := app.Test(req, -1)
			if err != nil {
				t.Fatalf("Failed to execute request %s: %v", tc.route, err)
			}
			if resp.StatusCode != tc.expectedStatus {
				t.Errorf("Expected status %d for %s, got %d", tc.expectedStatus, tc.route, resp.StatusCode)
			}
			bodyBytes, _ := io.ReadAll(resp.Body)
			if !strings.Contains(string(bodyBytes), tc.containsBody) {
				t.Errorf("Expected body to contain '%s', got '%s'", tc.containsBody, string(bodyBytes))
			}
		})
	}
}

func newGatewayWithFakeTenantDB(t *testing.T, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/api/v1/tenants/public/greenwood" {
			_, _ = w.Write([]byte(`{"success":true,"data":{"id":"db-tenant-1","name":"Greenwood Academy","subdomain":"greenwood","status":"ACTIVE","branding":{"logo_url":"/g.png","primary_color":"#0a0"}}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestGatewayTenantLookupComesFromDatabaseNotSeed(t *testing.T) {
	var hits atomic.Int32
	db := newGatewayWithFakeTenantDB(t, &hits)
	cfg := &config.Config{}
	cfg.Services.TenantService.URL = db.URL
	app := gateway.NewGatewayServer(cfg).SetupRoutes()

	get := func(sub string) (int, map[string]any) {
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/tenants/public/lookup?subdomain="+sub, nil), 5000)
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Data map[string]any `json:"data"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return resp.StatusCode, body.Data
	}

	status, data := get("greenwood")
	if status != 200 || data["tenant_id"] != "db-tenant-1" || data["school_name"] != "Greenwood Academy" || data["is_cached_in_ram"] != false {
		t.Fatalf("first lookup: %d %+v", status, data)
	}
	if _, data = get("greenwood"); data["is_cached_in_ram"] != true {
		t.Errorf("second lookup should come from cache: %+v", data)
	}
	if hits.Load() != 1 {
		t.Errorf("database hits = %d, want 1", hits.Load())
	}
	// A formerly pre-seeded demo tenant that is not in the database no longer resolves.
	if status, _ := get("oakridge"); status != 404 {
		t.Errorf("unknown tenant status = %d, want 404", status)
	}
}

func TestGatewayLookupReportsBadGatewayWhenTenantServiceDown(t *testing.T) {
	cfg := &config.Config{}
	cfg.Services.TenantService.URL = "http://127.0.0.1:1"
	app := gateway.NewGatewayServer(cfg).SetupRoutes()
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/tenants/public/lookup?subdomain=greenwood", nil), 8000)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", resp.StatusCode)
	}
}

func TestGatewayProbesArePublic(t *testing.T) {
	app := gateway.NewGatewayServer(&config.Config{Port: 8000}).SetupRoutes()

	tests := []struct {
		name  string
		route string
	}{
		{name: "Root health", route: "/health"},
		{name: "Versioned health (Swagger basePath)", route: "/api/v1/health"},
		{name: "Root readiness", route: "/ready"},
		{name: "Versioned readiness (Swagger basePath)", route: "/api/v1/ready"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := app.Test(httptest.NewRequest(http.MethodGet, tt.route, nil))
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			defer resp.Body.Close()

			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("expected 200 without Authorization header, got %d: %s", resp.StatusCode, body)
			}
			if !strings.Contains(string(body), `"service":"api-gateway"`) {
				t.Errorf("expected api-gateway probe payload, got %s", body)
			}
		})
	}
}

func TestGatewayProbesSkipTenantResolution(t *testing.T) {
	var hits atomic.Int32
	db := newGatewayWithFakeTenantDB(t, &hits)
	cfg := &config.Config{}
	cfg.Services.TenantService.URL = db.URL
	app := gateway.NewGatewayServer(cfg).SetupRoutes()

	for _, route := range []string{"/health", "/ready"} {
		req := httptest.NewRequest(http.MethodGet, route, nil)
		req.Host = "greenwood.skoolsaas.com"
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatalf("GET %s failed: %v", route, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", route, resp.StatusCode)
		}
	}
	if hits.Load() != 0 {
		t.Errorf("probes triggered %d tenant-service lookups, want 0", hits.Load())
	}
}

// What a handler reads from a request is unchanged by the requests that follow on the connection.
func TestGateway_RequestStringsOutliveTheirRequest(t *testing.T) {
	app := gateway.NewGatewayServerWithStorage(&config.Config{}, nil).App()
	kept := make(chan []string, 8)
	app.Post("/kept/:param", func(c *fiber.Ctx) error {
		kept <- []string{c.Params("param"), c.Query("query"), c.Get("X-Value"), c.Cookies("cookie"), c.FormValue("form"), c.Hostname(), c.Path(), string(c.Body())}
		return nil
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	defer func() { _ = app.Shutdown() }()
	client := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1}, Timeout: 10 * time.Second}
	defer client.CloseIdleConnections()
	var first []string
	for _, value := range []string{"alpha", "bravo", "gamma", "delta"} {
		req, _ := http.NewRequest(http.MethodPost, "http://"+ln.Addr().String()+"/kept/"+value+"?query="+value, strings.NewReader("form="+value))
		req.Host = value + ".example.com"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Value", value)
		req.Header.Set("Cookie", "cookie="+value)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		got := <-kept
		if first == nil {
			first = got
		}
	}
	want := []string{"alpha", "alpha", "alpha", "alpha", "alpha", "alpha.example.com", "/kept/alpha", "form=alpha"}
	if strings.Join(first, "|") != strings.Join(want, "|") {
		t.Errorf("later requests changed what the first one read: %q, want %q", first, want)
	}
}

// Behind the real router, a request is for the school it names, whichever others share its connection.
func TestGateway_TrafficOfManySchoolsIsNeverMixed(t *testing.T) {
	tenants := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/api/v1/tenants/public/")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"id": "id-" + name}})
	}))
	defer tenants.Close()
	member := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.Header.Get("X-Tenant-ID"))
	}))
	defer member.Close()
	cfg := &config.Config{}
	cfg.Services.TenantService.URL = tenants.URL
	cfg.Services.MemberService.URL = member.URL
	cfg.Internal.GatewayIdentityPrivateKey = servicetokentest.PrivateKey
	app := gateway.NewGatewayServerWithStorage(cfg, nil).SetupRoutes()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	defer func() { _ = app.Shutdown() }()

	client := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1}, Timeout: 10 * time.Second}
	defer client.CloseIdleConnections()
	for i := range 600 {
		name := fmt.Sprintf("s%03d", i*7%40)
		req, _ := http.NewRequest(http.MethodGet, "http://"+ln.Addr().String()+"/api/v1/admissions/public/page", nil)
		want := "id-" + name
		switch i % 3 {
		case 0:
			req.Header.Set("X-Tenant-Subdomain", name)
		case 1:
			req.Host = name + ".example.com"
		case 2:
			req.URL.Path, req.URL.RawQuery = "/api/v1/tenants/public/lookup", "subdomain="+name
			want = `"tenant_id":"id-` + name + `","subdomain":"` + name + `"`
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if i%3 == 2 && !strings.Contains(string(raw), want) || i%3 != 2 && string(raw) != want {
			t.Fatalf("request %d for %s was answered %s", i, name, raw)
		}
	}
}
