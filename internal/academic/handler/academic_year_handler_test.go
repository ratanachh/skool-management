package handler_test

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
)

const (
	yearBody = `{"name":"2027-2028","start_date":"2027-09-01T00:00:00Z","end_date":"2028-08-31T00:00:00Z"}`
	termBody = `{"academic_year_id":"y-a","name":"Term 1","start_date":"2026-09-01T00:00:00Z","end_date":"2026-12-20T00:00:00Z"}`
)

func newYearApp(t *testing.T) (*fiber.App, *mockAcademicRepository) {
	t.Helper()
	repo := newMockAcademicRepository()
	seedTeacherFixture(repo)
	return setupScopedAcademicApp(repo, fixtureGrants()), repo
}

func TestAcademicYearRoutes_AdminLifecycle(t *testing.T) {
	t.Parallel()
	app, _ := newYearApp(t)

	if status, body := send(t, app, adminA, "GET", "/years/active", ""); status != 404 {
		t.Errorf("active before any is set = %d, want 404: %s", status, body)
	}
	status, body := send(t, app, adminA, "POST", "/years", strings.Replace(yearBody, `"name"`, `"is_current":true,"name"`, 1))
	if status != fiber.StatusCreated {
		t.Fatalf("create = %d: %s", status, body)
	}
	var created struct {
		Data domain.AcademicYear `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatal(err)
	}
	if status, body := send(t, app, studentA, "GET", "/years/"+created.Data.ID, ""); status != 200 || !strings.Contains(body, "2027-2028") {
		t.Errorf("get = %d: %s", status, body)
	}
	if status, body := send(t, app, teachA1, "GET", "/years/active", ""); status != 200 || !strings.Contains(body, created.Data.ID) {
		t.Errorf("active = %d: %s", status, body)
	}
	if status, body := send(t, app, adminA, "POST", "/years/y-a/set-active", ""); status != 200 {
		t.Errorf("set active = %d: %s", status, body)
	}
	if _, body := send(t, app, adminA, "GET", "/years/active", ""); !strings.Contains(body, `"id":"y-a"`) {
		t.Errorf("active after switching = %s, want y-a", body)
	}
	if status, body := send(t, app, adminA, "GET", "/years", ""); status != 200 || strings.Count(body, `"id"`) != 2 {
		t.Errorf("list = %d: %s, want school A's two years", status, body)
	}
	if _, body := send(t, app, teachB1, "GET", "/years", ""); strings.Contains(body, "y-a") || strings.Contains(body, created.Data.ID) {
		t.Errorf("school B lists school A's years: %s", body)
	}

	if status, body := send(t, app, adminA, "POST", "/terms", termBody); status != fiber.StatusCreated {
		t.Fatalf("create term = %d: %s", status, body)
	}
	if status, body := send(t, app, parentA, "GET", "/terms?academic_year_id=y-a", ""); status != 200 || !strings.Contains(body, "Term 1") {
		t.Errorf("list terms = %d: %s", status, body)
	}
	if _, body := send(t, app, teachB1, "GET", "/terms", ""); strings.Contains(body, "Term 1") {
		t.Errorf("school B lists school A's terms: %s", body)
	}

	t.Run("a create answers 201 as documented", func(t *testing.T) {
		app, _ := newYearApp(t)
		if status, _ := send(t, app, adminA, "POST", "/years", yearBody); status != fiber.StatusCreated {
			t.Errorf("status = %d, want 201", status)
		}
	})
}

func TestAcademicYearRoutes_RefusedRequests(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		who      caller
		method   string
		path     string
		body     string
		want     int
		wantText string
	}{
		{"a teacher can't create a year", teachA1, "POST", "/years", yearBody, 403, ""},
		{"a student can't switch the active year", studentA, "POST", "/years/y-a/set-active", "", 403, ""},
		{"a teacher can't create a term", teachA1, "POST", "/terms", termBody, 403, ""},
		{"an unknown role reads no years", caller{fixSchoolA, "u-x", "VISITOR"}, "GET", "/years", "", 403, ""},
		{"a malformed year is a bad request", adminA, "POST", "/years", `{"name":1}`, 400, "Invalid request payload"},
		{"a malformed term is a bad request", adminA, "POST", "/terms", `{`, 400, "Invalid request payload"},
		{"a year without a name is refused", adminA, "POST", "/years", strings.Replace(yearBody, "2027-2028", " ", 1), 400, "name is required"},
		{"a year ending before it starts is refused", adminA, "POST", "/years", `{"name":"Y","start_date":"2027-09-01T00:00:00Z","end_date":"2027-01-01T00:00:00Z"}`, 400, "invalid date range"},
		{"a term ending before it starts is refused", adminA, "POST", "/terms", strings.Replace(termBody, "2026-12-20", "2026-08-01", 1), 400, "invalid date range"},
		{"a term without a year is refused", adminA, "POST", "/terms", strings.Replace(termBody, `"y-a"`, `""`, 1), 400, "academic year ID is required"},
		{"a missing year is not found", adminA, "GET", "/years/none", "", 404, "academic year not found"},
		{"another school's year is not found", teachB1, "GET", "/years/y-a", "", 404, "academic year not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			app, _ := newYearApp(t)
			status, body := send(t, app, tt.who, tt.method, tt.path, tt.body)
			if status != tt.want || !strings.Contains(body, tt.wantText) {
				t.Errorf("answer = %d %s, want %d with %q", status, body, tt.want, tt.wantText)
			}
			assertNoInternalDetail(t, body)
		})
	}

	t.Run("switching to a missing year is not found", func(t *testing.T) {
		app, _ := newYearApp(t)
		if status, body := send(t, app, adminA, "POST", "/years/y-b/set-active", ""); status != 404 {
			t.Errorf("status = %d, want 404: %s", status, body)
		}
	})
}

func TestAcademicTermRoutes_DatesFitTheYear(t *testing.T) {
	t.Parallel()
	t.Run("a term outside its year is refused", func(t *testing.T) {
		app, repo := newYearApp(t)
		repo.years["y-a"].StartDate, repo.years["y-a"].EndDate = mustDay(t, "2026-09-01"), mustDay(t, "2027-08-31")
		body := strings.NewReplacer("2026-09-01", "2030-01-01", "2026-12-20", "2030-03-01").Replace(termBody)
		if status, _ := send(t, app, adminA, "POST", "/terms", body); status != 400 {
			t.Errorf("status = %d, want 400", status)
		}
	})
	t.Run("a term overlapping another term of the year is refused", func(t *testing.T) {
		app, _ := newYearApp(t)
		if status, body := send(t, app, adminA, "POST", "/terms", termBody); status >= 300 {
			t.Fatalf("first term = %d: %s", status, body)
		}
		overlap := strings.NewReplacer("Term 1", "Term 2", "2026-09-01", "2026-12-01", "2026-12-20", "2027-03-01").Replace(termBody)
		if status, _ := send(t, app, adminA, "POST", "/terms", overlap); status != 400 && status != 409 {
			t.Errorf("status = %d, want 400 or 409", status)
		}
	})
}

func mustDay(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.Parse("2006-01-02", s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// The internal current-year read answers the school of the service token only, and "no year" is a 200
// with exists false (a 404 means a missing route, never "no year").
func TestInternalCurrentYearLookup(t *testing.T) {
	repo := newMockAcademicRepository()
	repo.years["y-a"] = &domain.AcademicYear{ID: "y-a", SchoolID: internalSchoolA, Name: "2026-2027", IsCurrent: true,
		StartDate: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2027, 8, 31, 0, 0, 0, 0, time.UTC)}
	repo.years["y-a-old"] = &domain.AcademicYear{ID: "y-a-old", SchoolID: internalSchoolA, Name: "2025-2026",
		StartDate: time.Date(2025, 9, 1, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 8, 31, 0, 0, 0, 0, time.UTC)}
	app := setupInternalAcademicApp(t, repo)

	tests := []struct {
		name  string
		token string
		want  int
		exact string
	}{
		{name: "the school's current year", token: signAs(t, "assessment-service", "academic-service", internalSchoolA), want: 200,
			exact: `{"success":true,"data":{"exists":true,"start_date":"2026-09-01","end_date":"2027-08-31"}}`},
		{name: "a school with no current year: another school's does not count", token: signAs(t, "assessment-service", "academic-service", internalSchoolB), want: 200,
			exact: `{"success":true,"data":{"exists":false,"start_date":"","end_date":""}}`},
		{name: "an untrusted caller", token: signAs(t, "finance-service", "academic-service", internalSchoolA), want: 401},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/api/v1/internal/academic-years/current", nil)
			req.Header.Set(servicetoken.Header, tt.token)
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.want || (tt.exact != "" && string(raw) != tt.exact) {
				t.Errorf("status %d body %s, want %d %s", resp.StatusCode, raw, tt.want, tt.exact)
			}
		})
	}
}

// A write the database's one-current rule refuses is a 409 with its own message, for create year,
// create term and set-active alike.
func TestAcademicCalendarRoutes_OneCurrentRefusalIsAConflict(t *testing.T) {
	t.Parallel()
	app, repo := newYearApp(t)
	repo.currentErr = domain.ErrCurrentCalendarConflict
	for _, tt := range []struct{ name, path, body string }{
		{"create a current year", "/years", strings.Replace(yearBody, `"name"`, `"is_current":true,"name"`, 1)},
		{"create a current term", "/terms", strings.Replace(termBody, `"name"`, `"is_current":true,"name"`, 1)},
		{"set-active", "/years/y-a/set-active", ""},
	} {
		status, body := send(t, app, adminA, "POST", tt.path, tt.body)
		if status != fiber.StatusConflict || !strings.Contains(body, "another current academic year or term") {
			t.Errorf("%s = %d: %s, want 409", tt.name, status, body)
		}
	}
}
