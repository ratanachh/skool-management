package handler_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/internal/gateway/tenantresolver"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
)

// Whatever schools share the gateway's connections, a request is for the school it names.
func TestTenantResolution_TrafficOfManySchoolsIsNeverMixed(t *testing.T) {
	tenants := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/api/v1/tenants/public/")
		if strings.HasPrefix(name, "x") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"id": "id-" + name}})
	}))
	defer tenants.Close()
	const connections, requests = 4, 400

	for _, schools := range []int{5, 40, 200} {
		for _, caller := range []string{"anonymous by header", "anonymous by host", "super admin by header", "super admin by host", "public lookup"} {
			t.Run(fmt.Sprintf("%s, %d schools", caller, schools), func(t *testing.T) {
				// Without Immutable, so it is the resolver's own copies that are tested.
				app := fiber.New(fiber.Config{DisableStartupMessage: true})
				resolver := tenantresolver.New(tenants.URL, time.Minute)
				app.Use(handler.TenantResolutionMiddleware(resolver))
				api := app.Group("/api/v1")
				api.Use(handler.NewAuthMiddleware(service.NewAuthService(validator{claims: &iamclaims.TokenClaims{UserID: "root", Roles: []string{"SUPER_ADMIN"}}})))
				handler.NewTenantLookupHandler(service.NewTenantLookupService(resolver)).RegisterRoutes(api)
				api.Get("/*", func(c *fiber.Ctx) error { return c.SendString(c.Get("X-Tenant-ID")) })
				ln, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				go func() { _ = app.Listener(ln) }()
				defer func() { _ = app.Shutdown() }()

				var wg sync.WaitGroup
				var mu sync.Mutex
				wrong, example := 0, ""
				for connection := range connections {
					wg.Add(1)
					go func() {
						defer wg.Done()
						client := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1}, Timeout: 10 * time.Second}
						defer client.CloseIdleConnections()
						for i := range requests {
							name := fmt.Sprintf("s%03d", (i*7+connection)%schools)
							want := "id-" + name
							if i%10 == 9 { // names of no school, which must never be answered with one
								name, want = fmt.Sprintf("x%03d", i%schools), ""
							}
							path := "/api/v1/auth/login"
							if strings.HasPrefix(caller, "super admin") {
								path = "/api/v1/students"
							}
							if caller == "public lookup" {
								path = "/api/v1/tenants/public/lookup?subdomain=" + name
							}
							req, _ := http.NewRequest(http.MethodGet, "http://"+ln.Addr().String()+path, nil)
							req.Header.Set("Authorization", "Bearer token")
							if strings.HasSuffix(caller, "header") {
								req.Header.Set("X-Tenant-Subdomain", name)
							}
							if strings.HasSuffix(caller, "host") {
								req.Host = name + ".example.com"
							}
							resp, err := client.Do(req)
							if err != nil {
								t.Error(err)
								return
							}
							raw, _ := io.ReadAll(resp.Body)
							resp.Body.Close()
							got := string(raw)
							if caller == "public lookup" {
								var answer struct {
									Data struct {
										TenantID  string `json:"tenant_id"`
										Subdomain string `json:"subdomain"`
									} `json:"data"`
								}
								_ = json.Unmarshal(raw, &answer)
								got = answer.Data.TenantID
								if want != "" && answer.Data.Subdomain != name {
									got += " named " + answer.Data.Subdomain
								}
							}
							if got != want {
								mu.Lock()
								wrong, example = wrong+1, name+" was answered "+got
								mu.Unlock()
							}
						}
					}()
				}
				wg.Wait()
				if wrong != 0 {
					t.Errorf("%d of %d requests got another answer, e.g. %s", wrong, connections*requests, example)
				}
			})
		}
	}
}

func TestExtractSubdomain(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		hostname string
		want     string
	}{
		{name: "school subdomain", hostname: "greenwood.skoolsaas.com", want: "greenwood"},
		{name: "school subdomain with port", hostname: "greenwood.skoolsaas.com:8000", want: "greenwood"},
		{name: "mixed case is normalized", hostname: "GreenWood.SkoolSaaS.com", want: "greenwood"},
		{name: "trailing dot", hostname: "greenwood.skoolsaas.com.", want: "greenwood"},
		{name: "bare domain", hostname: "skoolsaas.com"},
		{name: "bare domain with trailing dot", hostname: "skoolsaas.com."},
		{name: "www is not a school", hostname: "www.skoolsaas.com"},
		{name: "single label", hostname: "api-gateway"},
		{name: "single label with port", hostname: "localhost:8000"},
		{name: "IPv4", hostname: "127.0.0.1"},
		{name: "IPv4 with port", hostname: "10.0.12.7:8000"},
		{name: "IPv6", hostname: "::1"},
		{name: "bracketed IPv6", hostname: "[::1]"},
		{name: "bracketed IPv6 with port", hostname: "[2001:db8::1]:8000"},
		{name: "empty", hostname: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := handler.ExtractSubdomain(tt.hostname); got != tt.want {
				t.Errorf("ExtractSubdomain(%q) = %q, want %q", tt.hostname, got, tt.want)
			}
		})
	}
}
