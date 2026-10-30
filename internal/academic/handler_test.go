package academic_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/handler"
	"github.com/ratanachh/skool-management/internal/academic/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/response"
)

func setupTestAcademicApp(repo domain.AcademicRepository) *fiber.App {
	app := fiber.New()

	// Middleware injecting tenant_id for testing protected routes
	app.Use(func(c *fiber.Ctx) error {
		tenantID := c.Get("X-Tenant-ID")
		if tenantID == "" {
			tenantID = "tenant-greenwood-uuid-001"
		}
		c.Locals("tenant_id", tenantID)
		return c.Next()
	})

	cfg := &config.Config{}
	svc := newAcademicServiceForTest(cfg, repo)
	h := handler.NewAcademicHTTPHandler(svc)

	api := app.Group("/api/v1")
	h.RegisterRoutes(api)
	return app
}

func TestTimetableHTTPHandler_PeriodEndpoints(t *testing.T) {
	repo := newMockAcademicRepository()
	app := setupTestAcademicApp(repo)

	// 1. POST /api/v1/academic/timetable/periods
	periodPayload := service.CreatePeriodDTO{
		Name:         "Period 1",
		PeriodNumber: 1,
		StartTime:    "08:00",
		EndTime:      "08:50",
		Type:         domain.PeriodTypeLesson,
		DayOfWeek:    domain.DayAll,
	}
	body, _ := json.Marshal(periodPayload)
	req := httptest.NewRequest("POST", "/api/v1/academic/timetable/periods", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("POST /periods failed: %v", err)
	}
	if resp.StatusCode != fiber.StatusCreated {
		t.Errorf("Expected 201 Created, got %d", resp.StatusCode)
	}

	var apiResp response.APIResponse
	respBytes, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(respBytes, &apiResp)
	if !apiResp.Success {
		t.Errorf("Expected success response, got %s", string(respBytes))
	}

	// 2. GET /api/v1/academic/timetable/periods
	getReq := httptest.NewRequest("GET", "/api/v1/academic/timetable/periods?day=ALL", nil)
	getResp, err := app.Test(getReq)
	if err != nil || getResp.StatusCode != fiber.StatusOK {
		t.Fatalf("GET /periods failed with status %d (err: %v)", getResp.StatusCode, err)
	}
}

func TestTimetableHTTPHandler_SlotAssignmentAndGrid(t *testing.T) {
	repo := newMockAcademicRepository()
	app := setupTestAcademicApp(repo)
	schoolID := "tenant-greenwood-uuid-001"

	// Pre-seed Year, Class, Section, Subject, Period directly in mock
	_ = repo.CreateAcademicYear(nil, &domain.AcademicYear{ID: "year-1", SchoolID: schoolID, Name: "2026-2027", StartDate: time.Now(), EndDate: time.Now().AddDate(1, 0, 0), IsCurrent: true})
	_ = repo.CreateClass(nil, &domain.GradeClass{ID: "class-1", SchoolID: schoolID, Name: "Grade 10", Code: "G10", GradeLevel: 10})
	_ = repo.CreateSection(nil, &domain.Section{ID: "sec-1", SchoolID: schoolID, ClassID: "class-1", Name: "A", Capacity: 30})
	_ = repo.CreateSubject(nil, &domain.Subject{ID: "subj-1", SchoolID: schoolID, Code: "ENG-101", Name: "English", Type: domain.SubjectTypeCore, CreditHours: 4, WeeklyPeriods: 5})
	_ = repo.CreatePeriod(nil, &domain.TimetablePeriod{ID: "p-1", SchoolID: schoolID, Name: "Period 1", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:50", Type: domain.PeriodTypeLesson, DayOfWeek: domain.DayAll})

	// 1. POST /api/v1/academic/timetable/slots
	slotPayload := service.AssignSlotDTO{
		AcademicYearID: "year-1",
		ClassID:        "class-1",
		SectionID:      "sec-1",
		SubjectID:      "subj-1",
		TeacherID:      "usr-teacher-01",
		PeriodID:       "p-1",
		DayOfWeek:      domain.DayMonday,
		RoomNumber:     "Room 101",
	}
	body, _ := json.Marshal(slotPayload)
	req := httptest.NewRequest("POST", "/api/v1/academic/timetable/slots", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != fiber.StatusCreated {
		t.Fatalf("POST /slots failed with status %d (err: %v)", resp.StatusCode, err)
	}

	// 2. GET /api/v1/academic/timetable/grid?class_id=class-1&section_id=sec-1
	gridReq := httptest.NewRequest("GET", "/api/v1/academic/timetable/grid?class_id=class-1&section_id=sec-1", nil)
	gridResp, err := app.Test(gridReq)
	if err != nil || gridResp.StatusCode != fiber.StatusOK {
		t.Fatalf("GET /grid failed with status %d (err: %v)", gridResp.StatusCode, err)
	}

	// 3. GET /api/v1/academic/timetable/teachers/usr-teacher-01
	teachReq := httptest.NewRequest("GET", "/api/v1/academic/timetable/teachers/usr-teacher-01", nil)
	teachResp, err := app.Test(teachReq)
	if err != nil || teachResp.StatusCode != fiber.StatusOK {
		t.Fatalf("GET /teachers/:teacherId failed with status %d (err: %v)", teachResp.StatusCode, err)
	}
}

func TestTeacherAcademicTools_HTTPHandler(t *testing.T) {
	repo := newMockAcademicRepository()
	app := setupTestAcademicApp(repo)
	schoolID := "tenant-greenwood-uuid-001"

	// Pre-seed
	_ = repo.CreateAcademicYear(nil, &domain.AcademicYear{ID: "year-1", SchoolID: schoolID, Name: "2026-2027", StartDate: time.Now(), EndDate: time.Now().AddDate(1, 0, 0), IsCurrent: true})
	_ = repo.CreateClass(nil, &domain.GradeClass{ID: "class-1", SchoolID: schoolID, Name: "Grade 10", Code: "G10", GradeLevel: 10})
	_ = repo.CreateSubject(nil, &domain.Subject{ID: "subj-1", SchoolID: schoolID, Code: "BIO-101", Name: "Biology"})

	teacherID := "usr-teacher-bio"

	// 1. POST /api/v1/academic/lesson-plans
	planPayload := service.CreateLessonPlanDTO{
		TeacherID:          teacherID,
		AcademicYearID:     "year-1",
		ClassID:            "class-1",
		SubjectID:          "subj-1",
		Title:              "Cell Biology & Mitosis",
		LearningObjectives: "Understand cell division phases",
		DurationPeriods:    2,
	}
	pBody, _ := json.Marshal(planPayload)
	pReq := httptest.NewRequest("POST", "/api/v1/academic/lesson-plans", bytes.NewReader(pBody))
	pReq.Header.Set("Content-Type", "application/json")
	pResp, err := app.Test(pReq)
	if err != nil || pResp.StatusCode != fiber.StatusCreated {
		t.Fatalf("POST /academic/lesson-plans failed with status %d (err: %v)", pResp.StatusCode, err)
	}

	// 2. POST /api/v1/academic/materials
	matPayload := service.CreateStudyMaterialDTO{
		TeacherID:    teacherID,
		ClassID:      "class-1",
		SubjectID:    "subj-1",
		Title:        "Mitosis Diagram & Notes",
		MaterialType: domain.MaterialTypeDocument,
		FileURL:      "https://cdn.greenwood.edu/materials/mitosis.pdf",
		Status:       domain.MaterialStatusPublished,
	}
	mBody, _ := json.Marshal(matPayload)
	mReq := httptest.NewRequest("POST", "/api/v1/academic/materials", bytes.NewReader(mBody))
	mReq.Header.Set("Content-Type", "application/json")
	mResp, err := app.Test(mReq)
	if err != nil || mResp.StatusCode != fiber.StatusCreated {
		t.Fatalf("POST /academic/materials failed with status %d (err: %v)", mResp.StatusCode, err)
	}

	// 3. GET /api/v1/academic/teachers/:teacherId/dashboard
	dashReq := httptest.NewRequest("GET", "/api/v1/academic/teachers/"+teacherID+"/dashboard?date=2026-08-31", nil)
	dashResp, err := app.Test(dashReq)
	if err != nil || dashResp.StatusCode != fiber.StatusOK {
		t.Fatalf("GET /academic/teachers/:teacherId/dashboard failed with status %d (err: %v)", dashResp.StatusCode, err)
	}
}
