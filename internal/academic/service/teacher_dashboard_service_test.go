package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/service"
)

func TestAcademicService_TeacherAcademicDashboard(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := newAcademicServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	year, _ := svc.CreateAcademicYear(ctx, schoolID, "actor-1", service.CreateAcademicYearDTO{
		Name:      "2026-2027",
		StartDate: time.Now(),
		EndDate:   time.Now().AddDate(1, 0, 0),
		IsCurrent: true,
	})
	class, _ := svc.CreateClass(ctx, schoolID, "actor-1", service.CreateClassDTO{Name: "Grade 11", Code: "G11", GradeLevel: 11})
	sec, _ := svc.CreateSection(ctx, schoolID, "actor-1", service.CreateSectionDTO{ClassID: class.ID, Name: "A"})
	subj, _ := svc.CreateSubject(ctx, schoolID, "actor-1", service.CreateSubjectDTO{Code: "CHE-101", Name: "Chemistry"})
	teacherID := "usr-teacher-curie"

	// Create periods and assign slots for Monday
	p1, _ := svc.CreatePeriod(ctx, schoolID, "actor-1", service.CreatePeriodDTO{Name: "Period 1", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:50"})
	p2, _ := svc.CreatePeriod(ctx, schoolID, "actor-1", service.CreatePeriodDTO{Name: "Period 2", PeriodNumber: 2, StartTime: "09:00", EndTime: "09:50"})

	_, _ = svc.AssignSlot(ctx, schoolID, "actor-1", service.AssignSlotDTO{
		AcademicYearID: year.ID,
		ClassID:        class.ID,
		SectionID:      sec.ID,
		SubjectID:      subj.ID,
		TeacherID:      teacherID,
		PeriodID:       p1.ID,
		DayOfWeek:      domain.DayMonday,
	})
	_, _ = svc.AssignSlot(ctx, schoolID, "actor-1", service.AssignSlotDTO{
		AcademicYearID: year.ID,
		ClassID:        class.ID,
		SectionID:      sec.ID,
		SubjectID:      subj.ID,
		TeacherID:      teacherID,
		PeriodID:       p2.ID,
		DayOfWeek:      domain.DayMonday,
	})

	// Create lesson plans
	_, _ = svc.CreateLessonPlan(ctx, schoolID, asAdmin, service.CreateLessonPlanDTO{
		TeacherID:       teacherID,
		AcademicYearID:  year.ID,
		ClassID:         class.ID,
		SubjectID:       subj.ID,
		Title:           "Atomic Theory 101",
		DurationPeriods: 1,
	})

	// Test dashboard on a Monday
	mondayDate := time.Date(2026, 8, 31, 8, 30, 0, 0, time.UTC) // Monday at 08:30
	dashboard, err := svc.GetTeacherDashboard(ctx, schoolID, teacherID, mondayDate)
	if err != nil {
		t.Fatalf("GetTeacherDashboard() failed: %v", err)
	}

	if dashboard.TotalTodayClasses != 2 {
		t.Errorf("Expected 2 classes today, got %d", dashboard.TotalTodayClasses)
	}
	if dashboard.CurrentPeriod == nil || dashboard.CurrentPeriod.PeriodNumber != 1 {
		t.Errorf("Expected current period 1 (08:00-08:50 at 08:30), got %+v", dashboard.CurrentPeriod)
	}
	if dashboard.NextPeriod == nil || dashboard.NextPeriod.PeriodNumber != 2 {
		t.Errorf("Expected next period 2, got %+v", dashboard.NextPeriod)
	}
	if len(dashboard.SyllabusProgress) != 1 {
		t.Errorf("Expected 1 syllabus progress item, got %d", len(dashboard.SyllabusProgress))
	}
}
