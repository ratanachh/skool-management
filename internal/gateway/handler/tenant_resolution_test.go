package handler_test

import (
	"context"
	"encoding/json"
	"errors"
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
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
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

// schoolStatuses answers TenantInService from a map; an unknown school is an error.
type schoolStatuses struct {
	inService map[string]bool
	asked     []string
}

func (s *schoolStatuses) TenantInService(_ context.Context, tenantID string) (bool, error) {
	s.asked = append(s.asked, tenantID)
	inService, ok := s.inService[tenantID]
	if !ok {
		return false, errors.New("tenant-service down")
	}
	return inService, nil
}

func TestTenantStatusMiddleware(t *testing.T) {
	tests := []struct {
		name      string
		path      string
		tenantID  string
		role      rbac.Role
		want      int
		wantAsked bool
	}{
		{name: "a school in service passes", path: "/api/v1/students", tenantID: "open", role: rbac.RoleTeacher, want: http.StatusOK, wantAsked: true},
		{name: "a suspended school's admin is refused", path: "/api/v1/tenants/me", tenantID: "closed", role: rbac.RoleSchoolAdmin, want: http.StatusForbidden, wantAsked: true},
		{name: "a suspended school's teacher is refused", path: "/api/v1/students", tenantID: "closed", role: rbac.RoleTeacher, want: http.StatusForbidden, wantAsked: true},
		{name: "a status that can't be read refuses", path: "/api/v1/students", tenantID: "unknown", role: rbac.RoleTeacher, want: http.StatusInternalServerError, wantAsked: true},
		{name: "the super admin still reaches a suspended school", path: "/api/v1/tenants/closed/status", tenantID: "closed", role: rbac.RoleSuperAdmin, want: http.StatusOK},
		{name: "the platform's own tenant is not a school", path: "/api/v1/tenants", tenantID: rbac.PlatformTenantID, role: rbac.RoleTeacher, want: http.StatusOK},
		{name: "no tenant, nothing to check", path: "/api/v1/students", role: rbac.RoleTeacher, want: http.StatusOK},
		{name: "public routes are left to sign-in", path: "/api/v1/auth/login", tenantID: "closed", want: http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			statuses := &schoolStatuses{inService: map[string]bool{"open": true, "closed": false}}
			app := fiber.New()
			app.Use(func(c *fiber.Ctx) error {
				if tt.tenantID != "" {
					c.Locals(middleware.LocalTenantID, tt.tenantID)
				}
				c.Locals(middleware.LocalUserRole, string(tt.role))
				return c.Next()
			})
			app.Use(handler.NewTenantStatusMiddleware(statuses))
			app.All("/*", func(c *fiber.Ctx) error { return c.SendString("ok") })

			resp, err := app.Test(httptest.NewRequest(http.MethodGet, tt.path, nil))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.want {
				t.Fatalf("status = %d (%s), want %d", resp.StatusCode, body, tt.want)
			}
			if tt.want == http.StatusForbidden && !strings.Contains(string(body), "suspended") {
				t.Errorf("body = %s, want it to say the school is suspended", body)
			}
			if tt.want == http.StatusInternalServerError && strings.Contains(string(body), "tenant-service") {
				t.Errorf("body leaks the cause: %s", body)
			}
			if asked := len(statuses.asked) > 0; asked != tt.wantAsked {
				t.Errorf("asked for the status: %v, want %v", statuses.asked, tt.wantAsked)
			}
		})
	}
}
