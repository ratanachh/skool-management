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
	progressChildA = "stu-p1"
	progressChildB = "stu-p2"
	progressExamA  = "exam-mid"
	progressExamB  = "exam-final"
)

// progressGateway serves the portal endpoints used by the parent progress page.
type progressGateway struct {
	mu       sync.Mutex
	calls    map[string]int
	children []domain.PortalStudent
	homework map[string][]domain.PortalHomeworkItem
	exams    map[string][]domain.PortalExam
	results  map[string][]domain.PortalExamResult // keyed by child + "/" + exam
	cards    map[string]*domain.PortalReportCard  // keyed by child + "/" + exam
	// fail answers the given URL path with that status and a raw backend error.
	fail map[string]int
}

// progressFixture holds the random figures one test run expects to see rendered (W7).
type progressFixture struct {
	marks, maxMarks, total, maxTotal, percentage, rank, classSize int
	grade, overallGrade, remark, cardRemark, subject, title       string
}

func newProgressGateway(t *testing.T) (*progressGateway, progressFixture) {
	t.Helper()
	r := rand.New(rand.NewSource(time.Now().UnixNano()))
	fx := progressFixture{
		marks:        40 + r.Intn(50),
		maxMarks:     100,
		total:        300 + r.Intn(150),
		maxTotal:     500,
		percentage:   55 + r.Intn(40),
		rank:         1 + r.Intn(20),
		classSize:    25 + r.Intn(15),
		grade:        fmt.Sprintf("G%d", r.Intn(1000)),
		overallGrade: fmt.Sprintf("OG%d", r.Intn(1000)),
		remark:       fmt.Sprintf("Steady work %d", r.Intn(100000)),
		cardRemark:   fmt.Sprintf("Principal note %d", r.Intn(100000)),
		subject:      fmt.Sprintf("Science %d", r.Intn(100000)),
		title:        fmt.Sprintf("Fractions worksheet %d", r.Intn(100000)),
	}
	past := time.Now().AddDate(0, 0, -3).UTC()
	future := time.Now().AddDate(0, 0, 5).UTC()
	g := &progressGateway{
		calls: make(map[string]int),
		children: []domain.PortalStudent{
			{ID: progressChildA, FirstName: "Dara", LastName: "Sok"},
			{ID: progressChildB, FirstName: "Vanna", LastName: "Chan"},
		},
		homework: map[string][]domain.PortalHomeworkItem{
			progressChildA: {
				{Assignment: &domain.PortalAssignment{ID: "hw-1", Title: fx.title, SubjectName: "Mathematics", DueDate: future}},
				{Assignment: &domain.PortalAssignment{ID: "hw-2", Title: "Reading log", SubjectName: "Khmer", DueDate: past}},
				{Assignment: &domain.PortalAssignment{ID: "hw-3", Title: "Map drawing", SubjectName: "Geography", DueDate: past}, Submission: &domain.PortalSubmission{Status: "GRADED"}},
				{Assignment: &domain.PortalAssignment{ID: "hw-4", Title: "Lab notes", SubjectName: "Science", DueDate: past}, Submission: &domain.PortalSubmission{Status: "LATE"}},
			},
		},
		exams: map[string][]domain.PortalExam{
			progressChildA: {
				{ID: progressExamA, Name: "Midterm Twenty Six", ExamType: "MID_TERM", StartDate: "2026-10-01", EndDate: "2026-10-07", Status: "PUBLISHED"},
				{ID: progressExamB, Name: "Final Twenty Six", ExamType: "FINAL", StartDate: "2026-12-01", EndDate: "2026-12-01", Status: "PUBLISHED"},
				{ID: "exam-draft", Name: "Draft Quiz Hidden", ExamType: "QUIZ", StartDate: "2026-11-01", Status: "SCHEDULED"},
			},
		},
		results: map[string][]domain.PortalExamResult{
			progressChildA + "/" + progressExamA: {
				{ID: "res-1", SubjectName: fx.subject, MarksObtained: float64(fx.marks), MaxMarks: float64(fx.maxMarks), Grade: fx.grade, Remarks: fx.remark},
				{ID: "res-2", SubjectName: "History", MaxMarks: 50, IsAbsent: true},
			},
		},
		cards: map[string]*domain.PortalReportCard{
			progressChildA + "/" + progressExamA: {
				ExamID: progressExamA, ExamName: "Midterm Twenty Six", StudentName: "Dara Sok",
				TotalMarksObtained: float64(fx.total), TotalMaxMarks: float64(fx.maxTotal),
				OverallPercentage: float64(fx.percentage) + 0.25, OverallGrade: fx.overallGrade,
				ClassRank: fx.rank, TotalClassStudents: fx.classSize, PrincipalRemarks: fx.cardRemark,
			},
		},
		fail: make(map[string]int),
	}
	return g, fx
}

func (g *progressGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	g.calls[r.URL.Path]++
	status := g.fail[r.URL.Path]
	g.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	if status != 0 {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": rawPortalError})
		return
	}
	notFound := func() {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "exam not found"})
	}

	path := r.URL.Path
	var data any
	if path == "/api/v1/parent/children" {
		data = g.children
	} else if rest, ok := strings.CutPrefix(path, "/api/v1/parent/children/"); ok {
		parts := strings.Split(rest, "/")
		child := parts[0]
		switch {
		case len(parts) == 2 && parts[1] == "homework":
			items := g.homework[child]
			if items == nil {
				items = []domain.PortalHomeworkItem{}
			}
			data = items
		case len(parts) == 2 && parts[1] == "exams":
			exams := g.exams[child]
			if exams == nil {
				exams = []domain.PortalExam{}
			}
			data = exams
		case len(parts) == 4 && parts[1] == "exams" && parts[3] == "results":
			res, found := g.results[child+"/"+parts[2]]
			if !found {
				notFound()
				return
			}
			data = res
		case len(parts) == 3 && parts[1] == "report-cards":
			card, found := g.cards[child+"/"+parts[2]]
			if !found {
				notFound()
				return
			}
			data = card
		default:
			notFound()
			return
		}
	} else {
		notFound()
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
}

func (g *progressGateway) callCount(path string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls[path]
}

func progressChildPath(child string, suffix string) string {
	return "/api/v1/parent/children/" + child + suffix
}

// Figures the old mock progress page showed (W7).
var progressMockFigures = []string{"97.2%", "#4 of 325", "Top 1.5%", "18.0", "Fall Semester", "Alex Morgan", "STU-2026-0891", "Advanced Physics 101", "Sarah Jenkins", "Calculus BC", "Michael Chen", "96.5% (A)", "Outstanding"}

func assertProgressContains(t *testing.T, body string, wanted ...string) {
	t.Helper()
	for _, text := range wanted {
		if !strings.Contains(body, text) {
			t.Errorf("page should contain %q", text)
		}
	}
}

func TestParentProgress_HomeworkAndPublishedExams(t *testing.T) {
	gw, fx := newProgressGateway(t)
	app := parentApp(t, gw)

	status, body := getAs(t, app, "parent", "/parent/progress")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	// Defaults to the first child; the selector lists both.
	assertProgressContains(t, body, `data-testid="child-selector"`, "Dara Sok", "Vanna Chan")
	// Homework: title, subject, due date, status, overdue marker.
	assertProgressContains(t, body, fx.title, "Mathematics", time.Now().AddDate(0, 0, 5).UTC().Format("2006-01-02"),
		"Not submitted", "Graded", "Late", "Overdue")
	if got := strings.Count(body, `data-testid="homework-item"`); got != 4 {
		t.Errorf("expected 4 homework rows, got %d", got)
	}
	if got := strings.Count(body, ">Overdue<"); got != 1 {
		t.Errorf("only the past-due unsubmitted assignment is overdue, got %d markers", got)
	}
	// Published exams only, with type label and dates.
	assertProgressContains(t, body, "Midterm Twenty Six", "Mid-term", "2026-10-01 – 2026-10-07", "Final Twenty Six", "Final")
	assertNotContains(t, body, "Draft Quiz Hidden")
	assertNotContains(t, body, `data-testid="exam-panel"`)
	assertNotContains(t, body, progressMockFigures...)

	if gw.callCount(progressChildPath(progressChildA, "/homework")) != 1 || gw.callCount(progressChildPath(progressChildA, "/exams")) != 1 {
		t.Errorf("expected one homework and one exams call for the first child")
	}
	if gw.callCount(progressChildPath(progressChildB, "/homework")) != 0 {
		t.Errorf("the unselected child must not be loaded")
	}
}

func TestParentProgress_SelectedExamShowsResultsAndReportCard(t *testing.T) {
	gw, fx := newProgressGateway(t)
	app := parentApp(t, gw)

	status, body := getAs(t, app, "parent", "/parent/progress?child="+progressChildA+"&exam="+progressExamA)
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	assertProgressContains(t, body,
		`data-testid="exam-panel"`, `data-testid="results-table"`, `data-testid="report-card"`,
		fx.subject, fmt.Sprintf("%d / %d", fx.marks, fx.maxMarks), fx.grade, fx.remark,
		"History", "Absent",
		fmt.Sprintf("%d / %d", fx.total, fx.maxTotal), fmt.Sprintf("%d.25%%", fx.percentage), fx.overallGrade,
		fmt.Sprintf("%d / %d", fx.rank, fx.classSize), fx.cardRemark,
		`aria-current="true"`, "Back to exams")
	assertNotContains(t, body, "Results are not published yet")
	assertNotContains(t, body, progressMockFigures...)
}

func TestParentProgress_UnpublishedExamIsInfoNotError(t *testing.T) {
	for _, tc := range []struct {
		name string
		lang string
		want string
	}{
		{"en", "en", "Results are not published yet"},
		{"km", "km", "លទ្ធផលមិនទាន់បានផ្សព្វផ្សាយនៅឡើយទេ"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gw, _ := newProgressGateway(t)
			app := parentApp(t, gw)
			// No results or report card for the final exam: the backend answers 404.
			status, body := getAs(t, app, "parent", "/parent/progress?child="+progressChildA+"&exam="+progressExamB, tc.lang)
			if status != http.StatusOK {
				t.Fatalf("a not-published exam must not be an error page, got %d", status)
			}
			assertProgressContains(t, body, tc.want, `data-testid="results-not-published"`, `data-testid="homework-list"`)
			assertNotContains(t, body, `data-testid="list-error"`, `data-testid="results-table"`, "exam not found")
		})
	}
}

func TestParentProgress_ReportCard404AloneIsNotPublished(t *testing.T) {
	gw, _ := newProgressGateway(t)
	delete(gw.cards, progressChildA+"/"+progressExamA)
	app := parentApp(t, gw)
	_, body := getAs(t, app, "parent", "/parent/progress?child="+progressChildA+"&exam="+progressExamA)
	assertProgressContains(t, body, "Results are not published yet")
	assertNotContains(t, body, `data-testid="results-table"`)
}

func TestParentProgress_EmptyStates(t *testing.T) {
	gw, _ := newProgressGateway(t)
	app := parentApp(t, gw)
	status, body := getAs(t, app, "parent", "/parent/progress?child="+progressChildB)
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	assertProgressContains(t, body, "No homework assigned yet", "No published exams yet")
	assertNotContains(t, body, `data-testid="list-error"`, "Dara Sok</p>")
}

func TestParentProgress_EmptyResultsList(t *testing.T) {
	gw, _ := newProgressGateway(t)
	gw.results[progressChildA+"/"+progressExamA] = []domain.PortalExamResult{}
	app := parentApp(t, gw)
	_, body := getAs(t, app, "parent", "/parent/progress?child="+progressChildA+"&exam="+progressExamA)
	assertProgressContains(t, body, "No results recorded for this exam yet", `data-testid="report-card"`)
}

func TestParentProgress_NoChildren(t *testing.T) {
	gw, _ := newProgressGateway(t)
	gw.children = []domain.PortalStudent{}
	app := parentApp(t, gw)
	status, body := getAs(t, app, "parent", "/parent/progress")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	assertProgressContains(t, body, "No children linked to your account")
	assertNotContains(t, body, `data-testid="homework-block"`)
}

func TestParentProgress_ChildrenCallFails(t *testing.T) {
	for _, code := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			gw, _ := newProgressGateway(t)
			gw.fail["/api/v1/parent/children"] = code
			app := parentApp(t, gw)
			status, body := getAs(t, app, "parent", "/parent/progress")
			if status != http.StatusOK {
				t.Fatalf("expected error state with 200, got %d", status)
			}
			assertProgressContains(t, body, `data-testid="list-error"`, "Something went wrong")
			assertNotContains(t, body, rawPortalError, "pq:", "gateway returned status")
		})
	}
}

func TestParentProgress_BlockErrorsArePerCard(t *testing.T) {
	cases := []struct {
		name      string
		path      string
		exam      string
		stillShow string
	}{
		{"homework 500", progressChildPath(progressChildA, "/homework"), "", "Midterm Twenty Six"},
		{"exams 503", progressChildPath(progressChildA, "/exams"), "", "Reading log"},
		{"results 500", progressChildPath(progressChildA, "/exams/"+progressExamA+"/results"), progressExamA, `data-testid="report-card"`},
		{"report card 503", progressChildPath(progressChildA, "/report-cards/"+progressExamA), progressExamA, `data-testid="results-table"`},
	}
	for _, tc := range cases {
		for _, code := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable} {
			t.Run(fmt.Sprintf("%s/%d", tc.name, code), func(t *testing.T) {
				gw, _ := newProgressGateway(t)
				gw.fail[tc.path] = code
				app := parentApp(t, gw)
				url := "/parent/progress?child=" + progressChildA
				if tc.exam != "" {
					url += "&exam=" + tc.exam
				}
				status, body := getAs(t, app, "parent", url)
				if status != http.StatusOK {
					t.Fatalf("expected 200, got %d", status)
				}
				if got := strings.Count(body, `data-testid="list-error"`); got != 1 {
					t.Errorf("expected exactly one failed block, got %d", got)
				}
				assertProgressContains(t, body, tc.stillShow)
				assertNotContains(t, body, rawPortalError, "pq:", "gateway returned status", "Results are not published yet")
			})
		}
	}
}

func TestParentProgress_ForeignChild(t *testing.T) {
	t.Run("not in the guardian's list", func(t *testing.T) {
		gw, _ := newProgressGateway(t)
		app := parentApp(t, gw)
		status, body := getAs(t, app, "parent", "/parent/progress?child=stu-other-family")
		if status != http.StatusNotFound {
			t.Errorf("expected 404, got %d", status)
		}
		if gw.callCount(progressChildPath("stu-other-family", "/homework")) != 0 {
			t.Errorf("an unlisted child must not be requested")
		}
		assertNotContains(t, body, `data-testid="homework-block"`, rawPortalError)
	})
	for _, code := range []int{http.StatusForbidden, http.StatusNotFound} {
		t.Run(fmt.Sprintf("backend refuses %d", code), func(t *testing.T) {
			gw, _ := newProgressGateway(t)
			gw.fail[progressChildPath(progressChildA, "/homework")] = code
			gw.fail[progressChildPath(progressChildA, "/exams")] = code
			app := parentApp(t, gw)
			status, body := getAs(t, app, "parent", "/parent/progress?child="+progressChildA+"&exam="+progressExamA)
			if status != http.StatusNotFound {
				t.Errorf("expected 404, got %d", status)
			}
			assertNotContains(t, body, `data-testid="homework-block"`, `data-testid="exam-panel"`, rawPortalError)
		})
	}
}

func TestParentProgress_ForbiddenForOtherRoles(t *testing.T) {
	gw, _ := newProgressGateway(t)
	app := parentApp(t, gw)
	for _, role := range []string{"school_admin", "teacher", "student"} {
		t.Run(role, func(t *testing.T) {
			status, body := getAs(t, app, role, "/parent/progress?child="+progressChildA)
			if status != http.StatusNotFound && status != http.StatusForbidden {
				t.Errorf("expected 403/404, got %d", status)
			}
			assertNotContains(t, body, "Dara Sok", "Reading log")
		})
	}
	if gw.callCount("/api/v1/parent/children") != 0 || gw.callCount(progressChildPath(progressChildA, "/homework")) != 0 {
		t.Errorf("parent endpoints must not be called for other roles")
	}
}

func TestParentProgress_Khmer(t *testing.T) {
	gw, _ := newProgressGateway(t)
	gw.homework = map[string][]domain.PortalHomeworkItem{}
	app := parentApp(t, gw)
	_, body := getAs(t, app, "parent", "/parent/progress?child="+progressChildA, "km")
	assertProgressContains(t, body, "មិនទាន់មានកិច្ចការផ្ទះនៅឡើយទេ", "ការប្រឡងពាក់កណ្តាលឆមាស")
	assertNotContains(t, body, "No homework assigned yet")
}

// TestParentProgress_SubjectNamesShownWithFallback checks that the page shows the subject names
// the backend sends and still answers 200 when subject_name is empty (academic service down).
func TestParentProgress_SubjectNamesShownWithFallback(t *testing.T) {
	gw, _ := newProgressGateway(t)
	app := parentApp(t, gw)

	status, body := getAs(t, app, "parent", "/parent/progress?child="+progressChildA+"&exam="+progressExamA)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if !strings.Contains(body, "Mathematics") || !strings.Contains(body, "History") {
		t.Errorf("expected homework and exam subject names in body")
	}

	// Clear subject names (academic-service down): page still renders 200.
	for i := range gw.homework[progressChildA] {
		gw.homework[progressChildA][i].Assignment.SubjectName = ""
	}
	key := progressChildA + "/" + progressExamA
	for i := range gw.results[key] {
		gw.results[key][i].SubjectName = ""
	}
	status, body = getAs(t, app, "parent", "/parent/progress?child="+progressChildA+"&exam="+progressExamA)
	if status != http.StatusOK {
		t.Fatalf("empty subject_name status = %d, want 200", status)
	}
	if !strings.Contains(body, `data-testid="exam-panel"`) {
		t.Errorf("expected exam panel to render even without subject names")
	}
}

const (
	parentProgressQAChildID = "stu-qa-child-1"
	parentProgressQAExamID  = "exam-qa-published-1"
	parentProgressQAToken   = "parent-qa-bearer-token-xyz"
)

// parentProgressCountingGateway tracks incoming requests, headers, and supplies configurable responses.
type parentProgressCountingGateway struct {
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

func newParentProgressCountingGateway() *parentProgressCountingGateway {
	return &parentProgressCountingGateway{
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

func (g *parentProgressCountingGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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

func (g *parentProgressCountingGateway) callCount(path string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls[path]
}

func (g *parentProgressCountingGateway) authHeader(path string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.authHeaders[path]
}

// parentProgressAPIPath returns the standard portal endpoint path for a given child.
func parentProgressAPIPath(childID, suffix string) string {
	return "/api/v1/parent/children/" + childID + suffix
}

// TestParentProgress_TokenForwarding verifies that the caller's JWT bearer token
// is forwarded to all child endpoints (children, homework, exams, results, report cards).
func TestParentProgress_TokenForwarding(t *testing.T) {
	gw := newParentProgressCountingGateway()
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
		parentProgressAPIPath(parentProgressQAChildID, "/homework"),
		parentProgressAPIPath(parentProgressQAChildID, "/exams"),
		parentProgressAPIPath(parentProgressQAChildID, "/exams/"+parentProgressQAExamID+"/results"),
		parentProgressAPIPath(parentProgressQAChildID, "/report-cards/"+parentProgressQAExamID),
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

// TestParentProgress_RoleIsolation_AllUnauthorizedRoles tests that admin, school_admin, teacher,
// student, superadmin, super_admin and unauthenticated requests are forbidden from /parent/progress.
func TestParentProgress_RoleIsolation_AllUnauthorizedRoles(t *testing.T) {
	gw := newParentProgressCountingGateway()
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

// TestParentProgress_ExamStatusFiltering ensures only PUBLISHED exams are rendered,
// and other statuses (DRAFT, SCHEDULED, CANCELLED, COMPLETED, ARCHIVED) are strictly filtered out.
func TestParentProgress_ExamStatusFiltering(t *testing.T) {
	gw := newParentProgressCountingGateway()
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

// TestParentProgress_Results404Alone_ShowsNotPublishedInfoState verifies that if /results returns 404
// even when /report-cards returns 200, the page shows the 'Results are not published yet' info state.
func TestParentProgress_Results404Alone_ShowsNotPublishedInfoState(t *testing.T) {
	gw := newParentProgressCountingGateway()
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

// TestParentProgress_Homework_OverdueAndDueDateMatrix verifies overdue and status calculation
// across various submission states and due dates.
func TestParentProgress_Homework_OverdueAndDueDateMatrix(t *testing.T) {
	gw := newParentProgressCountingGateway()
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

// TestParentProgress_BadGateway502_Handling tests that upstream 502 Bad Gateway
// produces localized generic errors and never leaks Go error strings or raw proxy errors.
func TestParentProgress_BadGateway502_Handling(t *testing.T) {
	endpoints := []struct {
		name string
		path string
		exam string
	}{
		{"children", "/api/v1/parent/children", ""},
		{"homework", parentProgressAPIPath(parentProgressQAChildID, "/homework"), ""},
		{"exams", parentProgressAPIPath(parentProgressQAChildID, "/exams"), ""},
		{"results", parentProgressAPIPath(parentProgressQAChildID, "/exams/"+parentProgressQAExamID+"/results"), parentProgressQAExamID},
		{"report_card", parentProgressAPIPath(parentProgressQAChildID, "/report-cards/"+parentProgressQAExamID), parentProgressQAExamID},
	}

	for _, ep := range endpoints {
		t.Run(ep.name, func(t *testing.T) {
			gw := newParentProgressCountingGateway()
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

// TestParentProgress_NoMockDataAndDynamicRendering verifies that random scores,
// marks, names and remarks are displayed without any legacy mock numbers.
func TestParentProgress_NoMockDataAndDynamicRendering(t *testing.T) {
	gw := newParentProgressCountingGateway()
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

// On a phone each result is a subject card with the same data as the table, and the report card is
// stacked label and value pairs (S-PA-PROGRESS-PHONE).
func TestParentProgress_PhoneResultCardsShowTheSameResultsAsTheTable(t *testing.T) {
	gw, fx := newProgressGateway(t)
	app := parentApp(t, gw)

	status, body := getAs(t, app, "parent", "/parent/progress?child="+progressChildA+"&exam="+progressExamA)
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	if !strings.Contains(body, `class="md:hidden divide-y divide-white/5" data-testid="result-cards"`) ||
		!strings.Contains(body, `class="hidden md:block overflow-x-auto"`) {
		t.Errorf("cards must show below md and the table from md up")
	}
	cards := sectionAfter(t, body, `data-testid="result-cards"`, `</ul>`)
	if cardCount, rowCount := strings.Count(cards, `data-testid="result-card"`), strings.Count(body, `data-testid="result-row"`); cardCount != rowCount || cardCount == 0 {
		t.Errorf("expected one card per table row, got %d cards and %d rows", cardCount, rowCount)
	}
	assertProgressContains(t, cards, fx.subject, fmt.Sprintf("%d / %d", fx.marks, fx.maxMarks), fx.grade, fx.remark, "History", "Absent")

	report := sectionAfter(t, body, `data-testid="report-card"`, `</dl>`)
	if !strings.Contains(body, `class="grid grid-cols-1 sm:grid-cols-4 gap-3 sm:gap-4 text-sm" data-testid="report-card"`) {
		t.Errorf("the report card must stack to one column on a phone")
	}
	if n := strings.Count(report, `class="flex items-baseline justify-between gap-3 sm:block"`); n < 3 {
		t.Errorf("expected label and value pairs on one line on a phone, got %d", n)
	}
}
