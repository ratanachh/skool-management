package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/adaptor"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/mock"
)

func TestGatewayProxyKeepsOriginalPathAndQuery(t *testing.T) {
	var gotPath, gotQuery string
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		_, _ = w.Write([]byte("ok"))
	}))
	defer gateway.Close()

	app := fiber.New()
	cfg := &config.Config{
		GatewayURL:   gateway.URL,
		MockFallback: false,
	}
	app.Use("/api/v1", gatewayProxy(cfg, nil))

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/assets/public/t1/branding/logo.png?v=2", nil), 5000)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "ok" {
		t.Fatalf("status %d body %q", resp.StatusCode, body)
	}
	if gotPath != "/api/v1/assets/public/t1/branding/logo.png" || gotQuery != "v=2" {
		t.Errorf("gateway received path=%q query=%q", gotPath, gotQuery)
	}
}

func TestGatewayProxyFallsBackToMockWhenOffline(t *testing.T) {
	app := fiber.New()
	cfg := &config.Config{
		GatewayURL:    "http://127.0.0.1:59999", // dead offline gateway
		DefaultTenant: "skool.app",
		DefaultLogo:   "/api/v1/assets/public/school-logo.png",
		DefaultColor:  "#16c589",
		MockFallback:  true,
	}
	mockHandler := mock.NewHandler(cfg)
	mockFiber := adaptor.HTTPHandler(mockHandler)
	app.Use("/api/v1", gatewayProxy(cfg, mockFiber))

	// Test mock tenant lookup fallback
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/tenants/public/lookup?subdomain=greenwood", nil), 5000)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from mock fallback, got %d", resp.StatusCode)
	}
	var lookupResp domain.TenantLookupResponse
	if err := json.NewDecoder(resp.Body).Decode(&lookupResp); err != nil {
		t.Fatal(err)
	}
	if lookupResp.Data == nil || lookupResp.Data.SchoolName != "Greenwood International School" {
		t.Errorf("expected Greenwood International School, got %+v", lookupResp.Data)
	}
}

// The gateway trusts X-Forwarded-For from this server, so a browser must not be able to set it.
func TestGatewayProxy_OverwritesAClaimedClientIP(t *testing.T) {
	var got []string
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Values("X-Forwarded-For")
	}))
	defer gateway.Close()

	app := fiber.New()
	app.Use("/api/v1", gatewayProxy(&config.Config{GatewayURL: gateway.URL}, nil))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	req.Header.Set("X-Forwarded-For", "198.51.100.77")
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	// app.Test's connections come from 0.0.0.0.
	if len(got) != 1 || got[0] != "0.0.0.0" {
		t.Errorf("X-Forwarded-For at the gateway = %v, want only the connection's real address", got)
	}
}

// Even with MOCK_FALLBACK=true, a write that cannot reach the gateway gets the error, never mock data.
func TestGatewayProxy_WritesNeverFallBackToMock(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			mockCalls := 0
			mockFiber := func(c *fiber.Ctx) error {
				mockCalls++
				return c.SendString(`{"success":true}`)
			}
			app := fiber.New()
			cfg := &config.Config{GatewayURL: "http://127.0.0.1:59999", MockFallback: true}
			app.Use("/api/v1", gatewayProxy(cfg, mockFiber))

			resp, err := app.Test(httptest.NewRequest(method, "/api/v1/tenants/t1/subscription", nil), 5000)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if mockCalls != 0 {
				t.Fatalf("%s was answered by the mock", method)
			}
			if resp.StatusCode < 500 {
				t.Fatalf("%s status = %d, want a server error", method, resp.StatusCode)
			}
		})
	}
}

func TestMockWarnings(t *testing.T) {
	tests := []struct {
		name     string
		cfg      config.Config
		wantLine string // "" = no warning
	}{
		{name: "default", cfg: config.Config{}},
		{name: "MOCK_API", cfg: config.Config{MockMode: true}, wantLine: "WARNING: MOCK_API=true"},
		{name: "MOCK_FALLBACK", cfg: config.Config{MockFallback: true}, wantLine: "WARNING: MOCK_FALLBACK=true"},
		{name: "both", cfg: config.Config{MockMode: true, MockFallback: true}, wantLine: "WARNING: MOCK_API=true"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mockWarnings(&tt.cfg)
			if tt.wantLine == "" {
				if len(got) != 0 {
					t.Fatalf("want no warning, got %q", got)
				}
				return
			}
			if len(got) != 1 || !strings.HasPrefix(got[0], tt.wantLine) {
				t.Fatalf("want exactly one warning starting %q, got %q", tt.wantLine, got)
			}
		})
	}
}

// What a handler reads from a request is unchanged by the requests that follow on the connection.
func TestNewApp_RequestStringsOutliveTheirRequest(t *testing.T) {
	app := newApp()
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

func TestNewApp_ReadsTheClientAddressOnlyFromTrustedProxies(t *testing.T) {
	for _, proxies := range []string{"", "10.0.0.1,10.0.0.2"} {
		t.Setenv("TRUSTED_PROXIES", proxies)
		cfg := newApp().Config()
		trusted := proxies != ""
		header := ""
		if trusted {
			header = fiber.HeaderXForwardedFor
		}
		if cfg.ProxyHeader != header || cfg.EnableTrustedProxyCheck != trusted || cfg.EnableIPValidation != trusted || strings.Join(cfg.TrustedProxies, ",") != proxies {
			t.Errorf("TRUSTED_PROXIES=%q: header %q, check %v, validation %v, proxies %v", proxies, cfg.ProxyHeader, cfg.EnableTrustedProxyCheck, cfg.EnableIPValidation, cfg.TrustedProxies)
		}
	}
}
