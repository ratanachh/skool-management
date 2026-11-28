package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/assessment/handler"
	assessmentMigrations "github.com/ratanachh/skool-management/migrations/assessment"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// Exam setup writes are SCHOOL_ADMIN only (CTO F-5, C-20; INC2-03 AC12, made for the INC2-07 page).
// Reads keep TEACHER and SCHOOL_ADMIN (TD-27).

// examSetupWrites are the four setup writes the role guard narrows.
var examSetupWrites = []struct {
	name, method, path, body string
}{
	{"create exam", http.MethodPost, "/api/v1/exams", `{"name":"Mid","academic_year_id":"yr-1","exam_type":"MID_TERM","start_date":"2026-12-01","end_date":"2026-12-05"}`},
	{"update exam", http.MethodPut, "/api/v1/exams/ex-1", `{"name":"Renamed"}`},
	{"create schedule", http.MethodPost, "/api/v1/exams/ex-1/schedules", `{"class_id":"cls-1","subject_id":"sub-1","exam_date":"2026-12-01"}`},
	{"create grading scale", http.MethodPost, "/api/v1/exams/grading-scales", `{"name":"A-F","scale_type":"LETTER","rules":[]}`},
}

// TestExamSetupWritesRejectNonAdminRoles checks the guard alone: it answers before any handler runs,
// so the handler needs no service. SUPER_ADMIN is not listed: RequireRole lets it through by design.
func TestExamSetupWritesRejectNonAdminRoles(t *testing.T) {
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals(middleware.LocalTenantID, "school-a")
		c.Locals(middleware.LocalUserID, "usr-1")
		c.Locals(middleware.LocalUserRole, c.Get("X-Test-Role"))
		return c.Next()
	})
	handler.NewAssessmentHTTPHandler(nil).RegisterRoutes(app.Group("/api/v1"))

	for _, route := range examSetupWrites {
		for _, role := range []string{"TEACHER", "PARENT", "STUDENT", ""} {
			t.Run(route.name+" as "+role, func(t *testing.T) {
				req := httptest.NewRequest(route.method, route.path, strings.NewReader(route.body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-Test-Role", role)
				resp, err := app.Test(req, -1)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				if resp.StatusCode != http.StatusForbidden {
					t.Errorf("status = %d, want 403", resp.StatusCode)
				}
			})
		}
	}
}

// TestExamSetupRejectsTeacherWithTestcontainers checks against a real database that a teacher's
// setup writes change nothing, the admin's succeed, and the teacher can still read.
func TestExamSetupRejectsTeacherWithTestcontainers(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	defer cleanup()
	app, repo, _, _ := newAssessmentSecurityApp(t, pool, &fakeMemberDirectory{})
	ctx := context.Background()
	const school = "school-exam-setup"

	call := func(role string, method string, path string, body string) (int, map[string]any) {
		t.Helper()
		status, raw := assessmentCall(t, app, method, path, school, "usr-"+strings.ToLower(role), role, body)
		var envelope map[string]any
		_ = json.Unmarshal(raw, &envelope)
		return status, envelope
	}

	// A teacher can't create an exam; nothing is stored.
	if status, _ := call("TEACHER", http.MethodPost, "/api/v1/exams", examSetupWrites[0].body); status != http.StatusForbidden {
		t.Fatalf("teacher create exam: status %d, want 403", status)
	}
	if exams, err := repo.ListExams(ctx, school, "", ""); err != nil || len(exams) != 0 {
		t.Fatalf("teacher created an exam: %v %v", exams, err)
	}

	// The admin can.
	status, envelope := call("SCHOOL_ADMIN", http.MethodPost, "/api/v1/exams", examSetupWrites[0].body)
	if status != http.StatusCreated {
		t.Fatalf("admin create exam: status %d %v", status, envelope)
	}
	examID, _ := envelope["data"].(map[string]any)["id"].(string)
	if examID == "" {
		t.Fatalf("no exam id in %v", envelope)
	}
	examPath := "/api/v1/exams/" + examID

	// A teacher can't rename it, add a schedule, or make a grading scale.
	if status, _ := call("TEACHER", http.MethodPut, examPath, `{"name":"Teacher rename"}`); status != http.StatusForbidden {
		t.Errorf("teacher update exam: status %d, want 403", status)
	}
	if exam, err := repo.GetExam(ctx, school, examID); err != nil || exam.Name != "Mid" {
		t.Errorf("exam changed by a teacher: %+v %v", exam, err)
	}
	if status, _ := call("TEACHER", http.MethodPost, examPath+"/schedules", examSetupWrites[2].body); status != http.StatusForbidden {
		t.Errorf("teacher create schedule: status %d, want 403", status)
	}
	if schedules, err := repo.ListExamSchedules(ctx, school, examID, ""); err != nil || len(schedules) != 0 {
		t.Errorf("teacher added a schedule: %v %v", schedules, err)
	}
	if status, _ := call("TEACHER", http.MethodPost, "/api/v1/exams/grading-scales", examSetupWrites[3].body); status != http.StatusForbidden {
		t.Errorf("teacher create grading scale: status %d, want 403", status)
	}
	if scales, err := repo.ListGradingScales(ctx, school); err != nil || len(scales) != 0 {
		t.Errorf("teacher made a grading scale: %v %v", scales, err)
	}

	// The admin's writes succeed.
	if status, envelope := call("SCHOOL_ADMIN", http.MethodPut, examPath, `{"name":"Mid-term"}`); status != http.StatusOK {
		t.Errorf("admin update exam: status %d %v", status, envelope)
	}
	if status, envelope := call("SCHOOL_ADMIN", http.MethodPost, examPath+"/schedules", examSetupWrites[2].body); status != http.StatusCreated {
		t.Errorf("admin create schedule: status %d %v", status, envelope)
	}
	// A duplicate (class, subject) is a conflict (INC2-07 AC2).
	if status, _ := call("SCHOOL_ADMIN", http.MethodPost, examPath+"/schedules", examSetupWrites[2].body); status != http.StatusConflict {
		t.Errorf("duplicate schedule: status %d, want 409", status)
	}
	scaleBody := `{"name":"A-F","scale_type":"LETTER","rules":[{"min_score":50,"max_score":100,"grade":"A"},{"min_score":0,"max_score":49.99,"grade":"F"}]}`
	if status, envelope := call("SCHOOL_ADMIN", http.MethodPost, "/api/v1/exams/grading-scales", scaleBody); status != http.StatusCreated {
		t.Errorf("admin create grading scale: status %d %v", status, envelope)
	}

	// Reads stay open to the teacher.
	for _, path := range []string{"/api/v1/exams", examPath, examPath + "/schedules", "/api/v1/exams/grading-scales"} {
		if status, _ := call("TEACHER", http.MethodGet, path, ""); status != http.StatusOK {
			t.Errorf("teacher GET %s: status %d, want 200", path, status)
		}
	}
}
