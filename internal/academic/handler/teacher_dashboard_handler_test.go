package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/service"
)

func TestTeacherAcademicTools_HTTPHandler(t *testing.T) {
	repo := newMockAcademicRepository()
	app := setupTestAcademicApp(repo)
	schoolID := "tenant-greenwood-uuid-001"

	// Pre-seed
	_ = repo.CreateAcademicYear(context.Background(), &domain.AcademicYear{ID: "year-1", SchoolID: schoolID, Name: "2026-2027", StartDate: time.Now(), EndDate: time.Now().AddDate(1, 0, 0), IsCurrent: true})
	_ = repo.CreateClass(context.Background(), &domain.GradeClass{ID: "class-1", SchoolID: schoolID, Name: "Grade 10", Code: "G10", GradeLevel: 10})
	_ = repo.CreateSubject(context.Background(), &domain.Subject{ID: "subj-1", SchoolID: schoolID, Code: "BIO-101", Name: "Biology"})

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
