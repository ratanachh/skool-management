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
}

func (g *teacherGradingGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")

	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assignments":
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": g.assignments})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/assignments/") && strings.HasSuffix(r.URL.Path, "/submissions"):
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
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": domain.TeacherSubmission{
				ID:            "sub-1",
				AssignmentID:  "asgn-1",
				StudentName:   "Alex Student",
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
	srv := httptest.NewServer(gw)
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
