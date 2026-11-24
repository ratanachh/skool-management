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

// TestQA_StudentDashboard_GetDashboard_RoleBehavior verifies that GET / renders the real
// student dashboard for STUDENT, while other roles' GET / routing is completely unchanged
// and never invokes student portal endpoints (INC1-22, T-22 scope check).
func TestQA_StudentDashboard_GetDashboard_RoleBehavior(t *testing.T) {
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

// TestQA_StudentDashboard_TokenForwarding verifies that the student's bearer token from cookies
// is strictly forwarded to all upstream portal endpoints for multi-tenancy and role isolation (INC1-22).
func TestQA_StudentDashboard_TokenForwarding(t *testing.T) {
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

// TestQA_StudentDashboard_HeaderClassSectionVariations tests the rendering of class and section
// in the header when only one or neither is present (W7).
func TestQA_StudentDashboard_HeaderClassSectionVariations(t *testing.T) {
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

// TestQA_StudentDashboard_HomeworkFilteringAndDueSorting tests that due soon items are correctly
// filtered (past window, submitted, missing assignment) and sorted (overdue first, then soonest) (INC1-22).
func TestQA_StudentDashboard_HomeworkFilteringAndDueSorting(t *testing.T) {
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
