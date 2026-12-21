package handler_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// Exam setup page tests.

// fakeExamGateway serves the gateway endpoints the exam setup pages call.
type fakeExamGateway struct {
	mu        sync.Mutex
	calls     []string
	bodies    map[string]string
	exams     []domain.Exam
	schedules map[string][]domain.ExamSchedule
	scales    []domain.GradingScale
	classes   []domain.GradeClass
	subjects  []domain.Subject
	overrides map[string]http.HandlerFunc
}

func newFakeExamGateway() *fakeExamGateway {
	return &fakeExamGateway{
		bodies:    map[string]string{},
		overrides: map[string]http.HandlerFunc{},
		exams: []domain.Exam{
			{ID: "ex-mid", AcademicYearID: "yr-26", TermID: "tm-1", Name: "Mid-term 2026", ExamType: "MID_TERM",
				StartDate: "2026-12-01", EndDate: "2026-12-05", Status: domain.ExamStatusScheduled},
			{ID: "ex-pub", AcademicYearID: "yr-26", TermID: "tm-1", Name: "Quiz week", ExamType: "QUIZ",
				StartDate: "2026-10-01", EndDate: "2026-10-02", GradingScaleID: "gs-1", Status: domain.ExamStatusPublished},
		},
		schedules: map[string][]domain.ExamSchedule{
			"ex-mid": {
				{ID: "sc-1", ExamID: "ex-mid", ClassID: "cls-7", SubjectID: "sub-math", ExamDate: "2026-12-01", MaxMarks: 100},
				{ID: "sc-2", ExamID: "ex-mid", ClassID: "cls-8", SubjectID: "sub-kh", ExamDate: "2026-12-02", MaxMarks: 50},
			},
			"ex-pub": {{ID: "sc-3", ExamID: "ex-pub", ClassID: "cls-7", SubjectID: "sub-kh", ExamDate: "2026-10-01", MaxMarks: 20}},
		},
		scales: []domain.GradingScale{{ID: "gs-1", Name: "Letters", ScaleType: "LETTER", Rules: []domain.GradeRule{
			{MinScore: 50, MaxScore: 100, Grade: "A"}, {MinScore: 0, MaxScore: 49.99, Grade: "F"}}}},
		classes:  []domain.GradeClass{{ID: "cls-7", Name: "Grade 7"}, {ID: "cls-8", Name: "Grade 8"}},
		subjects: []domain.Subject{{ID: "sub-math", Name: "Mathematics"}, {ID: "sub-kh", Name: "Khmer"}},
	}
}

func (g *fakeExamGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	key := r.Method + " " + r.URL.Path
	g.mu.Lock()
	g.calls = append(g.calls, key)
	g.bodies[key] = string(body)
	override := g.overrides[key]
	g.mu.Unlock()
	if override != nil {
		override(w, r)
		return
	}

	send := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": v})
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case key == "GET /api/v1/auth/me":
		send(http.StatusOK, domain.UserAccount{ID: "u"})
	case key == "GET /api/v1/tenants/me":
		send(http.StatusOK, domain.SchoolTenant{ID: "t-1", Name: "Riverside Academy", Regional: domain.TenantRegional{Currency: "USD", DefaultLanguage: "en"}})
	case key == "GET /api/v1/academic/years":
		send(http.StatusOK, []domain.AcademicYear{{ID: "yr-25", Name: "2025-2026"}, {ID: "yr-26", Name: "2026-2027", IsCurrent: true}})
	case key == "GET /api/v1/academic/terms":
		terms := map[string][]domain.AcademicTerm{
			"yr-26": {{ID: "tm-1", Name: "Term 1"}, {ID: "tm-2", Name: "Term 2"}},
			"yr-25": {{ID: "tm-old", Name: "Term 1"}},
		}[r.URL.Query().Get("year_id")]
		send(http.StatusOK, terms)
	case key == "GET /api/v1/academic/classes":
		send(http.StatusOK, g.classes)
	case key == "GET /api/v1/academic/subjects":
		send(http.StatusOK, g.subjects)
	case key == "GET /api/v1/exams/grading-scales":
		send(http.StatusOK, g.scales)
	case key == "POST /api/v1/exams/grading-scales":
		var req domain.CreateGradingScaleRequest
		_ = json.Unmarshal(body, &req)
		scale := domain.GradingScale{ID: "gs-new", Name: req.Name, ScaleType: req.ScaleType, Rules: req.Rules}
		g.scales = append(g.scales, scale)
		send(http.StatusCreated, scale)
	case key == "GET /api/v1/exams":
		list := []domain.Exam{}
		for _, exam := range g.exams {
			if year := r.URL.Query().Get("academic_year_id"); year != "" && exam.AcademicYearID != year {
				continue
			}
			if term := r.URL.Query().Get("term_id"); term != "" && exam.TermID != term {
				continue
			}
			list = append(list, exam)
		}
		send(http.StatusOK, list)
	case key == "POST /api/v1/exams":
		var req domain.SaveExamRequest
		_ = json.Unmarshal(body, &req)
		exam := domain.Exam{ID: "ex-new", Name: req.Name, ExamType: req.ExamType, AcademicYearID: req.AcademicYearID,
			TermID: req.TermID, StartDate: req.StartDate, EndDate: req.EndDate, Status: domain.ExamStatusScheduled}
		g.exams = append(g.exams, exam)
		send(http.StatusCreated, exam)
	case strings.HasPrefix(r.URL.Path, "/api/v1/exams/"):
		rest := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/exams/"), "/")
		index := -1
		for i := range g.exams {
			if g.exams[i].ID == rest[0] {
				index = i
			}
		}
		if index < 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "exam not found"})
			return
		}
		exam := &g.exams[index]
		switch {
		case len(rest) == 1 && r.Method == http.MethodGet:
			send(http.StatusOK, *exam)
		case len(rest) == 1 && r.Method == http.MethodPut:
			var req domain.SaveExamRequest
			_ = json.Unmarshal(body, &req)
			if req.Name != "" {
				exam.Name = req.Name
			}
			if req.AcademicYearID != "" {
				exam.AcademicYearID, exam.TermID = req.AcademicYearID, req.TermID
			}
			if req.GradingScaleID != "" {
				exam.GradingScaleID = req.GradingScaleID
			}
			send(http.StatusOK, *exam)
		case len(rest) == 2 && rest[1] == "schedules" && r.Method == http.MethodGet:
			send(http.StatusOK, g.schedules[exam.ID])
		case len(rest) == 2 && rest[1] == "schedules" && r.Method == http.MethodPost:
			var req domain.CreateExamScheduleRequest
			_ = json.Unmarshal(body, &req)
			for _, s := range g.schedules[exam.ID] {
				if s.ClassID == req.ClassID && s.SubjectID == req.SubjectID {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusConflict)
					_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "A record with these details already exists"})
					return
				}
			}
			s := domain.ExamSchedule{ID: "sc-new", ExamID: exam.ID, ClassID: req.ClassID, SubjectID: req.SubjectID, ExamDate: req.ExamDate, MaxMarks: req.MaxMarks}
			g.schedules[exam.ID] = append(g.schedules[exam.ID], s)
			send(http.StatusCreated, s)
		case len(rest) == 3 && rest[1] == "schedules" && r.Method == http.MethodDelete:
			kept := g.schedules[exam.ID][:0:0]
			found := false
			for _, s := range g.schedules[exam.ID] {
				if s.ID == rest[2] {
					found = true
					continue
				}
				kept = append(kept, s)
			}
			if !found {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "exam schedule not found"})
				return
			}
			g.schedules[exam.ID] = kept
			send(http.StatusOK, map[string]string{"id": rest[2]})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	default:
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "not found"})
	}
}

func (g *fakeExamGateway) count(key string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, c := range g.calls {
		if c == key {
			n++
		}
	}
	return n
}

func (g *fakeExamGateway) body(key string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.bodies[key]
}

func examFail(status int, message string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": message})
	}
}

func examRequest(t *testing.T, app *fiber.App, role string, method string, target string, form url.Values, htmx bool) (*http.Response, string) {
	t.Helper()
	var reader io.Reader
	if form != nil {
		reader = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, target, reader)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT(role, "admin.user", "Admin User", "Riverside Academy")})
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

var formTokenRe = regexp.MustCompile(`name="form_token" value="([^"]+)"`)

// examFormToken loads a page and returns the form token of the form posting to action.
func examFormToken(t *testing.T, app *fiber.App, page string, action string) string {
	t.Helper()
	_, body := examRequest(t, app, "school_admin", http.MethodGet, page, nil, false)
	start := strings.Index(body, `hx-post="`+action+`"`)
	if start < 0 {
		t.Fatalf("no form posting to %s on %s", action, page)
	}
	match := formTokenRe.FindStringSubmatch(body[start:])
	if match == nil {
		t.Fatalf("no form token after the %s form", action)
	}
	return match[1]
}

func TestExamListShowsExamsWithNamesCountsAndStatus(t *testing.T) {
	gateway := newFakeExamGateway()
	app := payrollApp(t, gateway)

	resp, body := examRequest(t, app, "school_admin", http.MethodGet, "/admin/exams", nil, false)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	assertContains(t, body, "Mid-term 2026", "Quiz week", "Mid-term", "Quiz", "2026-2027 · Term 1",
		"1 Dec 2026 – 5 Dec 2026", "Scheduled", "Published", `href="/admin/exams/ex-mid"`, "New exam", `href="/admin/exams"`)
	// The sidebar has the new item.
	assertContains(t, body, `href="/admin/exams"`)
	if got := gateway.count("GET /api/v1/exams/ex-mid/schedules"); got != 1 {
		t.Errorf("schedule count calls for ex-mid = %d, want 1", got)
	}
	// The modal has no status field and offers the formal type labels.
	assertNotContains(t, body, `name="status"`, "Publish</button>")
	assertContains(t, body, `value="MID_TERM"`, `value="UNIT_TEST"`, "Unit test")
	// The current year is preselected.
	assertContains(t, body, `<option value="yr-26" selected`)
}

func TestExamListEmptyAndFilteredEmpty(t *testing.T) {
	gateway := newFakeExamGateway()
	gateway.exams = nil
	app := payrollApp(t, gateway)

	_, body := examRequest(t, app, "school_admin", http.MethodGet, "/admin/exams", nil, false)
	assertContains(t, body, "No exams yet", `data-testid="list-empty"`)

	gateway = newFakeExamGateway()
	app = payrollApp(t, gateway)
	_, body = examRequest(t, app, "school_admin", http.MethodGet, "/admin/exams?academic_year_id=yr-25", nil, false)
	assertContains(t, body, "No exams match these filters", "Clear filters")
	assertNotContains(t, body, "Mid-term 2026")
	if gateway.count("GET /api/v1/exams") != 1 {
		t.Error("exam list not requested once")
	}
}

func TestExamListGatewayFailureShowsListError(t *testing.T) {
	gateway := newFakeExamGateway()
	gateway.overrides["GET /api/v1/exams"] = examFail(http.StatusInternalServerError, "pq: relation exams does not exist")
	app := payrollApp(t, gateway)

	_, body := examRequest(t, app, "school_admin", http.MethodGet, "/admin/exams", nil, false)
	assertContains(t, body, `data-testid="list-error"`)
	assertNotContains(t, body, "pq: relation")
}

func TestExamPagesAreNotFoundForTeacherAndParent(t *testing.T) {
	for _, role := range []string{"teacher", "parent", "student"} {
		for _, target := range []string{"/admin/exams", "/admin/exams/ex-mid"} {
			t.Run(role+" "+target, func(t *testing.T) {
				gateway := newFakeExamGateway()
				app := payrollApp(t, gateway)
				resp, body := examRequest(t, app, role, http.MethodGet, target, nil, false)
				if resp.StatusCode != http.StatusNotFound {
					t.Fatalf("status = %d, want 404", resp.StatusCode)
				}
				assertNotContains(t, body, "Mid-term 2026")
				if gateway.count("GET /api/v1/exams") != 0 || gateway.count("GET /api/v1/exams/ex-mid") != 0 {
					t.Error("a wrong role must not reach the exam API")
				}
			})
		}
	}
	gateway := newFakeExamGateway()
	app := payrollApp(t, gateway)
	resp, _ := examRequest(t, app, "teacher", http.MethodPost, "/admin/exams/ex-mid/schedules",
		url.Values{"class_id": {"cls-7"}, "subject_id": {"sub-kh"}, "exam_date": {"2026-12-03"}, "max_marks": {"50"}}, true)
	if resp.StatusCode != http.StatusNotFound || gateway.count("POST /api/v1/exams/ex-mid/schedules") != 0 {
		t.Errorf("teacher post: status %d, gateway calls %d", resp.StatusCode, gateway.count("POST /api/v1/exams/ex-mid/schedules"))
	}
}

func TestExamCreateRedirectsToDetailAndSendsNoStatus(t *testing.T) {
	gateway := newFakeExamGateway()
	app := payrollApp(t, gateway)
	token := examFormToken(t, app, "/admin/exams", "/admin/exams")

	form := url.Values{"form_token": {token}, "name": {"Final 2026"}, "exam_type": {"FINAL"}, "academic_year_id": {"yr-26"},
		"term_id": {"tm-2"}, "start_date": {"2027-03-01"}, "end_date": {"2027-03-10"}}
	resp, _ := examRequest(t, app, "school_admin", http.MethodPost, "/admin/exams", form, true)
	if got := resp.Header.Get("HX-Redirect"); got != "/admin/exams/ex-new?notice=created" {
		t.Fatalf("HX-Redirect = %q", got)
	}
	sent := gateway.body("POST /api/v1/exams")
	for _, want := range []string{`"name":"Final 2026"`, `"exam_type":"FINAL"`, `"term_id":"tm-2"`, `"start_date":"2027-03-01"`} {
		if !strings.Contains(sent, want) {
			t.Errorf("body %s lacks %s", sent, want)
		}
	}
	if strings.Contains(sent, "status") {
		t.Errorf("create body must not carry a status: %s", sent)
	}

	// Replaying the spent token makes no second exam.
	_, body := examRequest(t, app, "school_admin", http.MethodPost, "/admin/exams", form, true)
	assertContains(t, body, "This form has expired")
	if gateway.count("POST /api/v1/exams") != 1 {
		t.Error("a replayed form created a second exam")
	}

	// The new exam's page shows it SCHEDULED with the created notice.
	_, body = examRequest(t, app, "school_admin", http.MethodGet, "/admin/exams/ex-new?notice=created", nil, false)
	assertContains(t, body, "Final 2026", "Scheduled", "Exam created")
}

func TestExamCreateRejectsInvalidForm(t *testing.T) {
	cases := []struct {
		name   string
		change func(url.Values)
		want   string
	}{
		{"no name", func(v url.Values) { v.Set("name", " ") }, "Enter the exam name, up to 150 characters."},
		{"name longer than the database column", func(v url.Values) { v.Set("name", strings.Repeat("ក", 151)) }, "Enter the exam name, up to 150 characters."},
		{"unknown type", func(v url.Values) { v.Set("exam_type", "ORAL") }, "Choose the exam type."},
		{"unknown year", func(v url.Values) { v.Set("academic_year_id", "yr-99") }, "Choose an academic year."},
		{"term of another year", func(v url.Values) { v.Set("term_id", "tm-old") }, "Choose a term of this academic year."},
		{"end before start", func(v url.Values) { v.Set("end_date", "2026-11-01") }, "the end can&#39;t be before the start"},
		{"bad date", func(v url.Values) { v.Set("start_date", "tomorrow") }, "Enter a start and end date"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gateway := newFakeExamGateway()
			app := payrollApp(t, gateway)
			form := url.Values{"form_token": {examFormToken(t, app, "/admin/exams", "/admin/exams")}, "name": {"Final"},
				"exam_type": {"FINAL"}, "academic_year_id": {"yr-26"}, "term_id": {"tm-1"}, "start_date": {"2026-12-01"}, "end_date": {"2026-12-05"}}
			tc.change(form)
			resp, body := examRequest(t, app, "school_admin", http.MethodPost, "/admin/exams", form, true)
			if resp.Header.Get("HX-Redirect") != "" {
				t.Fatal("an invalid form redirected")
			}
			assertContains(t, body, tc.want, `role="alert"`, `hx-swap-oob="true"`)
			if gateway.count("POST /api/v1/exams") != 0 {
				t.Error("an invalid form reached the backend")
			}
		})
	}
}

func TestExamCreateShowsBackendValidationMessageButNotInternalErrors(t *testing.T) {
	for _, tc := range []struct {
		status  int
		message string
		want    string
		hidden  string
	}{
		{http.StatusBadRequest, "exam name is required", "exam name is required", ""},
		{http.StatusInternalServerError, "dial tcp 10.0.0.7:5432: connection refused", "couldn&#39;t be saved", "dial tcp"},
	} {
		gateway := newFakeExamGateway()
		gateway.overrides["POST /api/v1/exams"] = examFail(tc.status, tc.message)
		app := payrollApp(t, gateway)
		form := url.Values{"form_token": {examFormToken(t, app, "/admin/exams", "/admin/exams")}, "name": {"Final"},
			"exam_type": {"FINAL"}, "academic_year_id": {"yr-26"}, "start_date": {"2026-12-01"}, "end_date": {"2026-12-05"}}
		_, body := examRequest(t, app, "school_admin", http.MethodPost, "/admin/exams", form, true)
		assertContains(t, body, tc.want)
		if tc.hidden != "" {
			assertNotContains(t, body, tc.hidden)
		}
	}
}

func TestExamDetailShowsCardsWithoutPublishOrSection(t *testing.T) {
	gateway := newFakeExamGateway()
	app := payrollApp(t, gateway)

	resp, body := examRequest(t, app, "school_admin", http.MethodGet, "/admin/exams/ex-mid", nil, false)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	assertContains(t, body, "Mid-term 2026", "Details", "2026-2027", "Term 1", "Grading scale", "Letters · A–F · 2 grades",
		"Subjects", "Grade 7", "Mathematics", "Grade 8", "Khmer", "1 Dec 2026", ">100<", ">50<",
		"Add subject", `name="class_id"`, `name="subject_id"`, `inputmode="numeric"`, `min="1"`,
		"Teachers enter marks and results are published from the marksheet.", "Edit", `href="/admin/exams"`)
	assertNotContains(t, body, `name="section_id"`, "Section", "Publish</button>", `name="status"`)
}

func TestExamDetailUnknownExamIsNotFound(t *testing.T) {
	gateway := newFakeExamGateway()
	app := payrollApp(t, gateway)
	resp, _ := examRequest(t, app, "school_admin", http.MethodGet, "/admin/exams/ex-other-school", nil, false)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
}

func TestExamDetailPublishedIsReadOnly(t *testing.T) {
	gateway := newFakeExamGateway()
	app := payrollApp(t, gateway)

	_, body := examRequest(t, app, "school_admin", http.MethodGet, "/admin/exams/ex-pub", nil, false)
	assertContains(t, body, "This exam is published and can no longer be changed.", "Published", "Letters · A–F · 2 grades")
	assertNotContains(t, body, "Add subject", `data-testid="edit-exam"`, `hx-post="/admin/exams/ex-pub/grading-scale"`, `hx-post="/admin/exams/ex-pub"`)

	// A stale post changes nothing.
	resp, _ := examRequest(t, app, "school_admin", http.MethodPost, "/admin/exams/ex-pub/schedules",
		url.Values{"form_token": {"stale"}, "class_id": {"cls-8"}, "subject_id": {"sub-math"}, "exam_date": {"2026-10-01"}, "max_marks": {"20"}}, true)
	if resp.StatusCode != http.StatusOK || gateway.count("POST /api/v1/exams/ex-pub/schedules") != 0 {
		t.Errorf("published exam got a schedule post (status %d)", resp.StatusCode)
	}
}

func TestExamAddScheduleAddsWholeClassSubject(t *testing.T) {
	gateway := newFakeExamGateway()
	app := payrollApp(t, gateway)
	token := examFormToken(t, app, "/admin/exams/ex-mid", "/admin/exams/ex-mid/schedules")

	resp, body := examRequest(t, app, "school_admin", http.MethodPost, "/admin/exams/ex-mid/schedules",
		url.Values{"form_token": {token}, "class_id": {"cls-7"}, "subject_id": {"sub-kh"}, "exam_date": {"2026-12-03"}, "max_marks": {"50"}}, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	assertContains(t, body, `id="exam-subjects-card"`, "Subject added", `id="exam-schedule-sc-new"`)
	sent := gateway.body("POST /api/v1/exams/ex-mid/schedules")
	for _, want := range []string{`"class_id":"cls-7"`, `"subject_id":"sub-kh"`, `"exam_date":"2026-12-03"`, `"max_marks":50`} {
		if !strings.Contains(sent, want) {
			t.Errorf("body %s lacks %s", sent, want)
		}
	}
	if strings.Contains(sent, "section") {
		t.Errorf("a schedule is the whole class; body has a section: %s", sent)
	}
}

func TestExamAddScheduleDuplicateShowsFieldErrorAndKeepsValues(t *testing.T) {
	gateway := newFakeExamGateway()
	app := payrollApp(t, gateway)
	token := examFormToken(t, app, "/admin/exams/ex-mid", "/admin/exams/ex-mid/schedules")

	_, body := examRequest(t, app, "school_admin", http.MethodPost, "/admin/exams/ex-mid/schedules",
		url.Values{"form_token": {token}, "class_id": {"cls-7"}, "subject_id": {"sub-math"}, "exam_date": {"2026-12-04"}, "max_marks": {"80"}}, true)
	assertContains(t, body, `data-testid="schedule-duplicate"`, "This class and subject is already in this exam",
		`aria-invalid="true"`, `<option value="cls-7" selected`, `<option value="sub-math" selected`, `value="2026-12-04"`, `value="80"`)
	assertNotContains(t, body, "A record with these details already exists", "Subject added")

	// The re-rendered card has a fresh token, so the admin can correct and retry.
	match := formTokenRe.FindStringSubmatch(body[strings.Index(body, `hx-post="/admin/exams/ex-mid/schedules"`):])
	if match == nil || match[1] == token {
		t.Fatal("no fresh token after the duplicate")
	}
	_, body = examRequest(t, app, "school_admin", http.MethodPost, "/admin/exams/ex-mid/schedules",
		url.Values{"form_token": {match[1]}, "class_id": {"cls-8"}, "subject_id": {"sub-math"}, "exam_date": {"2026-12-04"}, "max_marks": {"80"}}, true)
	assertContains(t, body, "Subject added")
}

func TestExamAddScheduleKhmerDuplicateMessage(t *testing.T) {
	gateway := newFakeExamGateway()
	app := payrollApp(t, gateway)
	_, page := examRequestLang(t, app, "km", "/admin/exams/ex-mid")
	match := formTokenRe.FindStringSubmatch(page[strings.Index(page, `hx-post="/admin/exams/ex-mid/schedules"`):])
	if match == nil {
		t.Fatal("no schedule form token")
	}
	req := httptest.NewRequest(http.MethodPost, "/admin/exams/ex-mid/schedules", strings.NewReader(url.Values{
		"form_token": {match[1]}, "class_id": {"cls-7"}, "subject_id": {"sub-math"}, "exam_date": {"2026-12-04"}, "max_marks": {"80"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.AddCookie(&http.Cookie{Name: "skool_lang", Value: "km"})
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("school_admin", "admin.user", "Admin User", "Riverside Academy")})
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	assertContains(t, string(b), "ថ្នាក់ និងមុខវិជ្ជានេះមានក្នុងការប្រឡងនេះរួចហើយ")
}

func examRequestLang(t *testing.T, app *fiber.App, lang string, target string) (*http.Response, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.AddCookie(&http.Cookie{Name: "skool_lang", Value: lang})
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("school_admin", "admin.user", "Admin User", "Riverside Academy")})
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func TestExamAddScheduleRejectsInvalidInput(t *testing.T) {
	for name, form := range map[string]url.Values{
		"unknown class":  {"class_id": {"cls-x"}, "subject_id": {"sub-kh"}, "exam_date": {"2026-12-03"}, "max_marks": {"50"}},
		"zero max marks": {"class_id": {"cls-7"}, "subject_id": {"sub-kh"}, "exam_date": {"2026-12-03"}, "max_marks": {"0"}},
		"too many marks": {"class_id": {"cls-7"}, "subject_id": {"sub-kh"}, "exam_date": {"2026-12-03"}, "max_marks": {"1000"}},
		"no date":        {"class_id": {"cls-7"}, "subject_id": {"sub-kh"}, "exam_date": {""}, "max_marks": {"50"}},
	} {
		t.Run(name, func(t *testing.T) {
			gateway := newFakeExamGateway()
			app := payrollApp(t, gateway)
			form.Set("form_token", examFormToken(t, app, "/admin/exams/ex-mid", "/admin/exams/ex-mid/schedules"))
			_, body := examRequest(t, app, "school_admin", http.MethodPost, "/admin/exams/ex-mid/schedules", form, true)
			assertContains(t, body, "Choose a class and a subject, an exam date and max marks of at least 1.")
			if gateway.count("POST /api/v1/exams/ex-mid/schedules") != 0 {
				t.Error("invalid schedule reached the backend")
			}
		})
	}
}

func TestExamSetScaleSavesExistingScale(t *testing.T) {
	gateway := newFakeExamGateway()
	app := payrollApp(t, gateway)
	token := examFormToken(t, app, "/admin/exams/ex-mid", "/admin/exams/ex-mid/grading-scale")

	_, body := examRequest(t, app, "school_admin", http.MethodPost, "/admin/exams/ex-mid/grading-scale",
		url.Values{"form_token": {token}, "grading_scale_id": {"gs-1"}}, true)
	assertContains(t, body, `id="exam-scale-card"`, "Grading scale saved", `<option value="gs-1" selected`)
	if sent := gateway.body("PUT /api/v1/exams/ex-mid"); sent != `{"grading_scale_id":"gs-1"}` {
		t.Errorf("PUT body = %q, want only the scale", sent)
	}

	// A scale that isn't the school's is refused without a call.
	token = examFormToken(t, app, "/admin/exams/ex-mid", "/admin/exams/ex-mid/grading-scale")
	_, body = examRequest(t, app, "school_admin", http.MethodPost, "/admin/exams/ex-mid/grading-scale",
		url.Values{"form_token": {token}, "grading_scale_id": {"gs-foreign"}}, true)
	assertContains(t, body, "Choose one of the listed scales.")
	if gateway.count("PUT /api/v1/exams/ex-mid") != 1 {
		t.Error("an unknown scale reached the backend")
	}
}

func TestExamNoScaleOffersStandardScaleAndPicksIt(t *testing.T) {
	gateway := newFakeExamGateway()
	gateway.scales = nil
	app := payrollApp(t, gateway)

	_, page := examRequest(t, app, "school_admin", http.MethodGet, "/admin/exams/ex-mid", nil, false)
	assertContains(t, page, "No grading scales yet. Create one before teachers enter marks.", "Create the standard A–F scale")
	token := examFormToken(t, app, "/admin/exams/ex-mid", "/admin/exams/ex-mid/grading-scale/standard")

	_, body := examRequest(t, app, "school_admin", http.MethodPost, "/admin/exams/ex-mid/grading-scale/standard",
		url.Values{"form_token": {token}}, true)
	assertContains(t, body, "Grading scale created and chosen for this exam", `<option value="gs-new" selected`)
	created := gateway.body("POST /api/v1/exams/grading-scales")
	for _, want := range []string{`"scale_type":"LETTER"`, `"grade":"A"`, `"grade":"F"`, `"min_score":90`} {
		if !strings.Contains(created, want) {
			t.Errorf("scale body %s lacks %s", created, want)
		}
	}
	if !strings.Contains(gateway.body("PUT /api/v1/exams/ex-mid"), `"grading_scale_id":"gs-new"`) {
		t.Error("the new scale was not picked for the exam")
	}
}

func TestExamEditSavesScheduledExamOnly(t *testing.T) {
	gateway := newFakeExamGateway()
	app := payrollApp(t, gateway)
	token := examFormToken(t, app, "/admin/exams/ex-mid", "/admin/exams/ex-mid")

	form := url.Values{"form_token": {token}, "name": {"Mid-term (rev)"}, "exam_type": {"MID_TERM"}, "academic_year_id": {"yr-26"},
		"term_id": {"tm-1"}, "start_date": {"2026-12-01"}, "end_date": {"2026-12-06"}}
	resp, _ := examRequest(t, app, "school_admin", http.MethodPost, "/admin/exams/ex-mid", form, true)
	if got := resp.Header.Get("HX-Redirect"); got != "/admin/exams/ex-mid?notice=saved" {
		t.Fatalf("HX-Redirect = %q", got)
	}
	if sent := gateway.body("PUT /api/v1/exams/ex-mid"); strings.Contains(sent, "status") || !strings.Contains(sent, "Mid-term (rev)") {
		t.Errorf("PUT body = %s", sent)
	}

	// A published exam is never edited, even by a crafted post.
	resp, body := examRequest(t, app, "school_admin", http.MethodPost, "/admin/exams/ex-pub", form, true)
	if resp.Header.Get("HX-Redirect") != "" || gateway.count("PUT /api/v1/exams/ex-pub") != 0 {
		t.Fatal("a published exam was edited")
	}
	assertContains(t, body, "This form has expired")
}

func TestExamPagesRenderInKhmer(t *testing.T) {
	gateway := newFakeExamGateway()
	app := payrollApp(t, gateway)
	_, body := examRequestLang(t, app, "km", "/admin/exams")
	assertContains(t, body, "ការប្រឡងថ្មី", "ការប្រឡងពាក់កណ្តាលឆមាស", "បានកំណត់កាលវិភាគ", "1 ធ្នូ 2026")
	_, body = examRequestLang(t, app, "km", "/admin/exams/ex-mid")
	assertContains(t, body, "មាត្រដ្ឋានពិន្ទុ", "បន្ថែមមុខវិជ្ជា", "គ្រូបញ្ចូលពិន្ទុ")
}

// The exam page names subjects in km by their Khmer name (schedule list and the add-subject choice),
// by the other name when there is none, and never by the Khmer name in en.
func TestExamDetailShowsTheKhmerSubjectNameInKhmer(t *testing.T) {
	gateway := newFakeExamGateway()
	gateway.subjects = []domain.Subject{{ID: "sub-math", Name: "Mathematics", NameKm: "គណិតវិទ្យា"}, {ID: "sub-kh", Name: "Khmer"}}
	app := payrollApp(t, gateway)
	_, body := examRequestLang(t, app, "km", "/admin/exams/ex-mid")
	assertContains(t, body, `aria-label="ដក គណិតវិទ្យា សម្រាប់ Grade 7"`, `<option value="sub-math">គណិតវិទ្យា</option>`, "Khmer")
	assertNotContains(t, body, "Mathematics")
	_, body = examRequestLang(t, app, "en", "/admin/exams/ex-mid")
	assertContains(t, body, `<option value="sub-math">Mathematics</option>`)
	assertNotContains(t, body, "គណិតវិទ្យា")
}

func TestExamListCountUnknownWhenSchedulesFail(t *testing.T) {
	gateway := newFakeExamGateway()
	gateway.overrides["GET /api/v1/exams/ex-mid/schedules"] = examFail(http.StatusBadGateway, "upstream")
	app := payrollApp(t, gateway)
	_, body := examRequest(t, app, "school_admin", http.MethodGet, "/admin/exams", nil, false)
	row := body[strings.Index(body, `id="exam-row-ex-mid"`):]
	row = row[:strings.Index(row, "</tr>")]
	assertContains(t, row, "—")
}
