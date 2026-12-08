package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/service"
)

func TestAcademicService_LessonPlanningAndSyllabusProgress(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := newAcademicServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	year, _ := svc.CreateAcademicYear(ctx, schoolID, service.CreateAcademicYearDTO{
		Name:      "2026-2027",
		StartDate: time.Now(),
		EndDate:   time.Now().AddDate(1, 0, 0),
		IsCurrent: true,
	})
	class, _ := svc.CreateClass(ctx, schoolID, service.CreateClassDTO{Name: "Grade 10", Code: "G10", GradeLevel: 10})
	subj, _ := svc.CreateSubject(ctx, schoolID, service.CreateSubjectDTO{Code: "MTH-101", Name: "Mathematics"})

	teacherID := "usr-teacher-sarah"

	// 1. Create Lesson Plan
	target := time.Now().AddDate(0, 0, 3)
	plan, err := svc.CreateLessonPlan(ctx, schoolID, service.CreateLessonPlanDTO{
		TeacherID:          teacherID,
		AcademicYearID:     year.ID,
		ClassID:            class.ID,
		SubjectID:          subj.ID,
		Title:              "Quadratic Equations Unit 1",
		UnitChapter:        "Chapter 2",
		Topic:              "Factoring Polynomials",
		LearningObjectives: "Students can factor quadratic trinomials",
		PlannedActivities:  "Group whiteboard problem solving",
		DurationPeriods:    2,
		TargetDate:         &target,
	})
	if err != nil {
		t.Fatalf("CreateLessonPlan() failed: %v", err)
	}
	if plan.Status != domain.LessonPlanStatusPlanned || plan.CompletionPercentage != 0 {
		t.Errorf("Unexpected lesson plan state: %+v", plan)
	}

	// 2. Unhappy path: Missing title
	_, err = svc.CreateLessonPlan(ctx, schoolID, service.CreateLessonPlanDTO{
		TeacherID:      teacherID,
		AcademicYearID: year.ID,
		ClassID:        class.ID,
		SubjectID:      subj.ID,
		Title:          "",
	})
	if !errors.Is(err, domain.ErrInvalidLessonPlanTitle) {
		t.Errorf("Expected ErrInvalidLessonPlanTitle, got %v", err)
	}

	// 3. Update Progress to 100% (should auto-complete)
	updated, err := svc.UpdateLessonPlan(ctx, schoolID, plan.ID, service.UpdateLessonPlanDTO{
		CompletionPercentage: 100,
	})
	if err != nil {
		t.Fatalf("UpdateLessonPlan() failed: %v", err)
	}
	if updated.Status != domain.LessonPlanStatusCompleted || updated.CompletedDate == nil {
		t.Errorf("Expected auto-completed status and completed_date, got %+v", updated)
	}
}
