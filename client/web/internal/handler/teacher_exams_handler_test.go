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
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
)

type fakeMarksheetGateway struct {
	mu           sync.Mutex
	exams        []domain.TeacherExamSummary
	marksheets   map[string]*domain.ExamMarksheetView
	savedReqs    []domain.SaveMarksheetRequest
	publishCount int
	saveErrCode  int
	pubErrCode   int
	rawErrMsg    string
}

func newFakeMarksheetGateway() *fakeMarksheetGateway {
	m1 := 85.0
	return &fakeMarksheetGateway{
		rawErrMsg: "pq: constraint violation on 10.0.0.9:5432 exam_marks",
		exams: []domain.TeacherExamSummary{
			{
				ID:                   "exm-in-scope",
				Name:                 "Midterm 2026",
				ExamType:             "MIDTERM",
				StartDate:            "2026-10-12",
				EndDate:              "2026-10-16",
				Status:               "DRAFT",
				CanPublish:           false,
				PublishBlockedReason: "not_whole_class_owner",
				Schedules: []domain.TeacherExamSchedule{
					{ID: "sched-math", ClassID: "cls-5", ClassName: "Grade 5", SubjectName: "Mathematics", MaxMarks: 100, PassMarks: 50},
				},
			},
		},
		marksheets: map[string]*domain.ExamMarksheetView{
			"exm-in-scope": {
				Exam: domain.Exam{ID: "exm-in-scope", Name: "Midterm 2026", Status: "DRAFT", StartDate: "2026-10-12", EndDate: "2026-10-16"},
				Schedules: []domain.TeacherExamSchedule{
					{ID: "sched-math", ClassID: "cls-5", ClassName: "Grade 5", SubjectName: "Mathematics", MaxMarks: 100, PassMarks: 50},
				},
				SelectedScheduleID: "sched-math",
				Pupils: []domain.MarksheetPupilRow{
					{StudentID: "stu-1", StudentName: "Alex Morgan", SectionName: "5A", MarksObtained: &m1, Grade: "A"},
					{StudentID: "stu-2", StudentName: "Sophia Chen", SectionName: "5A"},
				},
				EnteredCount:         1,
				TotalCount:           2,
				CanPublish:           false,
				PublishBlockedReason: "not_whole_class_owner",
			},
			"exm-owner": {
				Exam: domain.Exam{ID: "exm-owner", Name: "Homeroom Quiz", Status: "DRAFT", StartDate: "2026-10-12", EndDate: "2026-10-16"},
				Schedules: []domain.TeacherExamSchedule{
					{ID: "sched-sci", ClassID: "cls-5", ClassName: "Grade 5", SubjectName: "Science", MaxMarks: 50, PassMarks: 25},
				},
				SelectedScheduleID: "sched-sci",
				Pupils: []domain.MarksheetPupilRow{
					{StudentID: "stu-1", StudentName: "Alex Morgan", SectionName: "5A"},
				},
				TotalCount: 1,
				CanPublish: true,
			},
			"exm-nosched": {
				Exam:                 domain.Exam{ID: "exm-nosched", Name: "Empty Exam", Status: "DRAFT"},
				CanPublish:           false,
				PublishBlockedReason: "no_schedules",
			},
		},
	}
}

func (g *fakeMarksheetGateway) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")

		path := strings.TrimPrefix(r.URL.Path, "/api/v1")
		switch {
		case r.Method == http.MethodGet && path == "/exams/mine":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": g.exams})
		case r.Method == http.MethodGet && strings.HasPrefix(path, "/exams/") && strings.HasSuffix(path, "/marksheet"):
			id := strings.TrimSuffix(strings.TrimPrefix(path, "/exams/"), "/marksheet")
			view, ok := g.marksheets[id]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":{"message":"exam not found"}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": view})
		case r.Method == http.MethodPost && strings.HasPrefix(path, "/exams/") && strings.HasSuffix(path, "/marksheet"):
			if g.saveErrCode != 0 {
				w.WriteHeader(g.saveErrCode)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": g.rawErrMsg}})
				return
			}
			id := strings.TrimSuffix(strings.TrimPrefix(path, "/exams/"), "/marksheet")
			var req domain.SaveMarksheetRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			g.savedReqs = append(g.savedReqs, req)
			if view, ok := g.marksheets[id]; ok {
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
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]int{"saved": len(req.Entries)}})
		case r.Method == http.MethodPost && strings.HasPrefix(path, "/exams/") && strings.HasSuffix(path, "/publish"):
			if g.pubErrCode != 0 {
				w.WriteHeader(g.pubErrCode)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": g.rawErrMsg}})
				return
			}
			id := strings.TrimSuffix(strings.TrimPrefix(path, "/exams/"), "/publish")
			view, ok := g.marksheets[id]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			g.publishCount++
			view.Exam.Status = "PUBLISHED"
			view.CanPublish = false
			view.PublishBlockedReason = "already_published"
			_ = json.NewEncoder(w).Encode(map[string]any{"data": view.Exam})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func newMarksheetTestApp(t *testing.T, gw *fakeMarksheetGateway) *fiber.App {
	t.Helper()
	srv := httptest.NewServer(gw.handler())
	t.Cleanup(srv.Close)
	cfg := newTestConfig(srv.URL)
	app := fiber.New()
	app.Use(middleware.I18n())
	handler.NewDashboardHandler(cfg, client.NewGatewayClientWithHTTP(cfg, srv.Client())).SetupRoutes(app)
	return app
}

func doMarksheetReq(t *testing.T, app *fiber.App, method string, path string, role string, form url.Values) *http.Response {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, path, body)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT(role, role+".user", "Test User", "Skool Academy")})
	req.AddCookie(&http.Cookie{Name: "skool_lang", Value: "en"})
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	res, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return res
}

func extractMarksheetFormToken(t *testing.T, body string, actionSuffix string) string {
	t.Helper()
	re := regexp.MustCompile(`action="[^"]*` + regexp.QuoteMeta(actionSuffix) + `"[^>]*>\s*<input type="hidden" name="form_token" value="([^"]+)"`)
	m := re.FindStringSubmatch(body)
	if len(m) < 2 {
		t.Fatalf("form_token not found for action %q in body", actionSuffix)
	}
	return m[1]
}

func TestTeacherExams_ScopeAnd404(t *testing.T) {
	gw := newFakeMarksheetGateway()
	app := newMarksheetTestApp(t, gw)

	// List shows in-scope exams.
	res := doMarksheetReq(t, app, http.MethodGet, "/teacher/exams", "teacher", nil)
	bodyBytes, _ := io.ReadAll(res.Body)
	body := string(bodyBytes)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Midterm 2026") {
		t.Fatalf("expected 200 with Midterm 2026, got %d", res.StatusCode)
	}

	// Out-of-scope / foreign-school exam returns 404 Not Found page.
	res = doMarksheetReq(t, app, http.MethodGet, "/teacher/exams/exm-foreign", "teacher", nil)
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for out-of-scope exam, got %d", res.StatusCode)
	}
}

func TestTeacherExams_SaveMarksAndBlockedPublish(t *testing.T) {
	gw := newFakeMarksheetGateway()
	app := newMarksheetTestApp(t, gw)

	// Subject teacher sees not_whole_class_owner message and NO Publish button.
	res := doMarksheetReq(t, app, http.MethodGet, "/teacher/exams/exm-in-scope", "teacher", nil)
	bodyBytes, _ := io.ReadAll(res.Body)
	body := string(bodyBytes)
	if !strings.Contains(body, "School admin publishes this exam.") {
		t.Fatalf("expected blocked reason message, got: %s", body)
	}
	if strings.Contains(body, `data-testid="publish-exam-btn"`) {
		t.Fatalf("publish button must not render when can_publish is false")
	}

	// Save marks twice (idempotent upsert check).
	for _, score := range []string{"92", "94.5"} {
		res = doMarksheetReq(t, app, http.MethodGet, "/teacher/exams/exm-in-scope", "teacher", nil)
		b, _ := io.ReadAll(res.Body)
		tok := extractMarksheetFormToken(t, string(b), "/teacher/exams/exm-in-scope/save")

		form := url.Values{
			"form_token":    {tok},
			"schedule_id":   {"sched-math"},
			"marks_stu-1":   {score},
			"marks_stu-2":   {"88"},
			"remarks_stu-1": {"Strong work"},
		}
		postRes := doMarksheetReq(t, app, http.MethodPost, "/teacher/exams/exm-in-scope/save", "teacher", form)
		if postRes.StatusCode != http.StatusSeeOther {
			t.Fatalf("expected 303 redirect after save, got %d", postRes.StatusCode)
		}
	}

	if len(gw.savedReqs) != 2 {
		t.Fatalf("expected 2 save calls, got %d", len(gw.savedReqs))
	}
	if len(gw.savedReqs[1].Entries) != 2 || gw.savedReqs[1].Entries[0].MarksObtained != 94.5 {
		t.Fatalf("unexpected second save payload: %+v", gw.savedReqs[1].Entries)
	}

	// No-schedules blocked reason renders expected text.
	res = doMarksheetReq(t, app, http.MethodGet, "/teacher/exams/exm-nosched", "teacher", nil)
	b, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(b), "This exam has no subjects scheduled yet.") {
		t.Fatalf("expected no_schedules message")
	}
}

func TestTeacherExams_PublishConfirmAndReadOnly(t *testing.T) {
	gw := newFakeMarksheetGateway()
	app := newMarksheetTestApp(t, gw)

	// Owner sees Publish button and confirmation dialog with en warning text.
	res := doMarksheetReq(t, app, http.MethodGet, "/teacher/exams/exm-owner", "teacher", nil)
	b, _ := io.ReadAll(res.Body)
	body := string(b)
	if !strings.Contains(body, `data-testid="publish-exam-btn"`) {
		t.Fatalf("expected publish button when can_publish=true")
	}
	if !strings.Contains(body, "Parents and students will see the results immediately") {
		t.Fatalf("expected publish confirmation warning text")
	}

	// Confirm publish.
	pubTok := extractMarksheetFormToken(t, body, "/teacher/exams/exm-owner/publish")
	postRes := doMarksheetReq(t, app, http.MethodPost, "/teacher/exams/exm-owner/publish", "teacher", url.Values{"form_token": {pubTok}})
	if postRes.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected 303 redirect after publish, got %d", postRes.StatusCode)
	}
	if gw.publishCount != 1 {
		t.Fatalf("expected 1 publish call, got %d", gw.publishCount)
	}

	// After publish, marksheet is PUBLISHED and read-only (no inputs, no Save button, no Publish button).
	res = doMarksheetReq(t, app, http.MethodGet, "/teacher/exams/exm-owner?published=1", "teacher", nil)
	b, _ = io.ReadAll(res.Body)
	after := string(b)
	if !strings.Contains(after, `data-testid="marksheet-read-only"`) {
		t.Fatalf("expected read-only banner after publish")
	}
	if strings.Contains(after, `data-testid="save-marksheet-btn"`) || strings.Contains(after, `data-testid="publish-exam-btn"`) {
		t.Fatalf("published marksheet must not show save or publish buttons")
	}
}

func TestAdminExams_MarksheetRoleGuardAndAccess(t *testing.T) {
	gw := newFakeMarksheetGateway()
	app := newMarksheetTestApp(t, gw)

	// SCHOOL_ADMIN accesses /admin/exams/:id/marks -> 200 OK.
	res := doMarksheetReq(t, app, http.MethodGet, "/admin/exams/exm-owner/marks", "school_admin", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for school_admin, got %d", res.StatusCode)
	}

	// Non-admin roles (teacher, parent, student) get 404 Not Found.
	for _, role := range []string{"teacher", "parent", "student"} {
		res = doMarksheetReq(t, app, http.MethodGet, "/admin/exams/exm-owner/marks", role, nil)
		if res.StatusCode != http.StatusNotFound {
			t.Fatalf("expected 404 for %s on admin marksheet, got %d", role, res.StatusCode)
		}
	}
}

func TestTeacherExams_ErrorMappingNeverLeaksRawError(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		expectText string
	}{
		{name: "403 forbidden", status: http.StatusForbidden, expectText: "You do not have permission"},
		{name: "409 conflict", status: http.StatusConflict, expectText: "cannot be modified in its current state"},
		{name: "500 server", status: http.StatusInternalServerError, expectText: "Could not reach the exam service"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gw := newFakeMarksheetGateway()
			gw.pubErrCode = tc.status
			app := newMarksheetTestApp(t, gw)

			res := doMarksheetReq(t, app, http.MethodGet, "/teacher/exams/exm-owner", "teacher", nil)
			b, _ := io.ReadAll(res.Body)
			pubTok := extractMarksheetFormToken(t, string(b), "/teacher/exams/exm-owner/publish")

			postRes := doMarksheetReq(t, app, http.MethodPost, "/teacher/exams/exm-owner/publish", "teacher", url.Values{"form_token": {pubTok}})
			respBytes, _ := io.ReadAll(postRes.Body)
			respBody := string(respBytes)
			if !strings.Contains(respBody, tc.expectText) {
				t.Fatalf("expected localized message %q, got: %s", tc.expectText, respBody)
			}
			if strings.Contains(respBody, gw.rawErrMsg) {
				t.Fatalf("response leaked raw error %q", gw.rawErrMsg)
			}
		})
	}
}
