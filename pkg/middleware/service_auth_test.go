package middleware_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

func localOrEmpty(c *fiber.Ctx, key string) string {
	value, _ := c.Locals(key).(string)
	return value
}

func TestRequireServiceToken(t *testing.T) {
	app := fiber.New()
	// What UserIdentityMiddleware would have set for a request that also carried user headers.
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("user_id", "kc-mallory")
		c.Locals("user_role", "SCHOOL_ADMIN")
		c.Locals(middleware.LocalUserRoles, []string{"SCHOOL_ADMIN"})
		c.Locals(middleware.LocalCustomPermissions, []string{"finance.invoicing"})
		c.Locals("tenant_id", c.Get("X-Tenant-ID"))
		return c.Next()
	})
	app.Get("/internal/x", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("member-service", "assessment-service")), func(c *fiber.Ctx) error {
		return c.JSON(map[string]string{
			"user_id":     middleware.UserID(c),
			"user_role":   string(middleware.UserRole(c)),
			"tenant_id":   middleware.TenantID(c),
			"caller":      localOrEmpty(c, middleware.LocalServiceCaller),
			"roles":       fmt.Sprint(c.Locals(middleware.LocalUserRoles)),
			"permissions": fmt.Sprint(len(middleware.CustomPermissions(c))),
		})
	})

	token, err := servicetokentest.ServiceSigner("assessment-service").Sign("member-service", "tenant-a")
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name       string
		headers    map[string]string
		wantStatus int
		want       map[string]string
	}{
		{name: "missing token", headers: map[string]string{"X-Tenant-ID": "tenant-a"}, wantStatus: 401},
		{name: "token in Authorization is ignored", headers: map[string]string{"Authorization": "Bearer " + token}, wantStatus: 401},
		{
			name:       "valid token sets the tenant and caller and clears the user",
			headers:    map[string]string{servicetoken.Header: token, "X-Tenant-ID": "tenant-b"},
			wantStatus: 200,
			want: map[string]string{
				"user_id": "", "user_role": "", "tenant_id": "tenant-a", "caller": "assessment-service",
				"roles": "<nil>", "permissions": "0",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/internal/x", nil)
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d (%s), want %d", resp.StatusCode, raw, tt.wantStatus)
			}
			if tt.want == nil {
				return
			}
			var got map[string]string
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			for k, v := range tt.want {
				if got[k] != v {
					t.Errorf("%s = %q, want %q", k, got[k], v)
				}
			}
		})
	}
}
