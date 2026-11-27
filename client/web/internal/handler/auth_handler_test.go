package handler_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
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
	// Under INC1-01 / AC3, non-GET requests must never fall back to mock data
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
// RequireAuth render the shell, but every backend call gets 401 and no backend data is rendered (C-11).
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
			req.AddCookie(&http.Cookie{Name: "access_token", Value: unsignedJWT(tc.role, "forged-user")})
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
// SameSite=Lax on access_token and refresh_token, and that PostLogout clears them (C-11).
func TestPostLogin_SessionCookieFlagsAndLogoutClears(t *testing.T) {
	gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/auth/login" {
			_ = json.NewEncoder(w).Encode(domain.AuthResponse{
				Success: true,
				Data: &domain.AuthData{
					AccessToken:  unsignedJWT("PARENT", "u-1"),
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
// Origin is another school subdomain (C-15).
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
