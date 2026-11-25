package handler_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/internal/tenant/handler"
	"github.com/ratanachh/skool-management/internal/tenant/infrastructure"
	"github.com/ratanachh/skool-management/internal/tenant/service"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestMain(m *testing.M) { testutil.Main(m) }

func sec30TenantApp(svc *service.TenantService) *fiber.App {
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		if v := c.Get("X-Test-Tenant"); v != "" {
			c.Locals(middleware.LocalTenantID, v)
		}
		if v := c.Get("X-Test-User"); v != "" {
			c.Locals(middleware.LocalUserID, v)
		}
		if v := c.Get("X-Test-Role"); v != "" {
			c.Locals(middleware.LocalUserRole, v)
		}
		return c.Next()
	})
	handler.NewTenantHandler(svc).RegisterRoutes(app.Group("/api/v1"))
	return app
}

func sec30TenantCall(t *testing.T, app *fiber.App, method, path, role, tenantID, body string) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, r)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if role != "" {
		req.Header.Set("X-Test-Role", role)
		req.Header.Set("X-Test-User", "usr-sec30-"+strings.ToLower(role))
	}
	if tenantID != "" {
		req.Header.Set("X-Test-Tenant", tenantID)
	}
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

// TestTenantSecurity_C01_Isolation_WithTestcontainers verifies C-01 tenant isolation on R4
// (/tenants/me/currency) and R6 (/tenants/:id/onboarding) plus /tenants/me and /tenants/:id
// against real PostgreSQL with migrations applied.
func TestTenantSecurity_C01_Isolation_WithTestcontainers(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	repo, err := infrastructure.NewPostgresTenantRepository(ctx, pool)
	if err != nil {
		t.Fatalf("NewPostgresTenantRepository: %v", err)
	}
	svc := service.NewTenantService(repo, repo, outbox.NewStore())
	app := sec30TenantApp(svc)

	schoolA, err := svc.RegisterTenant(ctx, service.RegisterTenantDTO{
		SchoolName: "Alpha Academy", Subdomain: "alpha-sec30", AdminEmail: "admin@alpha.edu",
	})
	if err != nil {
		t.Fatalf("RegisterTenant(A): %v", err)
	}
	schoolB, err := svc.RegisterTenant(ctx, service.RegisterTenantDTO{
		SchoolName: "Beta Academy", Subdomain: "beta-sec30", AdminEmail: "admin@beta.edu",
	})
	if err != nil {
		t.Fatalf("RegisterTenant(B): %v", err)
	}

	// School A sets KHR, School B sets THB.
	if st, raw := sec30TenantCall(t, app, http.MethodPatch, "/api/v1/tenants/me", "SCHOOL_ADMIN", schoolA.ID, `{"currency":"KHR"}`); st != http.StatusOK {
		t.Fatalf("PATCH A currency: %d (%s)", st, raw)
	}
	if st, raw := sec30TenantCall(t, app, http.MethodPatch, "/api/v1/tenants/me", "SCHOOL_ADMIN", schoolB.ID, `{"currency":"THB"}`); st != http.StatusOK {
		t.Fatalf("PATCH B currency: %d (%s)", st, raw)
	}

	t.Run("R4 currency is strictly scoped to caller token tenant", func(t *testing.T) {
		for _, role := range []string{"PARENT", "STUDENT", "TEACHER", "SCHOOL_ADMIN"} {
			st, raw := sec30TenantCall(t, app, http.MethodGet, "/api/v1/tenants/me/currency", role, schoolB.ID, "")
			if st != http.StatusOK {
				t.Fatalf("role=%s status=%d (%s)", role, st, raw)
			}
			var env struct {
				Data struct {
					Currency string `json:"currency"`
				} `json:"data"`
			}
			if err := json.Unmarshal(raw, &env); err != nil {
				t.Fatalf("unmarshal: %v (%s)", err, raw)
			}
			if env.Data.Currency != "THB" || strings.Contains(string(raw), "KHR") {
				t.Errorf("role=%s leaked school A currency: %s", role, raw)
			}
		}
		if st, _ := sec30TenantCall(t, app, http.MethodGet, "/api/v1/tenants/me/currency", "SUPER_ADMIN", schoolA.ID, ""); st != http.StatusForbidden {
			t.Errorf("SUPER_ADMIN currency status = %d, want 403", st)
		}
	})

	t.Run("R6 onboarding rejects cross-tenant SCHOOL_ADMIN with 404 and leaves target unchanged", func(t *testing.T) {
		beforeA, err := repo.FindByID(ctx, schoolA.ID)
		if err != nil {
			t.Fatalf("FindByID(A): %v", err)
		}
		st, raw := sec30TenantCall(t, app, http.MethodPost, "/api/v1/tenants/"+schoolA.ID+"/onboarding", "SCHOOL_ADMIN", schoolB.ID, `{"step":2}`)
		if st != http.StatusNotFound {
			t.Fatalf("cross-tenant onboarding status = %d, want 404 (body=%s)", st, raw)
		}
		if strings.Contains(string(raw), "alpha-sec30") || strings.Contains(string(raw), "Alpha Academy") {
			t.Errorf("cross-tenant 404 leaked school A data: %s", raw)
		}
		afterA, err := repo.FindByID(ctx, schoolA.ID)
		if err != nil {
			t.Fatalf("FindByID(A) after: %v", err)
		}
		if afterA.OnboardingStep != beforeA.OnboardingStep || afterA.Status != beforeA.Status {
			t.Errorf("school A mutated cross-tenant: before=(%d,%s) after=(%d,%s)",
				beforeA.OnboardingStep, beforeA.Status, afterA.OnboardingStep, afterA.Status)
		}
	})

	t.Run("cross-tenant GET /tenants/:id returns 404 with no school A data", func(t *testing.T) {
		st, raw := sec30TenantCall(t, app, http.MethodGet, "/api/v1/tenants/"+schoolA.ID, "SCHOOL_ADMIN", schoolB.ID, "")
		if st != http.StatusNotFound {
			t.Fatalf("status = %d, want 404 (body=%s)", st, raw)
		}
		if strings.Contains(string(raw), "Alpha Academy") || strings.Contains(string(raw), "alpha-sec30") {
			t.Errorf("cross-tenant read leaked school A data: %s", raw)
		}
	})

	t.Run("R6 onboarding enforces step order in real Postgres", func(t *testing.T) {
		st, raw := sec30TenantCall(t, app, http.MethodPost, "/api/v1/tenants/"+schoolA.ID+"/onboarding", "SCHOOL_ADMIN", schoolA.ID, `{"step":5}`)
		if st != http.StatusBadRequest {
			t.Fatalf("skip onboarding status = %d, want 400 (%s)", st, raw)
		}
		gotA, err := repo.FindByID(ctx, schoolA.ID)
		if err != nil {
			t.Fatal(err)
		}
		if gotA.Status != domain.StatusTrial {
			t.Errorf("tenant became %s on skipped onboarding step", gotA.Status)
		}
	})

	t.Run("C-10 DB outage returns generic 500 without SQL text", func(t *testing.T) {
		// Closing a separate pool isn't possible on shared testutil pool without affecting other subtests,
		// so close the pool at the very end of this test.
		pool.Close()
		st, raw := sec30TenantCall(t, app, http.MethodGet, "/api/v1/tenants/me/currency", "PARENT", schoolA.ID, "")
		if st != http.StatusInternalServerError {
			t.Fatalf("closed pool status = %d, want 500 (%s)", st, raw)
		}
		lower := strings.ToLower(string(raw))
		if strings.Contains(lower, "closed pool") || strings.Contains(lower, "pgx") || strings.Contains(lower, "sql") {
			t.Errorf("500 leaked internal error text: %s", raw)
		}
	})
}
