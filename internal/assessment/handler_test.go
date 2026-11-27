package assessment_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/handler"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/response"
)

func setupTestAssessmentApp(attRepo domain.AttendanceRepository, assessRepo domain.AssessmentRepository) *fiber.App {
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		tenantID := c.Get("X-Tenant-ID")
		if tenantID == "" {
			tenantID = "tenant-greenwood-uuid-001"
		}
		c.Locals("tenant_id", tenantID)
		c.Locals("user_id", "usr-admin")
		role := c.Get("X-Test-Role")
		if role == "" {
			role = "SCHOOL_ADMIN"
		}
		c.Locals("user_role", role)
		return c.Next()
	})

	attSvc := newAttendanceServiceForTest(attRepo)
	assessSvc := newAssessmentServiceForTest(assessRepo, attRepo)

	attHandler := handler.NewAttendanceHTTPHandler(attSvc)
	assessHandler := handler.NewAssessmentHTTPHandler(assessSvc)

	api := app.Group("/api/v1")
	attHandler.RegisterRoutes(api)
	assessHandler.RegisterRoutes(api)
	return app
}

func TestAttendanceHTTPHandler_BatchAndQueryEndpoints(t *testing.T) {
	attRepo := newMockAttendanceRepository()
	assessRepo := newMockAssessmentRepository()
	app := setupTestAssessmentApp(attRepo, assessRepo)

	// 1. POST /api/v1/attendance/batch
	payload := service.RecordBatchAttendanceDTO{
		ClassID:        "cls-10",
		SectionID:      "sec-10a",
		Date:           "2026-08-31",
		AttendanceMode: domain.ModeDaily,
		Records: []service.BatchStudentStatusDTO{
			{StudentID: "std-01", Status: domain.StatusPresent},
			{StudentID: "std-02", Status: domain.StatusAbsent, Remarks: "Sick with flu"},
		},
	}
	body, _ := json.Marshal(payload)
	req := httptest.NewRequest("POST", "/api/v1/attendance/batch", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != fiber.StatusOK {
		t.Fatalf("POST /attendance/batch failed with status %d (err: %v)", resp.StatusCode, err)
	}

	var apiResp response.APIResponse
	respBytes, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(respBytes, &apiResp)
	if !apiResp.Success {
		t.Errorf("Expected success response, got %s", string(respBytes))
	}

	// 2. GET /api/v1/attendance
	getReq := httptest.NewRequest("GET", "/api/v1/attendance?class_id=cls-10&section_id=sec-10a&date=2026-08-31", nil)
	getResp, err := app.Test(getReq)
	if err != nil || getResp.StatusCode != fiber.StatusOK {
		t.Fatalf("GET /attendance failed with status %d (err: %v)", getResp.StatusCode, err)
	}
}

func TestAssessmentHTTPHandler_AssignmentsAndExamsFlow(t *testing.T) {
	attRepo := newMockAttendanceRepository()
	assessRepo := newMockAssessmentRepository()
	app := setupTestAssessmentApp(attRepo, assessRepo)

	// 1. POST /api/v1/assignments
	asgnPayload := service.CreateAssignmentDTO{
		ClassID:   "cls-10",
		SubjectID: "subj-math",
		TeacherID: "staff-sarah",
		Title:     "Algebra Problem Set 1",
		DueDate:   time.Now().AddDate(0, 0, 5),
		MaxMarks:  100.0,
	}
	aBody, _ := json.Marshal(asgnPayload)
	aReq := httptest.NewRequest("POST", "/api/v1/assignments", bytes.NewReader(aBody))
	aReq.Header.Set("Content-Type", "application/json")
	aResp, err := app.Test(aReq)
	if err != nil || aResp.StatusCode != fiber.StatusCreated {
		t.Fatalf("POST /assignments failed with status %d (err: %v)", aResp.StatusCode, err)
	}

	// 2. POST /api/v1/exams
	examPayload := service.CreateExamDTO{
		AcademicYearID: "year-2026",
		Name:           "Mid-Term Exam 2026",
		ExamType:       domain.ExamTypeMidTerm,
		StartDate:      "2026-10-10",
		EndDate:        "2026-10-20",
	}
	eBody, _ := json.Marshal(examPayload)
	eReq := httptest.NewRequest("POST", "/api/v1/exams", bytes.NewReader(eBody))
	eReq.Header.Set("Content-Type", "application/json")
	eResp, err := app.Test(eReq)
	if err != nil || eResp.StatusCode != fiber.StatusCreated {
		t.Fatalf("POST /exams failed with status %d (err: %v)", eResp.StatusCode, err)
	}
}

func TestAssessmentRoutes_RoleChecks(t *testing.T) {
	tests := []struct {
		name   string
		method string
		path   string
		role   string
		want   int
	}{
		{name: "student can't write attendance", method: "POST", path: "/api/v1/attendance/batch", role: "STUDENT", want: fiber.StatusForbidden},
		{name: "parent can't read school-wide attendance", method: "GET", path: "/api/v1/attendance", role: "PARENT", want: fiber.StatusForbidden},
		{name: "student can't read low-attendance alerts", method: "GET", path: "/api/v1/attendance/alerts/low-attendance", role: "STUDENT", want: fiber.StatusForbidden},
		{name: "student can't create an assignment", method: "POST", path: "/api/v1/assignments", role: "STUDENT", want: fiber.StatusForbidden},
		{name: "student can't record marks", method: "POST", path: "/api/v1/exams/ex-1/marksheet", role: "STUDENT", want: fiber.StatusForbidden},
		{name: "teacher reads attendance", method: "GET", path: "/api/v1/attendance", role: "TEACHER", want: fiber.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestAssessmentApp(newMockAttendanceRepository(), newMockAssessmentRepository())
			req := httptest.NewRequest(tt.method, tt.path, nil)
			req.Header.Set("X-Test-Role", tt.role)
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			if resp.StatusCode != tt.want {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.want)
			}
		})
	}
}

func TestGetSchoolAttendanceSummary(t *testing.T) {
	tests := []struct {
		name string
		date string
		want int
	}{
		{name: "valid date", date: "2026-10-31", want: fiber.StatusOK},
		{name: "missing date", date: "", want: fiber.StatusBadRequest},
		{name: "malformed date", date: "31-10-2026", want: fiber.StatusBadRequest},
		{name: "injection attempt", date: "2026-10-31'--", want: fiber.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestAssessmentApp(newMockAttendanceRepository(), newMockAssessmentRepository())
			resp, err := app.Test(httptest.NewRequest("GET", "/api/v1/attendance/summary?date="+url.QueryEscape(tt.date), nil))
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			if resp.StatusCode != tt.want {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.want)
			}
			if tt.want != fiber.StatusOK {
				return
			}
			var body struct {
				Data domain.SchoolAttendanceSummary `json:"data"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
				t.Fatalf("decode: %v", err)
			}
			total := body.Data.Total
			// (8 present + 5 present + 2 late + 2 half days * 0.5) / 20 students
			if total.TotalStudents != 20 || total.PresentCount != 13 || total.AbsentCount != 2 || total.AttendancePercentage != 80 || len(body.Data.Sections) != 2 {
				t.Errorf("unexpected summary: %+v", body.Data)
			}
		})
	}
}

// FU-W7-1: the staff submit-on-behalf route answers 409 for a GRADED submission.
func TestAssessmentHTTPHandler_SubmitAssignment_GradedIs409(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		prior     domain.SubmissionStatus
		want409   bool
		wantGrade bool
	}{
		{name: "graded", prior: domain.SubmissionStatusGraded, want409: true, wantGrade: true},
		{name: "submitted", prior: domain.SubmissionStatusSubmitted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo, _, _, asgnID, subID := staffSubmitFixture(t, tt.prior)
			app := setupTestAssessmentApp(newMockAttendanceRepository(), repo)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/assignments/"+asgnID+"/submissions", strings.NewReader(`{"student_id":"std-01","submission_text":"second answer"}`))
			req.Header.Set("Content-Type", "application/json")
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			if got := resp.StatusCode == http.StatusConflict; got != tt.want409 {
				t.Fatalf("status = %d, want409 %v; body %s", resp.StatusCode, tt.want409, raw)
			}
			if tt.want409 && !strings.Contains(string(raw), "already been graded") {
				t.Errorf("409 body must carry the domain message: %s", raw)
			}
			stored, err := repo.GetSubmission(t.Context(), "tenant-greenwood-uuid-001", subID)
			if err != nil {
				t.Fatal(err)
			}
			if tt.wantGrade && (stored.SubmissionText != "first answer" || stored.Status != domain.SubmissionStatusGraded || stored.MarksObtained == nil) {
				t.Errorf("graded row changed: %+v", stored)
			}
			if !tt.wantGrade && stored.SubmissionText != "second answer" {
				t.Errorf("ungraded row not rewritten: %+v", stored)
			}
		})
	}
}
