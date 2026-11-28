package handler_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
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
	studentAssignmentsHomeworkPath = "/api/v1/student/homework"
	studentAssignmentsRawError     = "pq: relation assignment_submissions does not exist at 10.0.0.9:5432"
)

// studentAssignmentsGateway fakes the student homework endpoints of the API gateway.
type studentAssignmentsGateway struct {
	mu          sync.Mutex
	calls       map[string]int
	homework    []domain.PortalHomeworkItem
	submissions map[string]*domain.PortalSubmission
	fail        map[string]int
}

func newStudentAssignmentsGateway() *studentAssignmentsGateway {
	return &studentAssignmentsGateway{
		calls:       map[string]int{},
		homework:    []domain.PortalHomeworkItem{},
		submissions: map[string]*domain.PortalSubmission{},
		fail:        map[string]int{},
	}
}

func (g *studentAssignmentsGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls[r.URL.Path]++
	w.Header().Set("Content-Type", "application/json")

	if status := g.fail[r.URL.Path]; status != 0 {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": studentAssignmentsRawError})
		return
	}

	path := r.URL.Path
	var data any
	switch {
	case path == studentAssignmentsHomeworkPath:
		data = g.homework
	case strings.HasPrefix(path, studentAssignmentsHomeworkPath+"/") && strings.HasSuffix(path, "/submission"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, studentAssignmentsHomeworkPath+"/"), "/submission")
		sub, ok := g.submissions[id]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "submission not found"})
			return
		}
		data = sub
	default:
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "not found"})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
}

func (g *studentAssignmentsGateway) callCount(path string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls[path]
}

func studentAssignmentsApp(t *testing.T, gateway http.Handler) *fiber.App {
	t.Helper()
	srv := httptest.NewServer(gateway)
	t.Cleanup(srv.Close)
	cfg := newTestConfig(srv.URL)
	app := fiber.New()
	app.Use(middleware.I18n())
	handler.NewDashboardHandler(cfg, client.NewGatewayClientWithHTTP(cfg, srv.Client())).SetupRoutes(app)
	return app
}

func studentAssignmentsSubmissionPath(id string) string {
	return studentAssignmentsHomeworkPath + "/" + id + "/submission"
}

func studentAssignmentsFloat(v float64) *float64 { return &v }

// studentAssignmentsSeed gives the gateway three homework items: one overdue and not submitted,
// one due in the future and not submitted, and one graded.
func studentAssignmentsSeed(g *studentAssignmentsGateway) {
	past := time.Now().AddDate(0, 0, -10).UTC().Truncate(24 * time.Hour)
	future := time.Now().AddDate(0, 0, 10).UTC().Truncate(24 * time.Hour)
	g.homework = []domain.PortalHomeworkItem{
		{Assignment: &domain.PortalAssignment{ID: "hw-future", Title: "Essay on Angkor Wat", SubjectName: "Khmer Literature", DueDate: future, Status: "PUBLISHED", Description: "Write about the temple's history."}},
		{Assignment: &domain.PortalAssignment{ID: "hw-overdue", Title: "Fractions worksheet", SubjectName: "Mathematics", DueDate: past, Status: "PUBLISHED"}},
		{
			Assignment: &domain.PortalAssignment{ID: "hw-graded", Title: "Plant cell diagram", SubjectName: "Biology", DueDate: past.AddDate(0, 0, -5), Status: "PUBLISHED", MaxMarks: 20},
			Submission: &domain.PortalSubmission{ID: "sub-1", AssignmentID: "hw-graded", Status: "GRADED"},
		},
	}
	g.submissions["hw-graded"] = &domain.PortalSubmission{
		ID: "sub-1", AssignmentID: "hw-graded", Status: "GRADED",
		SubmittedAt:   time.Date(2026, 10, 3, 14, 30, 0, 0, time.UTC),
		MarksObtained: studentAssignmentsFloat(17.5), MaxMarks: 20,
		Feedback: "Clear labels, check the nucleus.",
	}
}

// Figures from the old mock assignments page (W7).
var studentAssignmentsMockFigures = []string{"3 Tasks", "24 Tasks", "95.2%", "Due this week", "Submitted on time", "Top percentile", "Average Score"}

var studentAssignmentsSubmitControls = []string{`type="file"`, "<textarea", `action="/student/assignments`, `hx-post="/student/assignments`}

func TestStudentAssignments_ListWithOverdueMarking(t *testing.T) {
	gw := newStudentAssignmentsGateway()
	studentAssignmentsSeed(gw)
	app := studentAssignmentsApp(t, gw)

	status, body := getAs(t, app, "student", "/student/assignments")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	for _, want := range []string{
		"Fractions worksheet", "Mathematics", "Essay on Angkor Wat", "Khmer Literature", "Plant cell diagram", "Biology",
		time.Now().AddDate(0, 0, -10).UTC().Format("2006-01-02"),
		"Not submitted", "Graded", "Overdue",
		`href="/student/assignments/hw-overdue"`, `href="/student/assignments/hw-graded"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("list must contain %q", want)
		}
	}
	if n := strings.Count(body, `data-overdue="true"`); n != 1 {
		t.Errorf("exactly one item (past due, not submitted) must be marked overdue, got %d", n)
	}
	overdueRow := regexp.MustCompile(`(?s)data-overdue="true".*?</li>`).FindString(body)
	if !strings.Contains(overdueRow, "Fractions worksheet") {
		t.Errorf("the overdue mark must be on the not-submitted past-due item")
	}
	// Soonest due first: graded (oldest) < overdue < future.
	if !(strings.Index(body, "Plant cell diagram") < strings.Index(body, "Fractions worksheet") &&
		strings.Index(body, "Fractions worksheet") < strings.Index(body, "Essay on Angkor Wat")) {
		t.Errorf("items must be sorted by due date")
	}
	assertNotContains(t, body, studentAssignmentsMockFigures...)
	assertNotContains(t, body, studentAssignmentsSubmitControls...)
	assertNotContains(t, body, studentAssignmentsRawError)
}

func TestStudentAssignments_FilterTabs(t *testing.T) {
	gw := newStudentAssignmentsGateway()
	studentAssignmentsSeed(gw)
	app := studentAssignmentsApp(t, gw)

	tests := []struct {
		name    string
		path    string
		want    []string
		notWant []string
		current string
	}{
		{"all", "/student/assignments?filter=all", []string{"Fractions worksheet", "Essay on Angkor Wat", "Plant cell diagram"}, nil, "filter=all"},
		{"unknown filter falls back to all", "/student/assignments?filter=bogus", []string{"Fractions worksheet", "Plant cell diagram"}, nil, "filter=all"},
		{"to do", "/student/assignments?filter=todo", []string{"Fractions worksheet", "Essay on Angkor Wat"}, []string{"Plant cell diagram"}, "filter=todo"},
		{"done", "/student/assignments?filter=done", []string{"Plant cell diagram"}, []string{"Fractions worksheet", "Essay on Angkor Wat"}, "filter=done"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := getAs(t, app, "student", tt.path)
			if status != http.StatusOK {
				t.Fatalf("expected 200, got %d", status)
			}
			for _, w := range tt.want {
				if !strings.Contains(body, w) {
					t.Errorf("must contain %q", w)
				}
			}
			assertNotContains(t, body, tt.notWant...)
			if !strings.Contains(body, `href="/student/assignments?`+tt.current+`" aria-current="page"`) {
				t.Errorf("tab %s must be marked current", tt.current)
			}
		})
	}
}

func TestStudentAssignments_FilteredEmpty(t *testing.T) {
	gw := newStudentAssignmentsGateway()
	studentAssignmentsSeed(gw)
	gw.homework = gw.homework[:2] // nothing submitted
	app := studentAssignmentsApp(t, gw)

	_, body := getAs(t, app, "student", "/student/assignments?filter=done")
	if !strings.Contains(body, "No homework matches this filter") {
		t.Errorf("filtered-empty state missing")
	}
	if strings.Contains(body, "No homework assigned yet") {
		t.Errorf("filtered-empty must not show the no-homework state")
	}
}

func TestStudentAssignments_Empty(t *testing.T) {
	for _, tc := range []struct{ lang, want string }{
		{"en", "No homework assigned yet"},
		{"km", "មិនទាន់មានកិច្ចការផ្ទះត្រូវបានចាត់ឱ្យនៅឡើយទេ"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			app := studentAssignmentsApp(t, newStudentAssignmentsGateway())
			status, body := getAs(t, app, "student", "/student/assignments", tc.lang)
			if status != http.StatusOK {
				t.Fatalf("expected 200, got %d", status)
			}
			if !strings.Contains(body, tc.want) || !strings.Contains(body, `data-testid="list-empty"`) {
				t.Errorf("empty state %q missing", tc.want)
			}
			if strings.Contains(body, `data-testid="assignment-row"`) {
				t.Errorf("empty list must render no rows")
			}
			assertNotContains(t, body, studentAssignmentsMockFigures...)
		})
	}
}

func TestStudentAssignments_ListErrors(t *testing.T) {
	for _, code := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable, http.StatusBadRequest} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			gw := newStudentAssignmentsGateway()
			studentAssignmentsSeed(gw)
			gw.fail[studentAssignmentsHomeworkPath] = code
			app := studentAssignmentsApp(t, gw)

			status, body := getAs(t, app, "student", "/student/assignments")
			if status != http.StatusOK {
				t.Fatalf("expected 200 page with error state, got %d", status)
			}
			if !strings.Contains(body, `data-testid="list-error"`) {
				t.Errorf("error state missing")
			}
			assertNotContains(t, body, studentAssignmentsRawError, "No homework assigned yet", "Fractions worksheet")
			assertNotContains(t, body, studentAssignmentsMockFigures...)
		})
	}
}

func TestStudentAssignmentDetail_SubmissionShown(t *testing.T) {
	gw := newStudentAssignmentsGateway()
	studentAssignmentsSeed(gw)
	app := studentAssignmentsApp(t, gw)

	status, body := getAs(t, app, "student", "/student/assignments/hw-graded")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	for _, want := range []string{"Plant cell diagram", "Biology", "Your submission", "2026-10-03 14:30", "Graded", "17.5 / 20", "Clear labels, check the nucleus."} {
		if !strings.Contains(body, want) {
			t.Errorf("detail must contain %q", want)
		}
	}
	assertNotContains(t, body, "Not submitted yet", "Overdue", studentAssignmentsRawError)
	assertNotContains(t, body, studentAssignmentsSubmitControls...)
	if gw.callCount(studentAssignmentsSubmissionPath("hw-graded")) != 1 {
		t.Errorf("detail must read the submission endpoint once")
	}
}

func TestStudentAssignmentDetail_SubmittedNotGraded(t *testing.T) {
	gw := newStudentAssignmentsGateway()
	studentAssignmentsSeed(gw)
	gw.submissions["hw-future"] = &domain.PortalSubmission{ID: "sub-2", AssignmentID: "hw-future", Status: "LATE", SubmittedAt: time.Date(2026, 11, 1, 8, 5, 0, 0, time.UTC)}
	app := studentAssignmentsApp(t, gw)

	_, body := getAs(t, app, "student", "/student/assignments/hw-future")
	for _, want := range []string{"Write about the temple", "Late", "Not graded yet", "2026-11-01 08:05"} {
		if !strings.Contains(body, want) {
			t.Errorf("detail must contain %q", want)
		}
	}
	assertNotContains(t, body, "Not submitted yet", "Teacher feedback")
}

// FU-W7-1: a row that is not GRADED may still carry an older grade from the backend. The page
// must show neither that mark nor that feedback next to work the teacher has not graded.
func TestStudentAssignmentDetail_StaleMarksHiddenUnlessGraded(t *testing.T) {
	tests := []struct {
		name       string
		status     string
		wantStatus string
		wantMark   bool
	}{
		{name: "submitted with stale grade", status: "SUBMITTED", wantStatus: "Submitted"},
		{name: "late with stale grade", status: "LATE", wantStatus: "Late"},
		{name: "graded shows the grade", status: "GRADED", wantStatus: "Graded", wantMark: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newStudentAssignmentsGateway()
			studentAssignmentsSeed(gw)
			gw.submissions["hw-graded"] = &domain.PortalSubmission{
				ID: "sub-1", AssignmentID: "hw-graded", Status: tt.status,
				SubmittedAt:   time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC),
				MarksObtained: studentAssignmentsFloat(17.5), MaxMarks: 20,
				Feedback: "Clear labels, check the nucleus.",
			}
			app := studentAssignmentsApp(t, gw)

			status, body := getAs(t, app, "student", "/student/assignments/hw-graded")
			if status != http.StatusOK {
				t.Fatalf("expected 200, got %d", status)
			}
			if !strings.Contains(body, tt.wantStatus) {
				t.Errorf("detail must contain status %q", tt.wantStatus)
			}
			if tt.wantMark {
				for _, want := range []string{"17.5 / 20", "Clear labels, check the nucleus."} {
					if !strings.Contains(body, want) {
						t.Errorf("graded detail must contain %q", want)
					}
				}
				return
			}
			if !strings.Contains(body, "Not graded yet") {
				t.Errorf("ungraded detail must say %q", "Not graded yet")
			}
			assertNotContains(t, body, "17.5", "Clear labels, check the nucleus.", "Teacher feedback")
		})
	}
}

func TestStudentAssignmentDetail_NotSubmittedYet(t *testing.T) {
	tests := []struct {
		name        string
		id          string
		wantOverdue bool
	}{
		{"past due", "hw-overdue", true},
		{"not yet due", "hw-future", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newStudentAssignmentsGateway()
			studentAssignmentsSeed(gw)
			app := studentAssignmentsApp(t, gw)

			status, body := getAs(t, app, "student", "/student/assignments/"+tt.id)
			if status != http.StatusOK {
				t.Fatalf("expected 200, got %d", status)
			}
			if !strings.Contains(body, `data-testid="submission-none"`) || !strings.Contains(body, "Not submitted yet") {
				t.Errorf("404 submission must show \"Not submitted yet\"")
			}
			if got := strings.Contains(body, "Overdue"); got != tt.wantOverdue {
				t.Errorf("overdue badge shown = %v, want %v", got, tt.wantOverdue)
			}
			assertNotContains(t, body, `data-testid="list-error"`, "submission not found")
			assertNotContains(t, body, studentAssignmentsSubmitControls...)
		})
	}
}

func TestStudentAssignmentDetail_NotSubmittedYetKhmer(t *testing.T) {
	gw := newStudentAssignmentsGateway()
	studentAssignmentsSeed(gw)
	app := studentAssignmentsApp(t, gw)

	_, body := getAs(t, app, "student", "/student/assignments/hw-overdue", "km")
	for _, want := range []string{"មិនទាន់បានដាក់ស្នើនៅឡើយទេ", "ហួសកាលកំណត់"} {
		if !strings.Contains(body, want) {
			t.Errorf("km detail must contain %q", want)
		}
	}
}

func TestStudentAssignmentDetail_SubmissionErrors(t *testing.T) {
	for _, code := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			gw := newStudentAssignmentsGateway()
			studentAssignmentsSeed(gw)
			gw.fail[studentAssignmentsSubmissionPath("hw-graded")] = code
			app := studentAssignmentsApp(t, gw)

			status, body := getAs(t, app, "student", "/student/assignments/hw-graded")
			if status != http.StatusOK {
				t.Fatalf("expected 200, got %d", status)
			}
			if !strings.Contains(body, "Plant cell diagram") || !strings.Contains(body, `data-testid="list-error"`) {
				t.Errorf("assignment must show with an error block for the submission")
			}
			// A failed read is not "not submitted", and no status is guessed.
			assertNotContains(t, body, "Not submitted yet", "17.5", "Graded", studentAssignmentsRawError)
		})
	}
}

func TestStudentAssignmentDetail_ListFails(t *testing.T) {
	gw := newStudentAssignmentsGateway()
	studentAssignmentsSeed(gw)
	gw.fail[studentAssignmentsHomeworkPath] = http.StatusServiceUnavailable
	app := studentAssignmentsApp(t, gw)

	status, body := getAs(t, app, "student", "/student/assignments/hw-graded")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	if !strings.Contains(body, `data-testid="list-error"`) || !strings.Contains(body, `href="/student/assignments/hw-graded"`) {
		t.Errorf("error state with retry link missing")
	}
	assertNotContains(t, body, studentAssignmentsRawError, "Not submitted yet")
	if gw.callCount(studentAssignmentsSubmissionPath("hw-graded")) != 0 {
		t.Errorf("submission must not be read when the homework list failed")
	}
}

func TestStudentAssignmentDetail_UnknownAssignmentIsNotFound(t *testing.T) {
	gw := newStudentAssignmentsGateway()
	studentAssignmentsSeed(gw)
	gw.submissions["hw-other-class"] = &domain.PortalSubmission{ID: "x", AssignmentID: "hw-other-class", Status: "GRADED", Feedback: "Secret feedback"}
	app := studentAssignmentsApp(t, gw)

	status, body := getAs(t, app, "student", "/student/assignments/hw-other-class")
	if status != http.StatusNotFound {
		t.Errorf("expected 404 for homework not in the student's list, got %d", status)
	}
	assertNotContains(t, body, "Secret feedback")
	if gw.callCount(studentAssignmentsSubmissionPath("hw-other-class")) != 0 {
		t.Errorf("submission must not be read for homework outside the student's list")
	}
}

func TestStudentAssignments_ForbiddenForOtherRoles(t *testing.T) {
	gw := newStudentAssignmentsGateway()
	studentAssignmentsSeed(gw)
	app := studentAssignmentsApp(t, gw)
	for _, role := range []string{"school_admin", "teacher", "parent"} {
		for _, path := range []string{"/student/assignments", "/student/assignments/hw-graded"} {
			t.Run(role+path, func(t *testing.T) {
				status, body := getAs(t, app, role, path)
				if status != http.StatusNotFound && status != http.StatusForbidden {
					t.Errorf("expected 403/404, got %d", status)
				}
				assertNotContains(t, body, "Plant cell diagram", "Clear labels")
			})
		}
	}
	if gw.callCount(studentAssignmentsHomeworkPath) != 0 || gw.callCount(studentAssignmentsSubmissionPath("hw-graded")) != 0 {
		t.Errorf("student endpoints must not be called for other roles")
	}
}

func TestStudentAssignments_UnauthenticatedRedirects(t *testing.T) {
	gw := newStudentAssignmentsGateway()
	studentAssignmentsSeed(gw)
	app := studentAssignmentsApp(t, gw)

	for _, path := range []string{"/student/assignments", "/student/assignments/hw-graded"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.StatusCode != http.StatusFound {
			t.Errorf("expected 302 redirect for %s, got %d", path, resp.StatusCode)
		}
		if loc := resp.Header.Get("Location"); loc != "/login" {
			t.Errorf("expected redirect to /login, got %s", loc)
		}
	}
	if gw.callCount(studentAssignmentsHomeworkPath) != 0 || gw.callCount(studentAssignmentsSubmissionPath("hw-graded")) != 0 {
		t.Errorf("gateway must not be called for unauthenticated requests")
	}
}

func TestStudentAssignments_FilteredEmptyTodo(t *testing.T) {
	gw := newStudentAssignmentsGateway()
	studentAssignmentsSeed(gw)
	gw.homework = []domain.PortalHomeworkItem{gw.homework[2]}
	app := studentAssignmentsApp(t, gw)

	_, body := getAs(t, app, "student", "/student/assignments?filter=todo")
	if !strings.Contains(body, "No homework matches this filter") {
		t.Errorf("filtered-empty state missing for todo tab")
	}
	if strings.Contains(body, "No homework assigned yet") {
		t.Errorf("filtered-empty must not show the no-homework state")
	}
}

func TestStudentAssignmentDetail_ZeroDueDateAndMarksWithoutMax(t *testing.T) {
	gw := newStudentAssignmentsGateway()
	gw.homework = []domain.PortalHomeworkItem{
		{
			Assignment: &domain.PortalAssignment{ID: "hw-nodue", Title: "Reading task", SubjectName: "History", Status: "PUBLISHED"},
			Submission: &domain.PortalSubmission{ID: "sub-nodue", AssignmentID: "hw-nodue", Status: "GRADED"},
		},
	}
	gw.submissions["hw-nodue"] = &domain.PortalSubmission{
		ID:            "sub-nodue",
		AssignmentID:  "hw-nodue",
		Status:        "GRADED",
		MarksObtained: studentAssignmentsFloat(9.5),
		MaxMarks:      0,
	}
	app := studentAssignmentsApp(t, gw)

	status, body := getAs(t, app, "student", "/student/assignments/hw-nodue")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	if !strings.Contains(body, "Reading task") {
		t.Errorf("expected title to be present")
	}
	if !strings.Contains(body, "9.5") {
		t.Errorf("expected marks 9.5")
	}
	if strings.Contains(body, "9.5 /") {
		t.Errorf("expected marks without max marks divisor")
	}
	assertNotContains(t, body, "Overdue")
}

// TestStudentAssignments_SubjectNamesShownWithFallback checks that the list and detail pages show
// the subject names the backend sends and still answer 200 when subject_name is empty.
func TestStudentAssignments_SubjectNamesShownWithFallback(t *testing.T) {
	gw := newStudentAssignmentsGateway()
	studentAssignmentsSeed(gw)
	app := studentAssignmentsApp(t, gw)

	status, body := getAs(t, app, "student", "/student/assignments")
	if status != http.StatusOK {
		t.Fatalf("list status = %d, want 200", status)
	}
	if !strings.Contains(body, "Mathematics") || !strings.Contains(body, "Biology") {
		t.Errorf("expected subject names on student assignments list")
	}
	status, body = getAs(t, app, "student", "/student/assignments/hw-graded")
	if status != http.StatusOK {
		t.Fatalf("detail status = %d, want 200", status)
	}
	if !strings.Contains(body, "Biology") {
		t.Errorf("expected subject name on student assignment detail")
	}

	for i := range gw.homework {
		gw.homework[i].Assignment.SubjectName = ""
	}
	status, body = getAs(t, app, "student", "/student/assignments")
	if status != http.StatusOK || !strings.Contains(body, "Fractions worksheet") {
		t.Errorf("list empty subject_name failed: status=%d", status)
	}
	status, body = getAs(t, app, "student", "/student/assignments/hw-graded")
	if status != http.StatusOK || !strings.Contains(body, "Plant cell diagram") {
		t.Errorf("detail empty subject_name failed: status=%d", status)
	}
}

// TestStudentAssignmentDetail_StaleGradeHiddenForAnyNonGradedStatus (QA-46 criterion 6): the mark
// and feedback appear only for exactly GRADED, whatever other status or locale the row comes with.
func TestStudentAssignmentDetail_StaleGradeHiddenForAnyNonGradedStatus(t *testing.T) {
	tests := []struct {
		name     string
		status   string
		lang     string
		marks    *float64
		wantMark bool
		wantFb   bool
	}{
		{name: "unknown status", status: "PENDING", lang: "en", marks: studentAssignmentsFloat(17.5)},
		{name: "empty status", status: "", lang: "en", marks: studentAssignmentsFloat(17.5)},
		{name: "lower-case graded is not GRADED", status: "graded", lang: "en", marks: studentAssignmentsFloat(17.5)},
		{name: "km submitted with stale grade", status: "SUBMITTED", lang: "km", marks: studentAssignmentsFloat(17.5)},
		{name: "km graded shows the grade", status: "GRADED", lang: "km", marks: studentAssignmentsFloat(17.5), wantMark: true, wantFb: true},
		{name: "graded with feedback and no mark", status: "GRADED", lang: "en", wantFb: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newStudentAssignmentsGateway()
			studentAssignmentsSeed(gw)
			gw.submissions["hw-graded"] = &domain.PortalSubmission{
				ID: "sub-1", AssignmentID: "hw-graded", Status: tt.status,
				SubmittedAt:   time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC),
				MarksObtained: tt.marks, MaxMarks: 20,
				Feedback: "Clear labels, check the nucleus.",
			}
			app := studentAssignmentsApp(t, gw)

			status, body := getAs(t, app, "student", "/student/assignments/hw-graded", tt.lang)
			if status != http.StatusOK {
				t.Fatalf("expected 200, got %d", status)
			}
			if got := strings.Contains(body, "17.5"); got != tt.wantMark {
				t.Errorf("mark shown = %v, want %v", got, tt.wantMark)
			}
			if got := strings.Contains(body, "Clear labels, check the nucleus."); got != tt.wantFb {
				t.Errorf("feedback shown = %v, want %v", got, tt.wantFb)
			}
		})
	}
}
