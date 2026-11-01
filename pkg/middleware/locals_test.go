package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
)

func TestLocalAccessors(t *testing.T) {
	tests := []struct {
		name   string
		set    func(c *fiber.Ctx)
		user   string
		role   rbac.Role
		email  string
		uName  string
		tenant string
		sub    string
		perms  []string
	}{
		{name: "nothing set reads as empty"},
		{
			name: "values set under the exported keys",
			set: func(c *fiber.Ctx) {
				c.Locals(middleware.LocalUserID, "u1")
				c.Locals(middleware.LocalUserRole, "TEACHER")
				c.Locals(middleware.LocalUserEmail, "a@b.c")
				c.Locals(middleware.LocalUserName, "Ann")
				c.Locals(middleware.LocalTenantID, "t1")
				c.Locals(middleware.LocalTenantSubdomain, "green")
				c.Locals(middleware.LocalCustomPermissions, []string{"audit:read"})
			},
			user: "u1", role: rbac.RoleTeacher, email: "a@b.c", uName: "Ann", tenant: "t1", sub: "green", perms: []string{"audit:read"},
		},
		{
			name: "a value of the wrong type reads as empty",
			set: func(c *fiber.Ctx) {
				c.Locals(middleware.LocalTenantID, 42)
				c.Locals(middleware.LocalCustomPermissions, "audit:read")
			},
		},
		{
			name: "an explicitly cleared value reads as empty",
			set:  func(c *fiber.Ctx) { c.Locals(middleware.LocalTenantID, nil) },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := fiber.New()
			app.Get("/", func(c *fiber.Ctx) error {
				if tt.set != nil {
					tt.set(c)
				}
				if middleware.UserID(c) != tt.user || middleware.UserRole(c) != tt.role || middleware.UserEmail(c) != tt.email ||
					middleware.UserName(c) != tt.uName || middleware.TenantID(c) != tt.tenant || middleware.TenantSubdomain(c) != tt.sub ||
					!slices.Equal(middleware.CustomPermissions(c), tt.perms) {
					t.Errorf("accessors = %q %q %q %q %q %q %v", middleware.UserID(c), middleware.UserRole(c), middleware.UserEmail(c),
						middleware.UserName(c), middleware.TenantID(c), middleware.TenantSubdomain(c), middleware.CustomPermissions(c))
				}
				return nil
			})
			resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/", nil))
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
		})
	}
}

func TestClientIP(t *testing.T) {
	gateway := servicetoken.NewSigner(identityTestSecret, servicetoken.GatewaySubject)
	sign := func(t *testing.T, id servicetoken.Identity) string {
		t.Helper()
		token, err := gateway.SignIdentity("member-service", id)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	tests := []struct {
		name    string
		headers func(t *testing.T) map[string]string
		want    string
	}{
		{
			name: "the gateway's assertion wins",
			headers: func(t *testing.T) map[string]string {
				return map[string]string{servicetoken.GatewayHeader: sign(t, servicetoken.Identity{ClientIP: "203.0.113.7"})}
			},
			want: "203.0.113.7",
		},
		{
			name: "a header can't claim one",
			headers: func(*testing.T) map[string]string {
				return map[string]string{"X-Forwarded-For": "198.51.100.1", "X-Client-IP": "198.51.100.1"}
			},
			want: "0.0.0.0",
		},
		{
			name: "a forged assertion is ignored on a public route",
			headers: func(t *testing.T) map[string]string {
				forged, err := servicetoken.NewSigner(identityTestSecret, "finance-service").SignIdentity("member-service", servicetoken.Identity{ClientIP: "198.51.100.1"})
				if err != nil {
					t.Fatal(err)
				}
				return map[string]string{servicetoken.GatewayHeader: forged}
			},
			want: "0.0.0.0",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := fiber.New()
			app.Use(middleware.UserIdentityMiddleware(hmacVerifier{}, servicetoken.NewVerifier(identityTestSecret, "member-service")))
			var got string
			app.Get("/api/v1/auth/login", func(c *fiber.Ctx) error {
				got = middleware.ClientIP(c)
				return nil
			})
			req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/login", nil)
			for k, v := range tt.headers(t) {
				req.Header.Set(k, v)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if got != tt.want {
				t.Errorf("ClientIP = %q, want %q", got, tt.want)
			}
		})
	}
}
