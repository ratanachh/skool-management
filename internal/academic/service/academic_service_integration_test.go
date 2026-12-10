package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/handler"
	"github.com/ratanachh/skool-management/internal/academic/infrastructure"
	"github.com/ratanachh/skool-management/internal/academic/service"
	academicMigrations "github.com/ratanachh/skool-management/migrations/academic"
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

	svc := service.NewAcademicService(repo, repo, outbox.NewStore(), service.WithStaffDirectory(&mockStaffDirectory{}))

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
	lessonPlan, err := svc.CreateLessonPlan(ctx, schoolID, asAdmin, service.CreateLessonPlanDTO{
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
	updatedLP, err := svc.UpdateLessonPlan(ctx, schoolID, asAdmin, lessonPlan.ID, service.UpdateLessonPlanDTO{
		CompletionPercentage: new(100),
	})
	if err != nil || updatedLP.Status != domain.LessonPlanStatusCompleted {
		t.Fatalf("UpdateLessonPlan() failed: status=%s (err: %v)", updatedLP.Status, err)
	}

	// 13. Test Study Material Publishing & Download in Real Postgres
	material, err := svc.CreateStudyMaterial(ctx, schoolID, asAdmin, service.CreateStudyMaterialDTO{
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

	downloaded, err := svc.GetStudyMaterial(ctx, schoolID, asAdmin, material.ID)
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

// The staff lookup is another service's answer: no database connection may be held while it runs.
func TestAcademicCreates_AskForStaffWithNoConnectionHeld(t *testing.T) {
	s := newParentStack(t)
	s.addSchool(t, "b")
	lookups := 0
	check := func() {
		lookups++
		if held := s.pool.Stat().AcquiredConns(); held != 0 {
			t.Errorf("lookup %d ran with %d connections held", lookups, held)
		}
	}
	svc := service.NewAcademicService(s.repo, s.repo, outbox.NewStore(), service.WithStaffDirectory(&mockStaffDirectory{
		exists: func(_ string, id string) bool { check(); return id == "b-staff" },
		byUser: func(string, string) string { check(); return "b-staff" },
	}))
	ctx, section, teacher := context.Background(), "b-section", "b-staff"
	for name, create := range map[string]func() error{
		"section": func() error {
			_, err := svc.CreateSection(ctx, "b", service.CreateSectionDTO{ClassID: "b-class", Name: "New", HeadTeacherID: "b-user"})
			return err
		},
		"mapping": func() error {
			_, err := svc.AssignClassSubject(ctx, "b", service.AssignClassSubjectDTO{ClassID: "b-class", SectionID: &section, SubjectID: "b-subject", TeacherID: &teacher})
			return err
		},
		"slot": func() error {
			_, err := svc.AssignSlot(ctx, "b", service.AssignSlotDTO{AcademicYearID: "b-year", ClassID: "b-class", SubjectID: "b-subject", PeriodID: "b-period", TeacherID: teacher})
			return err
		},
		"lesson plan": func() error {
			_, err := svc.CreateLessonPlan(ctx, "b", asAdmin, service.CreateLessonPlanDTO{AcademicYearID: "b-year", ClassID: "b-class", SubjectID: "b-subject", TeacherID: teacher, Title: "New"})
			return err
		},
		"material": func() error {
			_, err := svc.CreateStudyMaterial(ctx, "b", asAdmin, service.CreateStudyMaterialDTO{SubjectID: "b-subject", TeacherID: teacher, Title: "New", FileURL: "https://example.test/a.pdf"})
			return err
		},
	} {
		lookups = 0
		if err := create(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if lookups == 0 {
			t.Errorf("%s asked for no staff member", name)
		}
	}
}

// parentStack is the academic service on real PostgreSQL behind its HTTP routes. The school and the
// role of a request are its X-Tenant-ID and X-Test-Role headers.
type parentStack struct {
	pool *pgxpool.Pool
	repo *infrastructure.PostgresAcademicRepository
	app  *fiber.App
}

func newParentStack(t *testing.T) *parentStack {
	t.Helper()
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, academicMigrations.MigrationFiles)
	t.Cleanup(cleanup)
	repo, err := infrastructure.NewPostgresAcademicRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	staff := &mockStaffDirectory{exists: func(schoolID string, staffID string) bool { return staffID == schoolID+"-staff" },
		byUser: func(schoolID string, userID string) string {
			if userID == schoolID+"-user" {
				return schoolID + "-staff"
			}
			return ""
		}}
	svc := service.NewAcademicService(repo, repo, outbox.NewStore(), service.WithStaffDirectory(staff))
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("tenant_id", c.Get("X-Tenant-ID"))
		c.Locals("user_id", "u1")
		c.Locals("user_role", c.Get("X-Test-Role"))
		return c.Next()
	})
	handler.NewAcademicHTTPHandler(svc).RegisterRoutes(app.Group("/api/v1"))
	return &parentStack{pool: pool, repo: repo, app: app}
}

func (s *parentStack) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := s.pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// addSchool stores one of every parent for school: IDs are the school's ID plus a suffix. The "2" rows
// disagree with the first ones: class2 holds section2, plan2 is for class2, plan3 for subject2.
func (s *parentStack) addSchool(t *testing.T, school string) {
	t.Helper()
	s.exec(t, `INSERT INTO academic_years (id, school_id, name, start_date, end_date)
		SELECT $1::text || x, $1, x, '2026-09-01', '2027-08-31' FROM unnest(ARRAY['-year', '-year2']) x`, school)
	s.exec(t, `INSERT INTO academic_terms (id, school_id, academic_year_id, name, start_date, end_date)
		SELECT $1::text || '-term' || x, $1, $1::text || '-year' || x, 'T', '2026-09-01', '2026-12-31' FROM unnest(ARRAY['', '2']) x`, school)
	s.exec(t, `INSERT INTO classes (id, school_id, name, code, grade_level)
		SELECT $1::text || x, $1, x, $1::text || x, 1 FROM unnest(ARRAY['-class', '-class2']) x`, school)
	s.exec(t, `INSERT INTO sections (id, school_id, class_id, name)
		SELECT $1::text || '-section' || x, $1, $1::text || '-class' || x, 'S' FROM unnest(ARRAY['', '2']) x`, school)
	s.exec(t, `INSERT INTO subjects (id, school_id, code, name)
		SELECT $1::text || x, $1, $1::text || x, x FROM unnest(ARRAY['-subject', '-subject2']) x`, school)
	s.exec(t, `INSERT INTO timetable_periods (id, school_id, name, period_number, start_time, end_time)
		VALUES ($1::text || '-period', $1, 'P1', 1, '08:00', '08:50')`, school)
	s.exec(t, `INSERT INTO lesson_plans (id, school_id, teacher_id, academic_year_id, class_id, subject_id, title)
		SELECT $1::text || '-plan' || p, $1, $1::text || '-staff', $1::text || '-year', $1::text || c, $1::text || s, 'Plan'
		FROM (VALUES ('', '-class', '-subject'), ('2', '-class2', '-subject'), ('3', '-class', '-subject2')) v(p, c, s)`, school)
}
