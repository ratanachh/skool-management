package handler_test

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

const (
	parentProgressQAChildID = "stu-qa-child-1"
	parentProgressQAExamID  = "exam-qa-published-1"
	parentProgressQAToken   = "parent-qa-bearer-token-xyz"
)

// parentProgressQAGateway tracks incoming requests, headers, and supplies configurable responses.
type parentProgressQAGateway struct {
	mu          sync.Mutex
	calls       map[string]int
	authHeaders map[string]string
	failStatus  map[string]int
	children    []domain.PortalStudent
	homework    map[string][]domain.PortalHomeworkItem
	exams       map[string][]domain.PortalExam
	results     map[string][]domain.PortalExamResult
	reportCards map[string]*domain.PortalReportCard
}

func parentProgressNewQAGateway() *parentProgressQAGateway {
	return &parentProgressQAGateway{
		calls:       make(map[string]int),
		authHeaders: make(map[string]string),
		failStatus:  make(map[string]int),
		children: []domain.PortalStudent{
			{ID: parentProgressQAChildID, FirstName: "Vireak", LastName: "Keo"},
		},
		homework:    make(map[string][]domain.PortalHomeworkItem),
		exams:       make(map[string][]domain.PortalExam),
		results:     make(map[string][]domain.PortalExamResult),
		reportCards: make(map[string]*domain.PortalReportCard),
	}
}

func (g *parentProgressQAGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	path := r.URL.Path
	g.calls[path]++
	g.authHeaders[path] = r.Header.Get("Authorization")
	status := g.failStatus[path]
	g.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	if status != 0 {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": false,
			"error":   fmt.Sprintf("backend upstream error status %d", status),
		})
		return
	}

	notFound := func() {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": false,
			"error":   "resource not found",
		})
	}

	switch {
	case path == "/api/v1/parent/children":
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": g.children})
	case strings.HasPrefix(path, "/api/v1/parent/children/"):
		rest := strings.TrimPrefix(path, "/api/v1/parent/children/")
		parts := strings.Split(rest, "/")
		childID := parts[0]
		switch {
		case len(parts) == 2 && parts[1] == "homework":
			items := g.homework[childID]
			if items == nil {
				items = []domain.PortalHomeworkItem{}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": items})
		case len(parts) == 2 && parts[1] == "exams":
			exams := g.exams[childID]
			if exams == nil {
				exams = []domain.PortalExam{}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": exams})
		case len(parts) == 4 && parts[1] == "exams" && parts[3] == "results":
			key := childID + "/" + parts[2]
			res, ok := g.results[key]
			if !ok {
				notFound()
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": res})
		case len(parts) == 3 && parts[1] == "report-cards":
			key := childID + "/" + parts[2]
			card, ok := g.reportCards[key]
			if !ok {
				notFound()
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": card})
		default:
			notFound()
		}
	default:
		notFound()
	}
}

func (g *parentProgressQAGateway) callCount(path string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls[path]
}

func (g *parentProgressQAGateway) authHeader(path string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.authHeaders[path]
}

// parentProgressQAPath returns the standard portal endpoint path for a given child.
func parentProgressQAPath(childID, suffix string) string {
	return "/api/v1/parent/children/" + childID + suffix
}

// TestQA_ParentProgress_TokenForwarding verifies that the caller's JWT bearer token
// is forwarded to all child endpoints (children, homework, exams, results, report cards).
func TestQA_ParentProgress_TokenForwarding(t *testing.T) {
	gw := parentProgressNewQAGateway()
	gw.exams[parentProgressQAChildID] = []domain.PortalExam{
		{ID: parentProgressQAExamID, Name: "Quarterly Exam", Status: "PUBLISHED"},
	}
	gw.results[parentProgressQAChildID+"/"+parentProgressQAExamID] = []domain.PortalExamResult{
		{ID: "res-qa-1", SubjectName: "Biology", MarksObtained: 85, MaxMarks: 100, Grade: "A"},
	}
	gw.reportCards[parentProgressQAChildID+"/"+parentProgressQAExamID] = &domain.PortalReportCard{
		ExamID:             parentProgressQAExamID,
		ExamName:           "Quarterly Exam",
		TotalMarksObtained: 85,
		TotalMaxMarks:      100,
		OverallPercentage:  85.0,
		OverallGrade:       "A",
	}

	app := parentApp(t, gw)

	req := httptest.NewRequest(http.MethodGet, "/parent/progress?child="+parentProgressQAChildID+"&exam="+parentProgressQAExamID, nil)
	tokenVal := makeHandlerTestJWT("parent", "parent.vireak", "Sophea Lim", "Riverside Academy")
	req.AddCookie(&http.Cookie{Name: "access_token", Value: tokenVal})
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	expectedPrefix := "Bearer " + tokenVal
	expectedPaths := []string{
		"/api/v1/parent/children",
		parentProgressQAPath(parentProgressQAChildID, "/homework"),
		parentProgressQAPath(parentProgressQAChildID, "/exams"),
		parentProgressQAPath(parentProgressQAChildID, "/exams/"+parentProgressQAExamID+"/results"),
		parentProgressQAPath(parentProgressQAChildID, "/report-cards/"+parentProgressQAExamID),
	}

	for _, p := range expectedPaths {
		if gw.callCount(p) != 1 {
			t.Errorf("expected 1 call to %s, got %d", p, gw.callCount(p))
		}
		if gotAuth := gw.authHeader(p); gotAuth != expectedPrefix {
			t.Errorf("expected auth header %q for %s, got %q", expectedPrefix, p, gotAuth)
		}
	}
}

// TestQA_ParentProgress_RoleIsolation_AllUnauthorizedRoles tests that admin, school_admin, teacher,
// student, superadmin, super_admin and unauthenticated requests are forbidden from /parent/progress.
func TestQA_ParentProgress_RoleIsolation_AllUnauthorizedRoles(t *testing.T) {
	gw := parentProgressNewQAGateway()
	app := parentApp(t, gw)

	unauthorizedRoles := []string{
		"admin",
		"school_admin",
		"teacher",
		"student",
		"superadmin",
		"super_admin",
	}

	for _, role := range unauthorizedRoles {
		t.Run(role, func(t *testing.T) {
			status, body := getAs(t, app, role, "/parent/progress?child="+parentProgressQAChildID)
			if status != http.StatusNotFound && status != http.StatusForbidden {
				t.Fatalf("expected 404 or 403 for role %s, got %d", role, status)
			}
			assertNotContains(t, body, "Vireak Keo", "data-testid=\"homework-block\"")
		})
	}

	// Also verify unauthenticated request
	t.Run("unauthenticated", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/parent/progress", nil)
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatalf("test request failed: %v", err)
		}
		defer resp.Body.Close()
		// Middleware redirects unauthenticated to /auth/login (302) or returns 401/404
		if resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusNotFound {
			t.Errorf("expected redirect (302) or 401/404 for unauthenticated, got %d", resp.StatusCode)
		}
	})

	if gw.callCount("/api/v1/parent/children") != 0 {
		t.Errorf("no backend calls should have been made for unauthorized roles")
	}
}

// TestQA_ParentProgress_ExamStatusFiltering ensures only PUBLISHED exams are rendered,
// and other statuses (DRAFT, SCHEDULED, CANCELLED, COMPLETED, ARCHIVED) are strictly filtered out.
func TestQA_ParentProgress_ExamStatusFiltering(t *testing.T) {
	gw := parentProgressNewQAGateway()
	gw.exams[parentProgressQAChildID] = []domain.PortalExam{
		{ID: "e-pub-upper", Name: "Exam Published Upper", Status: "PUBLISHED"},
		{ID: "e-pub-lower", Name: "Exam Published Lower", Status: "published"},
		{ID: "e-draft", Name: "Exam Draft Hidden", Status: "DRAFT"},
		{ID: "e-scheduled", Name: "Exam Scheduled Hidden", Status: "SCHEDULED"},
		{ID: "e-cancelled", Name: "Exam Cancelled Hidden", Status: "CANCELLED"},
		{ID: "e-completed", Name: "Exam Completed Hidden", Status: "COMPLETED"},
		{ID: "e-archived", Name: "Exam Archived Hidden", Status: "ARCHIVED"},
		{ID: "e-ongoing", Name: "Exam Ongoing Hidden", Status: "ONGOING"},
	}

	app := parentApp(t, gw)
	status, body := getAs(t, app, "parent", "/parent/progress?child="+parentProgressQAChildID)
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}

	// Should contain published exams
	assertProgressContains(t, body, "Exam Published Upper", "Exam Published Lower")

	// Must NOT contain non-published exams
	assertNotContains(t, body,
		"Exam Draft Hidden",
		"Exam Scheduled Hidden",
		"Exam Cancelled Hidden",
		"Exam Completed Hidden",
		"Exam Archived Hidden",
		"Exam Ongoing Hidden",
	)
}

// TestQA_ParentProgress_Results404Alone_ShowsNotPublishedInfoState verifies that if /results returns 404
// even when /report-cards returns 200, the page shows the 'Results are not published yet' info state.
func TestQA_ParentProgress_Results404Alone_ShowsNotPublishedInfoState(t *testing.T) {
	gw := parentProgressNewQAGateway()
	gw.exams[parentProgressQAChildID] = []domain.PortalExam{
		{ID: parentProgressQAExamID, Name: "Midterm Exam", Status: "PUBLISHED"},
	}
	// Report card exists, but results returns 404 (not in gw.results map)
	gw.reportCards[parentProgressQAChildID+"/"+parentProgressQAExamID] = &domain.PortalReportCard{
		ExamID:             parentProgressQAExamID,
		ExamName:           "Midterm Exam",
		TotalMarksObtained: 90,
		TotalMaxMarks:      100,
		OverallPercentage:  90.0,
		OverallGrade:       "A",
	}

	app := parentApp(t, gw)

	for _, lang := range []struct {
		code string
		msg  string
	}{
		{"en", "Results are not published yet"},
		{"km", "លទ្ធផលមិនទាន់បានផ្សព្វផ្សាយនៅឡើយទេ"},
	} {
		t.Run(lang.code, func(t *testing.T) {
			status, body := getAs(t, app, "parent", "/parent/progress?child="+parentProgressQAChildID+"&exam="+parentProgressQAExamID, lang.code)
			if status != http.StatusOK {
				t.Fatalf("expected 200, got %d", status)
			}
			assertProgressContains(t, body, lang.msg, `data-testid="results-not-published"`)
			assertNotContains(t, body, `data-testid="results-table"`, `data-testid="list-error"`)
		})
	}
}

// TestQA_ParentProgress_Homework_OverdueAndDueDateMatrix verifies overdue and status calculation
// across various submission states and due dates.
func TestQA_ParentProgress_Homework_OverdueAndDueDateMatrix(t *testing.T) {
	gw := parentProgressNewQAGateway()
	past := time.Now().AddDate(0, 0, -2).UTC()
	future := time.Now().AddDate(0, 0, 3).UTC()

	gw.homework[parentProgressQAChildID] = []domain.PortalHomeworkItem{
		// 1. Past due date + nil submission => Overdue
		{Assignment: &domain.PortalAssignment{ID: "hw-past-nosub", Title: "HW Past No Sub", SubjectName: "History", DueDate: past}},
		// 2. Future due date + nil submission => Not overdue
		{Assignment: &domain.PortalAssignment{ID: "hw-fut-nosub", Title: "HW Future No Sub", SubjectName: "Science", DueDate: future}},
		// 3. Past due date + SUBMITTED => Not overdue
		{Assignment: &domain.PortalAssignment{ID: "hw-past-sub", Title: "HW Past Submitted", SubjectName: "Khmer", DueDate: past}, Submission: &domain.PortalSubmission{Status: "SUBMITTED"}},
		// 4. Past due date + GRADED => Not overdue
		{Assignment: &domain.PortalAssignment{ID: "hw-past-grad", Title: "HW Past Graded", SubjectName: "English", DueDate: past}, Submission: &domain.PortalSubmission{Status: "GRADED"}},
		// 5. Past due date + LATE => Not overdue (marked Late badge, not Overdue badge)
		{Assignment: &domain.PortalAssignment{ID: "hw-past-late", Title: "HW Past Late", SubjectName: "Math", DueDate: past}, Submission: &domain.PortalSubmission{Status: "LATE"}},
		// 6. Zero due date + nil submission => Not overdue, dash for date
		{Assignment: &domain.PortalAssignment{ID: "hw-zero-date", Title: "HW Zero Date", SubjectName: "Art"}},
	}

	app := parentApp(t, gw)
	status, body := getAs(t, app, "parent", "/parent/progress?child="+parentProgressQAChildID)
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}

	// Verify all items are present
	assertProgressContains(t, body,
		"HW Past No Sub",
		"HW Future No Sub",
		"HW Past Submitted",
		"HW Past Graded",
		"HW Past Late",
		"HW Zero Date",
	)

	// Exactly 1 item should have the "Overdue" badge
	if got := strings.Count(body, ">Overdue<"); got != 1 {
		t.Errorf("expected exactly 1 Overdue badge, got %d", got)
	}
}

// TestQA_ParentProgress_BadGateway502_Handling tests that upstream 502 Bad Gateway
// produces localized generic errors and never leaks Go error strings or raw proxy errors.
func TestQA_ParentProgress_BadGateway502_Handling(t *testing.T) {
	endpoints := []struct {
		name string
		path string
		exam string
	}{
		{"children", "/api/v1/parent/children", ""},
		{"homework", parentProgressQAPath(parentProgressQAChildID, "/homework"), ""},
		{"exams", parentProgressQAPath(parentProgressQAChildID, "/exams"), ""},
		{"results", parentProgressQAPath(parentProgressQAChildID, "/exams/"+parentProgressQAExamID+"/results"), parentProgressQAExamID},
		{"report_card", parentProgressQAPath(parentProgressQAChildID, "/report-cards/"+parentProgressQAExamID), parentProgressQAExamID},
	}

	for _, ep := range endpoints {
		t.Run(ep.name, func(t *testing.T) {
			gw := parentProgressNewQAGateway()
			gw.exams[parentProgressQAChildID] = []domain.PortalExam{
				{ID: parentProgressQAExamID, Name: "Final Exam", Status: "PUBLISHED"},
			}
			gw.results[parentProgressQAChildID+"/"+parentProgressQAExamID] = []domain.PortalExamResult{
				{ID: "res-1", SubjectName: "Physics", MarksObtained: 90, MaxMarks: 100},
			}
			gw.reportCards[parentProgressQAChildID+"/"+parentProgressQAExamID] = &domain.PortalReportCard{
				ExamID:   parentProgressQAExamID,
				ExamName: "Final Exam",
			}

			gw.failStatus[ep.path] = http.StatusBadGateway

			app := parentApp(t, gw)
			url := "/parent/progress?child=" + parentProgressQAChildID
			if ep.exam != "" {
				url += "&exam=" + ep.exam
			}

			status, body := getAs(t, app, "parent", url)
			if status != http.StatusOK {
				t.Fatalf("expected 200 with error component, got %d", status)
			}

			assertProgressContains(t, body, `data-testid="list-error"`)
			assertNotContains(t, body, "502 Bad Gateway", "upstream error", "panic:", "nil pointer")
		})
	}
}

// TestQA_ParentProgress_W7_MockDataAbsenceAndDynamicRendering verifies that random scores,
// marks, names and remarks are displayed without any legacy mock numbers.
func TestQA_ParentProgress_W7_MockDataAbsenceAndDynamicRendering(t *testing.T) {
	gw := parentProgressNewQAGateway()
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))

	randMarks := 60 + rng.Intn(35)
	randPercentage := float64(70 + rng.Intn(25))
	randRank := 1 + rng.Intn(10)
	randClassSize := 30 + rng.Intn(15)
	randTitle := fmt.Sprintf("Algebra Quiz #%d", rng.Intn(10000))
	randSubject := fmt.Sprintf("Subject-%d", rng.Intn(10000))

	gw.homework[parentProgressQAChildID] = []domain.PortalHomeworkItem{
		{Assignment: &domain.PortalAssignment{ID: "hw-rand", Title: randTitle, SubjectName: randSubject}},
	}
	gw.exams[parentProgressQAChildID] = []domain.PortalExam{
		{ID: parentProgressQAExamID, Name: "Dynamic Exam", Status: "PUBLISHED"},
	}
	gw.results[parentProgressQAChildID+"/"+parentProgressQAExamID] = []domain.PortalExamResult{
		{ID: "res-rand", SubjectName: randSubject, MarksObtained: float64(randMarks), MaxMarks: 100, Grade: "B+"},
	}
	gw.reportCards[parentProgressQAChildID+"/"+parentProgressQAExamID] = &domain.PortalReportCard{
		ExamID:             parentProgressQAExamID,
		ExamName:           "Dynamic Exam",
		TotalMarksObtained: float64(randMarks),
		TotalMaxMarks:      100,
		OverallPercentage:  randPercentage,
		OverallGrade:       "B+",
		ClassRank:          randRank,
		TotalClassStudents: randClassSize,
	}

	app := parentApp(t, gw)
	status, body := getAs(t, app, "parent", "/parent/progress?child="+parentProgressQAChildID+"&exam="+parentProgressQAExamID)
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}

	assertProgressContains(t, body,
		randTitle,
		randSubject,
		fmt.Sprintf("%d / 100", randMarks),
		fmt.Sprintf("%.0f%%", randPercentage),
		fmt.Sprintf("%d / %d", randRank, randClassSize),
	)

	// Check legacy mock figures absence
	assertNotContains(t, body, progressMockFigures...)
	assertNotContains(t, body, parentMockFigures...)
}
