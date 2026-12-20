package handler_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/tenant/handler"
	"github.com/ratanachh/skool-management/internal/tenant/infrastructure"
	"github.com/ratanachh/skool-management/internal/tenant/service"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// TestSchoolCurrency_WithTestcontainers runs GET /tenants/me/currency against PostgreSQL with the
// tenant migrations applied: the value an admin saves through PATCH /tenants/me is what portal roles
// read, a school with no currency reads USD, and a caller only ever sees their own school's value.
func TestSchoolCurrency_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	repo, err := infrastructure.NewPostgresTenantRepository(ctx, pool)
	if err != nil {
		t.Fatalf("NewPostgresTenantRepository: %v", err)
	}
	svc := service.NewTenantService(repo, repo, outbox.NewStore())
	schoolA, err := svc.RegisterTenant(ctx, service.RegisterTenantDTO{SchoolName: "Currency A", Subdomain: "currency-a", AdminEmail: "a@currency.edu"})
	if err != nil {
		t.Fatalf("RegisterTenant(A): %v", err)
	}
	schoolB, err := svc.RegisterTenant(ctx, service.RegisterTenantDTO{SchoolName: "Currency B", Subdomain: "currency-b", AdminEmail: "b@currency.edu"})
	if err != nil {
		t.Fatalf("RegisterTenant(B): %v", err)
	}

	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("tenant_id", c.Get("X-Test-Tenant"))
		c.Locals("user_id", "usr-1")
		c.Locals("user_role", c.Get("X-Test-Role"))
		return c.Next()
	})
	handler.NewTenantHandler(svc).RegisterRoutes(app.Group("/api/v1"))

	call := func(t *testing.T, method string, path string, role string, tenantID string, body string) (int, []byte) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-Role", role)
		req.Header.Set("X-Test-Tenant", tenantID)
		resp, err := app.Test(req, -1)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, raw
	}
	readSettings := func(t *testing.T, role string, tenantID string) map[string]string {
		t.Helper()
		status, raw := call(t, "GET", "/api/v1/tenants/me/currency", role, tenantID, "")
		if status != 200 {
			t.Fatalf("GET currency as %s of %s: status %d (%s)", role, tenantID, status, raw)
		}
		var env struct {
			Data map[string]string `json:"data"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		if len(env.Data) != 2 {
			t.Fatalf("data = %v, want only currency and timezone", env.Data)
		}
		return env.Data
	}
	readCurrency := func(t *testing.T, role string, tenantID string) string {
		t.Helper()
		return readSettings(t, role, tenantID)["currency"]
	}

	// School A's admin sets KHR through PATCH /tenants/me; school B sets THB so the two differ.
	for _, set := range []struct{ school, currency string }{{schoolA.ID, "KHR"}, {schoolB.ID, "THB"}} {
		if status, raw := call(t, "PATCH", "/api/v1/tenants/me", "SCHOOL_ADMIN", set.school, `{"currency":"`+set.currency+`"}`); status != 200 {
			t.Fatalf("PATCH /tenants/me (%s): status %d (%s)", set.currency, status, raw)
		}
	}

	t.Run("portal roles read their school's saved value", func(t *testing.T) {
		for _, role := range []string{"PARENT", "STUDENT", "TEACHER", "SCHOOL_ADMIN"} {
			if got := readCurrency(t, role, schoolA.ID); got != "KHR" {
				t.Errorf("%s of A read %q, want KHR", role, got)
			}
		}
	})

	t.Run("school B reads B, never A", func(t *testing.T) {
		for _, role := range []string{"PARENT", "STUDENT", "TEACHER"} {
			if got := readCurrency(t, role, schoolB.ID); got != "THB" {
				t.Errorf("%s of B read %q, want THB (B's own value, not A's KHR)", role, got)
			}
		}
	})

	t.Run("super admin is forbidden", func(t *testing.T) {
		if status, raw := call(t, "GET", "/api/v1/tenants/me/currency", "SUPER_ADMIN", schoolA.ID, ""); status != 403 {
			t.Errorf("super admin: status %d, want 403 (%s)", status, raw)
		}
	})

	t.Run("a school with no currency reads USD", func(t *testing.T) {
		if _, err := pool.Exec(ctx, `DELETE FROM platform_settings WHERE tenant_id = $1 AND section = 'regional' AND field_name = 'currency'`, schoolB.ID); err != nil {
			t.Fatalf("clear B's currency: %v", err)
		}
		if got := readCurrency(t, "PARENT", schoolB.ID); got != "USD" {
			t.Errorf("unset currency read %q, want USD", got)
		}
		if got := readCurrency(t, "PARENT", schoolA.ID); got != "KHR" {
			t.Errorf("clearing B changed A: read %q, want KHR", got)
		}
	})

	t.Run("a school that never saved a zone reads empty, one that saved UTC reads UTC", func(t *testing.T) {
		var rows int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM platform_settings WHERE tenant_id = $1 AND section = 'regional' AND field_name = 'timezone'`, schoolA.ID).Scan(&rows); err != nil {
			t.Fatalf("count A's timezone rows: %v", err)
		}
		if rows != 0 {
			t.Fatalf("a new school has %d timezone rows, want 0", rows)
		}
		if got := readSettings(t, "PARENT", schoolA.ID)["timezone"]; got != "" {
			t.Errorf("never-saved zone read %q, want empty (not the UTC default)", got)
		}
		if status, raw := call(t, "PATCH", "/api/v1/tenants/me", "SCHOOL_ADMIN", schoolB.ID, `{"timezone":"UTC"}`); status != 200 {
			t.Fatalf("PATCH /tenants/me (UTC): status %d (%s)", status, raw)
		}
		if got := readSettings(t, "PARENT", schoolB.ID)["timezone"]; got != "UTC" {
			t.Errorf("saved UTC read %q, want UTC", got)
		}
		if got := readSettings(t, "PARENT", schoolA.ID)["timezone"]; got != "" {
			t.Errorf("saving B's zone changed A: read %q, want empty", got)
		}
	})

	t.Run("unknown school is not found", func(t *testing.T) {
		if status, raw := call(t, "GET", "/api/v1/tenants/me/currency", "PARENT", "00000000-0000-0000-0000-000000000000", ""); status != 404 {
			t.Errorf("unknown school: status %d, want 404 (%s)", status, raw)
		}
	})
}
