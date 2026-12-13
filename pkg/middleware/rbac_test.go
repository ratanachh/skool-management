package middleware_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

const mockSigningSecret = "mock-secret-signing-key-123456789012"

// hmacVerifier is a test TokenVerifier that genuinely checks signatures, using a shared HMAC
// secret in place of Zitadel's RSA keys.
type hmacVerifier struct{}

func (hmacVerifier) Verify(_ context.Context, tokenString string) (*iamclaims.TokenClaims, error) {
	claims := &iamclaims.TokenClaims{}
	raw := tokenString
	if len(raw) > 7 && raw[:7] == "Bearer " {
		raw = raw[7:]
	}
	_, err := jwt.ParseWithClaims(raw, claims, func(*jwt.Token) (any, error) {
		return []byte(mockSigningSecret), nil
	}, jwt.WithValidMethods([]string{"HS256"}))
	if err != nil {
		return nil, err
	}
	if claims.UserID == "" {
		return nil, errors.New("missing subject")
	}
	return claims, nil
}

// newRBACApp mounts routes behind UserIdentityMiddleware, the way every service runs them.
func newRBACApp() *fiber.App {
	app := fiber.New()
	app.Use(middleware.UserIdentityMiddleware(hmacVerifier{}, nil))
	return app
}

// forgedBearerToken is well formed and claims SUPER_ADMIN, but isn't signed with the real secret.
func forgedBearerToken() string {
	claims := iamclaims.TokenClaims{UserID: "kc-mallory", Roles: []string{string(rbac.RoleSuperAdmin)}}
	tokenString, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte("attacker-chosen-secret-0123456789"))
	return "Bearer " + tokenString
}

// generateMockBearerToken creates a validly signed JWT token with role claims for middleware testing
func generateMockBearerToken(role rbac.Role, username string) string {
	claims := iamclaims.TokenClaims{
		UserID:          "kc-" + username,
		Username:        username,
		Email:           username + "@greenwood.edu",
		TenantID:        "tenant-greenwood-uuid-001",
		TenantSubdomain: "greenwood",
		Roles:           []string{string(role)},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	tokenString, _ := token.SignedString([]byte(mockSigningSecret))
	return "Bearer " + tokenString
}

func TestRequireRole_UnhappyAndHappyFlows(t *testing.T) {
	app := newRBACApp()

	// Protected endpoint: Super Admin only
	app.Post("/super-admin/tenants", middleware.RequireRole(rbac.RoleSuperAdmin), func(c *fiber.Ctx) error {
		return c.SendStatus(fiber.StatusOK)
	})

	tests := []struct {
		name           string
		authHeader     string
		headers        map[string]string
		expectedStatus int
	}{
		{
			name:           "unhappy - missing authorization header",
			authHeader:     "",
			expectedStatus: http.StatusUnauthorized, // 401
		},
		{
			name:           "unhappy - student attempting super admin action",
			authHeader:     generateMockBearerToken(rbac.RoleStudent, "alex.student"),
			expectedStatus: http.StatusForbidden, // 403
		},
		{
			name:           "unhappy - teacher attempting super admin action",
			authHeader:     generateMockBearerToken(rbac.RoleTeacher, "sarah.teacher"),
			expectedStatus: http.StatusForbidden, // 403
		},
		{
			name:           "unhappy - school admin attempting super admin action",
			authHeader:     generateMockBearerToken(rbac.RoleSchoolAdmin, "greenwood.admin"),
			expectedStatus: http.StatusForbidden, // 403
		},
		{
			name:           "happy - super admin permitted",
			authHeader:     generateMockBearerToken(rbac.RoleSuperAdmin, "superadmin"),
			expectedStatus: http.StatusOK, // 200
		},
		{
			name:           "unhappy - forged super admin token rejected",
			authHeader:     forgedBearerToken(),
			expectedStatus: http.StatusUnauthorized,
		},
		{
			name:           "unhappy - super admin claimed in headers without a token",
			headers:        map[string]string{"X-User-ID": "kc-mallory", "X-User-Role": string(rbac.RoleSuperAdmin)},
			expectedStatus: http.StatusUnauthorized,
		},
		{
			name:           "unhappy - role header can't raise a student's role",
			authHeader:     generateMockBearerToken(rbac.RoleStudent, "alex.student"),
			headers:        map[string]string{"X-User-ID": "kc-alex.student", "X-User-Role": string(rbac.RoleSuperAdmin)},
			expectedStatus: http.StatusForbidden,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/super-admin/tenants", nil)
			if tt.authHeader != "" {
				req.Header.Set("Authorization", tt.authHeader)
			}
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("Failed to execute request: %v", err)
			}
			if resp.StatusCode != tt.expectedStatus {
				t.Errorf("Expected status code %d, got %d", tt.expectedStatus, resp.StatusCode)
			}
		})
	}
}

func TestRequirePermission_UnhappyAndHappyFlows(t *testing.T) {
	app := newRBACApp()

	// Protected endpoint: requires PermMemberWrite (User Provisioning)
	app.Post("/users/provision", middleware.RequirePermission(rbac.PermMemberWrite), func(c *fiber.Ctx) error {
		return c.SendStatus(fiber.StatusCreated)
	})

	// Protected endpoint: requires PermGradesWrite
	app.Post("/academics/grades", middleware.RequirePermission(rbac.PermGradesWrite), func(c *fiber.Ctx) error {
		return c.SendStatus(fiber.StatusOK)
	})

	tests := []struct {
		name           string
		endpoint       string
		authHeader     string
		expectedStatus int
	}{
		{
			name:           "unhappy - missing auth header on grades write",
			endpoint:       "/academics/grades",
			authHeader:     "",
			expectedStatus: http.StatusUnauthorized, // 401
		},
		{
			name:           "unhappy - student attempting to provision users",
			endpoint:       "/users/provision",
			authHeader:     generateMockBearerToken(rbac.RoleStudent, "alex.student"),
			expectedStatus: http.StatusForbidden, // 403
		},
		{
			name:           "unhappy - teacher attempting to provision users",
			endpoint:       "/users/provision",
			authHeader:     generateMockBearerToken(rbac.RoleTeacher, "sarah.teacher"),
			expectedStatus: http.StatusForbidden, // 403
		},
		{
			name:           "unhappy - student attempting to submit grades",
			endpoint:       "/academics/grades",
			authHeader:     generateMockBearerToken(rbac.RoleStudent, "alex.student"),
			expectedStatus: http.StatusForbidden, // 403
		},
		{
			name:           "happy - teacher permitted to submit grades",
			endpoint:       "/academics/grades",
			authHeader:     generateMockBearerToken(rbac.RoleTeacher, "sarah.teacher"),
			expectedStatus: http.StatusOK, // 200
		},
		{
			name:           "happy - school admin permitted to provision users",
			endpoint:       "/users/provision",
			authHeader:     generateMockBearerToken(rbac.RoleSchoolAdmin, "greenwood.admin"),
			expectedStatus: http.StatusCreated, // 201
		},
		{
			name:           "happy - super admin bypasses all permission gates",
			endpoint:       "/users/provision",
			authHeader:     generateMockBearerToken(rbac.RoleSuperAdmin, "superadmin"),
			expectedStatus: http.StatusCreated, // 201
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tt.endpoint, nil)
			if tt.authHeader != "" {
				req.Header.Set("Authorization", tt.authHeader)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("Failed to execute request: %v", err)
			}
			if resp.StatusCode != tt.expectedStatus {
				t.Errorf("Expected status code %d, got %d", tt.expectedStatus, resp.StatusCode)
			}
		})
	}
}

func TestPublicRoutesBypass_UnhappyAndHappyFlows(t *testing.T) {
	tests := []struct {
		path     string
		isPublic bool
	}{
		{"/api/v1/auth/login", true},
		{"/api/v1/auth/logout", true},
		{"/api/v1/auth/refresh", true},
		{"/api/v1/auth/forgot-password", true},
		{"/api/v1/auth/reset-password", true},
		{"/api/v1/auth/login-hint", true},
		{"/api/v1/auth/me/password", false},
		{"/api/v1/tenants/public/greenwood", true},
		{"/api/v1/tenants/public/lookup", true},
		{"/health", true},
		{"/api/v1/health", true},
		{"/api/v1/ready", true},
		{"/docs", true},
		{"/openapi.json", true},
		{"/api/v1/auth/me", false},
		{"/api/v1/auth/users", false},
		{"/api/v1/tenants", false},
		{"/api/v1/tenants/tenant-123", false},
		{"/api/v1/tenants/publicity", false},
		{"/api/v1/auth/login-history", false},
		{"/api/v1/healthz", false},
	}

	for _, tt := range tests {
		if got := middleware.IsPublicRoute(tt.path); got != tt.isPublic {
			t.Errorf("IsPublicRoute(%q) = %v; expected %v", tt.path, got, tt.isPublic)
		}
	}
}

func TestRequireTenant(t *testing.T) {
	tests := []struct {
		name   string
		path   string
		tenant string
		want   int
	}{
		{name: "request with a tenant passes", path: "/api/v1/students", tenant: "tenant-a", want: http.StatusOK},
		{name: "request without a tenant is rejected", path: "/api/v1/students", want: http.StatusForbidden},
		{name: "public route without a tenant passes", path: "/api/v1/tenants/public", want: http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := fiber.New()
			app.Use(func(c *fiber.Ctx) error {
				if tt.tenant != "" {
					c.Locals("tenant_id", tt.tenant)
				}
				return c.Next()
			})
			app.Use(middleware.RequireTenant())
			app.Get(tt.path, func(c *fiber.Ctx) error { return c.SendStatus(http.StatusOK) })

			resp, err := app.Test(httptest.NewRequest(http.MethodGet, tt.path, nil))
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			if resp.StatusCode != tt.want {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.want)
			}
		})
	}
}

func TestHasPermission(t *testing.T) {
	tests := []struct {
		name       string
		role       string
		custom     []string
		permission string
		want       bool
	}{
		{name: "from the role", role: "TEACHER", permission: rbac.PermGradesWrite, want: true},
		{name: "not held", role: "TEACHER", permission: rbac.PermAuditRead},
		{name: "from a custom grant", role: "TEACHER", custom: []string{rbac.PermAuditRead}, permission: rbac.PermAuditRead, want: true},
		{name: "super admin holds everything", role: "SUPER_ADMIN", permission: "anything:at-all", want: true},
		{name: "no role", permission: rbac.PermGradesRead},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := fiber.New()
			var got bool
			app.Get("/", func(c *fiber.Ctx) error {
				c.Locals("user_role", tt.role)
				c.Locals("custom_permissions", tt.custom)
				got = middleware.HasPermission(c, tt.permission)
				return nil
			})
			resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/", nil))
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if got != tt.want {
				t.Errorf("HasPermission = %v, want %v", got, tt.want)
			}
		})
	}
}
