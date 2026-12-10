package handler_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/academic/handler"
	"github.com/ratanachh/skool-management/internal/academic/infrastructure"
	"github.com/ratanachh/skool-management/internal/academic/service"
	academicMigrations "github.com/ratanachh/skool-management/migrations/academic"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// TestErrorResponses_AgainstRealPostgres drives real handlers, service and repository, so the
// database errors are the real ones and a leak would show up as it would in production.
func TestErrorResponses_AgainstRealPostgres(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, academicMigrations.MigrationFiles)
	defer cleanup()
	repo, err := infrastructure.NewPostgresAcademicRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("tenant_id", "tenant-a")
		c.Locals("user_id", "u1")
		c.Locals("user_role", "SCHOOL_ADMIN")
		return c.Next()
	})
	handler.NewAcademicHTTPHandler(service.NewAcademicService(repo, repo, outbox.NewStore())).RegisterRoutes(app.Group("/api/v1"))

	do := func(t *testing.T, method string, path string, body string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(raw)
	}
	assertNoLeak := func(t *testing.T, body string) {
		t.Helper()
		for _, leak := range []string{"SQLSTATE", "violates", "uq_classes", "duplicate key", "pool", "ERROR:", "relation "} {
			if strings.Contains(body, leak) {
				t.Errorf("response leaks %q: %s", leak, body)
			}
		}
	}
	const class = `{"name":"Grade 1","code":"G1","grade_level":1}`

	t.Run("a valid request succeeds", func(t *testing.T) {
		if status, body := do(t, http.MethodPost, "/api/v1/academic/classes", class); status != http.StatusCreated {
			t.Fatalf("status = %d: %s", status, body)
		}
	})
	t.Run("a section of the class is created with 201", func(t *testing.T) {
		status, body := do(t, http.MethodPost, "/api/v1/academic/classes", `{"name":"Grade 2","code":"G2","grade_level":2}`)
		if status != http.StatusCreated {
			t.Fatalf("class = %d: %s", status, body)
		}
		var created struct {
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(body), &created); err != nil {
			t.Fatal(err)
		}
		section := `{"name":"A","class_id":"` + created.Data.ID + `","capacity":30}`
		if status, body := do(t, http.MethodPost, "/api/v1/academic/sections", section); status != http.StatusCreated {
			t.Errorf("section = %d: %s", status, body)
		}
	})
	t.Run("a duplicate is a conflict, without the database's text", func(t *testing.T) {
		status, body := do(t, http.MethodPost, "/api/v1/academic/classes", class)
		if status != http.StatusConflict {
			t.Errorf("status = %d, want 409: %s", status, body)
		}
		assertNoLeak(t, body)
	})
	t.Run("a missing record is still a 404", func(t *testing.T) {
		status, body := do(t, http.MethodGet, "/api/v1/academic/classes/00000000-0000-0000-0000-000000000000", "")
		if status != http.StatusNotFound {
			t.Errorf("status = %d, want 404: %s", status, body)
		}
		assertNoLeak(t, body)
	})
	t.Run("a validation message still reaches the client", func(t *testing.T) {
		status, body := do(t, http.MethodPost, "/api/v1/academic/years", `{"start_date":"2026-09-01T00:00:00Z","end_date":"2027-06-30T00:00:00Z"}`)
		if status != http.StatusBadRequest || !strings.Contains(body, "academic year name is required") {
			t.Errorf("status = %d, want 400 with the validation message: %s", status, body)
		}
	})
	t.Run("an outage isn't reported as not found, and leaks nothing", func(t *testing.T) {
		pool.Close()
		status, body := do(t, http.MethodGet, "/api/v1/academic/classes/some-id", "")
		if status != http.StatusInternalServerError {
			t.Errorf("status = %d, want 500: %s", status, body)
		}
		assertNoLeak(t, body)
	})
}
