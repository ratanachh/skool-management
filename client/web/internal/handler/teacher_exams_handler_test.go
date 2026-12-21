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

type fakeTeacherExamGateway struct {
	mu        sync.Mutex
	calls     []string
	bodies    map[string]string
	mine      []domain.TeacherExamSummary
	marksheet map[string]domain.ExamMarksheetView
	overrides map[string]http.HandlerFunc
}

func newFakeTeacherExamGateway() *fakeTeacherExamGateway {
	mark88 := 88.0
	return &fakeTeacherExamGateway{
		bodies:    map[string]string{},
		overrides: map[string]http.HandlerFunc{},
		mine: []domain.TeacherExamSummary{
			{
				ID:                   "ex-1",
				AcademicYearID:       "yr-1",
				Name:                 "Midterm 2026",
				ExamType:             "MID_TERM",
				StartDate:            "2026-12-01",
				EndDate:              "2026-12-05",
				Status:               domain.ExamStatusScheduled,
				CanPublish:           false,
				PublishBlockedReason: domain.PublishBlockedNotWholeClassOwner,
				Schedules: []domain.TeacherExamSchedule{
					{ID: "sc-1", ClassID: "cls-7", ClassName: "Grade 7", SubjectID: "sub-math", SubjectName: "Mathematics", ExamDate: "2026-12-01", MaxMarks: 100, PassMarks: 50},
				},
			},
		},
		marksheet: map[string]domain.ExamMarksheetView{
			"ex-1": {
				Exam: &domain.Exam{
					ID:        "ex-1",
					Name:      "Midterm 2026",
					ExamType:  "MID_TERM",
					StartDate: "2026-12-01",
					EndDate:   "2026-12-05",
					Status:    domain.ExamStatusScheduled,
				},
				Schedules: []domain.TeacherExamSchedule{
					{ID: "sc-1", ClassID: "cls-7", ClassName: "Grade 7", SubjectID: "sub-math", SubjectName: "Mathematics", SubjectNameKm: "គណិតវិទ្យា", ExamDate: "2026-12-01", MaxMarks: 100, PassMarks: 50},
					{ID: "sc-2", ClassID: "cls-7", ClassName: "Grade 7", SubjectID: "sub-kh", SubjectName: "Khmer", ExamDate: "2026-12-02", MaxMarks: 100, PassMarks: 50},
				},
				SelectedScheduleID: "sc-1",
				Pupils: []domain.MarksheetPupilRow{
					{StudentID: "st-1", StudentName: "Sokha Chan", AdmissionNumber: "A-01", SectionID: "sec-a", SectionName: "7A", MarksObtained: &mark88},
					{StudentID: "st-2", StudentName: "Dara Kim", AdmissionNumber: "A-02", SectionID: "sec-a", SectionName: "7A", MarksObtained: nil},
				},
				EnteredCount:         1,
				TotalCount:           2,
				CanPublish:           false,
				PublishBlockedReason: domain.PublishBlockedNotWholeClassOwner,
			},
			"ex-whole": {
				Exam: &domain.Exam{
					ID:        "ex-whole",
					Name:      "Whole Class Quiz",
					ExamType:  "QUIZ",
					StartDate: "2026-12-01",
					EndDate:   "2026-12-02",
					Status:    domain.ExamStatusScheduled,
				},
				Schedules: []domain.TeacherExamSchedule{
					{ID: "sc-w1", ClassID: "cls-7", ClassName: "Grade 7", SubjectID: "sub-math", SubjectName: "Mathematics", ExamDate: "2026-12-01", MaxMarks: 50, PassMarks: 25},
				},
				SelectedScheduleID: "sc-w1",
				Pupils: []domain.MarksheetPupilRow{
					{StudentID: "st-1", StudentName: "Sokha Chan", SectionID: "sec-a", SectionName: "7A"},
				},
				EnteredCount: 0,
				TotalCount:   1,
				CanPublish:   true,
			},
			"ex-nosched": {
				Exam: &domain.Exam{
					ID:     "ex-nosched",
					Name:   "Empty Exam",
					Status: domain.ExamStatusScheduled,
				},
				Schedules:            nil,
				CanPublish:           false,
				PublishBlockedReason: domain.PublishBlockedNoSchedules,
			},
			"ex-pub": {
				Exam: &domain.Exam{
					ID:        "ex-pub",
					Name:      "Published Final",
					ExamType:  "FINAL",
					StartDate: "2026-11-01",
					EndDate:   "2026-11-05",
					Status:    domain.ExamStatusPublished,
				},
				Schedules: []domain.TeacherExamSchedule{
					{ID: "sc-p1", ClassID: "cls-7", ClassName: "Grade 7", SubjectID: "sub-math", SubjectName: "Mathematics", ExamDate: "2026-11-01", MaxMarks: 100, PassMarks: 50},
				},
				SelectedScheduleID: "sc-p1",
				Pupils: []domain.MarksheetPupilRow{
					{StudentID: "st-1", StudentName: "Sokha Chan", SectionID: "sec-a", SectionName: "7A", MarksObtained: &mark88, Grade: "B"},
				},
				EnteredCount:         1,
				TotalCount:           1,
				CanPublish:           false,
				PublishBlockedReason: domain.PublishBlockedAlreadyPublished,
			},
		},
	}
}

func (g *fakeTeacherExamGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	key := r.Method + " " + r.URL.Path
	fullKey := r.Method + " " + r.URL.RequestURI()

	g.mu.Lock()
	g.calls = append(g.calls, fullKey)
	g.bodies[key] = string(body)
	ov := g.overrides[key]
	if ov == nil {
		ov = g.overrides[fullKey]
	}
	g.mu.Unlock()

	if ov != nil {
		ov(w, r)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	writeJSON := func(status int, data any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": status < 300, "data": data})
	}

	switch {
	case key == "GET /api/v1/exams/mine":
		writeJSON(http.StatusOK, g.mine)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/exams/") && strings.HasSuffix(r.URL.Path, "/marksheet"):
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/exams/"), "/marksheet")
		g.mu.Lock()
		view, ok := g.marksheet[id]
		g.mu.Unlock()
		if !ok {
			writeJSON(http.StatusNotFound, nil)
			return
		}
		if sid := r.URL.Query().Get("schedule_id"); sid != "" {
			view.SelectedScheduleID = sid
		}
		writeJSON(http.StatusOK, view)
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/exams/") && strings.HasSuffix(r.URL.Path, "/marksheet"):
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/exams/"), "/marksheet")
		var req domain.BatchMarksheetRequest
		_ = json.Unmarshal(body, &req)
		g.mu.Lock()
		view, ok := g.marksheet[id]
		if ok {
			for _, entry := range req.Entries {
				for i := range view.Pupils {
					if view.Pupils[i].StudentID == entry.StudentID {
						val := entry.MarksObtained
						view.Pupils[i].MarksObtained = &val
						view.Pupils[i].IsAbsent = entry.IsAbsent
						view.Pupils[i].Remarks = entry.Remarks
					}
				}
			}
			view.EnteredCount = len(req.Entries)
			g.marksheet[id] = view
		}
		g.mu.Unlock()
		if !ok {
			writeJSON(http.StatusNotFound, nil)
			return
		}
		writeJSON(http.StatusOK, domain.BatchMarksheetResponse{RecordedCount: len(req.Entries), Status: "MARKSHEET_COMMITTED"})
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/exams/") && strings.HasSuffix(r.URL.Path, "/publish"):
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/exams/"), "/publish")
		g.mu.Lock()
		view, ok := g.marksheet[id]
		if ok {
			view.Exam.Status = domain.ExamStatusPublished
			view.CanPublish = false
			view.PublishBlockedReason = domain.PublishBlockedAlreadyPublished
			g.marksheet[id] = view
		}
		g.mu.Unlock()
		if !ok {
			writeJSON(http.StatusNotFound, nil)
			return
		}
		writeJSON(http.StatusOK, view.Exam)
	default:
		writeJSON(http.StatusNotFound, nil)
	}
}

func marksheetFormToken(t *testing.T, app *fiber.App, role string, pagePath string, actionPath string) string {
	t.Helper()
	resp, body := examRequest(t, app, role, http.MethodGet, pagePath, nil, false)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d", pagePath, resp.StatusCode)
	}
	pattern := `action="` + regexp.QuoteMeta(actionPath) + `"[^>]*>[\s\S]*?<input type="hidden" name="form_token" value="([^"]+)"`
	m := regexp.MustCompile(pattern).FindStringSubmatch(body)
	if len(m) != 2 {
		t.Fatalf("missing form_token for action %s on %s", actionPath, pagePath)
	}
	return m[1]
}

func TestTeacherExamsListAndScope404(t *testing.T) {
	t.Parallel()

	gateway := newFakeTeacherExamGateway()
	app := payrollApp(t, gateway)

	resp, body := examRequest(t, app, "teacher", http.MethodGet, "/teacher/exams", nil, false)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /teacher/exams = %d, want 200", resp.StatusCode)
	}
	assertContains(t, body, "Midterm 2026", `href="/teacher/exams/ex-1"`)

	// Exam outside teacher's scope or school (API 404) renders the not-found page.
	resp, body = examRequest(t, app, "teacher", http.MethodGet, "/teacher/exams/ex-foreign", nil, false)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /teacher/exams/ex-foreign = %d, want 404", resp.StatusCode)
	}
	assertContains(t, body, "Page Not Found")
}

func TestMarksheetSaveAndValidation(t *testing.T) {
	t.Parallel()

	gateway := newFakeTeacherExamGateway()
	app := payrollApp(t, gateway)

	token := marksheetFormToken(t, app, "teacher", "/teacher/exams/ex-1", "/teacher/exams/ex-1/marks")

	// Invalid marks (> max) returns inline error without calling POST /marksheet.
	badForm := url.Values{
		"form_token":       {token},
		"exam_schedule_id": {"sc-1"},
		"marks_st-1":       {"150"},
	}
	resp, body := examRequest(t, app, "teacher", http.MethodPost, "/teacher/exams/ex-1/marks", badForm, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("invalid save status = %d, want 200", resp.StatusCode)
	}
	assertContains(t, body, "Enter marks between 0 and 100.00")

	// Valid save via HTMX posts to /api/v1/exams/ex-1/marksheet and re-renders saved state.
	token2 := marksheetFormToken(t, app, "teacher", "/teacher/exams/ex-1", "/teacher/exams/ex-1/marks")
	goodForm := url.Values{
		"form_token":       {token2},
		"exam_schedule_id": {"sc-1"},
		"marks_st-1":       {"92"},
		"absent_st-2":      {"1"},
		"remarks_st-2":     {"Sick"},
	}
	resp, body = examRequest(t, app, "teacher", http.MethodPost, "/teacher/exams/ex-1/marks", goodForm, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid save status = %d, want 200", resp.StatusCode)
	}
	assertContains(t, body, "Marks saved", `value="92"`)

	gateway.mu.Lock()
	sent := gateway.bodies["POST /api/v1/exams/ex-1/marksheet"]
	gateway.mu.Unlock()
	if !strings.Contains(sent, `"marks_obtained":92`) || !strings.Contains(sent, `"is_absent":true`) {
		t.Errorf("unexpected POST marksheet body: %s", sent)
	}
}

func TestMarksheetPublishVisibilityAndBlockedReasons(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		role           string
		path           string
		wantPublishBtn bool
		wantText       string
	}{
		{
			name:           "not_whole_class_owner",
			role:           "teacher",
			path:           "/teacher/exams/ex-1",
			wantPublishBtn: false,
			wantText:       "The school admin publishes this exam.",
		},
		{
			name:           "no_schedules",
			role:           "teacher",
			path:           "/teacher/exams/ex-nosched",
			wantPublishBtn: false,
			wantText:       "This exam has no subjects yet.",
		},
		{
			name:           "already_published",
			role:           "teacher",
			path:           "/teacher/exams/ex-pub",
			wantPublishBtn: false,
			wantText:       "This exam is published. Results are visible to parents and students and marks are now read-only.",
		},
		{
			name:           "whole_class_owner_can_publish",
			role:           "teacher",
			path:           "/teacher/exams/ex-whole",
			wantPublishBtn: true,
			wantText:       "Parents and students will see the results immediately, and publishing cannot be undone in this version.",
		},
		{
			name:           "admin_route_can_publish",
			role:           "school_admin",
			path:           "/admin/exams/ex-whole/marks",
			wantPublishBtn: true,
			wantText:       "Parents and students will see the results immediately",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gateway := newFakeTeacherExamGateway()
			app := payrollApp(t, gateway)
			resp, body := examRequest(t, app, tt.role, http.MethodGet, tt.path, nil, false)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET %s = %d, want 200", tt.path, resp.StatusCode)
			}
			assertContains(t, body, tt.wantText)
			if tt.wantPublishBtn {
				assertContains(t, body, `data-testid="publish-exam-button"`, `data-testid="publish-cancel-button"`)
			} else {
				assertNotContains(t, body, `data-testid="publish-exam-button"`)
			}
		})
	}
}

func TestMarksheetPublishFlowAndReadOnlyAfterPublish(t *testing.T) {
	t.Parallel()

	gateway := newFakeTeacherExamGateway()
	app := payrollApp(t, gateway)

	pubToken := marksheetFormToken(t, app, "school_admin", "/admin/exams/ex-whole/marks", "/admin/exams/ex-whole/marks/publish")
	resp, body := examRequest(t, app, "school_admin", http.MethodPost, "/admin/exams/ex-whole/marks/publish", url.Values{
		"form_token": {pubToken},
	}, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST publish = %d, want 200", resp.StatusCode)
	}
	assertContains(t, body, "Exam results published", "Published", `data-testid="marksheet-published-readonly"`)
	assertNotContains(t, body, `data-testid="marksheet-form"`, `data-testid="publish-exam-button"`)
}

func TestMarksheetRouteRoleGuards(t *testing.T) {
	t.Parallel()

	gateway := newFakeTeacherExamGateway()
	app := payrollApp(t, gateway)

	// /admin/exams/{id}/marks -> 200 for school_admin, 404 for teacher, parent, student.
	for _, role := range []string{"teacher", "parent", "student"} {
		resp, _ := examRequest(t, app, role, http.MethodGet, "/admin/exams/ex-whole/marks", nil, false)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET /admin/exams/ex-whole/marks as %s = %d, want 404", role, resp.StatusCode)
		}
	}

	// /teacher/exams/{id} -> 404 for parent, student, school_admin.
	for _, role := range []string{"parent", "student", "school_admin"} {
		resp, _ := examRequest(t, app, role, http.MethodGet, "/teacher/exams/ex-1", nil, false)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET /teacher/exams/ex-1 as %s = %d, want 404", role, resp.StatusCode)
		}
	}
}

func TestMarksheetGatewayErrorsLocalizedWithoutRawErrorText(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		status  int
		rawErr  string
		wantMsg string
	}{
		{
			name:    "forbidden 403",
			status:  http.StatusForbidden,
			rawErr:  "internal rbac sql failure detail",
			wantMsg: "You do not have permission to modify or publish this exam.",
		},
		{
			name:    "conflict 409",
			status:  http.StatusConflict,
			rawErr:  "pq: unique constraint violation",
			wantMsg: "This exam has already been published or locked and can no longer be changed.",
		},
		{
			name:    "server 500",
			status:  http.StatusInternalServerError,
			rawErr:  "dial tcp 10.0.0.1:5432: connection refused",
			wantMsg: "Could not reach the assessment service right now. Please try again.",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gateway := newFakeTeacherExamGateway()
			app := payrollApp(t, gateway)
			pubToken := marksheetFormToken(t, app, "teacher", "/teacher/exams/ex-whole", "/teacher/exams/ex-whole/publish")

			gateway.mu.Lock()
			gateway.overrides["POST /api/v1/exams/ex-whole/publish"] = func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": tt.rawErr})
			}
			gateway.mu.Unlock()

			resp, body := examRequest(t, app, "teacher", http.MethodPost, "/teacher/exams/ex-whole/publish", url.Values{
				"form_token": {pubToken},
			}, true)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			assertContains(t, body, tt.wantMsg)
			assertNotContains(t, body, tt.rawErr)
		})
	}
}

func TestMarksheetKhmerLocalization(t *testing.T) {
	t.Parallel()

	gateway := newFakeTeacherExamGateway()
	app := payrollApp(t, gateway)

	_, adminBody := examRequestLang(t, app, "km", "/admin/exams/ex-whole/marks")
	assertContains(t, adminBody, "ផ្សព្វផ្សាយលទ្ធផល", "មាតាបិតា និងសិស្សនឹងឃើញលទ្ធផលភ្លាមៗ")

	req := httptest.NewRequest(http.MethodGet, "/teacher/exams/ex-whole", nil)
	req.AddCookie(&http.Cookie{Name: "skool_lang", Value: "km"})
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("teacher", "teacher.user", "Teacher User", "Riverside Academy")})
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	assertContains(t, string(b), "ផ្សព្វផ្សាយលទ្ធផល", "មាតាបិតា និងសិស្សនឹងឃើញលទ្ធផលភ្លាមៗ")
}

// The marksheet's paper tabs and heading name the subject in km by its Khmer name, by the other name
// when it has none, and never by the Khmer name in en.
func TestMarksheetShowsTheKhmerSubjectNameInKhmer(t *testing.T) {
	t.Parallel()
	app := payrollApp(t, newFakeTeacherExamGateway())
	page := func(lang string) string {
		req := httptest.NewRequest(http.MethodGet, "/teacher/exams/ex-1", nil)
		req.AddCookie(&http.Cookie{Name: "skool_lang", Value: lang})
		req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("teacher", "teacher.user", "Teacher User", "Riverside Academy")})
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	km := page("km")
	assertContains(t, km, "Grade 7 · គណិតវិទ្យា", "Grade 7 · Khmer")
	assertNotContains(t, km, "Mathematics")
	en := page("en")
	assertContains(t, en, "Grade 7 · Mathematics", "Grade 7 · Khmer")
	assertNotContains(t, en, "គណិតវិទ្យា")
}
