package handler_test

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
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

func newTenantSecurityApp(svc *service.TenantService) *fiber.App {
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

func tenantCall(t *testing.T, app *fiber.App, method, path, role, tenantID, body string) (int, []byte) {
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
		req.Header.Set("X-Test-User", "usr-isolation-"+strings.ToLower(role))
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

// TestTenantSecurity_TenantIsolation_WithTestcontainers verifies tenant isolation on R4
// (/tenants/me/currency) and R6 (/tenants/:id/onboarding) plus /tenants/me and /tenants/:id
// against real PostgreSQL with migrations applied.
func TestTenantSecurity_TenantIsolation_WithTestcontainers(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	repo, err := infrastructure.NewPostgresTenantRepository(ctx, pool)
	if err != nil {
		t.Fatalf("NewPostgresTenantRepository: %v", err)
	}
	svc := service.NewTenantService(repo, repo, outbox.NewStore())
	app := newTenantSecurityApp(svc)

	schoolA, err := svc.RegisterTenant(ctx, service.RegisterTenantDTO{
		SchoolName: "Alpha Academy", Subdomain: "alpha-isolation", AdminEmail: "admin@alpha.edu",
	})
	if err != nil {
		t.Fatalf("RegisterTenant(A): %v", err)
	}
	schoolB, err := svc.RegisterTenant(ctx, service.RegisterTenantDTO{
		SchoolName: "Beta Academy", Subdomain: "beta-isolation", AdminEmail: "admin@beta.edu",
	})
	if err != nil {
		t.Fatalf("RegisterTenant(B): %v", err)
	}

	// School A sets KHR, School B sets THB.
	if st, raw := tenantCall(t, app, http.MethodPatch, "/api/v1/tenants/me", "SCHOOL_ADMIN", schoolA.ID, `{"currency":"KHR"}`); st != http.StatusOK {
		t.Fatalf("PATCH A currency: %d (%s)", st, raw)
	}
	if st, raw := tenantCall(t, app, http.MethodPatch, "/api/v1/tenants/me", "SCHOOL_ADMIN", schoolB.ID, `{"currency":"THB"}`); st != http.StatusOK {
		t.Fatalf("PATCH B currency: %d (%s)", st, raw)
	}

	t.Run("R4 currency is strictly scoped to caller token tenant", func(t *testing.T) {
		for _, role := range []string{"PARENT", "STUDENT", "TEACHER", "SCHOOL_ADMIN"} {
			st, raw := tenantCall(t, app, http.MethodGet, "/api/v1/tenants/me/currency", role, schoolB.ID, "")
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
		if st, _ := tenantCall(t, app, http.MethodGet, "/api/v1/tenants/me/currency", "SUPER_ADMIN", schoolA.ID, ""); st != http.StatusForbidden {
			t.Errorf("SUPER_ADMIN currency status = %d, want 403", st)
		}
	})

	t.Run("R6 onboarding rejects cross-tenant SCHOOL_ADMIN with 404 and leaves target unchanged", func(t *testing.T) {
		beforeA, err := repo.FindByID(ctx, schoolA.ID)
		if err != nil {
			t.Fatalf("FindByID(A): %v", err)
		}
		st, raw := tenantCall(t, app, http.MethodPost, "/api/v1/tenants/"+schoolA.ID+"/onboarding", "SCHOOL_ADMIN", schoolB.ID, `{"step":2}`)
		if st != http.StatusNotFound {
			t.Fatalf("cross-tenant onboarding status = %d, want 404 (body=%s)", st, raw)
		}
		if strings.Contains(string(raw), "alpha-isolation") || strings.Contains(string(raw), "Alpha Academy") {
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
		st, raw := tenantCall(t, app, http.MethodGet, "/api/v1/tenants/"+schoolA.ID, "SCHOOL_ADMIN", schoolB.ID, "")
		if st != http.StatusNotFound {
			t.Fatalf("status = %d, want 404 (body=%s)", st, raw)
		}
		if strings.Contains(string(raw), "Alpha Academy") || strings.Contains(string(raw), "alpha-isolation") {
			t.Errorf("cross-tenant read leaked school A data: %s", raw)
		}
	})

	t.Run("R6 onboarding enforces step order in real Postgres", func(t *testing.T) {
		st, raw := tenantCall(t, app, http.MethodPost, "/api/v1/tenants/"+schoolA.ID+"/onboarding", "SCHOOL_ADMIN", schoolA.ID, `{"step":5}`)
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

	t.Run("DB outage returns generic 500 without SQL text", func(t *testing.T) {
		// Closing a separate pool isn't possible on shared testutil pool without affecting other subtests,
		// so close the pool at the very end of this test.
		pool.Close()
		st, raw := tenantCall(t, app, http.MethodGet, "/api/v1/tenants/me/currency", "PARENT", schoolA.ID, "")
		if st != http.StatusInternalServerError {
			t.Fatalf("closed pool status = %d, want 500 (%s)", st, raw)
		}
		lower := strings.ToLower(string(raw))
		if strings.Contains(lower, "closed pool") || strings.Contains(lower, "pgx") || strings.Contains(lower, "sql") {
			t.Errorf("500 leaked internal error text: %s", raw)
		}
	})
}

func TestTenantRoutes_TwoSchoolsOnPostgres(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanup()
	ctx := context.Background()
	repo, err := infrastructure.NewPostgresTenantRepository(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	svc := service.NewTenantService(repo, repo, outbox.NewStore())
	app := newTenantSecurityApp(svc)
	register := func(t *testing.T, body string) string {
		t.Helper()
		status, raw := tenantCall(t, app, http.MethodPost, "/api/v1/tenants", "SUPER_ADMIN", "", body)
		if status != http.StatusCreated {
			t.Fatalf("register %s: %d (%s)", body, status, raw)
		}
		var env struct {
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatal(err)
		}
		return env.Data.ID
	}
	schoolA := register(t, `{"school_name":"Alpha","subdomain":"alpha","admin_email":"office@alpha.edu"}`)
	schoolB := register(t, `{"school_name":"Beta","subdomain":"beta","admin_email":"office@beta.edu"}`)
	if status, raw := tenantCall(t, app, http.MethodPatch, "/api/v1/tenants/me", "SCHOOL_ADMIN", schoolB, `{"currency":"THB","school_motto":"Beta motto","require_staff_2fa":true}`); status != http.StatusOK {
		t.Fatalf("PATCH B: %d (%s)", status, raw)
	}
	beforeB, err := repo.FindByID(ctx, schoolB)
	if err != nil {
		t.Fatal(err)
	}
	unchangedB := func(t *testing.T) {
		t.Helper()
		got, err := repo.FindByID(ctx, schoolB)
		if err != nil {
			t.Fatal(err)
		}
		if got.Name != beforeB.Name || got.Status != beforeB.Status || got.Subdomain != beforeB.Subdomain ||
			got.Branding != beforeB.Branding || got.Regional != beforeB.Regional || got.Policies != beforeB.Policies ||
			got.OnboardingStep != beforeB.OnboardingStep || got.PlanID != beforeB.PlanID {
			t.Errorf("school B changed: before %+v, after %+v", beforeB, got)
		}
	}

	t.Run("school A's admin cannot reach school B by any id", func(t *testing.T) {
		attempts := []struct{ method, path, body string }{
			{http.MethodGet, "/api/v1/tenants/" + schoolB, ""},
			{http.MethodGet, "/api/v1/tenants/" + schoolB + "?tenant_id=" + schoolB, ""},
			{http.MethodPost, "/api/v1/tenants/" + schoolB + "/onboarding", `{"step":2}`},
			{http.MethodPatch, "/api/v1/tenants/" + schoolB + "/status", `{"status":"SUSPENDED"}`},
			{http.MethodPatch, "/api/v1/tenants/me?tenant_id=" + schoolB, `{"id":"` + schoolB + `","tenant_id":"` + schoolB + `","subdomain":"beta","name":"Hijacked","currency":"KHR"}`},
			{http.MethodGet, "/api/v1/tenants", ""},
			{http.MethodPost, "/api/v1/tenants", `{"school_name":"Beta","subdomain":"beta","admin_email":"x@beta.edu"}`},
		}
		for _, a := range attempts {
			status, raw := tenantCall(t, app, a.method, a.path, "SCHOOL_ADMIN", schoolA, a.body)
			if strings.Contains(string(raw), "Beta motto") || strings.Contains(string(raw), `"THB"`) || (status == http.StatusOK && strings.Contains(string(raw), schoolB)) {
				t.Errorf("%s %s leaked school B: %d %s", a.method, a.path, status, raw)
			}
		}
		unchangedB(t)
		gotA, err := repo.FindByID(ctx, schoolA)
		if err != nil {
			t.Fatal(err)
		}
		if gotA.Name != "Hijacked" || gotA.Subdomain != "alpha" || gotA.Regional.Currency != "KHR" {
			t.Errorf("PATCH /me should change only school A's own fields: %+v", gotA)
		}
	})

	t.Run("a currency-only PATCH stores no regional defaults and readers still get them", func(t *testing.T) {
		// School B was registered with no regional values and then PATCHed with currency THB only.
		storedRegional := func(t *testing.T, schoolID string) map[string]string {
			t.Helper()
			rows, err := pool.Query(ctx, `SELECT field_name, field_value FROM platform_settings WHERE tenant_id = $1 AND section = 'regional'`, schoolID)
			if err != nil {
				t.Fatalf("read regional rows: %v", err)
			}
			defer rows.Close()
			stored := map[string]string{}
			for rows.Next() {
				var name, value string
				if err := rows.Scan(&name, &value); err != nil {
					t.Fatalf("scan regional row: %v", err)
				}
				stored[name] = value
			}
			return stored
		}
		if got := storedRegional(t, schoolB); len(got) != 1 || got["currency"] != "THB" {
			t.Fatalf("stored regional = %v, want only currency=THB (no country, timezone or default_language)", got)
		}

		readData := func(t *testing.T, app *fiber.App, path string, role string, out any) {
			t.Helper()
			status, raw := tenantCall(t, app, http.MethodGet, path, role, schoolB, "")
			if status != http.StatusOK {
				t.Fatalf("GET %s: %d (%s)", path, status, raw)
			}
			env := struct {
				Data any `json:"data"`
			}{Data: out}
			if err := json.Unmarshal(raw, &env); err != nil {
				t.Fatalf("decode %s: %v", raw, err)
			}
		}
		var settings struct {
			Regional domain.TenantRegional `json:"regional"`
		}
		readData(t, app, "/api/v1/tenants/me", "SCHOOL_ADMIN", &settings)
		if want := (domain.TenantRegional{Country: "US", Currency: "THB", Timezone: "UTC", DefaultLanguage: "en"}); settings.Regional != want {
			t.Errorf("admin settings regional = %+v, want defaults around the saved currency %+v", settings.Regional, want)
		}
		var portal map[string]string
		readData(t, app, "/api/v1/tenants/me/currency", "PARENT", &portal)
		if portal["currency"] != "THB" || portal["timezone"] != "" {
			t.Errorf("portal settings (currency, invoices, reader pages) = %v, want THB and an empty zone", portal)
		}
		internalApp := fiber.New()
		internalApp.Use(func(c *fiber.Ctx) error {
			c.Locals(middleware.LocalTenantID, c.Get("X-Test-Tenant"))
			c.Locals(middleware.LocalServiceCaller, "notification-service")
			return c.Next()
		})
		handler.NewTenantHandler(svc).RegisterInternalRoutes(internalApp)
		var pushRegional map[string]string
		readData(t, internalApp, "/tenant/regional", "", &pushRegional)
		if pushRegional["timezone"] != "" {
			t.Errorf("push regional timezone = %q, want empty so push uses its fallback zone", pushRegional["timezone"])
		}

		// A value the admin sends is saved even when it equals the default.
		if status, raw := tenantCall(t, app, http.MethodPatch, "/api/v1/tenants/me", "SCHOOL_ADMIN", schoolB, `{"timezone":"UTC","country":"US"}`); status != http.StatusOK {
			t.Fatalf("PATCH B timezone UTC: %d (%s)", status, raw)
		}
		if got := storedRegional(t, schoolB); len(got) != 3 || got["timezone"] != "UTC" || got["country"] != "US" || got["currency"] != "THB" {
			t.Errorf("stored regional = %v, want currency=THB, country=US, timezone=UTC and no default_language", got)
		}
		readData(t, internalApp, "/tenant/regional", "", &pushRegional)
		readData(t, app, "/api/v1/tenants/me/currency", "PARENT", &portal)
		if pushRegional["timezone"] != "UTC" || portal["timezone"] != "UTC" {
			t.Errorf("saved UTC read as push %q, portal %q; want UTC for both", pushRegional["timezone"], portal["timezone"])
		}
		beforeB, err = repo.FindByID(ctx, schoolB)
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("settings validation answers 400 and stores nothing", func(t *testing.T) {
		for _, body := range []string{`{"currency":"usd"}`, `{"timezone":"Mars/Base"}`, `{"logo_url":"javascript:alert(1)"}`, `{"name":"  "}`, `{"require_staff_2fa":"yes"}`, `not json`} {
			status, raw := tenantCall(t, app, http.MethodPatch, "/api/v1/tenants/me", "SCHOOL_ADMIN", schoolA, body)
			if status != http.StatusBadRequest {
				t.Errorf("PATCH %s = %d, want 400 (%s)", body, status, raw)
			}
		}
		got, err := repo.FindByID(ctx, schoolA)
		if err != nil {
			t.Fatal(err)
		}
		if got.Regional.Currency != "KHR" || got.Name != "Hijacked" {
			t.Errorf("a rejected change was stored: %+v", got)
		}
	})

	t.Run("name longer than the column is a bad request", func(t *testing.T) {
		status, raw := tenantCall(t, app, http.MethodPatch, "/api/v1/tenants/me", "SCHOOL_ADMIN", schoolA, `{"name":"`+strings.Repeat("n", 256)+`"}`)
		if status != http.StatusBadRequest {
			t.Errorf("status = %d, want 400 (%s)", status, raw)
		}
	})

	t.Run("registration number longer than the column is a bad request", func(t *testing.T) {
		status, raw := tenantCall(t, app, http.MethodPatch, "/api/v1/tenants/me", "SCHOOL_ADMIN", schoolA, `{"registration_number":"`+strings.Repeat("9", 101)+`"}`)
		if status != http.StatusBadRequest {
			t.Errorf("status = %d, want 400 (%s)", status, raw)
		}
	})

	t.Run("a Khmer name at the column limit is stored", func(t *testing.T) {
		status, raw := tenantCall(t, app, http.MethodPatch, "/api/v1/tenants/me", "SCHOOL_ADMIN", schoolA, `{"name":"`+strings.Repeat("ក", 255)+`"}`)
		if status != http.StatusOK {
			t.Errorf("status = %d, want 200 (%s)", status, raw)
		}
	})

	t.Run("a registration with a bad email is refused and stores no school", func(t *testing.T) {
		status, raw := tenantCall(t, app, http.MethodPost, "/api/v1/tenants", "SUPER_ADMIN", "", `{"school_name":"Gamma","subdomain":"gamma","admin_email":"not-an-email"}`)
		if status != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 (%s)", status, raw)
		}
		if status, raw := tenantCall(t, app, http.MethodGet, "/api/v1/tenants/public/gamma", "", "", ""); status != http.StatusNotFound {
			t.Errorf("refused school resolves: %d (%s)", status, raw)
		}
	})

	t.Run("a blank public lookup finds no school", func(t *testing.T) {
		status, raw := tenantCall(t, app, http.MethodGet, "/api/v1/tenants/public/%20", "", "", "")
		if status != http.StatusNotFound {
			t.Errorf("status = %d, want 404 (%s)", status, raw)
		}
	})

	t.Run("suspending a school", func(t *testing.T) {
		if status, raw := tenantCall(t, app, http.MethodPatch, "/api/v1/tenants/"+schoolA+"/status", "SUPER_ADMIN", "", `{"status":"SUSPENDED"}`); status != http.StatusOK {
			t.Fatalf("suspend: %d (%s)", status, raw)
		}
		unchangedB(t)
		if status, raw := tenantCall(t, app, http.MethodGet, "/api/v1/tenants/public/beta", "", "", ""); status != http.StatusOK {
			t.Errorf("school B stopped resolving after A was suspended: %d (%s)", status, raw)
		}
		t.Run("it no longer resolves", func(t *testing.T) {
			if status, raw := tenantCall(t, app, http.MethodGet, "/api/v1/tenants/public/alpha", "", "", ""); status != http.StatusNotFound {
				t.Errorf("status = %d, want 404 (%s)", status, raw)
			}
		})
		t.Run("its admin can no longer change settings", func(t *testing.T) {
			if status, raw := tenantCall(t, app, http.MethodPatch, "/api/v1/tenants/me", "SCHOOL_ADMIN", schoolA, `{"name":"Still here"}`); status != http.StatusForbidden {
				t.Errorf("status = %d, want 403 (%s)", status, raw)
			}
		})
		t.Run("the platform still sees it", func(t *testing.T) {
			if status, raw := tenantCall(t, app, http.MethodGet, "/api/v1/tenants/"+schoolA, "SUPER_ADMIN", "", ""); status != http.StatusOK || !strings.Contains(string(raw), `"status":"SUSPENDED"`) {
				t.Errorf("status = %d, want 200 showing SUSPENDED (%s)", status, raw)
			}
		})
	})

	t.Run("reactivating a school", func(t *testing.T) {
		if status, raw := tenantCall(t, app, http.MethodPatch, "/api/v1/tenants/"+schoolA+"/status", "SUPER_ADMIN", "", `{"status":"ACTIVE"}`); status != http.StatusOK {
			t.Fatalf("reactivate: %d (%s)", status, raw)
		}
		if status, raw := tenantCall(t, app, http.MethodGet, "/api/v1/tenants/public/alpha", "", "", ""); status != http.StatusOK {
			t.Errorf("lookup after reactivation: %d (%s)", status, raw)
		}
		if status, raw := tenantCall(t, app, http.MethodPatch, "/api/v1/tenants/me", "SCHOOL_ADMIN", schoolA, `{"name":"Back again"}`); status != http.StatusOK {
			t.Errorf("settings after reactivation: %d (%s)", status, raw)
		}
		unchangedB(t)
	})

	t.Run("parallel registrations of one subdomain create one school", func(t *testing.T) {
		const parties = 5
		statuses := make([]int, parties)
		bodies := make([]string, parties)
		var wg sync.WaitGroup
		for i := range parties {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants", strings.NewReader(`{"school_name":"Racer","subdomain":"racer","admin_email":"a@racer.edu"}`))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-Test-Role", "SUPER_ADMIN")
				req.Header.Set("X-Test-User", "usr-super")
				resp, err := app.Test(req, -1)
				if err != nil {
					t.Error(err)
					return
				}
				defer resp.Body.Close()
				raw, _ := io.ReadAll(resp.Body)
				statuses[i], bodies[i] = resp.StatusCode, string(raw)
			}(i)
		}
		wg.Wait()
		created := 0
		for i, status := range statuses {
			switch status {
			case http.StatusCreated:
				created++
			case http.StatusBadRequest, http.StatusConflict:
				if strings.Contains(bodies[i], "SQLSTATE") || strings.Contains(bodies[i], "constraint") {
					t.Errorf("losing registration leaks database detail: %s", bodies[i])
				}
			default:
				t.Errorf("registration answered %d: %s", status, bodies[i])
			}
		}
		var rows int
		if err := pool.QueryRow(ctx, "SELECT COUNT(*) FROM tenants WHERE subdomain = 'racer'").Scan(&rows); err != nil {
			t.Fatal(err)
		}
		if created != 1 || rows != 1 {
			t.Errorf("created %d, rows %d, want exactly one school (statuses %v)", created, rows, statuses)
		}
	})
}

// updateStatusGolden rewrites testdata/status_and_limits.golden from the current code.
var updateStatusGolden = flag.Bool("update-golden", false, "rewrite testdata/status_and_limits.golden")

var (
	goldenTimestamp = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})`)
	goldenUUID      = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
)

// goldenPlanLimits is a plan source answering every plan with the same limits.
type goldenPlanLimits struct{}

func (goldenPlanLimits) PlanLimits(_ context.Context, _ string, _ string) (*service.PlanLimits, error) {
	return &service.PlanLimits{MaxStudents: 450, MaxTeachers: 30, MaxStorageMB: 2048}, nil
}

// The public and internal answers that show a school's status or its plan limits are the same as on
// develop before tenant-service stopped running billing's code (testdata/status_and_limits.golden,
// recorded there): registration, the status change, the school list and reads, and the gateway's
// policy and status lookups.
func TestTenantRoutes_StatusAndLimitsAnswersMatchGolden(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanup()
	repo, err := infrastructure.NewPostgresTenantRepository(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	svc := service.NewTenantService(repo, repo, outbox.NewStore())
	svc.UsePlanLimits(goldenPlanLimits{})
	app := newTenantSecurityApp(svc)
	internalApp := fiber.New()
	internalApp.Use(func(c *fiber.Ctx) error {
		c.Locals(middleware.LocalTenantID, c.Get("X-Test-Tenant"))
		c.Locals(middleware.LocalServiceCaller, "api-gateway")
		return c.Next()
	})
	handler.NewTenantHandler(svc).RegisterInternalRoutes(internalApp)

	var got strings.Builder
	record := func(name string, status int, raw []byte) {
		body := goldenUUID.ReplaceAllString(goldenTimestamp.ReplaceAllString(string(raw), "<time>"), "<id>")
		fmt.Fprintf(&got, "### %s\n%d %s\n\n", name, status, body)
	}

	status, raw := tenantCall(t, app, http.MethodPost, "/api/v1/tenants/", "SUPER_ADMIN", "",
		`{"school_name":"Golden School","subdomain":"golden","admin_email":"admin@golden.edu","plan_tier":"plan-growth-monthly"}`)
	record("POST /tenants (register)", status, raw)
	var registered struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &registered); err != nil || registered.Data.ID == "" {
		t.Fatalf("register: %d %s (%v)", status, raw, err)
	}
	id := registered.Data.ID

	status, raw = tenantCall(t, app, http.MethodGet, "/api/v1/tenants/"+id, "SCHOOL_ADMIN", id, "")
	record("GET /tenants/:id (trial)", status, raw)
	status, raw = tenantCall(t, app, http.MethodPatch, "/api/v1/tenants/"+id+"/status", "SUPER_ADMIN", "", `{"status":"ACTIVE"}`)
	record("PATCH /tenants/:id/status ACTIVE", status, raw)
	status, raw = tenantCall(t, app, http.MethodPatch, "/api/v1/tenants/"+id+"/status", "SUPER_ADMIN", "", `{"status":"SUSPENDED"}`)
	record("PATCH /tenants/:id/status SUSPENDED", status, raw)
	status, raw = tenantCall(t, app, http.MethodPatch, "/api/v1/tenants/"+id+"/status", "SUPER_ADMIN", "", `{"status":"SUSPENDED"}`)
	record("PATCH /tenants/:id/status SUSPENDED again", status, raw)
	status, raw = tenantCall(t, app, http.MethodGet, "/api/v1/tenants/?status=SUSPENDED", "SUPER_ADMIN", "", "")
	record("GET /tenants?status=SUSPENDED", status, raw)
	status, raw = tenantCall(t, app, http.MethodGet, "/api/v1/tenants/me", "SCHOOL_ADMIN", id, "")
	record("GET /tenants/me (suspended)", status, raw)
	status, raw = tenantCall(t, app, http.MethodGet, "/api/v1/tenants/public/golden", "", "", "")
	record("GET /tenants/public/:subdomain", status, raw)
	status, raw = tenantCall(t, internalApp, http.MethodGet, "/tenant/status", "", id, "")
	record("GET /internal/tenant/status", status, raw)
	status, raw = tenantCall(t, internalApp, http.MethodGet, "/tenant/policies", "", id, "")
	record("GET /internal/tenant/policies", status, raw)

	golden := filepath.Join("testdata", "status_and_limits.golden")
	if *updateStatusGolden {
		if err := os.MkdirAll("testdata", 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, []byte(got.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got.String() != string(want) {
		t.Errorf("answers differ from %s:\n--- got\n%s\n--- want\n%s", golden, got.String(), want)
	}
}
