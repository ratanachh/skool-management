package handler_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
	"github.com/ratanachh/skool-management/client/web/internal/mock"
)

func makeTestAuthJWT(role, username string) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payloadBytes, _ := json.Marshal(map[string]any{
		"sub":                "usr-" + username,
		"preferred_username": username,
		"role":               role,
		"roles":              []string{role},
	})
	payload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	sig := base64.RawURLEncoding.EncodeToString([]byte("test-sig"))
	return fmt.Sprintf("%s.%s.%s", header, payload, sig)
}

func newTestConfig(gatewayURL string) *config.Config {
	return &config.Config{
		GatewayURL:    gatewayURL,
		DebugMode:     false,
		DefaultTenant: "skool.app",
		DefaultColor:  "#16c589",
		DefaultLogo:   "/api/v1/assets/public/school-logo.png",
	}
}

func TestGetLogin_RedirectsWhenLoggedIn(t *testing.T) {
	app := fiber.New()
	cfg := newTestConfig("http://localhost:8000")
	authHandler := handler.NewAuthHandler(cfg)
	authHandler.SetupRoutes(app)

	req := httptest.NewRequest(http.MethodGet, "/login", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeTestAuthJWT("admin", "admin_user")})

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("failed to execute request: %v", err)
	}

	if resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected redirect status, got %d", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "/" {
		t.Fatalf("expected redirect to '/', got %q", loc)
	}
}

func TestGetLogin_RendersPage(t *testing.T) {
	app := fiber.New()
	cfg := newTestConfig("http://localhost:8000")
	authHandler := handler.NewAuthHandler(cfg)
	authHandler.SetupRoutes(app)

	req := httptest.NewRequest(http.MethodGet, "/login", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("failed to execute request: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "loginData") {
		t.Fatalf("expected login page content, got %s", string(body))
	}
}

func TestGetTenantLookup(t *testing.T) {
	gatewayServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/tenants/public/lookup" && r.URL.Query().Get("subdomain") == "greenwood" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(domain.TenantLookupResponse{
				Data: &domain.TenantData{
					TenantID:     "t-123",
					Subdomain:    "greenwood",
					SchoolName:   "Greenwood High",
					PrimaryColor: "#123456",
					LogoURL:      "/logo.png",
				},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer gatewayServer.Close()

	app := fiber.New()
	cfg := newTestConfig(gatewayServer.URL)
	authHandler := handler.NewAuthHandlerWithClient(cfg, gatewayServer.Client())
	authHandler.SetupRoutes(app)

	req := httptest.NewRequest(http.MethodGet, "/api/lookup?subdomain=greenwood", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	var lookup domain.TenantLookupResponse
	if err := json.NewDecoder(resp.Body).Decode(&lookup); err != nil {
		t.Fatalf("failed to decode json: %v", err)
	}
	if lookup.Data == nil || lookup.Data.SchoolName != "Greenwood High" {
		t.Fatalf("expected Greenwood High, got %+v", lookup.Data)
	}

	// Verify tenant cookie is NOT set
	for _, cookie := range resp.Cookies() {
		if cookie.Name == "tenant_subdomain" {
			t.Fatalf("tenant_subdomain cookie should NOT be set, got %v", cookie)
		}
	}
}

func TestPostLogin_RealAPISuccess(t *testing.T) {
	gatewayServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/login":
			var req domain.LoginRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Username == "greenwood.admin" && req.Password == "Secret123!" {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(domain.AuthResponse{
					Success: true,
					Data: &domain.AuthData{
						AccessToken:  "mock-jwt-token-123",
						RefreshToken: "mock-refresh-token-456",
						ExpiresIn:    3600,
						User: domain.UserAccount{
							ID:        "u-1",
							Username:  "greenwood.admin",
							FullName:  "Alice Admin",
							Role:      "SCHOOL_ADMIN",
							TenantID:  "t-123",
							Subdomain: "greenwood",
						},
					},
				})
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(domain.AuthResponse{
				Success: false,
				Error:   "invalid credentials",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gatewayServer.Close()

	app := fiber.New()
	cfg := newTestConfig(gatewayServer.URL)
	authHandler := handler.NewAuthHandlerWithClient(cfg, gatewayServer.Client())
	authHandler.SetupRoutes(app)

	formData := url.Values{}
	formData.Set("username", "greenwood.admin")
	formData.Set("password", "Secret123!")
	formData.Set("tenant", "greenwood")

	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(formData.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	if hxRedirect := resp.Header.Get("HX-Redirect"); hxRedirect != "/" {
		t.Fatalf("expected HX-Redirect to '/', got %q", hxRedirect)
	}

	// Validate cookies
	cookies := map[string]*http.Cookie{}
	for _, c := range resp.Cookies() {
		cookies[c.Name] = c
	}

	if c, ok := cookies["access_token"]; !ok || c.Value != "mock-jwt-token-123" {
		t.Fatalf("expected access_token cookie, got %v", c)
	}
	if c, ok := cookies["refresh_token"]; !ok || c.Value != "mock-refresh-token-456" {
		t.Fatalf("expected refresh_token cookie, got %v", c)
	}
	// Plaintext role/name/tenant cookies must NOT be set
	if c, ok := cookies["tenant_subdomain"]; ok {
		t.Fatalf("tenant_subdomain cookie should NOT be set, got %v", c)
	}
	if c, ok := cookies["user_role"]; ok {
		t.Fatalf("user_role cookie should NOT be set, got %v", c)
	}
	if c, ok := cookies["user_name"]; ok {
		t.Fatalf("user_name cookie should NOT be set, got %v", c)
	}
	if c, ok := cookies["user_full_name"]; ok {
		t.Fatalf("user_full_name cookie should NOT be set, got %v", c)
	}
}

func TestPostLogin_InvalidCredentials(t *testing.T) {
	gatewayServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(domain.AuthResponse{
			Success: false,
			Error:   "invalid username or password",
		})
	}))
	defer gatewayServer.Close()

	app := fiber.New()
	cfg := newTestConfig(gatewayServer.URL)
	authHandler := handler.NewAuthHandlerWithClient(cfg, gatewayServer.Client())
	authHandler.SetupRoutes(app)

	formData := url.Values{}
	formData.Set("username", "baduser")
	formData.Set("password", "wrongpass")

	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(formData.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "Invalid username or password") && !strings.Contains(string(body), "invalid username or password") {
		t.Fatalf("expected error message rendered in login page, got: %s", string(body))
	}
}

func TestPostLogout_ClearsCookies(t *testing.T) {
	app := fiber.New()
	cfg := newTestConfig("http://localhost:8000")
	authHandler := handler.NewAuthHandler(cfg)
	authHandler.SetupRoutes(app)

	req := httptest.NewRequest(http.MethodPost, "/logout", nil)
	req.AddCookie(&http.Cookie{Name: "user_role", Value: "admin"})
	req.AddCookie(&http.Cookie{Name: "access_token", Value: "token-123"})

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}
	if hxRedirect := resp.Header.Get("HX-Redirect"); hxRedirect != "/login" {
		t.Fatalf("expected HX-Redirect to '/login', got %q", hxRedirect)
	}

	for _, c := range resp.Cookies() {
		if c.Name == "user_role" || c.Name == "access_token" || c.Name == "refresh_token" || c.Name == "user_name" || c.Name == "tenant_subdomain" {
			if c.Value != "" && c.Expires.After(time.Now()) {
				t.Fatalf("expected cookie %s to be cleared, got value %q expires %v", c.Name, c.Value, c.Expires)
			}
		}
	}
}

func TestPostLogin_AllSeedUsers(t *testing.T) {
	seedUsers := []struct {
		username     string
		password     string
		rawRole      string
		expectedRole string
		tenantID     string
		subdomain    string
		fullName     string
	}{
		{
			username:     "superadmin",
			password:     "AdminSecret123!",
			rawRole:      "SUPER_ADMIN",
			expectedRole: "superadmin",
			tenantID:     "system-global",
			subdomain:    "admin",
			fullName:     "Global Administrator",
		},
		{
			username:     "greenwood.admin",
			password:     "AdminSecret123!",
			rawRole:      "SCHOOL_ADMIN",
			expectedRole: "admin",
			tenantID:     "tenant-greenwood-uuid-001",
			subdomain:    "greenwood",
			fullName:     "Robert Greenwood",
		},
		{
			username:     "sarah.teacher",
			password:     "TeacherSecret123!",
			rawRole:      "TEACHER",
			expectedRole: "teacher",
			tenantID:     "tenant-greenwood-uuid-001",
			subdomain:    "greenwood",
			fullName:     "Sarah Jenkins",
		},
		{
			username:     "alex.student",
			password:     "StudentSecret123!",
			rawRole:      "STUDENT",
			expectedRole: "student",
			tenantID:     "tenant-greenwood-uuid-001",
			subdomain:    "greenwood",
			fullName:     "Alex Morgan",
		},
		{
			username:     "parent.mary",
			password:     "ParentSecret123!",
			rawRole:      "PARENT",
			expectedRole: "parent",
			tenantID:     "tenant-greenwood-uuid-001",
			subdomain:    "greenwood",
			fullName:     "Mary Morgan",
		},
		{
			username:     "oakridge.admin",
			password:     "AdminSecret123!",
			rawRole:      "SCHOOL_ADMIN",
			expectedRole: "admin",
			tenantID:     "tenant-oakridge-uuid-002",
			subdomain:    "oakridge",
			fullName:     "Oakridge Administrator",
		},
		{
			username:     "oakridge.teacher",
			password:     "TeacherSecret123!",
			rawRole:      "TEACHER",
			expectedRole: "teacher",
			tenantID:     "tenant-oakridge-uuid-002",
			subdomain:    "oakridge",
			fullName:     "Marcus Vance",
		},
	}

	gatewayServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/login" {
			var req domain.LoginRequest
			_ = json.NewDecoder(r.Body).Decode(&req)

			for _, u := range seedUsers {
				if req.Username == u.username && req.Password == u.password {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(domain.AuthResponse{
						Success: true,
						Data: &domain.AuthData{
							AccessToken:  "jwt-" + u.username,
							RefreshToken: "refresh-" + u.username,
							ExpiresIn:    3600,
							TokenType:    "Bearer",
							User: domain.UserAccount{
								ID:        "id-" + u.username,
								Username:  u.username,
								FullName:  u.fullName,
								Role:      u.rawRole,
								TenantID:  u.tenantID,
								Subdomain: u.subdomain,
							},
						},
					})
					return
				}
			}
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(domain.AuthResponse{
				Success: false,
				Error:   "invalid credentials",
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer gatewayServer.Close()

	for _, tc := range seedUsers {
		t.Run(tc.username, func(t *testing.T) {
			app := fiber.New()
			cfg := newTestConfig(gatewayServer.URL)
			authHandler := handler.NewAuthHandlerWithClient(cfg, gatewayServer.Client())
			authHandler.SetupRoutes(app)

			formData := url.Values{}
			formData.Set("username", tc.username)
			formData.Set("password", tc.password)
			if tc.subdomain != "admin" {
				formData.Set("tenant", tc.subdomain)
			}

			req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(formData.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("request failed for %s: %v", tc.username, err)
			}

			if resp.StatusCode != http.StatusOK {
				t.Fatalf("expected status 200 for %s, got %d", tc.username, resp.StatusCode)
			}

			if hxRedirect := resp.Header.Get("HX-Redirect"); hxRedirect != "/" {
				t.Fatalf("expected HX-Redirect to '/' for %s, got %q", tc.username, hxRedirect)
			}

			cookies := map[string]*http.Cookie{}
			for _, c := range resp.Cookies() {
				cookies[c.Name] = c
			}

			if c, ok := cookies["access_token"]; !ok || c.Value != "jwt-"+tc.username {
				t.Fatalf("for user %s expected access_token 'jwt-%s', got %v", tc.username, tc.username, c)
			}
			if _, ok := cookies["user_role"]; ok {
				t.Fatalf("for user %s user_role cookie should NOT be set", tc.username)
			}
			if _, ok := cookies["user_name"]; ok {
				t.Fatalf("for user %s user_name cookie should NOT be set", tc.username)
			}
			if _, ok := cookies["user_full_name"]; ok {
				t.Fatalf("for user %s user_full_name cookie should NOT be set", tc.username)
			}
			if c, ok := cookies["tenant_subdomain"]; ok {
				t.Fatalf("for user %s tenant_subdomain cookie should NOT be set, got %v", tc.username, c)
			}
		})
	}
}

func TestPostLogin_MockMode(t *testing.T) {
	app := fiber.New()
	cfg := &config.Config{
		GatewayURL:    "http://127.0.0.1:59999", // dead offline gateway
		DefaultTenant: "skool.app",
		DefaultColor:  "#16c589",
		DefaultLogo:   "/api/v1/assets/public/school-logo.png",
		Environment:   "test",
		MockMode:      true,
	}
	mockHandler := mock.NewHandler(cfg)
	gatewayClient := client.NewGatewayClient(cfg, mockHandler)
	authHandler := handler.NewAuthHandler(cfg, gatewayClient)
	authHandler.SetupRoutes(app)

	formData := url.Values{}
	formData.Set("username", "greenwood.admin")
	formData.Set("password", "AdminSecret123!")
	formData.Set("tenant", "greenwood")

	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(formData.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}
	if hxRedirect := resp.Header.Get("HX-Redirect"); hxRedirect != "/" {
		t.Fatalf("expected HX-Redirect to '/', got %q", hxRedirect)
	}

	cookies := map[string]*http.Cookie{}
	for _, c := range resp.Cookies() {
		cookies[c.Name] = c
	}
	if c, ok := cookies["access_token"]; !ok || c.Value == "" {
		t.Fatalf("expected non-empty access_token cookie, got %v", c)
	}
	if _, ok := cookies["user_role"]; ok {
		t.Fatalf("user_role cookie should NOT be set")
	}
	if c, ok := cookies["tenant_subdomain"]; ok {
		t.Fatalf("tenant_subdomain cookie should NOT be set, got %v", c)
	}
}

func TestPostLogin_OfflineFallback(t *testing.T) {
	app := fiber.New()
	cfg := &config.Config{
		GatewayURL:    "http://127.0.0.1:59999", // dead offline gateway
		DefaultTenant: "skool.app",
		DefaultColor:  "#16c589",
		DefaultLogo:   "/api/v1/assets/public/school-logo.png",
		MockMode:      false,
		Environment:   "test",
		MockFallback:  true,
	}
	gatewayClient := client.NewGatewayClient(cfg, nil)
	authHandler := handler.NewAuthHandler(cfg, gatewayClient)
	authHandler.SetupRoutes(app)

	formData := url.Values{}
	formData.Set("username", "superadmin")
	formData.Set("password", "AdminSecret123!")

	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(formData.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}
	// Non-GET requests must never fall back to mock data
	if hxRedirect := resp.Header.Get("HX-Redirect"); hxRedirect != "" {
		t.Fatalf("expected no HX-Redirect on gateway failure (POST must not fall back to mock), got %q", hxRedirect)
	}

	body, _ := io.ReadAll(resp.Body)
	bodyStr := string(body)
	if strings.Contains(bodyStr, "dial tcp") || strings.Contains(bodyStr, "connection refused") {
		t.Errorf("found Go error text in body: %s", bodyStr)
	}

	for _, c := range resp.Cookies() {
		if c.Name == "access_token" && c.Value != "" {
			t.Fatalf("access_token cookie should NOT be set on gateway failure")
		}
	}
}

func TestPostRefresh_Success(t *testing.T) {
	gatewayServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/refresh" && r.Method == http.MethodPost {
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["refresh_token"] == "valid-refresh" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(domain.AuthResponse{
					Success: true,
					Data: &domain.AuthData{
						AccessToken:  "refreshed-access-token",
						RefreshToken: "refreshed-refresh-token",
						ExpiresIn:    1800,
					},
				})
				return
			}
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer gatewayServer.Close()

	app := fiber.New()
	cfg := newTestConfig(gatewayServer.URL)
	gc := client.NewGatewayClientWithHTTP(cfg, gatewayServer.Client())
	authHandler := handler.NewAuthHandler(cfg, gc)
	authHandler.SetupRoutes(app)

	req := httptest.NewRequest(http.MethodPost, "/api/auth/refresh", nil)
	req.AddCookie(&http.Cookie{Name: "refresh_token", Value: "valid-refresh"})

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("failed to execute refresh request: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	var resBody map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&resBody); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if resBody["success"] != true {
		t.Errorf("expected success: true, got %v", resBody["success"])
	}
	if resBody["expires_in"] != float64(1800) {
		t.Errorf("expected expires_in: 1800, got %v", resBody["expires_in"])
	}

	cookies := map[string]*http.Cookie{}
	for _, c := range resp.Cookies() {
		cookies[c.Name] = c
	}
	if c, ok := cookies["access_token"]; !ok || c.Value != "refreshed-access-token" {
		t.Errorf("expected access_token 'refreshed-access-token', got %v", c)
	} else if !c.Secure {
		t.Errorf("expected access_token cookie to have Secure=true")
	}
	if c, ok := cookies["refresh_token"]; !ok || c.Value != "refreshed-refresh-token" {
		t.Errorf("expected refresh_token 'refreshed-refresh-token', got %v", c)
	} else if !c.Secure {
		t.Errorf("expected refresh_token cookie to have Secure=true")
	}
}

func TestPostRefresh_MissingToken(t *testing.T) {
	app := fiber.New()
	cfg := newTestConfig("http://localhost:8080")
	authHandler := handler.NewAuthHandler(cfg)
	authHandler.SetupRoutes(app)

	req := httptest.NewRequest(http.MethodPost, "/api/auth/refresh", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("failed to execute refresh request: %v", err)
	}

	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected status 401 Unauthorized, got %d", resp.StatusCode)
	}
}

func TestPostRefresh_GatewayFailure(t *testing.T) {
	gatewayServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer gatewayServer.Close()

	app := fiber.New()
	cfg := newTestConfig(gatewayServer.URL)
	gc := client.NewGatewayClientWithHTTP(cfg, gatewayServer.Client())
	authHandler := handler.NewAuthHandler(cfg, gc)
	authHandler.SetupRoutes(app)

	req := httptest.NewRequest(http.MethodPost, "/api/auth/refresh", nil)
	req.AddCookie(&http.Cookie{Name: "refresh_token", Value: "expired-refresh-token"})

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("failed to execute refresh request: %v", err)
	}

	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected status 401 Unauthorized, got %d", resp.StatusCode)
	}
}

// TestRequireAuth_ForgedCookieRendersNoBackendData checks that a forged unsigned JWT cookie lets
// RequireAuth render the shell, but every backend call gets 401 and no backend data is rendered.
func TestRequireAuth_ForgedCookieRendersNoBackendData(t *testing.T) {
	var gwCalls atomic.Int32
	gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gwCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "Invalid or expired token"})
	})
	app := newGatewayBackedApp(t, gw)

	routes := []struct {
		role, path string
	}{
		{"PARENT", "/parent/"},
		{"PARENT", "/parent/children"},
		{"PARENT", "/parent/attendance"},
		{"PARENT", "/parent/progress"},
		{"PARENT", "/parent/tuition"},
		{"STUDENT", "/student/"},
		{"STUDENT", "/student/assignments"},
		{"STUDENT", "/student/grades"},
		{"SCHOOL_ADMIN", "/admin/fees"},
		{"SCHOOL_ADMIN", "/admin/invoices"},
		{"SCHOOL_ADMIN", "/admin/collections"},
		{"SCHOOL_ADMIN", "/admin/payroll"},
		{"TEACHER", "/teacher/payslips"},
	}
	for _, tc := range routes {
		t.Run(tc.role+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.AddCookie(&http.Cookie{Name: "access_token", Value: forgedJWT(tc.role, "forged-user")})
			resp, err := app.Test(req, 5000)
			if err != nil {
				t.Fatalf("GET %s: %v", tc.path, err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			body := string(raw)
			if strings.Contains(body, "Dara Sok") || strings.Contains(body, "Invalid or expired token") {
				t.Errorf("GET %s leaked data or raw auth error: %s", tc.path, body)
			}
		})
	}
	if gwCalls.Load() == 0 {
		t.Error("expected gateway to be called and reject the forged token")
	}
}

// TestPostLogin_SessionCookieFlagsAndLogoutClears checks that PostLogin sets HttpOnly, Secure and
// SameSite=Lax on access_token and refresh_token, and that PostLogout clears them.
func TestPostLogin_SessionCookieFlagsAndLogoutClears(t *testing.T) {
	gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/auth/login" {
			_ = json.NewEncoder(w).Encode(domain.AuthResponse{
				Success: true,
				Data: &domain.AuthData{
					AccessToken:  forgedJWT("PARENT", "u-1"),
					RefreshToken: "refresh-token-123",
					ExpiresIn:    900,
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{}})
	})
	app := newGatewayBackedApp(t, gw)

	form := url.Values{"username": {"parent1"}, "password": {"Secret123!"}, "tenant_subdomain": {"alpha"}}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Host = "alpha.skool.com"
	req.Header.Set("Origin", "https://alpha.skool.com")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PostLogin status = %d, want 200", resp.StatusCode)
	}
	seen := map[string]*http.Cookie{}
	for _, c := range resp.Cookies() {
		seen[c.Name] = c
	}
	for _, name := range []string{"access_token", "refresh_token"} {
		c, ok := seen[name]
		if !ok {
			t.Fatalf("missing cookie %q", name)
		}
		if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode {
			t.Errorf("cookie %q flags = (HttpOnly=%v, Secure=%v, SameSite=%v), want (true, true, Lax)", name, c.HttpOnly, c.Secure, c.SameSite)
		}
	}

	// Logout with valid same-origin POST clears cookies.
	logoutReq := httptest.NewRequest(http.MethodPost, "/logout", nil)
	logoutReq.Host = "alpha.skool.com"
	logoutReq.Header.Set("Origin", "https://alpha.skool.com")
	logoutReq.AddCookie(&http.Cookie{Name: "access_token", Value: "tok"})
	logoutReq.AddCookie(&http.Cookie{Name: "refresh_token", Value: "ref"})
	logoutResp, err := app.Test(logoutReq, 5000)
	if err != nil {
		t.Fatal(err)
	}
	defer logoutResp.Body.Close()
	if logoutResp.StatusCode != http.StatusOK {
		t.Fatalf("PostLogout status = %d, want 200", logoutResp.StatusCode)
	}
	cleared := map[string]*http.Cookie{}
	for _, c := range logoutResp.Cookies() {
		cleared[c.Name] = c
	}
	for _, name := range []string{"access_token", "refresh_token"} {
		c, ok := cleared[name]
		if !ok || c.Value != "" || !c.Expires.Before(time.Now()) {
			t.Errorf("logout did not clear %q: %+v", name, c)
		}
	}
}

// TestPostLogout_CrossSubdomainOriginBlocked checks that ValidateOrigin rejects a POST whose
// Origin is another school subdomain.
func TestPostLogout_CrossSubdomainOriginBlocked(t *testing.T) {
	app := newGatewayBackedApp(t, http.NotFoundHandler())
	req := httptest.NewRequest(http.MethodPost, "/logout", nil)
	req.Host = "school-a.skool.com"
	req.Header.Set("Origin", "https://school-b.skool.com")
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-subdomain POST status = %d, want 403", resp.StatusCode)
	}
}

// sessionGateway is a fake gateway that accepts only the tokens it was told about and counts writes.
type sessionGateway struct {
	mu       sync.Mutex
	accepted map[string]string // token -> school ID
	name     map[string]string // school ID -> name
	refusal  int
	denied   bool // /tenants/me answers 403
	writes   int
	steps    int
}

func (g *sessionGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if strings.HasSuffix(r.URL.Path, "/public/lookup") {
		_, _ = fmt.Fprint(w, `{"success":true,"data":{"tenant_id":"school-1","school_name":"PUBLIC-1","subdomain":"alpha"}}`)
		return
	}
	if r.URL.Path == "/api/v1/auth/refresh" {
		_, _ = fmt.Fprintf(w, `{"success":true,"data":{"access_token":%q,"refresh_token":"works","expires_in":900}}`, sessionToken("SCHOOL_ADMIN", "school-1", "refreshed"))
		return
	}
	school, ok := g.accepted[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if !ok {
		w.WriteHeader(g.refusal)
		return
	}
	record := fmt.Sprintf(`{"success":true,"data":{"id":%q,"name":%q,"subdomain":"alpha","email":"KEPT-MAIL","onboarding_step":0,"branding":{"logo_url":"https://example.test/KEPT-LOGO.png"}}}`, school, g.name[school])
	switch {
	case r.URL.Path == "/api/v1/auth/me":
		_, _ = fmt.Fprintf(w, `{"success":true,"data":{"username":"user","tenant_id":%q}}`, school)
	case r.URL.Path == "/api/v1/tenants/me" && g.denied:
		w.WriteHeader(http.StatusForbidden)
	case r.URL.Path == "/api/v1/tenants/me" && r.Method == http.MethodPatch:
		g.writes++
		var update struct {
			Name *string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&update)
		if update.Name != nil {
			g.name[school] = *update.Name
		}
		_, _ = fmt.Fprintf(w, `{"success":true,"data":{"id":%q,"name":%q,"subdomain":"alpha"}}`, school, g.name[school])
	case r.URL.Path == "/api/v1/tenants/me":
		_, _ = fmt.Fprint(w, record)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/onboarding"):
		g.writes++
		g.steps++
		_, _ = fmt.Fprint(w, record)
	case r.Method != http.MethodGet:
		g.writes++
		_, _ = fmt.Fprint(w, `{"success":true,"data":{}}`)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (g *sessionGateway) set(change func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	change()
}

func (g *sessionGateway) count(of *int) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return *of
}

// signedHeader is a JWT header naming a signing algorithm: the web client refuses unsigned tokens.
var signedHeader = base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))

func sessionToken(role string, school string, signature string) string {
	payload, _ := json.Marshal(map[string]any{
		"sub": "user", "role": role, "tenant_id": school, "tenant_subdomain": "alpha",
		"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
	})
	return signedHeader + "." + base64.RawURLEncoding.EncodeToString(payload) + "." + signature
}

type keptDataFixture struct {
	t        *testing.T
	gw       *sessionGateway
	app      *fiber.App
	server   *httptest.Server
	admin    string
	stranger string
}

// newKeptDataFixture returns an app where an accepted admin has just loaded the school.
func newKeptDataFixture(t *testing.T) *keptDataFixture {
	t.Helper()
	f := &keptDataFixture{t: t, admin: sessionToken("SCHOOL_ADMIN", "school-1", "ok"), stranger: sessionToken("SCHOOL_ADMIN", "school-1", "other")}
	f.gw = &sessionGateway{accepted: map[string]string{f.admin: "school-1"}, name: map[string]string{"school-1": "KEPT-1", "school-2": "KEPT-2"}, refusal: http.StatusUnauthorized}
	f.server = httptest.NewServer(f.gw)
	t.Cleanup(f.server.Close)
	cfg := &config.Config{GatewayURL: f.server.URL}
	gatewayClient := client.NewGatewayClient(cfg, nil)
	f.app = fiber.New()
	handler.NewAuthHandler(cfg, gatewayClient).SetupRoutes(f.app)
	handler.NewDashboardHandler(cfg, gatewayClient).SetupRoutes(f.app)
	if _, body := f.do(http.MethodGet, "/admin/settings", f.admin, nil); !strings.Contains(body, "KEPT-1") {
		t.Fatal("the accepted admin must see the school")
	}
	return f
}

func (f *keptDataFixture) do(method string, path string, token string, form url.Values) (*http.Response, string) {
	f.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", fiber.MIMEApplicationForm)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: token})
	resp, err := f.app.Test(req, 20000)
	if err != nil {
		f.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

type routeCall struct{ method, path string }

// protectedRoutes walks the real route table, so a page added later is covered without editing this test.
func protectedRoutes(app *fiber.App) []routeCall {
	var calls []routeCall
	for _, route := range app.GetRoutes(true) {
		prefix := route.Path == "/"
		for _, p := range []string{"/admin", "/teacher", "/student", "/parent", "/superadmin"} {
			prefix = prefix || route.Path == p || strings.HasPrefix(route.Path, p+"/")
		}
		if !prefix || route.Method == http.MethodHead || strings.HasSuffix(route.Path, "/cluster/stream") {
			continue
		}
		path := route.Path
		for _, param := range route.Params {
			value := "x1"
			if param == "step" {
				value = "1"
			}
			path = strings.Replace(path, ":"+param, value, 1)
		}
		calls = append(calls, routeCall{route.Method, path})
	}
	return calls
}

func roleOf(path string) string {
	for prefix, role := range map[string]string{"/teacher": "TEACHER", "/student": "STUDENT", "/parent": "PARENT", "/superadmin": "SUPER_ADMIN"} {
		if strings.HasPrefix(path, prefix) {
			return role
		}
	}
	return "SCHOOL_ADMIN"
}

func TestRequireAuth_WarmKeptSchoolIsHiddenFromUnacceptedSessions(t *testing.T) {
	for _, refusal := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusInternalServerError, http.StatusServiceUnavailable} {
		t.Run(fmt.Sprint(refusal), func(t *testing.T) {
			f := newKeptDataFixture(t)
			f.gw.set(func() { f.gw.refusal = refusal })
			calls := protectedRoutes(f.app)
			if len(calls) < 60 {
				t.Fatalf("only %d routes found", len(calls))
			}
			for _, call := range calls {
				form := url.Values{"section": {"profile"}, "name": {"Changed"}}
				resp, body := f.do(call.method, call.path, sessionToken(roleOf(call.path), "school-1", "other"), form)
				if strings.Contains(body, "KEPT-") || strings.Contains(body, "PUBLIC-1") {
					t.Errorf("%s %s shows school data", call.method, call.path)
				}
				if toLogin := resp.StatusCode == http.StatusFound && resp.Header.Get("Location") == "/login"; toLogin != (refusal == http.StatusUnauthorized) {
					t.Errorf("%s %s: status %d, location %q", call.method, call.path, resp.StatusCode, resp.Header.Get("Location"))
				}
			}
			if n := f.gw.count(&f.gw.writes); n != 0 {
				t.Errorf("%d writes accepted", n)
			}
			if _, body := f.do(http.MethodGet, "/admin/settings", f.admin, nil); !strings.Contains(body, "KEPT-1") {
				t.Error("the accepted admin lost the school")
			}
		})
	}
}

func TestRequireAuth_RefusedSessionSignsInAndOutageDoesNotSignOut(t *testing.T) {
	for role, home := range map[string]string{"SCHOOL_ADMIN": "/admin", "TEACHER": "/teacher", "STUDENT": "/student", "PARENT": "/parent", "SUPER_ADMIN": "/superadmin"} {
		for _, warm := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s warm=%v", role, warm), func(t *testing.T) {
				f := newKeptDataFixture(t)
				token := sessionToken(role, "school-1", "valid")
				if warm {
					f.gw.set(func() { f.gw.accepted[token] = "school-1" })
					f.do(http.MethodGet, home, token, nil)
					f.gw.set(func() { delete(f.gw.accepted, token) })
				}
				f.gw.set(func() { f.gw.refusal = http.StatusServiceUnavailable })
				resp, body := f.do(http.MethodGet, home, token, nil)
				if resp.StatusCode == http.StatusFound || len(resp.Cookies()) != 0 {
					t.Errorf("5xx signed the user out: %d %v", resp.StatusCode, resp.Cookies())
				}
				if !warm && (strings.Contains(body, "KEPT-") || strings.Contains(body, "PUBLIC-1")) {
					t.Error("5xx showed kept data to a session never accepted")
				}
				f.server.Close()
				if resp, _ := f.do(http.MethodGet, home, token, nil); resp.StatusCode == http.StatusFound || len(resp.Cookies()) != 0 {
					t.Errorf("unreachable gateway signed the user out: %d", resp.StatusCode)
				}
			})
		}
		t.Run(role+" refused", func(t *testing.T) {
			f := newKeptDataFixture(t)
			resp, _ := f.do(http.MethodGet, home, sessionToken(role, "school-1", "other"), nil)
			cookies := resp.Cookies()
			if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/login" ||
				len(cookies) != 1 || cookies[0].Name != "access_token" || cookies[0].Value != "" || !cookies[0].Expires.Before(time.Now()) {
				t.Errorf("status %d, cookies %v", resp.StatusCode, cookies)
			}
		})
	}
}

func TestRequireAuth_RefusedPartialRequestRedirectsTheWholePage(t *testing.T) {
	f := newKeptDataFixture(t)
	req := httptest.NewRequest(http.MethodGet, "/admin/students/table", nil)
	req.Header.Set("HX-Request", "true")
	req.AddCookie(&http.Cookie{Name: "access_token", Value: f.stranger})
	resp, err := f.app.Test(req, 20000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Redirect") != "/login" {
		t.Errorf("status %d, HX-Redirect %q", resp.StatusCode, resp.Header.Get("HX-Redirect"))
	}
}

func TestLogout_MissingOrBadTokenStillSignsOut(t *testing.T) {
	f := newKeptDataFixture(t)
	for _, token := range []string{"", "not-a-token", f.stranger} {
		resp, _ := f.do(http.MethodPost, "/logout", token, nil)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Redirect") != "/login" {
			t.Errorf("sign-out with %q: status %d", token, resp.StatusCode)
		}
	}
}

// A refused token whose refresh still works must end at the sign-in page, not in a redirect loop.
func TestRequireAuth_RefusedTokenWithWorkingRefreshEndsAtSignIn(t *testing.T) {
	f := newKeptDataFixture(t)
	expired := func() string {
		payload, _ := json.Marshal(map[string]any{"sub": "user", "role": "SCHOOL_ADMIN", "exp": time.Now().Add(-time.Minute).Unix()})
		return signedHeader + "." + base64.RawURLEncoding.EncodeToString(payload) + ".old"
	}()
	for name, start := range map[string]string{"current": f.stranger, "expired": expired, "absent": ""} {
		t.Run(name, func(t *testing.T) {
			jar := map[string]string{"refresh_token": "works", "access_token": start}
			path := "/admin"
			for range 5 {
				req := httptest.NewRequest(http.MethodGet, path, nil)
				for k, v := range jar {
					if v != "" {
						req.AddCookie(&http.Cookie{Name: k, Value: v})
					}
				}
				resp, err := f.app.Test(req, 20000)
				if err != nil {
					t.Fatal(err)
				}
				for _, cookie := range resp.Cookies() { // in order, so the last one wins as in a browser
					jar[cookie.Name] = cookie.Value
				}
				_ = resp.Body.Close()
				if jar["access_token"] != "" {
					t.Fatal("the refused access token was left in the browser")
				}
				if jar["refresh_token"] == "" {
					t.Fatal("the refresh cookie was cleared")
				}
				if resp.StatusCode == http.StatusOK && path == "/login" {
					return
				}
				if path = resp.Header.Get("Location"); path == "" {
					t.Fatalf("status %d without a redirect", resp.StatusCode)
				}
			}
			t.Fatal("redirect loop")
		})
	}
}

// gatewayAnswer is what the gateway says to a session it has not accepted. A nil error with status 0
// is not used; a non-nil err is a transport failure.
type gatewayAnswer struct {
	status int
	body   string
	err    error
}

type gatewayCall struct {
	method, path, token string
	status              int
}

// scriptedGateway is an in-memory gateway that knows which tokens it accepts and for which school.
type scriptedGateway struct {
	mu       sync.Mutex
	accepted map[string]string // token -> school ID
	schools  map[string]map[string]any
	refuse   gatewayAnswer
	calls    []gatewayCall
	lookups  int // public lookups answered; each answer is named after its number
}

func (g *scriptedGateway) RoundTrip(r *http.Request) (*http.Response, error) {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
		_ = r.Body.Close()
	}
	answer := g.answer(r, token, body)
	if answer.err != nil {
		return nil, answer.err
	}
	return &http.Response{
		StatusCode: answer.status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(answer.body)), Request: r,
	}, nil
}

func (g *scriptedGateway) answer(r *http.Request, token string, body []byte) (answer gatewayAnswer) {
	g.mu.Lock()
	defer g.mu.Unlock()
	defer func() {
		g.calls = append(g.calls, gatewayCall{r.Method, r.URL.Path, token, answer.status})
	}()
	data := func(value any) gatewayAnswer {
		encoded, _ := json.Marshal(map[string]any{"success": true, "data": value})
		return gatewayAnswer{status: http.StatusOK, body: string(encoded)}
	}
	if strings.HasSuffix(r.URL.Path, "/public/lookup") {
		g.lookups++
		return data(map[string]any{"tenant_id": "school-1", "school_name": "PUBLIC-" + fmt.Sprint(g.lookups), "subdomain": "alpha"})
	}
	schoolID, ok := g.accepted[token]
	if !ok {
		return g.refuse
	}
	school := g.schools[schoolID]
	switch path := r.URL.Path; {
	case path == "/api/v1/auth/me":
		return data(map[string]any{"username": "user", "full_name": "OWNNAME " + schoolID, "tenant_id": schoolID})
	case path == "/api/v1/tenants/me" && r.Method == http.MethodPatch:
		var update map[string]any
		_ = json.Unmarshal(body, &update)
		branding, _ := school["branding"].(map[string]any)
		for key, value := range update {
			if key == "logo_url" {
				branding[key] = value
			} else {
				school[key] = value
			}
		}
		return data(school)
	case path == "/api/v1/tenants/me":
		return data(school)
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/onboarding"):
		var step struct {
			Step int `json:"step"`
		}
		_ = json.Unmarshal(body, &step)
		school["onboarding_step"] = step.Step
		return data(school)
	case r.Method == http.MethodGet:
		return data([]any{})
	case path == "/api/v1/assets/upload":
		return data(map[string]any{"id": "asset", "url": "https://cdn.example.test/NEW-LOGO.png"})
	default:
		return data(map[string]any{"id": "new-id"})
	}
}

func (g *scriptedGateway) with(change func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	change()
}

// callsWith returns the recorded calls that match.
func (g *scriptedGateway) callsWith(match func(gatewayCall) bool) []gatewayCall {
	g.mu.Lock()
	defer g.mu.Unlock()
	var found []gatewayCall
	for _, call := range g.calls {
		if match(call) {
			found = append(found, call)
		}
	}
	return found
}

type scriptedWeb struct {
	t     *testing.T
	gw    *scriptedGateway
	app   *fiber.App
	admin string
}

func scriptedSchool(id string) map[string]any {
	return map[string]any{
		"id": id, "name": "KEPTNAME-" + id, "subdomain": "keptsub-" + id, "custom_domain": "keptdomain-" + id + ".test",
		"registration_no": "KEPTREG-" + id, "email": "keptmail-" + id + "@example.test", "phone": "KEPTPHONE-" + id,
		"address": "KEPTADDR-" + id, "status": "ACTIVE", "onboarding_step": 0,
		"branding": map[string]any{"logo_url": "https://cdn.example.test/KEPTLOGO-" + id + ".png", "primary_color": "#a1b2c3", "accent_color": "#c3b2a1"},
		"regional": map[string]any{"currency": "KHR", "timezone": "Asia/Phnom_Penh", "default_language": "en"},
	}
}

// newScriptedWeb builds the app as main does, with an accepted admin who has just loaded the school.
func newScriptedWeb(t *testing.T) *scriptedWeb {
	t.Helper()
	for _, service := range []string{"ACADEMIC_SERVICE_URL", "ASSESSMENT_SERVICE_URL", "AUTH_SERVICE_URL", "FINANCE_SERVICE_URL", "GATEWAY_URL", "MEMBER_SERVICE_URL", "NOTIFICATION_SERVICE_URL", "TENANT_SERVICE_URL"} {
		t.Setenv(service, "http://127.0.0.1:1") // the cluster page probes services directly; keep the tests off the machine's own
	}
	w := &scriptedWeb{t: t, admin: sessionToken("SCHOOL_ADMIN", "school-1", "admin")}
	w.gw = &scriptedGateway{
		accepted: map[string]string{w.admin: "school-1"},
		schools:  map[string]map[string]any{"school-1": scriptedSchool("school-1"), "school-2": scriptedSchool("school-2")},
		refuse:   gatewayAnswer{status: http.StatusUnauthorized},
	}
	cfg := &config.Config{GatewayURL: "http://gateway.test"}
	gatewayClient := client.NewGatewayClientWithHTTP(cfg, &http.Client{Transport: &client.GatewayTransport{Base: w.gw}})
	w.app = fiber.New()
	w.app.Use(middleware.I18n(), middleware.ClientIP(), middleware.ValidateOrigin(), handler.GatewayNoticeMiddleware())
	handler.NewAuthHandler(cfg, gatewayClient).SetupRoutes(w.app)
	handler.NewDashboardHandler(cfg, gatewayClient).SetupRoutes(w.app)
	if _, body := w.get("/admin/settings", w.admin); !strings.Contains(body, "KEPTNAME-school-1") {
		t.Fatal("the accepted admin must see the school")
	}
	return w
}

func (w *scriptedWeb) send(method string, path string, token string, contentType string, body io.Reader, headers map[string]string) (*http.Response, string) {
	w.t.Helper()
	req := httptest.NewRequest(method, path, body)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Origin", "http://example.com")
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	if token != "" {
		req.AddCookie(&http.Cookie{Name: "access_token", Value: token})
	}
	resp, err := w.app.Test(req, 20000)
	if err != nil {
		w.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	page, _ := io.ReadAll(resp.Body)
	return resp, string(page)
}

func (w *scriptedWeb) get(path string, token string) (*http.Response, string) {
	w.t.Helper()
	return w.send(http.MethodGet, path, token, fiber.MIMEApplicationForm, nil, nil)
}

func (w *scriptedWeb) post(method string, path string, token string, form url.Values, headers map[string]string) (*http.Response, string) {
	w.t.Helper()
	return w.send(method, path, token, fiber.MIMEApplicationForm, strings.NewReader(form.Encode()), headers)
}

// validFormToken issues the one-time token the page for this form action would carry. user matches the
// session's own ID and name, so the form check passes and the request is sent on to the gateway.
func validFormToken(method string, path string) string {
	if method == http.MethodGet {
		return ""
	}
	form, resource := "", ""
	switch {
	case strings.HasPrefix(path, "/admin/fees"):
		form, resource = "fees", "admin"
	case path == "/admin/invoices/generate":
		form = "invoice.generate"
	case strings.HasSuffix(path, "/payments"):
		form, resource = "invoice.payment", "x1"
	case strings.HasPrefix(path, "/admin/invoices") && strings.HasSuffix(path, "/cancel"):
		form, resource = "invoice.cancel", "x1"
	case path == "/admin/exams":
		form = "exam.new"
	case path == "/admin/exams/x1":
		form, resource = "exam.edit", "x1"
	case strings.HasSuffix(path, "/remove"):
		form, resource = "exam.schedule.remove", "x1"
	case strings.HasSuffix(path, "/schedules"):
		form, resource = "exam.schedule", "x1"
	case strings.Contains(path, "/grading-scale"):
		form, resource = "exam.scale", "x1"
	case path == "/admin/payroll/runs":
		form = "payroll.run.new"
	case strings.HasSuffix(path, "/adjustments"):
		form, resource = "payroll.run.adjustment", "x1:x1"
	case strings.HasPrefix(path, "/admin/payroll/runs/"):
		form, resource = "payroll.run.action", "x1"
	case strings.HasPrefix(path, "/admin/payroll/salary"):
		form = "payroll.salary"
	case strings.HasPrefix(path, "/admin/onboarding"):
		form, resource = "onboarding.step.1", "school-1"
	default:
		return ""
	}
	return formtoken.Issue("user", form, resource)
}

func filledForm(method string, path string) url.Values {
	return url.Values{
		"form_token": {validFormToken(method, path)}, "section": {"profile"}, "step": {"1"}, "name": {"Changed"}, "school_name": {"Changed"},
		"email": {"a@example.test"}, "phone": {"012345678"}, "address": {"Street"}, "country": {"KH"}, "currency": {"USD"},
		"timezone": {"Asia/Phnom_Penh"}, "default_language": {"en"}, "primary_color": {"#112233"}, "accent_color": {"#445566"},
		"first_name": {"A"}, "last_name": {"B"}, "gender": {"MALE"}, "date_of_birth": {"2015-01-01"}, "admission_number": {"A1"},
		"class_id": {"c1"}, "section_id": {"s1"}, "academic_year_id": {"y1"}, "term_id": {"t1"}, "subject_id": {"s1"}, "exam_type": {"MIDTERM"},
		"start_date": {"2026-01-01"}, "end_date": {"2026-02-01"}, "exam_date": {"2026-01-05"}, "start_time": {"08:00"}, "end_time": {"09:00"}, "max_marks": {"100"},
		"fee_head_type": {"TUITION"}, "category": {"TUITION"}, "cycle": {"MONTHLY"}, "amount": {"10"}, "value": {"10"}, "type": {"PERCENTAGE"}, "applicable_fee_head_type": {"TUITION"},
		"fee_structure_id": {"f1"}, "issue_date": {"2026-01-01"}, "due_date": {"2026-02-01"}, "target": {"class"}, "mode": {"CASH"}, "reason": {"x"},
		"staff_id": {"s1"}, "base_salary": {"100"}, "effective_from": {"2026-01-01"}, "month": {"1"}, "year": {"2026"}, "period_label": {"Jan"}, "note": {"n"}, "notes": {"n"},
		"grading_scale_id": {"g1"}, "sign": {"+"}, "capacity": {"10"}, "code": {"C1"}, "employee_id": {"E1"}, "designation": {"T"}, "department": {"D"}, "grade_level": {"1"},
		"smtp_host": {"mail.example.test"}, "smtp_port": {"587"}, "smtp_from_email": {"a@example.test"}, "smtp_encryption": {"STARTTLS"},
		"subdomain": {"newschool"}, "admin_email": {"a@example.test"}, "admin_name": {"A"}, "status": {"SUSPENDED"}, "plan_id": {"p1"}, "enabled": {"true"}, "maintenance": {"true"},
	}
}

// schoolMarks are in the warm school's record or public lookup and in nothing the tests send.
var schoolMarks = []string{"KEPT", "keptsub", "keptdomain", "keptmail", "PUBLIC-", "OWNNAME", "#a1b2c3", "#c3b2a1"}

func isWrite(call gatewayCall) bool { return call.method != http.MethodGet }

func TestUnacceptedSession_SeesAndWritesNothingWhateverTheGatewayAnswers(t *testing.T) {
	answers := map[string]gatewayAnswer{
		"401":              {status: 401},
		"401 not JSON":     {status: 401, body: "<html>no</html>"},
		"403":              {status: 403, body: `{"success":false,"error":"forbidden"}`},
		"404":              {status: 404},
		"429":              {status: 429},
		"500":              {status: 500},
		"502":              {status: 502},
		"503":              {status: 503},
		"timeout":          {err: context.DeadlineExceeded},
		"connection error": {err: errors.New("connection refused")},
		"200 empty":        {status: 200},
		"200 malformed":    {status: 200, body: `{"success":true,"data":{"id":`},
		"200 refused":      {status: 200, body: `{"success":false}`},
		"200 refused+data": {status: 200, body: `{"success":false,"data":{"username":"user","tenant_id":"school-1"}}`},
		"200 null data":    {status: 200, body: `{"success":true,"data":null}`},
	}
	headers := map[string]map[string]string{"plain": nil, "htmx": {"HX-Request": "true"}, "json": {"Accept": "application/json"}}
	for name, answer := range answers {
		for kind, header := range headers {
			if kind != "plain" && answer.status != 401 && answer.status != 500 {
				continue // the request kind matters only to the two ways of answering: sign in, or the unavailable page
			}
			t.Run(name+" "+kind, func(t *testing.T) {
				w := newScriptedWeb(t)
				before, _ := json.Marshal(w.gw.schools)
				w.gw.with(func() { w.gw.refuse = answer })
				calls := protectedRoutes(w.app)
				calls = append(calls, routeCall{http.MethodGet, "/superadmin/cluster/stream?once=true"})
				for _, call := range calls {
					token := sessionToken(roleOf(call.path), "school-1", "other")
					resp, body := w.post(call.method, call.path, token, filledForm(call.method, call.path), header)
					for _, mark := range schoolMarks {
						if strings.Contains(body, mark) || strings.Contains(fmt.Sprint(resp.Header), mark) {
							t.Errorf("%s %s shows %q", call.method, call.path, mark)
						}
					}
					if answer.status == http.StatusUnauthorized {
						signIn := resp.StatusCode == http.StatusFound && resp.Header.Get("Location") == "/login" || kind == "htmx" && resp.Header.Get("HX-Redirect") == "/login"
						if !signIn || strings.Contains(body, "<") {
							t.Errorf("%s %s: refused session got status %d", call.method, call.path, resp.StatusCode)
						}
					} else if resp.StatusCode != http.StatusServiceUnavailable {
						t.Errorf("%s %s: unverified session got status %d, want 503", call.method, call.path, resp.StatusCode)
					} else if len(resp.Cookies()) > 0 {
						for _, cookie := range resp.Cookies() {
							if cookie.Name == "access_token" || cookie.Name == "refresh_token" {
								t.Errorf("%s %s: signed out or changed %s", call.method, call.path, cookie.Name)
							}
						}
					}
				}
				if after, _ := json.Marshal(w.gw.schools); !bytes.Equal(before, after) {
					t.Error("a school changed")
				}
				if reached := w.gw.callsWith(isWrite); len(reached) > 0 {
					t.Errorf("a session the gateway did not accept reached the gateway: %v", reached)
				}
				if _, body := w.get("/admin/settings", w.admin); !strings.Contains(body, "KEPTNAME-school-1") {
					t.Error("the accepted admin lost the school")
				}
			})
		}
	}
}

// The profile call fails but the form token is valid: a form token never stands in for the gateway accepting the session.
func TestUnacceptedSession_ValidFormTokenDoesNotHelp(t *testing.T) {
	for _, status := range []int{401, 403, 500, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			w := newScriptedWeb(t)
			w.gw.with(func() { w.gw.refuse = gatewayAnswer{status: status} })
			stranger := sessionToken("SCHOOL_ADMIN", "school-1", "other")
			form := filledForm(http.MethodPost, "/admin/invoices/x1/payments")
			_, body := w.post(http.MethodPost, "/admin/invoices/x1/payments", stranger, form, nil)
			for _, mark := range schoolMarks {
				if strings.Contains(body, mark) {
					t.Errorf("shows %q", mark)
				}
			}
			for _, call := range w.gw.callsWith(isWrite) {
				if call.status < 300 {
					t.Errorf("accepted %v", call)
				}
			}
			// The refused session's answer must not have used up a one-time token it never reached.
			if status == 401 && !formtoken.Consume("user", "invoice.payment", "x1", form.Get("form_token")) {
				t.Error("a refused session used up the form token")
			}
		})
	}
}

func TestAcceptedSession_RecordFollowsTheTokenNotTheCookieClaims(t *testing.T) {
	w := newScriptedWeb(t)
	other := sessionToken("SCHOOL_ADMIN", "school-1", "other-school") // says school-1, accepted for school-2
	w.gw.with(func() { w.gw.accepted[other] = "school-2" })
	for _, call := range protectedRoutes(w.app) {
		if call.method != http.MethodGet || roleOf(call.path) != "SCHOOL_ADMIN" {
			continue
		}
		_, body := w.get(call.path, other)
		for _, mark := range []string{"KEPTNAME-school-1", "keptmail-school-1", "KEPTLOGO-school-1", "OWNNAME school-1"} {
			if strings.Contains(body, mark) {
				t.Errorf("%s shows %q", call.path, mark)
			}
		}
	}
}

func TestProfileCall_SignOutDropsOnlyThatSession(t *testing.T) {
	w := newScriptedWeb(t)
	second := sessionToken("SCHOOL_ADMIN", "school-1", "second")
	w.gw.with(func() { w.gw.accepted[second] = "school-1" })
	w.get("/admin", second)
	// A sign-out naming someone else's user but not their token leaves them signed in.
	w.post(http.MethodPost, "/logout", sessionToken("SCHOOL_ADMIN", "school-1", "attacker"), nil, nil)
	w.post(http.MethodPost, "/logout", second, nil, nil)
	w.gw.with(func() { w.gw.calls = nil })
	w.get("/admin", w.admin)
	w.get("/admin", second)
	asked := w.gw.callsWith(func(c gatewayCall) bool { return c.path == "/api/v1/auth/me" })
	if len(asked) != 1 || asked[0].token != second {
		t.Errorf("profile asked again for %v, want only the signed-out session", asked)
	}
}

// Only a 401 for the record ends the kept profile; a missing permission or an outage does not.
func TestProfileCall_RecordRefusalEndsTheKeptProfileOnlyOn401(t *testing.T) {
	for status, wantSignIn := range map[int]bool{401: true, 403: false, 404: false, 500: false, 503: false} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			w := newScriptedWeb(t)
			w.gw.with(func() { delete(w.gw.accepted, w.admin); w.gw.refuse = gatewayAnswer{status: status} })
			if _, body := w.get("/admin/settings", w.admin); strings.Contains(body, "KEPT") {
				t.Error("the record is still shown")
			}
			resp, _ := w.get("/admin/settings", w.admin)
			if got := resp.Header.Get("Location") == "/login"; got != wantSignIn {
				t.Errorf("sent to sign in: %v, want %v", got, wantSignIn)
			}
		})
	}
}

// A browser in a 401 fault recovers by itself once the gateway does, with its refresh token.
func TestRequireAuth_RefusedSessionKeepsItsRefreshToken(t *testing.T) {
	w := newScriptedWeb(t)
	req := httptest.NewRequest(http.MethodGet, "/admin", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: sessionToken("SCHOOL_ADMIN", "school-1", "other")})
	req.AddCookie(&http.Cookie{Name: "refresh_token", Value: "works"})
	resp, err := w.app.Test(req, 20000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	cleared := false
	for _, cookie := range resp.Cookies() {
		if cookie.Name == "refresh_token" {
			t.Error("the refresh token was touched")
		}
		cleared = cleared || cookie.Name == "access_token" && cookie.Value == "" && cookie.Path == "/" && cookie.Expires.Before(time.Now())
	}
	if !cleared {
		t.Error("the access cookie stays, so /login would send the browser back")
	}
}

// The school a sign-in names must not change when the visitor's connection carries its next request.
func TestPostLogin_SendsItsOwnCopyOfTheSchool(t *testing.T) {
	sent := make(chan http.Header, 8)
	gateway := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/login" {
			sent <- r.Header
		}
		w.WriteHeader(http.StatusNotFound)
	})
	cfg := newTestConfig("http://gateway")
	cfg.Environment = "test"
	cfg.MockMode = true // the gateway call is answered in-process, so its header values are kept as they are
	// Without Immutable, so it is the handler's own copies that are tested.
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	handler.NewAuthHandler(cfg, client.NewGatewayClient(cfg, gateway)).SetupRoutes(app)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	defer func() { _ = app.Shutdown() }()
	visitor := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1}, Timeout: 10 * time.Second}
	defer visitor.CloseIdleConnections()
	for _, school := range []string{"alpha", "bravo", "gamma"} {
		resp, err := visitor.PostForm("http://"+ln.Addr().String()+"/login", url.Values{"tenant": {school}, "username": {"u"}, "password": {"p"}})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body) // read to the end, so the connection is used again
		_ = resp.Body.Close()
	}
	if len(sent) != 3 {
		t.Fatalf("%d sign-ins sent, want 3", len(sent))
	}
	if got := (<-sent).Get("X-Tenant-Subdomain"); got != "alpha" {
		t.Errorf("the first sign-in's school became %q", got)
	}
}

func TestPostRefresh_LimitedKeepsTheSession(t *testing.T) {
	gatewayServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer gatewayServer.Close()
	app := fiber.New()
	cfg := newTestConfig(gatewayServer.URL)
	handler.NewAuthHandler(cfg, client.NewGatewayClientWithHTTP(cfg, gatewayServer.Client())).SetupRoutes(app)
	req := httptest.NewRequest(http.MethodPost, "/api/auth/refresh", nil)
	req.AddCookie(&http.Cookie{Name: "refresh_token", Value: "refresh"})
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusUnauthorized || len(resp.Cookies()) != 0 {
		t.Errorf("%d, cookies %v, want 401 and no cookie changed", resp.StatusCode, resp.Cookies())
	}
}

func TestPostLogout_RevokesCookieOnlyAndSetsClearSiteData(t *testing.T) {
	var gotPath, gotToken string
	gatewayServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		var payload map[string]string
		_ = json.NewDecoder(r.Body).Decode(&payload)
		gotToken = payload["refresh_token"]
		w.WriteHeader(http.StatusNoContent)
	}))
	defer gatewayServer.Close()

	app := fiber.New()
	cfg := newTestConfig(gatewayServer.URL)
	handler.NewAuthHandler(cfg, client.NewGatewayClientWithHTTP(cfg, gatewayServer.Client())).SetupRoutes(app)

	req := httptest.NewRequest(http.MethodPost, "/logout?refresh_token=query-token-ignored", strings.NewReader(`{"refresh_token":"body-token-ignored"}`))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "access_token", Value: "at-123"})
	req.AddCookie(&http.Cookie{Name: "refresh_token", Value: "rt-from-cookie"})

	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Redirect") != "/login" {
		t.Fatalf("status=%d, HX-Redirect=%q, want 200 and /login", resp.StatusCode, resp.Header.Get("HX-Redirect"))
	}
	if got := resp.Header.Get("Clear-Site-Data"); got != `"cache", "storage"` {
		t.Fatalf("Clear-Site-Data = %q, want %q", got, `"cache", "storage"`)
	}
	if gotPath != "/api/v1/auth/logout" || gotToken != "rt-from-cookie" {
		t.Fatalf("gateway call = (%q, %q), want (/api/v1/auth/logout, rt-from-cookie)", gotPath, gotToken)
	}
	cleared := map[string]*http.Cookie{}
	for _, c := range resp.Cookies() {
		cleared[c.Name] = c
	}
	for _, name := range []string{"access_token", "refresh_token"} {
		c, ok := cleared[name]
		if !ok || c.Value != "" || !c.Expires.Before(time.Now()) {
			t.Errorf("cookie %q not cleared: %+v", name, c)
		}
	}
}

func TestPostLogout_RevokeFailureStillSignsOutAndLogsWithoutToken(t *testing.T) {
	const secretRefresh = "rt-secret-must-not-appear-in-logs"
	gatewayServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer gatewayServer.Close()

	var logBuf bytes.Buffer
	origWriter := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origWriter) })

	app := fiber.New()
	cfg := newTestConfig(gatewayServer.URL)
	handler.NewAuthHandler(cfg, client.NewGatewayClientWithHTTP(cfg, gatewayServer.Client())).SetupRoutes(app)

	req := httptest.NewRequest(http.MethodPost, "/logout", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: "at-123"})
	req.AddCookie(&http.Cookie{Name: "refresh_token", Value: secretRefresh})

	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Redirect") != "/login" {
		t.Fatalf("status=%d, HX-Redirect=%q, want 200 and /login", resp.StatusCode, resp.Header.Get("HX-Redirect"))
	}
	if got := resp.Header.Get("Clear-Site-Data"); got != `"cache", "storage"` {
		t.Fatalf("Clear-Site-Data = %q, want %q", got, `"cache", "storage"`)
	}
	cleared := map[string]*http.Cookie{}
	for _, c := range resp.Cookies() {
		cleared[c.Name] = c
	}
	for _, name := range []string{"access_token", "refresh_token"} {
		c, ok := cleared[name]
		if !ok || c.Value != "" || !c.Expires.Before(time.Now()) {
			t.Errorf("cookie %q not cleared: %+v", name, c)
		}
	}

	logged := logBuf.String()
	if !strings.Contains(logged, "logout revoke failed") {
		t.Errorf("expected revoke failure in log, got %q", logged)
	}
	if strings.Contains(logged, secretRefresh) {
		t.Errorf("log leaked refresh token: %q", logged)
	}
}

func TestPostRefresh_PerRoleCookieMaxAge(t *testing.T) {
	t.Parallel()
	const daySeconds = 24 * 60 * 60
	tests := []struct {
		name             string
		role             string
		sessionExpiresIn int64
		wantMaxAge       int
	}{
		{name: "parent gets 30d rolling Max-Age", role: "PARENT", sessionExpiresIn: 90 * daySeconds, wantMaxAge: 30 * daySeconds},
		{name: "student gets 30d rolling Max-Age", role: "STUDENT", sessionExpiresIn: 90 * daySeconds, wantMaxAge: 30 * daySeconds},
		{name: "parent day 89 capped to 1d", role: "PARENT", sessionExpiresIn: daySeconds, wantMaxAge: daySeconds},
		{name: "teacher gets 7d rolling Max-Age", role: "TEACHER", sessionExpiresIn: 30 * daySeconds, wantMaxAge: 7 * daySeconds},
		{name: "teacher day 29 capped to 1d", role: "TEACHER", sessionExpiresIn: daySeconds, wantMaxAge: daySeconds},
		{name: "school admin unchanged 7d", role: "SCHOOL_ADMIN", sessionExpiresIn: 0, wantMaxAge: 7 * daySeconds},
		{name: "super admin unchanged 7d", role: "SUPER_ADMIN", sessionExpiresIn: 0, wantMaxAge: 7 * daySeconds},
		{name: "shorter tenant timeout wins", role: "PARENT", sessionExpiresIn: 1800, wantMaxAge: 1800},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gatewayServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(domain.AuthResponse{
					Success: true,
					Data: &domain.AuthData{
						AccessToken:      "refreshed-access",
						RefreshToken:     "refreshed-refresh",
						ExpiresIn:        900,
						User:             domain.UserAccount{Role: tt.role},
						SessionExpiresIn: tt.sessionExpiresIn,
					},
				})
			}))
			defer gatewayServer.Close()

			app := fiber.New()
			cfg := newTestConfig(gatewayServer.URL)
			gc := client.NewGatewayClientWithHTTP(cfg, gatewayServer.Client())
			handler.NewAuthHandler(cfg, gc).SetupRoutes(app)

			req := httptest.NewRequest(http.MethodPost, "/api/auth/refresh", nil)
			req.AddCookie(&http.Cookie{Name: "refresh_token", Value: "valid-refresh"})

			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			defer resp.Body.Close()

			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			for _, c := range resp.Cookies() {
				if c.Name == "refresh_token" {
					if c.MaxAge != tt.wantMaxAge {
						t.Errorf("refresh_token MaxAge = %d, want %d", c.MaxAge, tt.wantMaxAge)
					}
					return
				}
			}
			t.Fatal("missing refresh_token cookie")
		})
	}
}

func TestPostLogout_DeletesThisDevicesPushSubscriptionFirst(t *testing.T) {
	const endpoint = "https://fcm.googleapis.com/fcm/send/device-1"
	tests := []struct {
		name       string
		form       string
		wantDelete bool
	}{
		{name: "device subscribed", form: "push_endpoint=" + url.QueryEscape(endpoint), wantDelete: true},
		{name: "no subscription on this device", form: ""},
		{name: "endpoint that is not https", form: "push_endpoint=" + url.QueryEscape("http://fcm.googleapis.com/x")},
		{name: "endpoint too long", form: "push_endpoint=" + url.QueryEscape("https://fcm.googleapis.com/"+strings.Repeat("a", 1024))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var mu sync.Mutex
			var order []string
			var deleted map[string]string
			var deleteAuth string
			gatewayServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				order = append(order, r.Method+" "+r.URL.Path)
				if r.URL.Path == "/api/v1/notification/push/subscriptions" {
					_ = json.NewDecoder(r.Body).Decode(&deleted)
					deleteAuth = r.Header.Get("Authorization")
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer gatewayServer.Close()

			app := fiber.New()
			cfg := newTestConfig(gatewayServer.URL)
			handler.NewAuthHandler(cfg, client.NewGatewayClientWithHTTP(cfg, gatewayServer.Client())).SetupRoutes(app)

			req := httptest.NewRequest(http.MethodPost, "/logout", strings.NewReader(tt.form))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.AddCookie(&http.Cookie{Name: "access_token", Value: "at-123"})
			req.AddCookie(&http.Cookie{Name: "refresh_token", Value: "rt-1"})
			resp, err := app.Test(req, 5000)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Redirect") != "/login" || resp.Header.Get("Clear-Site-Data") == "" {
				t.Fatalf("logout did not complete: %d %q", resp.StatusCode, resp.Header.Get("HX-Redirect"))
			}

			mu.Lock()
			defer mu.Unlock()
			if !tt.wantDelete {
				for _, call := range order {
					if strings.Contains(call, "/notification/") {
						t.Errorf("unexpected push call %q", call)
					}
				}
				return
			}
			want := []string{"DELETE /api/v1/notification/push/subscriptions", "POST /api/v1/auth/logout"}
			if strings.Join(order, ",") != strings.Join(want, ",") {
				t.Fatalf("gateway calls = %v, want %v (subscription deleted before the revoke)", order, want)
			}
			if deleted["endpoint"] != endpoint || deleteAuth != "Bearer at-123" {
				t.Errorf("delete body = %v, auth = %q", deleted, deleteAuth)
			}
		})
	}
}

func TestPostLogout_PushDeleteFailureStillSignsOutAndLogsNoEndpoint(t *testing.T) {
	const endpoint = "https://fcm.googleapis.com/fcm/send/secret-capability-url"
	gatewayServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/notification/push/subscriptions" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer gatewayServer.Close()

	var logBuf bytes.Buffer
	origWriter := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origWriter) })

	app := fiber.New()
	cfg := newTestConfig(gatewayServer.URL)
	handler.NewAuthHandler(cfg, client.NewGatewayClientWithHTTP(cfg, gatewayServer.Client())).SetupRoutes(app)

	req := httptest.NewRequest(http.MethodPost, "/logout", strings.NewReader("push_endpoint="+url.QueryEscape(endpoint)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "access_token", Value: "at-123"})
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Redirect") != "/login" {
		t.Fatalf("status=%d, HX-Redirect=%q, want 200 and /login", resp.StatusCode, resp.Header.Get("HX-Redirect"))
	}
	logged := logBuf.String()
	if !strings.Contains(logged, "push subscription failed") {
		t.Errorf("expected the failure in the log, got %q", logged)
	}
	if strings.Contains(logged, "secret-capability-url") {
		t.Errorf("log leaked the push endpoint: %q", logged)
	}
}

// The school lookup of the sign-in page sends only a logo the browser can load before sign-in; for
// anything else it sends none, so the page shows its default logo.
func TestGetTenantLookup_SendsOnlyALogoThePageCanLoad(t *testing.T) {
	tests := []struct {
		name string
		logo string
		want string
	}{
		{"public asset", "/api/v1/assets/public/t-123/branding/logo.png", "/api/v1/assets/public/t-123/branding/logo.png"},
		{"placeholder from school creation", "/branding/greenwood-logo.png", ""},
		{"private asset", "/api/v1/assets/private/t-123/branding/logo.png", ""},
		{"outside url", "https://cdn.example.com/logo.png", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gatewayServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(domain.TenantLookupResponse{Data: &domain.TenantData{
					TenantID: "t-123", Subdomain: "greenwood", SchoolName: "Greenwood High", Status: "ACTIVE", LogoURL: tt.logo,
				}})
			}))
			defer gatewayServer.Close()
			app := fiber.New()
			handler.NewAuthHandlerWithClient(newTestConfig(gatewayServer.URL), gatewayServer.Client()).SetupRoutes(app)

			// Twice: the second answer comes from the client's cache, which the first must not change.
			for range 2 {
				resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/lookup?subdomain=greenwood", nil))
				if err != nil {
					t.Fatal(err)
				}
				var lookup domain.TenantLookupResponse
				if err := json.NewDecoder(resp.Body).Decode(&lookup); err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if lookup.Data == nil || lookup.Data.LogoURL != tt.want || lookup.Data.SchoolName != "Greenwood High" {
					t.Fatalf("lookup = %+v, want logo %q", lookup.Data, tt.want)
				}
			}
		})
	}
}
