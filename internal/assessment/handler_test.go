package assessment_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/handler"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/config"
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
		return c.Next()
	})

	cfg := &config.Config{}
	attSvc := newAttendanceServiceForTest(cfg, attRepo)
	assessSvc := newAssessmentServiceForTest(cfg, assessRepo, attRepo)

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
