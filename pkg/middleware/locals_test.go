package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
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
