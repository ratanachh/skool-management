package handler_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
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
