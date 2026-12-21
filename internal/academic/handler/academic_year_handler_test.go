package handler_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/handler"
	"github.com/ratanachh/skool-management/internal/academic/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
)

const (
	yearBody = `{"name":"2027-2028","start_date":"2028-01-01T00:00:00Z","end_date":"2028-12-31T00:00:00Z"}`
	termBody = `{"academic_year_id":"y-a","name":"Term 1","start_date":"2026-09-01T00:00:00Z","end_date":"2026-12-20T00:00:00Z"}`
)

// yearWithTerms is a year body starting on start and ending on 2028-12-31, with the given term
// objects (joined JSON) as terms when not empty.
func yearWithTerms(start string, terms string) string {
	body := `{"name":"2028","start_date":"` + start + `T00:00:00Z","end_date":"2028-12-31T00:00:00Z"`
	if terms != "" {
		body += `,"terms":[` + terms + `]`
	}
	return body + "}"
}

func yearTerm(name string, start string, end string, current bool) string {
	return fmt.Sprintf(`{"name":%q,"start_date":"%sT00:00:00Z","end_date":"%sT00:00:00Z","is_current":%t}`, name, start, end, current)
}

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
		{"a year overlapping another of the school is a conflict", adminA, "POST", "/years", yearWithTerms("2027-12-31", ""), 409, "academic year dates overlap another academic year"},
		{"a year name the school has is a conflict", adminA, "POST", "/years", strings.Replace(yearBody, "2027-2028", " 2026 ", 1), 409, "academic year with this name already exists"},
		{"more than 20 terms are refused", adminA, "POST", "/years", yearWithTerms("2028-01-01", strings.TrimSuffix(strings.Repeat(yearTerm("T", "2028-02-01", "2028-02-02", false)+",", 21), ",")), 400, "too many terms"},
		{"two current terms are refused", adminA, "POST", "/years", yearWithTerms("2028-01-01", yearTerm("A", "2028-01-01", "2028-05-31", true)+","+yearTerm("B", "2028-06-01", "2028-12-31", true)), 400, "only one term can be current"},
		{"a term outside its new year is refused", adminA, "POST", "/years", yearWithTerms("2028-01-01", yearTerm("A", "2027-12-01", "2028-05-31", false)), 400, "term dates must lie within the academic year"},
		{"terms sharing a day are a conflict", adminA, "POST", "/years", yearWithTerms("2028-01-01", yearTerm("A", "2028-01-01", "2028-05-31", false)+","+yearTerm("B", "2028-05-31", "2028-12-31", false)), 409, "term dates overlap another term"},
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

// A year created with terms answers 201 with the terms in start date order; without terms the
// answer has no terms key.
func TestAcademicYearRoutes_CreateWithTerms(t *testing.T) {
	t.Parallel()
	app, repo := newYearApp(t)
	status, body := send(t, app, adminA, "POST", "/years", yearWithTerms("2028-01-01",
		yearTerm("Term 2", "2028-06-01", "2028-12-31", false)+","+yearTerm("Term 1", "2028-01-01", "2028-05-31", true)))
	if status != fiber.StatusCreated {
		t.Fatalf("create = %d: %s", status, body)
	}
	var created struct {
		Data domain.AcademicYear `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatal(err)
	}
	if len(created.Data.Terms) != 2 || created.Data.Terms[0].Name != "Term 1" || !created.Data.Terms[0].IsCurrent || created.Data.Terms[1].IsCurrent {
		t.Errorf("terms = %+v, want Term 1 (current) then Term 2", created.Data.Terms)
	}
	for _, term := range created.Data.Terms {
		if stored, ok := repo.terms[term.ID]; !ok || stored.AcademicYearID != created.Data.ID || stored.SchoolID != fixSchoolA {
			t.Errorf("term %s not stored in the new year of the caller's school", term.Name)
		}
	}
	if status, body := send(t, app, adminA, "POST", "/years", `{"name":"2029","start_date":"2029-01-01T00:00:00Z","end_date":"2029-12-31T00:00:00Z"}`); status != fiber.StatusCreated || strings.Contains(body, `"terms"`) {
		t.Errorf("create without terms = %d %s, want 201 with no terms key", status, body)
	}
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

// The internal term lookup answers only the dates of the token's school's terms among the ids; unknown
// and other-school ids are left out, and only a trusted service token is accepted.
func TestInternalTermLookup(t *testing.T) {
	repo := newMockAcademicRepository()
	day := func(m time.Month, d int) time.Time { return time.Date(2026, m, d, 0, 0, 0, 0, time.UTC) }
	repo.terms["t-a1"] = &domain.AcademicTerm{ID: "t-a1", SchoolID: internalSchoolA, AcademicYearID: "y-a", Name: "Term 1", StartDate: day(1, 5), EndDate: day(6, 30)}
	repo.terms["t-a2"] = &domain.AcademicTerm{ID: "t-a2", SchoolID: internalSchoolA, AcademicYearID: "y-a", Name: "Term 2", StartDate: day(7, 1), EndDate: day(12, 20)}
	repo.terms["t-b1"] = &domain.AcademicTerm{ID: "t-b1", SchoolID: internalSchoolB, AcademicYearID: "y-b", Name: "Term 1", StartDate: day(2, 1), EndDate: day(5, 31)}
	app := setupInternalAcademicApp(t, repo)
	manyIDs := make([]string, service.MaxTermLookupIDs+1)
	for i := range manyIDs {
		manyIDs[i] = fmt.Sprintf("t-%d", i)
	}
	trustedA := signAs(t, "assessment-service", "academic-service", internalSchoolA)

	tests := []struct {
		name  string
		query string
		token string
		want  int
		exact string
	}{
		{name: "no token", query: "?ids=t-a1", want: 401},
		{name: "an untrusted caller", query: "?ids=t-a1", token: signAs(t, "finance-service", "academic-service", internalSchoolA), want: 401},
		{name: "the gateway's token", query: "?ids=t-a1", token: signAs(t, "api-gateway", "academic-service", internalSchoolA), want: 401},
		{name: "a token for another service", query: "?ids=t-a1", token: signAs(t, "assessment-service", "member-service", internalSchoolA), want: 401},
		{name: "known ids of the school, by start date; unknown and other-school ids left out", query: "?ids=t-a2,t-b1,t-missing,t-a1,t-a1", token: trustedA, want: 200,
			exact: `{"success":true,"data":[{"id":"t-a1","start_date":"2026-01-05","end_date":"2026-06-30"},{"id":"t-a2","start_date":"2026-07-01","end_date":"2026-12-20"}]}`},
		{name: "the school comes from the token", query: "?ids=t-a1,t-b1", token: signAs(t, "assessment-service", "academic-service", internalSchoolB), want: 200,
			exact: `{"success":true,"data":[{"id":"t-b1","start_date":"2026-02-01","end_date":"2026-05-31"}]}`},
		{name: "no ids is an empty list", query: "?ids=,%20", token: trustedA, want: 200, exact: `{"success":true,"data":[]}`},
		{name: "more than the cap", query: "?ids=" + strings.Join(manyIDs, ","), token: trustedA, want: 400, exact: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/api/v1/internal/terms"+tt.query, nil)
			if tt.token != "" {
				req.Header.Set(servicetoken.Header, tt.token)
			}
			resp, err := app.Test(req, -1)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.want || (tt.exact != "" && string(raw) != tt.exact) {
				t.Errorf("status %d body %s, want %d %s", resp.StatusCode, raw, tt.want, tt.exact)
			}
			if tt.want == 400 && !strings.Contains(string(raw), "at most 100 term ids") {
				t.Errorf("400 body = %s, want the apperr message", raw)
			}
		})
	}
	t.Run("a repository failure is a 500 without its text", func(t *testing.T) {
		failing := newMockAcademicRepository()
		failing.termLookupErr = fmt.Errorf("pq: connection reset")
		req := httptest.NewRequest("GET", "/api/v1/internal/terms?ids=t-a1", nil)
		req.Header.Set(servicetoken.Header, trustedA)
		resp, err := setupInternalAcademicApp(t, failing).Test(req, -1)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 500 || strings.Contains(string(raw), "connection reset") {
			t.Errorf("status %d body %s, want 500 without the cause", resp.StatusCode, raw)
		}
	})
	t.Run("not on the user-token API", func(t *testing.T) {
		resp, err := setupTestAcademicApp(repo).Test(httptest.NewRequest("GET", "/api/v1/internal/terms?ids=t-a1", nil), -1)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Errorf("user-route request = %d, want 404", resp.StatusCode)
		}
	})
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

// editCaller is who sends an edit: a school, a user, a role and the custom permissions their token
// carries (a stored grant).
type editCaller struct {
	school, user, role string
	grants             []string
}

var (
	editAdminA = editCaller{school: fixSchoolA, user: "u-admin-a", role: "SCHOOL_ADMIN"}
	editAdminB = editCaller{school: fixSchoolB, user: "u-admin-b", role: "SCHOOL_ADMIN"}
)

// newEditApp serves the teacher fixture, plus a current term t-a of y-a and t-b of y-b, with the
// caller's grants set as the JWT middleware sets them. It returns the outbox to count events.
func newEditApp(t *testing.T) (*fiber.App, *mockAcademicRepository, *mockOutboxAppender) {
	t.Helper()
	repo := newMockAcademicRepository()
	seedTeacherFixture(repo)
	for _, school := range []struct{ id, key string }{{fixSchoolA, "a"}, {fixSchoolB, "b"}} {
		repo.years["y-"+school.key].IsCurrent = true
		repo.terms["t-"+school.key] = &domain.AcademicTerm{ID: "t-" + school.key, SchoolID: school.id, AcademicYearID: "y-" + school.key,
			Name: "Term 1", StartDate: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC), IsCurrent: true}
	}
	outbox := &mockOutboxAppender{}
	svc := service.NewAcademicService(repo, &mockTxRunner{repo: repo}, outbox, service.WithStaffDirectory(fixtureStaff()))
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("tenant_id", strings.Clone(c.Get("X-Tenant-ID")))
		c.Locals("user_id", strings.Clone(c.Get("X-Test-User")))
		c.Locals("user_role", strings.Clone(c.Get("X-Test-Role")))
		if grants := c.Get("X-Test-Grants"); grants != "" {
			c.Locals(middleware.LocalCustomPermissions, strings.Split(strings.Clone(grants), ","))
		}
		return c.Next()
	})
	handler.NewAcademicHTTPHandler(svc).RegisterRoutes(app.Group("/api/v1"))
	return app, repo, outbox
}

// sendEdit makes one PUT to the academic route path as who and returns the status and body.
func sendEdit(t *testing.T, app *fiber.App, who editCaller, path string, body string) (int, string) {
	t.Helper()
	return sendAs(t, app, who, "PUT", path, body)
}

const (
	yearEditBody    = `{"name":"Renamed","start_date":"2026-01-01T00:00:00Z","end_date":"2027-12-31T00:00:00Z"}`
	termEditBody    = `{"name":"Renamed","start_date":"2026-01-01T00:00:00Z","end_date":"2026-06-30T00:00:00Z"}`
	subjectEditBody = `{"code":"MATH2","name":"Renamed"}`
)

// Only a school admin may edit a year, a term or a subject: a teacher (with or without a stored
// academic:write grant), a student, a parent and a super admin get 403 and change nothing; no user 401.
func TestEditRoutes_OnlySchoolAdminMayEdit(t *testing.T) {
	t.Parallel()
	routes := []struct{ path, body string }{
		{"/years/y-a", yearEditBody}, {"/terms/t-a", termEditBody}, {"/subjects/math-a", subjectEditBody},
	}
	refused := []struct {
		name   string
		who    editCaller
		status int
	}{
		{"teacher", editCaller{school: fixSchoolA, user: "u-a1", role: "TEACHER"}, fiber.StatusForbidden},
		{"teacher granted academic:write", editCaller{school: fixSchoolA, user: "u-a1", role: "TEACHER", grants: []string{"academic:write"}}, fiber.StatusForbidden},
		{"student", editCaller{school: fixSchoolA, user: "u-st", role: "STUDENT"}, fiber.StatusForbidden},
		{"parent", editCaller{school: fixSchoolA, user: "u-pa", role: "PARENT"}, fiber.StatusForbidden},
		{"super admin", editCaller{school: fixSchoolA, user: "u-root", role: "SUPER_ADMIN"}, fiber.StatusForbidden},
		{"no user", editCaller{school: fixSchoolA, role: "SCHOOL_ADMIN"}, fiber.StatusUnauthorized},
	}
	for _, route := range routes {
		app, repo, outbox := newEditApp(t)
		for _, c := range refused {
			if status, body := sendEdit(t, app, c.who, route.path, route.body); status != c.status {
				t.Errorf("%s PUT %s = %d %s, want %d", c.name, route.path, status, body, c.status)
			}
		}
		if repo.years["y-a"].Name != "2026" || repo.terms["t-a"].Name != "Term 1" || repo.subjects["math-a"].Code != "MATH" || len(outbox.appended) != 0 {
			t.Errorf("a refused PUT %s changed a row or stored an event", route.path)
		}
		if status, body := sendEdit(t, app, editAdminA, route.path, route.body); status != fiber.StatusOK || !strings.Contains(body, "Renamed") {
			t.Errorf("school admin PUT %s = %d %s, want 200 with the saved row", route.path, status, body)
		}
	}
}

// Each year and term edit refusal answers its documented status and fixed message.
func TestEditRoutes_YearAndTermRefusalsAnswerTheirStatus(t *testing.T) {
	t.Parallel()
	withTerms := func(terms string) string {
		return `{"name":"2026","start_date":"2026-01-01T00:00:00Z","end_date":"2027-12-31T00:00:00Z","terms":[` + terms + `]}`
	}
	listed := func(id string, start string, end string) string {
		return fmt.Sprintf(`{"id":%q,"name":"Term 1","start_date":"%sT00:00:00Z","end_date":"%sT00:00:00Z"}`, id, start, end)
	}
	tests := []struct {
		name, path, body string
		status           int
		message          string
	}{
		{"bad body", "/years/y-a", `{"name":`, 400, "Invalid request payload"},
		{"missing date", "/years/y-a", `{"name":"2026","start_date":"2026-01-01T00:00:00Z"}`, 400, "start and end dates are required"},
		{"unknown year", "/years/none", yearEditBody, 404, "academic year not found"},
		{"another school's year", "/years/y-b", yearEditBody, 404, "academic year not found"},
		{"unknown listed term", "/years/y-a", withTerms(listed("none", "2026-01-01", "2026-06-30")), 400, "academic term not found"},
		{"another school's listed term", "/years/y-a", withTerms(listed("t-b", "2026-01-01", "2026-06-30")), 400, "academic term not found"},
		{"term listed twice", "/years/y-a", withTerms(listed("t-a", "2026-01-01", "2026-06-30") + "," + listed("t-a", "2026-01-01", "2026-06-30")), 400, "each term may be listed once"},
		{"end before start", "/years/y-a", `{"name":"2026","start_date":"2027-01-01T00:00:00Z","end_date":"2026-01-01T00:00:00Z"}`, 400, "invalid date range"},
		{"listed term outside the year", "/years/y-a", withTerms(listed("t-a", "2025-12-01", "2026-06-30")), 400, "term dates must lie within the academic year"},
		{"year shrinks past its term", "/years/y-a", `{"name":"2026","start_date":"2026-03-01T00:00:00Z","end_date":"2027-12-31T00:00:00Z"}`, 409, "academic year dates must contain its terms"},
		{"unknown term", "/terms/none", termEditBody, 404, "academic term not found"},
		{"another school's term", "/terms/t-b", termEditBody, 404, "academic term not found"},
		{"term outside its year", "/terms/t-a", `{"name":"T","start_date":"2025-12-01T00:00:00Z","end_date":"2026-06-30T00:00:00Z"}`, 400, "term dates must lie within the academic year"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			app, _, outbox := newEditApp(t)
			status, body := sendEdit(t, app, editAdminA, tt.path, tt.body)
			if status != tt.status || !strings.Contains(body, tt.message) {
				t.Errorf("PUT %s = %d %s, want %d %q", tt.path, status, body, tt.status, tt.message)
			}
			if len(outbox.appended) != 0 {
				t.Errorf("a refusal stored %d events", len(outbox.appended))
			}
		})
	}
	t.Run("a term edit that moves its exam window out answers 400 and writes nothing", func(t *testing.T) {
		t.Parallel()
		for _, path := range []string{"/terms/t-a", "/years/y-a"} {
			app, repo, outbox := newEditApp(t)
			examStart, examEnd := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 6, 20, 0, 0, 0, 0, time.UTC)
			repo.terms["t-a"].ExamStartDate, repo.terms["t-a"].ExamEndDate = &examStart, &examEnd
			body := `{"name":"Term 1","start_date":"2026-01-01T00:00:00Z","end_date":"2026-05-31T00:00:00Z"}`
			if path == "/years/y-a" {
				body = withTerms(listed("t-a", "2026-01-01", "2026-05-31"))
			}
			status, answer := sendEdit(t, app, editAdminA, path, body)
			if status != fiber.StatusBadRequest || !strings.Contains(answer, "exam dates must lie within the term") {
				t.Errorf("PUT %s = %d %s, want 400 exam dates must lie within the term", path, status, answer)
			}
			if !repo.terms["t-a"].EndDate.Equal(time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)) || len(outbox.appended) != 0 {
				t.Errorf("PUT %s: a refusal changed the term or stored an event", path)
			}
		}
	})
	t.Run("another school's ID answers like an unknown one", func(t *testing.T) {
		t.Parallel()
		app, _, _ := newEditApp(t)
		for _, pair := range [][2]string{{"/years/y-a", "/years/none"}, {"/terms/t-a", "/terms/none"}, {"/subjects/math-a", "/subjects/none"}} {
			_, foreign := sendEdit(t, app, editAdminB, pair[0], subjectEditBody)
			_, unknown := sendEdit(t, app, editAdminB, pair[1], subjectEditBody)
			if foreign != unknown {
				t.Errorf("%s from school B = %s, unknown = %s; want the same answer", pair[0], foreign, unknown)
			}
		}
	})
}

// A year edit answers the stored year; with terms it adds every term of the year, by start date, and
// stores one event per edited row. The body cannot change is_current, the school or a term's year.
func TestEditRoutes_YearEditAnswersTheStoredRows(t *testing.T) {
	t.Parallel()
	app, repo, outbox := newEditApp(t)
	body := `{"name":"Renamed","start_date":"2026-01-01T00:00:00Z","end_date":"2027-12-31T00:00:00Z","is_current":false,"school_id":"school-b",
		"terms":[{"id":"t-a","name":"Edited","start_date":"2026-02-01T00:00:00Z","end_date":"2026-06-30T00:00:00Z","academic_year_id":"y-b","is_current":false}]}`
	status, answer := sendEdit(t, app, editAdminA, "/years/y-a", body)
	if status != fiber.StatusOK {
		t.Fatalf("edit = %d %s", status, answer)
	}
	var got struct {
		Data domain.AcademicYear `json:"data"`
	}
	if err := json.Unmarshal([]byte(answer), &got); err != nil {
		t.Fatal(err)
	}
	if got.Data.Name != "Renamed" || len(got.Data.Terms) != 1 || got.Data.Terms[0].Name != "Edited" {
		t.Errorf("answer = %+v, want the renamed year with its edited term", got.Data)
	}
	year, term := repo.years["y-a"], repo.terms["t-a"]
	if !year.IsCurrent || year.SchoolID != fixSchoolA || !term.IsCurrent || term.AcademicYearID != "y-a" || term.SchoolID != fixSchoolA {
		t.Errorf("the edit changed protected fields: year %+v, term %+v", year, term)
	}
	types := []string{}
	for _, evt := range outbox.appended {
		types = append(types, evt.Type)
		var payload struct {
			ActorUserID string `json:"actor_user_id"`
		}
		if err := json.Unmarshal(evt.Payload, &payload); err != nil || payload.ActorUserID != editAdminA.user {
			t.Errorf("%s actor = %q (%v), want the caller's user ID %q", evt.Type, payload.ActorUserID, err, editAdminA.user)
		}
	}
	if strings.Join(types, ",") != domain.EventAcademicYearUpdated+","+domain.EventAcademicTermUpdated {
		t.Errorf("events = %v, want the year's then the term's update", types)
	}
	if _, answer := sendEdit(t, app, editAdminA, "/years/y-a", yearEditBody); strings.Contains(answer, `"terms"`) {
		t.Errorf("an edit without terms answers terms: %s", answer)
	}
}
