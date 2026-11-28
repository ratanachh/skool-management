package handler_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
)

const (
	studentHomeProfilePath    = "/api/v1/student/me"
	studentHomeAttendancePath = "/api/v1/student/attendance"
	studentHomeHomeworkPath   = "/api/v1/student/homework"
)

// studentHomeGateway serves the student portal endpoints used by the student dashboard.
type studentHomeGateway struct {
	mu         sync.Mutex
	calls      map[string]int
	authHeader map[string]string
	profile    domain.PortalStudent
	attendance domain.PortalAttendanceView
	homework   []domain.PortalHomeworkItem
	// status overrides keyed by URL path; a non-zero value answers with that status.
	fail map[string]int
}

func newStudentHomeGateway() *studentHomeGateway {
	now := time.Now()
	return &studentHomeGateway{
		calls:      make(map[string]int),
		authHeader: make(map[string]string),
		profile: domain.PortalStudent{
			ID: "stu-9", AdmissionNumber: "ADM-9001", FirstName: "Chenda", LastName: "Keo",
			ClassName: "Grade Eight", SectionName: "Lotus",
		},
		attendance: domain.PortalAttendanceView{Stats: &domain.PortalAttendanceStats{
			StudentID: "stu-9", TotalDaysRecorded: 53, PresentDays: 47, AbsentDays: 4, LateDays: 2, AttendancePercentage: 88.68,
		}},
		homework: []domain.PortalHomeworkItem{
			// due in 3 days, not submitted -> listed
			{Assignment: &domain.PortalAssignment{ID: "a-1", Title: "Fractions worksheet", SubjectName: "Mathematics", DueDate: now.Add(72 * time.Hour)}},
			// overdue, not submitted -> listed first with the Overdue marker
			{Assignment: &domain.PortalAssignment{ID: "a-2", Title: "River essay", SubjectName: "Khmer Literature", DueDate: now.Add(-48 * time.Hour)}},
			// submitted -> not listed
			{
				Assignment: &domain.PortalAssignment{ID: "a-3", Title: "Plant cell diagram", SubjectName: "Biology", DueDate: now.Add(24 * time.Hour)},
				Submission: &domain.PortalSubmission{ID: "s-3", AssignmentID: "a-3", Status: "SUBMITTED"},
			},
			// due in 20 days -> outside the 7-day window
			{Assignment: &domain.PortalAssignment{ID: "a-4", Title: "Term project", SubjectName: "History", DueDate: now.Add(20 * 24 * time.Hour)}},
		},
		fail: make(map[string]int),
	}
}

func (g *studentHomeGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	g.calls[r.URL.Path]++
	g.authHeader[r.URL.Path] = r.Header.Get("Authorization")
	status := g.fail[r.URL.Path]
	g.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	if status != 0 {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": rawPortalError})
		return
	}

	var data any
	switch r.URL.Path {
	case studentHomeProfilePath:
		data = g.profile
	case studentHomeAttendancePath:
		data = g.attendance
	case studentHomeHomeworkPath:
		data = g.homework
	default:
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "not found"})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
}

func (g *studentHomeGateway) callCount(path string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls[path]
}

func (g *studentHomeGateway) authFor(path string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.authHeader[path]
}

// Every figure and name the old mock student pages showed (W7).
var studentHomeMockFigures = []string{
	"3.92", "Top 5% of Cohort", "6 Active", "18 Total Credits", "3 Tasks", "Physics &amp; History", "99.1%",
	"1 excused absence", "Advanced Physics 101", "PHY-301", "Sarah Jenkins", "Room 402", "96.5% (A)", "4 Credits",
}

func TestStudentHomeDashboard_DataFromPortal(t *testing.T) {
	for _, path := range []string{"/student/", "/"} {
		t.Run(path, func(t *testing.T) {
			gw := newStudentHomeGateway()
			app := parentApp(t, gw)

			status, body := getAs(t, app, "student", path)
			if status != http.StatusOK {
				t.Fatalf("expected 200, got %d", status)
			}
			assertContains(t, body,
				// profile: name and class from /student/me, not the JWT name
				"Hello, Chenda Keo", "Grade Eight · Lotus",
				// attendance summary
				`data-testid="attendance-block"`, "88.7%", ">47<", ">4<", ">2<",
				// due soon: overdue and within 7 days, not submitted
				`data-testid="due-soon"`, "Fractions worksheet", "Mathematics", "River essay", "Khmer Literature", "Overdue",
				`href="/student/assignments"`, "All assignments",
			)
			assertNotContains(t, body, "Plant cell diagram", "Term project", "Hello, Sophea Lim")
			assertNotContains(t, body, studentHomeMockFigures...)
			if strings.Index(body, "River essay") > strings.Index(body, "Fractions worksheet") {
				t.Errorf("due soon must be ordered by due date (overdue first)")
			}
			if strings.Count(body, ">Overdue<") != 1 {
				t.Errorf("only the overdue item carries the Overdue badge")
			}
			for _, p := range []string{studentHomeProfilePath, studentHomeAttendancePath, studentHomeHomeworkPath} {
				if gw.callCount(p) != 1 {
					t.Errorf("%s called %d times, want 1", p, gw.callCount(p))
				}
				if !strings.HasPrefix(gw.authFor(p), "Bearer ") || len(gw.authFor(p)) <= len("Bearer ") {
					t.Errorf("%s must be called with the request's bearer token", p)
				}
			}
		})
	}
}

func TestStudentHomeDashboard_Khmer(t *testing.T) {
	gw := newStudentHomeGateway()
	app := parentApp(t, gw)

	_, body := getAs(t, app, "student", "/student/", "km")
	assertContains(t, body, "សួស្តី Chenda Keo", "វត្តមាន", "ហួសកំណត់", "កិច្ចការទាំងអស់")
	assertNotContains(t, body, "Hello,", "All assignments", "Overdue")
}

func TestStudentHomeDashboard_EmptyStates(t *testing.T) {
	cases := []struct {
		name       string
		attendance domain.PortalAttendanceView
	}{
		{"zero stats", domain.PortalAttendanceView{Stats: &domain.PortalAttendanceStats{StudentID: "stu-9"}}},
		{"no stats", domain.PortalAttendanceView{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gw := newStudentHomeGateway()
			gw.attendance = tc.attendance
			gw.homework = []domain.PortalHomeworkItem{}
			app := parentApp(t, gw)

			status, body := getAs(t, app, "student", "/student/")
			if status != http.StatusOK {
				t.Fatalf("expected 200, got %d", status)
			}
			assertContains(t, body, "No attendance recorded yet", "No homework due", "Hello, Chenda Keo")
			assertNotContains(t, body, "0.0%", `data-testid="due-soon"`, `data-testid="list-error"`)
			assertNotContains(t, body, studentHomeMockFigures...)
		})
	}
}

func TestStudentHomeDashboard_OnlySubmittedOrLaterHomeworkIsEmpty(t *testing.T) {
	gw := newStudentHomeGateway()
	gw.homework = gw.homework[2:] // submitted one and the one due in 20 days
	app := parentApp(t, gw)

	_, body := getAs(t, app, "student", "/student/")
	assertContains(t, body, "No homework due")
	assertNotContains(t, body, "Plant cell diagram", "Term project")
}

func TestStudentHomeDashboard_BlockErrors(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Run("attendance fails, others render", func(t *testing.T) {
				gw := newStudentHomeGateway()
				gw.fail[studentHomeAttendancePath] = status
				app := parentApp(t, gw)

				code, body := getAs(t, app, "student", "/student/")
				if code != http.StatusOK {
					t.Fatalf("expected 200, got %d", code)
				}
				assertContains(t, body, "Something went wrong", "Hello, Chenda Keo", "Fractions worksheet")
				assertNotContains(t, body, rawPortalError, "pq:", "88.7%", "No attendance recorded yet")
				if n := strings.Count(body, `data-testid="list-error"`); n != 1 {
					t.Errorf("expected 1 block error, got %d", n)
				}
			})
			t.Run("homework fails, others render", func(t *testing.T) {
				gw := newStudentHomeGateway()
				gw.fail[studentHomeHomeworkPath] = status
				app := parentApp(t, gw)

				_, body := getAs(t, app, "student", "/student/")
				assertContains(t, body, "Something went wrong", "88.7%", "Grade Eight · Lotus")
				assertNotContains(t, body, rawPortalError, "Fractions worksheet", "No homework due")
			})
			t.Run("profile fails, falls back to the account name", func(t *testing.T) {
				gw := newStudentHomeGateway()
				gw.fail[studentHomeProfilePath] = status
				app := parentApp(t, gw)

				_, body := getAs(t, app, "student", "/student/")
				assertContains(t, body, `data-testid="profile-error"`, "Hello, Sophea Lim", "88.7%", "Fractions worksheet")
				assertNotContains(t, body, rawPortalError, "Grade Eight")
			})
			t.Run("all fail", func(t *testing.T) {
				gw := newStudentHomeGateway()
				for _, p := range []string{studentHomeProfilePath, studentHomeAttendancePath, studentHomeHomeworkPath} {
					gw.fail[p] = status
				}
				app := parentApp(t, gw)

				code, body := getAs(t, app, "student", "/student/")
				if code != http.StatusOK {
					t.Fatalf("expected 200, got %d", code)
				}
				if n := strings.Count(body, `data-testid="list-error"`); n != 2 {
					t.Errorf("expected 2 block errors, got %d", n)
				}
				assertContains(t, body, `data-testid="profile-error"`)
				assertNotContains(t, body, rawPortalError, "pq:")
				assertNotContains(t, body, studentHomeMockFigures...)
			})
		})
	}
}

func TestStudentHomeNotAvailablePages(t *testing.T) {
	cases := []struct {
		path string
		en   string
		km   string
	}{
		{"/student/courses", "Your courses will be shown here in a later update.", "មុខវិជ្ជារបស់អ្នកនឹងបង្ហាញនៅទីនេះ"},
		{"/student/schedule", "Your timetable will be shown here in a later update.", "កាលវិភាគរបស់អ្នកនឹងបង្ហាញនៅទីនេះ"},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			gw := newStudentHomeGateway()
			app := parentApp(t, gw)

			status, body := getAs(t, app, "student", tc.path)
			if status != http.StatusOK {
				t.Fatalf("expected 200, got %d", status)
			}
			assertContains(t, body, `data-testid="not-available"`, tc.en)
			assertNotContains(t, body, `data-testid="list-error"`, "<table")
			assertNotContains(t, body, studentHomeMockFigures...)
			assertNotContains(t, body, "Chenda Keo", "Mathematics", "88.7%")

			_, kmBody := getAs(t, app, "student", tc.path, "km")
			assertContains(t, kmBody, `data-testid="not-available"`, tc.km)

			// No portal call is needed: nothing on these pages comes from data.
			for _, p := range []string{studentHomeProfilePath, studentHomeAttendancePath, studentHomeHomeworkPath} {
				if gw.callCount(p) != 0 {
					t.Errorf("%s must not call %s", tc.path, p)
				}
			}
		})
	}
}

func TestStudentHomePages_ForbiddenForOtherRoles(t *testing.T) {
	gw := newStudentHomeGateway()
	app := parentApp(t, gw)
	for _, role := range []string{"school_admin", "teacher", "parent", "superadmin"} {
		for _, path := range []string{"/student/", "/student/courses", "/student/schedule"} {
			t.Run(role+path, func(t *testing.T) {
				status, body := getAs(t, app, role, path)
				if status != http.StatusNotFound && status != http.StatusForbidden {
					t.Errorf("expected 403/404, got %d", status)
				}
				assertNotContains(t, body, "Chenda Keo", "Fractions worksheet")
			})
		}
	}
	if gw.callCount(studentHomeProfilePath) != 0 {
		t.Errorf("other roles must not reach the student portal")
	}
}

// TestStudentHomeDashboard_SubjectNamesShownWithFallback checks that the dashboard shows the
// subject names the backend sends and still answers 200 when subject_name is empty.
func TestStudentHomeDashboard_SubjectNamesShownWithFallback(t *testing.T) {
	gw := newStudentHomeGateway()
	app := parentApp(t, gw)

	status, body := getAs(t, app, "student", "/student/")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if !strings.Contains(body, "Mathematics") || !strings.Contains(body, "Khmer Literature") {
		t.Errorf("expected due-soon subject names on student dashboard")
	}

	for i := range gw.homework {
		gw.homework[i].Assignment.SubjectName = ""
	}
	status, body = getAs(t, app, "student", "/student/")
	if status != http.StatusOK {
		t.Fatalf("empty subject_name status = %d, want 200", status)
	}
	if !strings.Contains(body, "Fractions worksheet") {
		t.Errorf("expected homework title to render even without subject name")
	}
}

// TestStudentHomeDashboard_RoleBehavior verifies that GET / renders the real
// student dashboard for STUDENT, while other roles' GET / routing is completely unchanged
// and never invokes student portal endpoints (INC1-22, T-22 scope check).
func TestStudentHomeDashboard_RoleBehavior(t *testing.T) {
	gw := newStudentHomeGateway()
	app := parentApp(t, gw)

	// 1. As STUDENT on GET /: renders real student dashboard.
	status, body := getAs(t, app, "student", "/")
	if status != http.StatusOK {
		t.Fatalf("expected 200 for student on GET /, got %d", status)
	}
	assertContains(t, body,
		"Hello, Chenda Keo",
		"Grade Eight · Lotus",
		`data-testid="attendance-block"`,
		"88.7%",
		`data-testid="due-soon"`,
		"Fractions worksheet",
	)
	assertNotContains(t, body, studentHomeMockFigures...)
	if gw.callCount(studentHomeProfilePath) == 0 {
		t.Errorf("student on GET / must invoke /student/me")
	}
	if gw.callCount(studentHomeAttendancePath) == 0 {
		t.Errorf("student on GET / must invoke /student/attendance")
	}
	if gw.callCount(studentHomeHomeworkPath) == 0 {
		t.Errorf("student on GET / must invoke /student/homework")
	}

	// Reset calls count
	gw.mu.Lock()
	gw.calls = make(map[string]int)
	gw.mu.Unlock()

	// 2. As TEACHER on GET /: renders teacher portal, never invokes student portal endpoints.
	tStatus, tBody := getAs(t, app, "teacher", "/")
	if tStatus != http.StatusOK {
		t.Fatalf("expected 200 for teacher on GET /, got %d", tStatus)
	}
	assertContains(t, tBody, "Teacher Hub")
	assertNotContains(t, tBody, "Hello, Chenda Keo", "Grade Eight · Lotus", `data-testid="attendance-block"`)
	if count := gw.callCount(studentHomeProfilePath) + gw.callCount(studentHomeAttendancePath) + gw.callCount(studentHomeHomeworkPath); count != 0 {
		t.Errorf("teacher on GET / must not invoke student portal endpoints, got %d calls", count)
	}

	// 3. As PARENT on GET /: renders parent portal, never invokes student portal endpoints.
	pStatus, pBody := getAs(t, app, "parent", "/")
	if pStatus != http.StatusOK {
		t.Fatalf("expected 200 for parent on GET /, got %d", pStatus)
	}
	assertContains(t, pBody, "Parent Portal")
	assertNotContains(t, pBody, "Hello, Chenda Keo", `data-testid="attendance-block"`)
	if count := gw.callCount(studentHomeProfilePath) + gw.callCount(studentHomeAttendancePath) + gw.callCount(studentHomeHomeworkPath); count != 0 {
		t.Errorf("parent on GET / must not invoke student portal endpoints, got %d calls", count)
	}

	// 4. As SCHOOL_ADMIN on GET /: renders admin portal, never invokes student portal endpoints.
	aStatus, aBody := getAs(t, app, "school_admin", "/")
	if aStatus != http.StatusOK {
		t.Fatalf("expected 200 for school_admin on GET /, got %d", aStatus)
	}
	assertContains(t, aBody, "Skool Admin")
	assertNotContains(t, aBody, "Hello, Chenda Keo", `data-testid="attendance-block"`)
	if count := gw.callCount(studentHomeProfilePath) + gw.callCount(studentHomeAttendancePath) + gw.callCount(studentHomeHomeworkPath); count != 0 {
		t.Errorf("school_admin on GET / must not invoke student portal endpoints, got %d calls", count)
	}

	// 5. As SUPERADMIN on GET /: renders superadmin portal, never invokes student portal endpoints.
	saStatus, saBody := getAs(t, app, "superadmin", "/")
	if saStatus != http.StatusOK {
		t.Fatalf("expected 200 for superadmin on GET /, got %d", saStatus)
	}
	assertContains(t, saBody, "Super Admin")
	assertNotContains(t, saBody, "Hello, Chenda Keo", `data-testid="attendance-block"`)
	if count := gw.callCount(studentHomeProfilePath) + gw.callCount(studentHomeAttendancePath) + gw.callCount(studentHomeHomeworkPath); count != 0 {
		t.Errorf("superadmin on GET / must not invoke student portal endpoints, got %d calls", count)
	}
}

// TestStudentHomeDashboard_TokenForwarding verifies that the student's bearer token from cookies
// is strictly forwarded to all upstream portal endpoints for multi-tenancy and role isolation (INC1-22).
func TestStudentHomeDashboard_TokenForwarding(t *testing.T) {
	var mu sync.Mutex
	authHeaders := make(map[string]string)

	gwSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		authHeaders[r.URL.Path] = r.Header.Get("Authorization")
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/student/me":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": domain.PortalStudent{
					ID:        "stu-qa-token",
					FirstName: "Dara",
					LastName:  "Sok",
					ClassName: "Grade 10",
				},
			})
		case "/api/v1/student/attendance":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": &domain.PortalAttendanceView{
					Stats: &domain.PortalAttendanceStats{
						StudentID:            "stu-qa-token",
						TotalDaysRecorded:    20,
						PresentDays:          19,
						AttendancePercentage: 95.0,
					},
				},
			})
		case "/api/v1/student/homework":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    []domain.PortalHomeworkItem{},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gwSrv.Close()

	cfg := newTestConfig(gwSrv.URL)
	app := fiber.New()
	app.Use(middleware.I18n())
	handler.NewDashboardHandler(cfg, client.NewGatewayClientWithHTTP(cfg, gwSrv.Client())).SetupRoutes(app)

	expectedToken := makeHandlerTestJWT("student", "student.qa", "Dara Sok", "QA Test School")
	req := httptest.NewRequest(http.MethodGet, "/student/", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: expectedToken})

	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	mu.Lock()
	defer mu.Unlock()

	expectedAuth := "Bearer " + expectedToken
	expectedPaths := []string{
		"/api/v1/student/me",
		"/api/v1/student/attendance",
		"/api/v1/student/homework",
	}

	for _, path := range expectedPaths {
		gotAuth := authHeaders[path]
		if gotAuth != expectedAuth {
			t.Errorf("path %s: expected Authorization %q, got %q", path, expectedAuth, gotAuth)
		}
	}
}

// TestStudentHomeDashboard_HeaderClassSectionVariations tests the rendering of class and section
// in the header when only one or neither is present (W7).
func TestStudentHomeDashboard_HeaderClassSectionVariations(t *testing.T) {
	cases := []struct {
		name        string
		className   string
		sectionName string
		expected    string
		notExpected string
	}{
		{
			name:        "both class and section",
			className:   "Grade 9",
			sectionName: "Lotus",
			expected:    "Grade 9 · Lotus",
			notExpected: "Grade 9 · Lotus ·",
		},
		{
			name:        "only class",
			className:   "Grade 9",
			sectionName: "",
			expected:    "Grade 9",
			notExpected: "Grade 9 ·",
		},
		{
			name:        "only section",
			className:   "",
			sectionName: "Lotus",
			expected:    "Lotus",
			notExpected: "· Lotus",
		},
		{
			name:        "neither class nor section",
			className:   "",
			sectionName: "",
			expected:    "",
			notExpected: "·",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gw := newStudentHomeGateway()
			gw.profile.ClassName = tc.className
			gw.profile.SectionName = tc.sectionName
			app := parentApp(t, gw)

			status, body := getAs(t, app, "student", "/student/")
			if status != http.StatusOK {
				t.Fatalf("expected 200, got %d", status)
			}
			if tc.expected != "" {
				assertContains(t, body, tc.expected)
			}
			if tc.notExpected != "" {
				assertNotContains(t, body, tc.notExpected)
			}
		})
	}
}

// TestStudentHomeDashboard_HomeworkFilteringAndDueSorting tests that due soon items are correctly
// filtered (past window, submitted, missing assignment) and sorted (overdue first, then soonest) (INC1-22).
func TestStudentHomeDashboard_HomeworkFilteringAndDueSorting(t *testing.T) {
	now := time.Now()
	gw := newStudentHomeGateway()
	gw.homework = []domain.PortalHomeworkItem{
		// 1. Due in 5 days, not submitted -> included
		{Assignment: &domain.PortalAssignment{ID: "hw-5d", Title: "Physics Problem Set", SubjectName: "Physics", DueDate: now.Add(5 * 24 * time.Hour)}},
		// 2. Overdue by 1 day, not submitted -> included first with Overdue
		{Assignment: &domain.PortalAssignment{ID: "hw-od", Title: "Chemistry Lab Report", SubjectName: "Chemistry", DueDate: now.Add(-24 * time.Hour)}},
		// 3. Due in 2 days, not submitted -> included second
		{Assignment: &domain.PortalAssignment{ID: "hw-2d", Title: "History Reading", SubjectName: "History", DueDate: now.Add(2 * 24 * time.Hour)}},
		// 4. Due in 8 days -> outside 7-day window -> excluded
		{Assignment: &domain.PortalAssignment{ID: "hw-8d", Title: "Literature Book Review", SubjectName: "Literature", DueDate: now.Add(8 * 24 * time.Hour)}},
		// 5. Due in 1 day but already submitted -> excluded
		{
			Assignment: &domain.PortalAssignment{ID: "hw-sub", Title: "Math Quiz Prep", SubjectName: "Math", DueDate: now.Add(24 * time.Hour)},
			Submission: &domain.PortalSubmission{ID: "sub-1", Status: "SUBMITTED"},
		},
		// 6. Zero due date -> excluded
		{Assignment: &domain.PortalAssignment{ID: "hw-zero", Title: "Art Portfolio", SubjectName: "Art", DueDate: time.Time{}}},
		// 7. Nil assignment -> excluded
		{Assignment: nil},
	}
	app := parentApp(t, gw)

	status, body := getAs(t, app, "student", "/student/")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}

	// Verify presence of included items
	assertContains(t, body, "Chemistry Lab Report", "History Reading", "Physics Problem Set")
	// Verify absence of excluded items
	assertNotContains(t, body, "Literature Book Review", "Math Quiz Prep", "Art Portfolio")

	// Verify order: Chemistry Lab Report (overdue) < History Reading (2d) < Physics Problem Set (5d)
	idxChem := strings.Index(body, "Chemistry Lab Report")
	idxHist := strings.Index(body, "History Reading")
	idxPhys := strings.Index(body, "Physics Problem Set")

	if !(idxChem < idxHist && idxHist < idxPhys) {
		t.Errorf("expected due soon ordering: overdue < 2d < 5d; got chem=%d, hist=%d, phys=%d", idxChem, idxHist, idxPhys)
	}
}
