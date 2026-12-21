package handler_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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

type teacherGradingGateway struct {
	mu          sync.Mutex
	assignments []domain.TeacherAssignment
	submissions map[string][]domain.TeacherSubmission
	gradeStatus int
	gradeCalls  int
	lastBody    string
	// listStatus and submissionsStatus, when set, make the assignment list and the
	// submissions list answer with that error status.
	listStatus        int
	submissionsStatus int
	// gradeOmitsName makes the grade response carry only the student ID, as the
	// assessment-service grade endpoint does.
	gradeOmitsName bool
}

func (g *teacherGradingGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")

	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assignments":
		if g.listStatus != 0 {
			writeGatewayError(w, g.listStatus, "error")
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": g.assignments})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/assignments/") && strings.HasSuffix(r.URL.Path, "/submissions"):
		if g.submissionsStatus != 0 {
			writeGatewayError(w, g.submissionsStatus, "error")
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/assignments/"), "/submissions")
		subs, ok := g.submissions[id]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "not found"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": subs})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/assignments/"):
		id := strings.TrimPrefix(r.URL.Path, "/api/v1/assignments/")
		for _, a := range g.assignments {
			if a.ID == id {
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": a})
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "not found"})
	case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/api/v1/assignments/submissions/") && strings.HasSuffix(r.URL.Path, "/grade"):
		g.gradeCalls++
		raw, _ := io.ReadAll(r.Body)
		g.lastBody = string(raw)
		if g.gradeStatus != 0 && g.gradeStatus != http.StatusOK {
			w.WriteHeader(g.gradeStatus)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "error"})
			return
		}
		var req domain.GradeSubmissionRequest
		_ = json.Unmarshal(raw, &req)
		marks := req.MarksObtained
		name := "Alex Student"
		if g.gradeOmitsName {
			name = ""
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": domain.TeacherSubmission{
				ID:            "sub-1",
				AssignmentID:  "asgn-1",
				StudentID:     "std-alex",
				StudentName:   name,
				SubmittedAt:   time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC),
				Status:        "GRADED",
				MarksObtained: &marks,
				MaxMarks:      20,
				Feedback:      req.Feedback,
			},
		})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func setupTeacherGradingApp(t *testing.T, gw http.Handler) *fiber.App {
	t.Helper()
	srv := httptest.NewServer(acceptsSessions(gw))
	t.Cleanup(srv.Close)
	cfg := newTestConfig(srv.URL)
	app := fiber.New()
	app.Use(middleware.I18n())
	handler.NewDashboardHandler(cfg, client.NewGatewayClientWithHTTP(cfg, srv.Client())).SetupRoutes(app)
	return app
}

func TestTeacherGrading_ListSubmissionsAndGradeFlows(t *testing.T) {
	submittedAt := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	staleMarks := 99.0
	gw := &teacherGradingGateway{
		assignments: []domain.TeacherAssignment{
			{
				ID: "asgn-1", ClassName: "Grade 10", SectionName: "A", SubjectName: "Math",
				Title: "Algebra Set 1", DueDate: time.Date(2026, 6, 5, 0, 0, 0, 0, time.UTC),
				MaxMarks: 20, SubmittedCount: 4, LateCount: 1, GradedCount: 2,
			},
		},
		submissions: map[string][]domain.TeacherSubmission{
			"asgn-1": {
				{
					ID: "sub-1", AssignmentID: "asgn-1", StudentName: "Alex Student",
					SubmittedAt: submittedAt, SubmissionText: "My solution", SubmissionFileURL: "https://example.com/work.pdf",
					Status: "SUBMITTED", MarksObtained: &staleMarks, Feedback: "hidden-stale-feedback",
				},
				{
					ID: "sub-2", AssignmentID: "asgn-1", StudentName: "Bella Student",
					SubmittedAt: submittedAt, SubmissionFileURL: "javascript:alert(1)",
					Status: "GRADED", MarksObtained: func() *float64 { v := 17.5; return &v }(), Feedback: "Well done",
				},
				{
					// The gateway can answer without a name (member-service down): the card shows the ID.
					ID: "sub-3", AssignmentID: "asgn-1", StudentID: "std-unnamed-7",
					SubmittedAt: submittedAt, Status: "SUBMITTED",
				},
			},
		},
	}

	app := setupTeacherGradingApp(t, gw)
	jwtCookie := &http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("teacher", "teacher.user", "Amara Teacher", "Greenwood High")}
	doReq := func(req *http.Request) *http.Response {
		t.Helper()
		req.AddCookie(jwtCookie)
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 1. List assignments (AC1, AC6)
	resp := doReq(httptest.NewRequest(http.MethodGet, "/teacher/grading", nil))
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	body := string(raw)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /teacher/grading = %d, want 200", resp.StatusCode)
	}
	for _, want := range []string{"Algebra Set 1", "4 submitted", "1 late", "2 graded"} {
		if !strings.Contains(body, want) {
			t.Errorf("grading list missing %q", want)
		}
	}
	if strings.Contains(body, "Grading will be available here in a later update") {
		t.Error("old placeholder text still present on /teacher/grading")
	}

	// 2. Out-of-scope assignment -> 404 (AC5)
	resp = doReq(httptest.NewRequest(http.MethodGet, "/teacher/grading/assignments/foreign", nil))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown assignment = %d, want 404", resp.StatusCode)
	}

	// 3. Submissions page (AC2, AC3, AC4)
	resp = doReq(httptest.NewRequest(http.MethodGet, "/teacher/grading/assignments/asgn-1", nil))
	raw, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	body = string(raw)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /teacher/grading/assignments/asgn-1 = %d, want 200", resp.StatusCode)
	}
	if !strings.Contains(body, `target="_blank" rel="noopener noreferrer"`) || !strings.Contains(body, "https://example.com/work.pdf") {
		t.Error("submission link missing target=_blank rel=noopener noreferrer")
	}
	if strings.Contains(body, "javascript:alert(1)") {
		t.Error("unsafe javascript: link rendered")
	}
	if strings.Contains(body, "hidden-stale-feedback") || strings.Contains(body, "99 / 20") {
		t.Error("non-GRADED submission leaked marks or feedback")
	}
	if !strings.Contains(body, "17.5 / 20") || !strings.Contains(body, "Edit grade") {
		t.Error("GRADED submission missing mark or Edit grade toggle")
	}
	for _, want := range []string{"Alex Student", "Bella Student", "std-unnamed-7"} {
		if !strings.Contains(body, want) {
			t.Errorf("submissions page missing student label %q", want)
		}
	}

	tokens := formTokenRe.FindAllStringSubmatch(body, -1)
	if len(tokens) < 1 {
		t.Fatalf("missing form_token in submissions page")
	}
	token1 := tokens[0][1]

	postGrade := func(ft string, marks string, wantStatus int) string {
		form := url.Values{
			"form_token":            {ft},
			"marks_obtained":        {marks},
			"feedback":              {"Nice work"},
			"expected_submitted_at": {submittedAt.UTC().Format(time.RFC3339Nano)},
		}
		req := httptest.NewRequest(http.MethodPost, "/teacher/grading/assignments/asgn-1/submissions/sub-1/grade", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		r := doReq(req)
		defer func() { _ = r.Body.Close() }()
		b, _ := io.ReadAll(r.Body)
		if r.StatusCode != wantStatus {
			t.Fatalf("POST grade = %d, want %d (%s)", r.StatusCode, wantStatus, b)
		}
		return string(b)
	}

	// 4. Out-of-range marks -> inline validation, 0 backend calls (AC3)
	errBody := postGrade(token1, "25", http.StatusOK)
	if !strings.Contains(errBody, "Enter a mark between 0 and the maximum.") {
		t.Errorf("out-of-range body = %s", errBody)
	}
	if gw.gradeCalls != 0 {
		t.Errorf("gradeCalls = %d, want 0 on validation error", gw.gradeCalls)
	}
	token1 = formTokenRe.FindStringSubmatch(errBody)[1]

	// 5. 409 Conflict -> localized message (AC5)
	gw.gradeStatus = http.StatusConflict
	conflictBody := postGrade(token1, "18", http.StatusOK)
	if !strings.Contains(conflictBody, "This submission changed while you were grading. Reload it and try again.") {
		t.Errorf("conflict body = %s", conflictBody)
	}
	token1 = formTokenRe.FindStringSubmatch(conflictBody)[1]

	// 6. 403 Forbidden -> "Not your class." (AC5)
	gw.gradeStatus = http.StatusForbidden
	forbBody := postGrade(token1, "18", http.StatusOK)
	if !strings.Contains(forbBody, "Not your class.") {
		t.Errorf("forbidden body = %s", forbBody)
	}
	token1 = formTokenRe.FindStringSubmatch(forbBody)[1]

	// 7. 500 -> generic error (AC5)
	gw.gradeStatus = http.StatusInternalServerError
	err500Body := postGrade(token1, "18", http.StatusOK)
	if !strings.Contains(err500Body, "Could not save the grade. Please try again.") {
		t.Errorf("500 body = %s", err500Body)
	}
	token1 = formTokenRe.FindStringSubmatch(err500Body)[1]

	// 8. Valid grade -> GRADED card + Edit grade + expected_submitted_at sent (AC3)
	gw.gradeStatus = http.StatusOK
	okBody := postGrade(token1, "18", http.StatusOK)
	if !strings.Contains(okBody, "Grade saved.") || !strings.Contains(okBody, "18 / 20") || !strings.Contains(okBody, "Edit grade") {
		t.Errorf("success body = %s", okBody)
	}
	if !strings.Contains(gw.lastBody, `"expected_submitted_at":"2026-06-01T09:00:00Z"`) {
		t.Errorf("grade request missing expected_submitted_at: %s", gw.lastBody)
	}
}

var gradingSubmittedAt = time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)

// newGradingFixture returns a gateway with one assignment and one ungraded submission,
// plus a function that sends a request as the signed-in teacher.
func newGradingFixture(t *testing.T) (*teacherGradingGateway, func(req *http.Request) *http.Response) {
	t.Helper()
	gw := &teacherGradingGateway{
		assignments: []domain.TeacherAssignment{{
			ID: "asgn-1", Title: "Algebra Set 1", MaxMarks: 20,
			DueDate: time.Date(2026, 6, 5, 0, 0, 0, 0, time.UTC),
		}},
		submissions: map[string][]domain.TeacherSubmission{
			"asgn-1": {{
				ID: "sub-1", AssignmentID: "asgn-1", StudentName: "Alex Student",
				SubmittedAt: gradingSubmittedAt, Status: "SUBMITTED",
			}},
		},
	}
	app := setupTeacherGradingApp(t, gw)
	jwtCookie := &http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("teacher", "teacher.user", "Amara Teacher", "Greenwood High")}
	return gw, func(req *http.Request) *http.Response {
		t.Helper()
		req.AddCookie(jwtCookie)
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
}

func readGradingBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// gradingFormToken loads the submissions page and returns the first card's form token.
func gradingFormToken(t *testing.T, doReq func(req *http.Request) *http.Response) string {
	t.Helper()
	body := readGradingBody(t, doReq(httptest.NewRequest(http.MethodGet, "/teacher/grading/assignments/asgn-1", nil)))
	m := formTokenRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no form_token on submissions page: %s", body)
	}
	return m[1]
}

func newGradePost(token string, marks string, expected string, htmx bool) *http.Request {
	form := url.Values{
		"form_token":            {token},
		"marks_obtained":        {marks},
		"feedback":              {"Nice work"},
		"expected_submitted_at": {expected},
	}
	req := httptest.NewRequest(http.MethodPost, "/teacher/grading/assignments/asgn-1/submissions/sub-1/grade", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	return req
}

func TestTeacherGradeSubmission_SavedCardKeepsTheListedStudentName(t *testing.T) {
	gw, doReq := newGradingFixture(t)
	gw.gradeOmitsName = true
	token := gradingFormToken(t, doReq)
	body := readGradingBody(t, doReq(newGradePost(token, "18", gradingSubmittedAt.Format(time.RFC3339Nano), true)))
	if !strings.Contains(body, "Grade saved.") {
		t.Fatalf("grade was not saved: %s", body)
	}
	if !strings.Contains(body, "Alex Student") || strings.Contains(body, "std-alex") {
		t.Errorf("saved card should show the listed name, not the student ID: %s", body)
	}
}

func TestTeacherGradeSubmission_RejectsMarksThatAreNotAValidNumber(t *testing.T) {
	expected := gradingSubmittedAt.Format(time.RFC3339Nano)
	tests := []struct {
		name  string
		marks string
	}{
		{name: "not a number", marks: "NaN"},
		{name: "infinity", marks: "Inf"},
		{name: "negative infinity", marks: "-Inf"},
		{name: "text", marks: "abc"},
		{name: "negative", marks: "-1"},
		{name: "empty", marks: ""},
		{name: "above maximum", marks: "20.5"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw, doReq := newGradingFixture(t)
			token := gradingFormToken(t, doReq)
			resp := doReq(newGradePost(token, tt.marks, expected, true))
			body := readGradingBody(t, resp)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			if !strings.Contains(body, "Enter a mark between 0 and the maximum.") {
				t.Errorf("marks %q: invalid-mark message missing: %s", tt.marks, body)
			}
			if strings.Contains(body, "Could not save the grade") {
				t.Errorf("marks %q: generic save error shown instead of the invalid-mark message", tt.marks)
			}
			if gw.gradeCalls != 0 {
				t.Errorf("marks %q: gradeCalls = %d, want 0", tt.marks, gw.gradeCalls)
			}
		})
	}
}

func TestTeacherGradeSubmission_RejectsUnparsableExpectedSubmittedAt(t *testing.T) {
	gw, doReq := newGradingFixture(t)
	token := gradingFormToken(t, doReq)
	body := readGradingBody(t, doReq(newGradePost(token, "18", "yesterday", true)))
	if !strings.Contains(body, "Your form expired. Reload the page and try again.") {
		t.Errorf("unparsable expected_submitted_at not refused: %s", body)
	}
	if gw.gradeCalls != 0 {
		t.Errorf("gradeCalls = %d, want 0: a grade must not be saved without its changed-submission guard", gw.gradeCalls)
	}
}

func TestTeacherGradeSubmission_ReusedFormTokenIsRefusedAsExpired(t *testing.T) {
	gw, doReq := newGradingFixture(t)
	token := gradingFormToken(t, doReq)
	expected := gradingSubmittedAt.Format(time.RFC3339Nano)
	_ = readGradingBody(t, doReq(newGradePost(token, "18", expected, true)))
	if gw.gradeCalls != 1 {
		t.Fatalf("first post gradeCalls = %d, want 1", gw.gradeCalls)
	}
	body := readGradingBody(t, doReq(newGradePost(token, "19", expected, true)))
	if !strings.Contains(body, "Your form expired. Reload the page and try again.") {
		t.Errorf("reused token not reported as expired: %s", body)
	}
	if gw.gradeCalls != 1 {
		t.Errorf("gradeCalls = %d after reused token, want 1", gw.gradeCalls)
	}
}

func TestTeacherGradeSubmission_NoJSPostCarriesResultToSubmissionsPage(t *testing.T) {
	expected := gradingSubmittedAt.Format(time.RFC3339Nano)
	tests := []struct {
		name        string
		marks       string
		gradeStatus int
		wantResult  string
		wantText    string
	}{
		{name: "invalid marks", marks: "NaN", wantResult: "invalidMarks", wantText: "Enter a mark between 0 and the maximum."},
		{name: "server error", marks: "18", gradeStatus: http.StatusInternalServerError, wantResult: "saveFailed", wantText: "Could not save the grade. Please try again."},
		{name: "conflict", marks: "18", gradeStatus: http.StatusConflict, wantResult: "submissionChanged", wantText: "This submission changed while you were grading."},
		{name: "forbidden", marks: "18", gradeStatus: http.StatusForbidden, wantResult: "notYourClass", wantText: "Not your class."},
		{name: "saved", marks: "18", wantResult: "saved", wantText: "Grade saved."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw, doReq := newGradingFixture(t)
			gw.gradeStatus = tt.gradeStatus
			token := gradingFormToken(t, doReq)
			resp := doReq(newGradePost(token, tt.marks, expected, false))
			_ = readGradingBody(t, resp)
			if resp.StatusCode != http.StatusSeeOther {
				t.Fatalf("status = %d, want 303", resp.StatusCode)
			}
			loc, err := url.Parse(resp.Header.Get("Location"))
			if err != nil {
				t.Fatal(err)
			}
			if loc.Path != "/teacher/grading/assignments/asgn-1" {
				t.Errorf("redirect path = %q", loc.Path)
			}
			if got := loc.Query().Get("result"); got != tt.wantResult {
				t.Errorf("result = %q, want %q", got, tt.wantResult)
			}
			if got := loc.Query().Get("submission"); got != "sub-1" {
				t.Errorf("submission = %q, want sub-1", got)
			}
			page := readGradingBody(t, doReq(httptest.NewRequest(http.MethodGet, loc.String(), nil)))
			if !strings.Contains(page, tt.wantText) {
				t.Errorf("submissions page after redirect missing %q", tt.wantText)
			}
		})
	}
}

func TestTeacherAssignmentSubmissions_IgnoresUnknownResultCode(t *testing.T) {
	_, doReq := newGradingFixture(t)
	page := readGradingBody(t, doReq(httptest.NewRequest(http.MethodGet, "/teacher/grading/assignments/asgn-1?submission=sub-1&result=%3Cscript%3E", nil)))
	for _, unwanted := range []string{"<script>", "&lt;script&gt;", "Grade saved.", "Could not save the grade"} {
		if strings.Contains(page, unwanted) {
			t.Errorf("unknown result code rendered %q", unwanted)
		}
	}
}

func TestTeacherGrading_ListLoadFailureShowsLoadError(t *testing.T) {
	gw, doReq := newGradingFixture(t)
	gw.listStatus = http.StatusInternalServerError
	resp := doReq(httptest.NewRequest(http.MethodGet, "/teacher/grading", nil))
	body := readGradingBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 with an error message", resp.StatusCode)
	}
	if !strings.Contains(body, "Could not load assignments. Please try again.") {
		t.Errorf("list 5xx did not show the load error: %s", body)
	}
}

// The grading list names each subject in the page language: Khmer when one is entered, else the
// English name, escaped, and nothing when the assessment read carries no name.
func TestTeacherGrading_ListNamesSubjectInPageLanguage(t *testing.T) {
	tests := []struct {
		name        string
		lang        string
		want        []string
		wantMissing []string
	}{
		{
			name:        "English shows the English names",
			lang:        "en",
			want:        []string{"Mathematics", "&lt;b&gt;Science&lt;/b&gt;"},
			wantMissing: []string{"គណិតវិទ្យា", "<b>Science</b>"},
		},
		{
			name:        "Khmer shows the Khmer name, the English one when none is entered",
			lang:        "km",
			want:        []string{"គណិតវិទ្យា", "&lt;b&gt;Science&lt;/b&gt;"},
			wantMissing: []string{"(Mathematics)", "<b>Science</b>"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw, doReq := newGradingFixture(t)
			due := time.Date(2026, 6, 5, 0, 0, 0, 0, time.UTC)
			gw.assignments = []domain.TeacherAssignment{
				{ID: "asgn-1", Title: "Algebra Set 1", MaxMarks: 20, DueDate: due, SubjectName: "Mathematics", SubjectNameKm: "គណិតវិទ្យា"},
				{ID: "asgn-2", Title: "Lab Set 1", MaxMarks: 20, DueDate: due, SubjectName: "<b>Science</b>"},
				{ID: "asgn-3", Title: "Unnamed Set", MaxMarks: 20, DueDate: due},
			}
			req := httptest.NewRequest(http.MethodGet, "/teacher/grading", nil)
			req.AddCookie(&http.Cookie{Name: "skool_lang", Value: tt.lang})
			resp := doReq(req)
			body := readGradingBody(t, resp)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			for _, w := range tt.want {
				if !strings.Contains(body, w) {
					t.Errorf("grading page (%s) is missing %q", tt.lang, w)
				}
			}
			for _, w := range tt.wantMissing {
				if strings.Contains(body, w) {
					t.Errorf("grading page (%s) shows %q", tt.lang, w)
				}
			}
			// GET /assignments names no class or section: a row shows only the subject, never empty
			// brackets or a leading separator.
			for _, stray := range []string{"(", ")", "> ·", "· <", "·  ·"} {
				if strings.Contains(placeCells(body), stray) {
					t.Errorf("grading page (%s) class and subject cells carry a stray %q: %s", tt.lang, stray, placeCells(body))
				}
			}
		})
	}
}

// placeCells returns the text of the grading list's class and subject cells and card lines.
func placeCells(body string) string {
	var out strings.Builder
	for _, marker := range []string{`<td class="px-4 py-3 text-slate-700">`, `<p class="mt-0.5 text-xs text-slate-600">`} {
		rest := body
		for {
			i := strings.Index(rest, marker)
			if i < 0 {
				break
			}
			rest = rest[i+len(marker):]
			end := strings.Index(rest, "</")
			if end < 0 {
				break
			}
			out.WriteString(rest[:end])
			out.WriteString("|")
		}
	}
	return out.String()
}

// A grading row joins the class, section and subject it has with one separator each, and nothing
// else: a missing class or section leaves no gap.
func TestTeacherGrading_ListJoinsOnlyTheClassSectionAndSubjectItHas(t *testing.T) {
	due := time.Date(2026, 6, 5, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name     string
		asgn     domain.TeacherAssignment
		wantCell string
		wantCard string
	}{
		{
			name:     "subject only",
			asgn:     domain.TeacherAssignment{ID: "a1", Title: "T", DueDate: due, SubjectName: "Math"},
			wantCell: "Math|",
			wantCard: "Math · 2026-06-05|",
		},
		{
			name:     "class, section and subject",
			asgn:     domain.TeacherAssignment{ID: "a1", Title: "T", DueDate: due, ClassName: "Grade 10", SectionName: "A", SubjectName: "Math"},
			wantCell: "Grade 10 · A · Math|",
			wantCard: "Grade 10 · Math · 2026-06-05|",
		},
		{
			name:     "nothing named",
			asgn:     domain.TeacherAssignment{ID: "a1", Title: "T", DueDate: due},
			wantCell: "|",
			wantCard: "2026-06-05|",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw, doReq := newGradingFixture(t)
			gw.assignments = []domain.TeacherAssignment{tt.asgn}
			body := readGradingBody(t, doReq(httptest.NewRequest(http.MethodGet, "/teacher/grading", nil)))
			got := strings.Join(strings.Fields(placeCells(body)), " ")
			want := strings.Join(strings.Fields(tt.wantCell+tt.wantCard), " ")
			if got != want {
				t.Errorf("class and subject text = %q, want %q", got, want)
			}
		})
	}
}

func TestTeacherAssignmentSubmissions_ListErrors(t *testing.T) {
	tests := []struct {
		name     string
		status   int
		wantText string
	}{
		{name: "forbidden", status: http.StatusForbidden, wantText: "Not your class."},
		{name: "server error", status: http.StatusInternalServerError, wantText: "Could not load assignments. Please try again."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw, doReq := newGradingFixture(t)
			gw.submissionsStatus = tt.status
			resp := doReq(httptest.NewRequest(http.MethodGet, "/teacher/grading/assignments/asgn-1", nil))
			body := readGradingBody(t, resp)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200 with an error message", resp.StatusCode)
			}
			if !strings.Contains(body, tt.wantText) {
				t.Errorf("submissions list %d did not show %q", tt.status, tt.wantText)
			}
			if strings.Contains(body, "form_token") {
				t.Error("grade form rendered although the submissions list failed")
			}
		})
	}
}
