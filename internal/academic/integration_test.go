package academic_test

import (
	"context"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/infrastructure"
	"github.com/ratanachh/skool-management/internal/academic/service"
	academicMigrations "github.com/ratanachh/skool-management/migrations/academic"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestPostgresAcademicIntegration_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, academicMigrations.MigrationFiles)
	defer cleanup()

	repo, err := infrastructure.NewPostgresAcademicRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresAcademicRepository() failed: %v", err)
	}

	cfg := &config.Config{}
	svc := service.NewAcademicService(cfg, repo, repo, outbox.NewStore())

	schoolID := "tenant-greenwood-uuid-001"

	// 1. Sync Initial Seed
	if err := svc.SyncInitialAcademicStructures(ctx, schoolID); err != nil {
		t.Fatalf("SyncInitialAcademicStructures() failed: %v", err)
	}

	// 2. Verify Seeded Academic Years
	years, err := svc.ListAcademicYears(ctx, schoolID)
	if err != nil || len(years) == 0 {
		t.Fatalf("Expected seeded academic years, got %d (err: %v)", len(years), err)
	}

	// 3. Verify Active Year
	activeYear, err := svc.GetActiveAcademicYear(ctx, schoolID)
	if err != nil || activeYear == nil {
		t.Fatalf("Expected active academic year, got error: %v", err)
	}

	// 4. Test Terms Query
	terms, err := svc.ListAcademicTerms(ctx, schoolID, activeYear.ID)
	if err != nil || len(terms) == 0 {
		t.Fatalf("Expected seeded terms, got %d (err: %v)", len(terms), err)
	}

	// 5. Test Classes and Sections Query
	classes, err := svc.ListClasses(ctx, schoolID)
	if err != nil || len(classes) == 0 {
		t.Fatalf("Expected seeded classes, got %d (err: %v)", len(classes), err)
	}

	sections, err := svc.ListSections(ctx, schoolID, classes[0].ID)
	if err != nil || len(sections) == 0 {
		t.Fatalf("Expected seeded sections for class %s, got %d", classes[0].Name, len(sections))
	}

	// 6. Test Subjects Catalog
	subjects, err := svc.ListSubjects(ctx, schoolID)
	if err != nil || len(subjects) == 0 {
		t.Fatalf("Expected seeded subjects, got %d (err: %v)", len(subjects), err)
	}

	// 7. Test New Class & Subject Creation & Mapping
	newClass, err := svc.CreateClass(ctx, schoolID, service.CreateClassDTO{
		Name:        "Grade 12 Senior",
		Code:        "G12",
		GradeLevel:  12,
		Description: "Graduating class",
	})
	if err != nil {
		t.Fatalf("CreateClass() failed: %v", err)
	}

	newSubj, err := svc.CreateSubject(ctx, schoolID, service.CreateSubjectDTO{
		Code:          "AP-CALC",
		Name:          "AP Calculus BC",
		Type:          domain.SubjectTypeCore,
		CreditHours:   5.0,
		WeeklyPeriods: 5,
		PassMarks:     60.0,
		MaxMarks:      100.0,
	})
	if err != nil {
		t.Fatalf("CreateSubject() failed: %v", err)
	}

	mapping, err := svc.AssignClassSubject(ctx, schoolID, service.AssignClassSubjectDTO{
		ClassID:   newClass.ID,
		SubjectID: newSubj.ID,
	})
	if err != nil {
		t.Fatalf("AssignClassSubject() failed: %v", err)
	}

	mappings, err := svc.ListClassSubjectMappings(ctx, schoolID, newClass.ID, "")
	if err != nil || len(mappings) != 1 {
		t.Fatalf("Expected 1 mapping for G12, got %d (err: %v)", len(mappings), err)
	}

	if err := svc.DeleteClassSubjectMapping(ctx, schoolID, mapping.ID); err != nil {
		t.Fatalf("DeleteClassSubjectMapping() failed: %v", err)
	}

	// 8. Test Timetable Period Creation
	period1, err := svc.CreatePeriod(ctx, schoolID, service.CreatePeriodDTO{
		Name:         "Period 1",
		PeriodNumber: 1,
		StartTime:    "08:00",
		EndTime:      "08:50",
		Type:         domain.PeriodTypeLesson,
		DayOfWeek:    domain.DayAll,
	})
	if err != nil {
		t.Fatalf("CreatePeriod() failed in real postgres: %v", err)
	}

	periods, err := svc.ListPeriods(ctx, schoolID, "ALL")
	if err != nil || len(periods) == 0 {
		t.Fatalf("Expected periods in postgres, got %d (err: %v)", len(periods), err)
	}

	// 9. Test Timetable Slot Assignment & Conflict Detection in Real Postgres
	slot1, err := svc.AssignSlot(ctx, schoolID, service.AssignSlotDTO{
		AcademicYearID: activeYear.ID,
		ClassID:        newClass.ID,
		SubjectID:      newSubj.ID,
		TeacherID:      "usr-teacher-007",
		PeriodID:       period1.ID,
		DayOfWeek:      domain.DayMonday,
		RoomNumber:     "Room 303",
	})
	if err != nil {
		t.Fatalf("AssignSlot() failed in real postgres: %v", err)
	}
	if slot1 == nil {
		t.Fatal("Expected assigned slot, got nil")
	}

	// Test Teacher Clash in real postgres
	_, err = svc.AssignSlot(ctx, schoolID, service.AssignSlotDTO{
		AcademicYearID: activeYear.ID,
		ClassID:        classes[0].ID,
		SubjectID:      newSubj.ID,
		TeacherID:      "usr-teacher-007", // Same teacher
		PeriodID:       period1.ID,
		DayOfWeek:      domain.DayMonday,
		RoomNumber:     "Room 404",
	})
	if err == nil {
		t.Fatal("Expected teacher clash error in real postgres, got nil")
	}

	// 10. Test Class Timetable Grid in Real Postgres
	grid, err := svc.GetClassTimetableGrid(ctx, schoolID, newClass.ID, "")
	if err != nil {
		t.Fatalf("GetClassTimetableGrid() failed in real postgres: %v", err)
	}
	if len(grid.Schedule[domain.DayMonday]) != 1 {
		t.Errorf("Expected 1 slot on Monday in grid, got %d", len(grid.Schedule[domain.DayMonday]))
	}

	// 11. Test Slot Deletion
	if err := svc.DeleteSlot(ctx, schoolID, slot1.ID); err != nil {
		t.Fatalf("DeleteSlot() failed in real postgres: %v", err)
	}

	// 12. Test Lesson Plan Creation & Syllabus Tracking in Real Postgres
	lessonPlan, err := svc.CreateLessonPlan(ctx, schoolID, service.CreateLessonPlanDTO{
		TeacherID:          "usr-teacher-007",
		AcademicYearID:     activeYear.ID,
		ClassID:            newClass.ID,
		SubjectID:          newSubj.ID,
		Title:              "Integrals & Fundamental Theorem of Calculus",
		UnitChapter:        "Unit 4",
		Topic:              "Definite Integrals",
		LearningObjectives: "Calculate area under curve using Riemann sums",
		DurationPeriods:    2,
	})
	if err != nil {
		t.Fatalf("CreateLessonPlan() failed in real postgres: %v", err)
	}
	if lessonPlan.Title != "Integrals & Fundamental Theorem of Calculus" {
		t.Errorf("Unexpected lesson plan title: %s", lessonPlan.Title)
	}

	// Update completion percentage
	updatedLP, err := svc.UpdateLessonPlan(ctx, schoolID, lessonPlan.ID, service.UpdateLessonPlanDTO{
		CompletionPercentage: 100,
	})
	if err != nil || updatedLP.Status != domain.LessonPlanStatusCompleted {
		t.Fatalf("UpdateLessonPlan() failed: status=%s (err: %v)", updatedLP.Status, err)
	}

	// 13. Test Study Material Publishing & Download in Real Postgres
	material, err := svc.CreateStudyMaterial(ctx, schoolID, service.CreateStudyMaterialDTO{
		TeacherID:     "usr-teacher-007",
		ClassID:       newClass.ID,
		SubjectID:     newSubj.ID,
		LessonPlanID:  lessonPlan.ID,
		Title:         "Calculus Formula Sheet PDF",
		MaterialType:  domain.MaterialTypeDocument,
		FileURL:       "https://cdn.greenwood.edu/materials/calc-sheet.pdf",
		FileSizeBytes: 524288,
		Status:        domain.MaterialStatusPublished,
	})
	if err != nil {
		t.Fatalf("CreateStudyMaterial() failed in real postgres: %v", err)
	}

	downloaded, err := svc.GetStudyMaterial(ctx, schoolID, material.ID)
	if err != nil || downloaded.DownloadCount != 1 {
		t.Errorf("Expected download count 1, got %d (err: %v)", downloaded.DownloadCount, err)
	}

	// 14. Test Teacher Dashboard in Real Postgres
	dashboard, err := svc.GetTeacherDashboard(ctx, schoolID, "usr-teacher-007", time.Now())
	if err != nil {
		t.Fatalf("GetTeacherDashboard() failed in real postgres: %v", err)
	}
	if dashboard.TotalLessonPlans != 1 || dashboard.TotalStudyMaterials != 1 {
		t.Errorf("Unexpected dashboard metrics: LP=%d, Materials=%d", dashboard.TotalLessonPlans, dashboard.TotalStudyMaterials)
	}
}
