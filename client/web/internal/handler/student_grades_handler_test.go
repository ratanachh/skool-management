package handler_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

const (
	gradesExamsPath = "/api/v1/student/exams"
	gradesExamA     = "exam-a1"
	gradesExamB     = "exam-b2"
)

func gradesResultsPath(examID string) string { return gradesExamsPath + "/" + examID + "/results" }

func gradesCardPath(examID string) string { return "/api/v1/student/report-cards/" + examID }

// fakeGradesGateway serves the three student portal endpoints used by the grades page (INC1-24).
type fakeGradesGateway struct {
	mu      sync.Mutex
	calls   map[string]int
	tokens  map[string]string
	exams   []domain.PortalExam
	results map[string][]domain.PortalExamResult
	cards   map[string]*domain.PortalReportCard
	// status overrides keyed by URL path; a non-zero value answers with that status.
	fail map[string]int
}

func newFakeGradesGateway() *fakeGradesGateway {
	return &fakeGradesGateway{
		calls:  make(map[string]int),
		tokens: make(map[string]string),
		exams: []domain.PortalExam{
			{ID: gradesExamA, Name: "Term Two Assessment 2026", ExamType: "MIDTERM", StartDate: "2026-10-05", EndDate: "2026-10-09", Status: "PUBLISHED"},
			{ID: gradesExamB, Name: "Spelling Check Nine", ExamType: "QUIZ", StartDate: "2026-09-14", EndDate: "2026-09-14", Status: "PUBLISHED"},
		},
		results: map[string][]domain.PortalExamResult{
			gradesExamA: {
				{ID: "r1", ExamID: gradesExamA, SubjectName: "Khmer Literature", MarksObtained: 73.5, MaxMarks: 80, Grade: "B+", Remarks: "Steady progress"},
				{ID: "r2", ExamID: gradesExamA, SubjectName: "Applied Geometry", MarksObtained: 0, MaxMarks: 60, Grade: "F", IsAbsent: true},
			},
			gradesExamB: {
				{ID: "r3", ExamID: gradesExamB, SubjectName: "English Spelling", MarksObtained: 17, MaxMarks: 25, Grade: "C"},
			},
		},
		cards: map[string]*domain.PortalReportCard{
			gradesExamA: {ExamID: gradesExamA, ExamName: "Term Two Assessment 2026", TotalMarksObtained: 73.5, TotalMaxMarks: 140, OverallPercentage: 52.5, OverallGrade: "C-", ClassRank: 17, TotalClassStudents: 43, PrincipalRemarks: "Attend the geometry retake"},
			gradesExamB: {ExamID: gradesExamB, ExamName: "Spelling Check Nine", TotalMarksObtained: 17, TotalMaxMarks: 25, OverallPercentage: 68, OverallGrade: "C"},
		},
		fail: make(map[string]int),
	}
}

func (g *fakeGradesGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	g.calls[r.URL.Path]++
	g.tokens[r.URL.Path] = r.Header.Get("Authorization")
	status := g.fail[r.URL.Path]
	g.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	if status != 0 {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": rawPortalError})
		return
	}

	path := r.URL.Path
	var data any
	switch {
	case path == gradesExamsPath:
		data = g.exams
	case strings.HasPrefix(path, gradesExamsPath+"/") && strings.HasSuffix(path, "/results"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, gradesExamsPath+"/"), "/results")
		res, ok := g.results[id]
		if !ok {
			g.notFound(w)
			return
		}
		data = res
	case strings.HasPrefix(path, "/api/v1/student/report-cards/"):
		card, ok := g.cards[strings.TrimPrefix(path, "/api/v1/student/report-cards/")]
		if !ok {
			g.notFound(w)
			return
		}
		data = card
	default:
		g.notFound(w)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
}

func (g *fakeGradesGateway) notFound(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNotFound)
	_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "exam not found"})
}

func (g *fakeGradesGateway) callCount(path string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls[path]
}

// totalCalls counts calls to the student portal endpoints (auth middleware calls are excluded).
func (g *fakeGradesGateway) totalCalls() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for p, c := range g.calls {
		if strings.HasPrefix(p, "/api/v1/student/") {
			n += c
		}
	}
	return n
}

// The figures the old mock grades page showed (W7).
var gradesMockFigures = []string{"3.92", "4.00 Scale", "48 / 60", "Dean&#39;s List", "Top 5% Cohort", "Advanced Physics 101", "Calculus BC", "96.5%", "98.0%", "Fall Semester 2026", "Greenwood High School", "Cumulative GPA"}

func TestStudentGrades_ExamsResultsAndReportCard(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		selected   string
		want       []string
		notWant    []string
		wantCalled []string
		notCalled  []string
	}{
		{
			name:     "default selects the most recent exam",
			path:     "/student/grades",
			selected: gradesExamA,
			want: []string{
				"Term Two Assessment 2026", "Spelling Check Nine", "Mid-term", "Quiz",
				"2026-10-05 – 2026-10-09", "2026-09-14",
				`href="/student/grades?exam=exam-b2"`,
				// results
				"Khmer Literature", "73.5 / 80", "B+", "Steady progress", "Applied Geometry", "Absent",
				// report card: total, percentage, grade, rank, remarks
				"73.5 / 140", "52.5%", "C-", "17 of 43", "Attend the geometry retake",
			},
			notWant:    []string{"English Spelling", "0 / 60"},
			wantCalled: []string{gradesResultsPath(gradesExamA), gradesCardPath(gradesExamA)},
			notCalled:  []string{gradesResultsPath(gradesExamB), gradesCardPath(gradesExamB)},
		},
		{
			name:     "?exam= selects another exam; no rank when the backend sends none",
			path:     "/student/grades?exam=" + gradesExamB,
			selected: gradesExamB,
			want:     []string{"English Spelling", "17 / 25", "68.0%"},
			notWant:  []string{"Khmer Literature", "Class rank", "Steady progress"},
			wantCalled: []string{
				gradesResultsPath(gradesExamB), gradesCardPath(gradesExamB),
			},
			notCalled: []string{gradesResultsPath(gradesExamA), gradesCardPath(gradesExamA)},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gw := newFakeGradesGateway()
			app := parentApp(t, gw)

			status, body := getAs(t, app, "student", tc.path)
			if status != http.StatusOK {
				t.Fatalf("expected 200, got %d", status)
			}
			assertContains(t, body, tc.want...)
			assertNotContains(t, body, tc.notWant...)
			assertNotContains(t, body, gradesMockFigures...)
			assertNotContains(t, body, "Results are not published yet", "No published exams yet", rawPortalError)
			if n := strings.Count(body, `data-testid="exam-item-selected"`); n != 1 {
				t.Errorf("expected exactly one selected exam, got %d", n)
			}
			if !strings.Contains(body, `href="/student/grades?exam=`+tc.selected+`" class="`) {
				t.Errorf("selected exam link for %s missing", tc.selected)
			}
			for _, p := range tc.wantCalled {
				if gw.callCount(p) != 1 {
					t.Errorf("expected one call to %s, got %d", p, gw.callCount(p))
				}
			}
			for _, p := range tc.notCalled {
				if gw.callCount(p) != 0 {
					t.Errorf("expected no call to %s", p)
				}
			}
			gw.mu.Lock()
			auth := gw.tokens[gradesExamsPath]
			gw.mu.Unlock()
			if !strings.HasPrefix(auth, "Bearer ") || len(auth) <= len("Bearer ") {
				t.Errorf("gateway call must carry the session token, got %q", auth)
			}
		})
	}
}

func TestStudentGrades_SelectedExamAriaCurrent(t *testing.T) {
	gw := newFakeGradesGateway()
	app := parentApp(t, gw)
	_, body := getAs(t, app, "student", "/student/grades?exam="+gradesExamB)
	i := strings.Index(body, `aria-current="true"`)
	if i < 0 {
		t.Fatalf("selected exam must have aria-current")
	}
	if !strings.Contains(body[i:min(len(body), i+400)], "Spelling Check Nine") {
		t.Errorf("aria-current must mark the selected exam")
	}
}

// Figures come from the API response: changing the backend data changes the page (W7).
func TestStudentGrades_NoHardCodedGrade(t *testing.T) {
	gw := newFakeGradesGateway()
	gw.results[gradesExamA] = []domain.PortalExamResult{{SubjectName: "Ceramics Studio", MarksObtained: 41.25, MaxMarks: 57, Grade: "Q7", Remarks: "zeta remark"}}
	gw.cards[gradesExamA] = &domain.PortalReportCard{TotalMarksObtained: 41.25, TotalMaxMarks: 57, OverallPercentage: 72.37, OverallGrade: "Q7", ClassRank: 4, TotalClassStudents: 9}
	app := parentApp(t, gw)

	_, body := getAs(t, app, "student", "/student/grades")
	assertContains(t, body, "Ceramics Studio", "41.25 / 57", "Q7", "zeta remark", "72.4%", "4 of 9")
	assertNotContains(t, body, "Khmer Literature", "73.5", "52.5%", "17 of 43", "B+")
	assertNotContains(t, body, gradesMockFigures...)
}

func TestStudentGrades_NotPublished404(t *testing.T) {
	tests := []struct {
		name        string
		mutate      func(g *fakeGradesGateway)
		path        string
		wantInfo    int
		want        []string
		wantNoTable bool
	}{
		{
			name: "results and report card both 404",
			mutate: func(g *fakeGradesGateway) {
				g.fail[gradesResultsPath(gradesExamA)] = http.StatusNotFound
				g.fail[gradesCardPath(gradesExamA)] = http.StatusNotFound
			},
			path:        "/student/grades",
			wantInfo:    2,
			wantNoTable: true,
		},
		{
			name:        "exam id outside the published list: backend 404",
			mutate:      func(g *fakeGradesGateway) {},
			path:        "/student/grades?exam=exam-draft-9",
			wantInfo:    2,
			wantNoTable: true,
			want:        []string{"Term Two Assessment 2026"},
		},
		{
			name: "only report card 404: results still shown",
			mutate: func(g *fakeGradesGateway) {
				g.fail[gradesCardPath(gradesExamA)] = http.StatusNotFound
			},
			path:     "/student/grades",
			wantInfo: 1,
			want:     []string{"Khmer Literature", "73.5 / 80"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gw := newFakeGradesGateway()
			tc.mutate(gw)
			app := parentApp(t, gw)

			status, body := getAs(t, app, "student", tc.path)
			if status != http.StatusOK {
				t.Fatalf("expected 200, got %d", status)
			}
			if n := strings.Count(body, "Results are not published yet"); n != tc.wantInfo {
				t.Errorf("expected %d not-published notes, got %d", tc.wantInfo, n)
			}
			assertContains(t, body, tc.want...)
			assertNotContains(t, body, rawPortalError, "exam not found", `data-testid="list-error"`)
			if tc.wantNoTable && strings.Contains(body, `data-testid="result-row"`) {
				t.Errorf("no result rows expected")
			}
		})
	}
}

func TestStudentGrades_NotPublishedKhmer(t *testing.T) {
	gw := newFakeGradesGateway()
	gw.fail[gradesResultsPath(gradesExamA)] = http.StatusNotFound
	app := parentApp(t, gw)
	_, body := getAs(t, app, "student", "/student/grades", "km")
	assertContains(t, body, "លទ្ធផលមិនទាន់បានផ្សព្វផ្សាយនៅឡើយទេ")
}

func TestStudentGrades_Empty(t *testing.T) {
	t.Run("no published exams", func(t *testing.T) {
		gw := newFakeGradesGateway()
		gw.exams = []domain.PortalExam{}
		app := parentApp(t, gw)

		status, body := getAs(t, app, "student", "/student/grades")
		if status != http.StatusOK {
			t.Fatalf("expected 200, got %d", status)
		}
		assertContains(t, body, "No published exams yet", `data-testid="list-empty"`)
		assertNotContains(t, body, gradesMockFigures...)
		assertNotContains(t, body, `data-testid="exam-list"`, "Report card")
		if gw.totalCalls() != 1 {
			t.Errorf("only the exams list may be called when it is empty, got %d calls", gw.totalCalls())
		}
	})
	t.Run("exam with no result rows", func(t *testing.T) {
		gw := newFakeGradesGateway()
		gw.results[gradesExamA] = []domain.PortalExamResult{}
		app := parentApp(t, gw)

		_, body := getAs(t, app, "student", "/student/grades")
		assertContains(t, body, "No results recorded for this exam yet", "73.5 / 140")
		assertNotContains(t, body, `data-testid="result-row"`)
	})
}

func TestStudentGrades_Errors(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable} {
		t.Run("exams list "+http.StatusText(status), func(t *testing.T) {
			gw := newFakeGradesGateway()
			gw.fail[gradesExamsPath] = status
			app := parentApp(t, gw)

			code, body := getAs(t, app, "student", "/student/grades")
			if code != http.StatusOK {
				t.Fatalf("expected 200 with error state, got %d", code)
			}
			assertContains(t, body, `data-testid="list-error"`, `href="/student/grades"`)
			assertNotContains(t, body, rawPortalError, "No published exams yet", "Results are not published yet")
			assertNotContains(t, body, gradesMockFigures...)
		})
		t.Run("results and report card "+http.StatusText(status), func(t *testing.T) {
			gw := newFakeGradesGateway()
			gw.fail[gradesResultsPath(gradesExamA)] = status
			gw.fail[gradesCardPath(gradesExamA)] = status
			app := parentApp(t, gw)

			_, body := getAs(t, app, "student", "/student/grades")
			if n := strings.Count(body, `data-testid="list-error"`); n != 2 {
				t.Errorf("expected an error state per block, got %d", n)
			}
			// The exam list still renders, the retry link keeps the selection.
			assertContains(t, body, "Term Two Assessment 2026", `href="/student/grades?exam=exam-a1"`)
			assertNotContains(t, body, rawPortalError, "Results are not published yet", "Khmer Literature", "52.5%")
		})
	}
	t.Run("only report card fails: results still shown", func(t *testing.T) {
		gw := newFakeGradesGateway()
		gw.fail[gradesCardPath(gradesExamA)] = http.StatusInternalServerError
		app := parentApp(t, gw)

		_, body := getAs(t, app, "student", "/student/grades")
		assertContains(t, body, "Khmer Literature", `data-testid="list-error"`)
		assertNotContains(t, body, "52.5%", rawPortalError)
	})
}

func TestStudentGrades_ForbiddenForOtherRoles(t *testing.T) {
	gw := newFakeGradesGateway()
	app := parentApp(t, gw)
	for _, role := range []string{"school_admin", "teacher", "parent"} {
		t.Run(role, func(t *testing.T) {
			status, body := getAs(t, app, role, "/student/grades?exam="+gradesExamA)
			if status != http.StatusNotFound && status != http.StatusForbidden {
				t.Errorf("expected 403/404, got %d", status)
			}
			assertNotContains(t, body, "Term Two Assessment 2026", "Khmer Literature")
		})
	}
	if gw.totalCalls() != 0 {
		t.Errorf("student endpoints must not be called for other roles")
	}
}

func TestStudentGrades_UnauthenticatedRedirect(t *testing.T) {
	gw := newFakeGradesGateway()
	app := parentApp(t, gw)

	req := httptest.NewRequest(http.MethodGet, "/student/grades", nil)
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("GET /student/grades: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusSeeOther && resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status = %d, want redirect or 401", resp.StatusCode)
	}
	if gw.totalCalls() != 0 {
		t.Errorf("student endpoints must not be called for unauthenticated requests, got %d calls", gw.totalCalls())
	}
}

func TestStudentGrades_ForeignExam_NoDataLeaked(t *testing.T) {
	gw := newFakeGradesGateway()
	app := parentApp(t, gw)

	status, body := getAs(t, app, "student", "/student/grades?exam=unknown-exam-999")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	// Sidebar still renders the published exams
	assertContains(t, body, "Term Two Assessment 2026", "Spelling Check Nine")
	// None is marked as selected
	if strings.Contains(body, `data-testid="exam-item-selected"`) {
		t.Errorf("expected no exam item to be marked selected for unknown exam")
	}
	// Both results and report card show "Results are not published yet"
	if n := strings.Count(body, "Results are not published yet"); n != 2 {
		t.Errorf("expected 2 not-published notices, got %d", n)
	}
	// Zero result rows or report card figures from examA or examB
	assertNotContains(t, body,
		"Khmer Literature", "Applied Geometry", "English Spelling",
		"73.5 / 80", "17 / 25", "73.5 / 140", "52.5%", "68.0%", "Attend the geometry retake",
	)
	if strings.Contains(body, `data-testid="result-row"`) {
		t.Errorf("expected no result rows in body")
	}
	if strings.Contains(body, `data-testid="report-card"`) {
		t.Errorf("expected no report card dl in body")
	}
}

func TestStudentGrades_EmptyKhmer(t *testing.T) {
	gw := newFakeGradesGateway()
	gw.exams = []domain.PortalExam{}
	app := parentApp(t, gw)

	status, body := getAs(t, app, "student", "/student/grades", "km")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	assertContains(t, body, "មិនទាន់មានការប្រឡងដែលបានផ្សព្វផ្សាយនៅឡើយទេ", `data-testid="list-empty"`)
}

func TestStudentGrades_ExamTypeBadge(t *testing.T) {
	gw := newFakeGradesGateway()
	gw.exams = []domain.PortalExam{
		{ID: "e1", Name: "Exam 1", ExamType: "FINAL", StartDate: "2026-12-01", Status: "PUBLISHED"},
		{ID: "e2", Name: "Exam 2", ExamType: "UNIT_TEST", StartDate: "2026-11-01", Status: "PUBLISHED"},
		{ID: "e3", Name: "Exam 3", ExamType: "CUSTOM_TYPE", StartDate: "2026-10-01", Status: "PUBLISHED"},
	}
	app := parentApp(t, gw)

	// English
	_, bodyEN := getAs(t, app, "student", "/student/grades")
	assertContains(t, bodyEN, "Final", "Unit test", "CUSTOM_TYPE")

	// Khmer
	_, bodyKM := getAs(t, app, "student", "/student/grades", "km")
	assertContains(t, bodyKM, "ការប្រឡងបញ្ចប់ឆមាស", "តេស្តតាមមេរៀន", "CUSTOM_TYPE")
}

// TestStudentGrades_SubjectNamesShownWithFallback checks that the grades page shows the subject
// names the backend sends and still answers 200 when subject_name is empty.
func TestStudentGrades_SubjectNamesShownWithFallback(t *testing.T) {
	gw := newFakeGradesGateway()
	app := parentApp(t, gw)

	status, body := getAs(t, app, "student", "/student/grades?exam="+gradesExamA)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if !strings.Contains(body, "Khmer Literature") || !strings.Contains(body, "Applied Geometry") {
		t.Errorf("expected subject names on student grades page")
	}

	for i := range gw.results[gradesExamA] {
		gw.results[gradesExamA][i].SubjectName = ""
	}
	gw.cards[gradesExamA].Subjects = []domain.PortalSubjectScoreReport{
		{SubjectID: "sub-1", SubjectName: "", MarksObtained: 73.5, MaxMarks: 80, Grade: "B+"},
	}
	status, body = getAs(t, app, "student", "/student/grades?exam="+gradesExamA)
	if status != http.StatusOK {
		t.Fatalf("empty subject_name status = %d, want 200", status)
	}
	if !strings.Contains(body, "73.5 / 80") {
		t.Errorf("expected marks to render even without subject names")
	}
}
