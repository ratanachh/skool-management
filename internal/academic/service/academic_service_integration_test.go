package service_test

import (
	"context"
	"errors"
	"slices"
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
	subjects, err := svc.ListSubjects(ctx, schoolID, false)
	if err != nil || len(subjects) == 0 {
		t.Fatalf("Expected seeded subjects, got %d (err: %v)", len(subjects), err)
	}

	// 7. Test New Class & Subject Creation & Mapping
	newClass, err := svc.CreateClass(ctx, schoolID, "actor-1", service.CreateClassDTO{
		Name:        "Grade 12 Senior",
		Code:        "G12",
		GradeLevel:  12,
		Description: "Graduating class",
	})
	if err != nil {
		t.Fatalf("CreateClass() failed: %v", err)
	}

	newSubj, err := svc.CreateSubject(ctx, schoolID, "actor-1", service.CreateSubjectDTO{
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

	mapping, err := svc.AssignClassSubject(ctx, schoolID, "actor-1", service.AssignClassSubjectDTO{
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

	if err := svc.DeleteClassSubjectMapping(ctx, schoolID, "actor-1", mapping.ID); err != nil {
		t.Fatalf("DeleteClassSubjectMapping() failed: %v", err)
	}

	// 8. Test Timetable Period Creation
	period1, err := svc.CreatePeriod(ctx, schoolID, "actor-1", service.CreatePeriodDTO{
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
	slot1, err := svc.AssignSlot(ctx, schoolID, "actor-1", service.AssignSlotDTO{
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
	_, err = svc.AssignSlot(ctx, schoolID, "actor-1", service.AssignSlotDTO{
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
	grid, err := svc.GetClassTimetableGrid(ctx, schoolID, newClass.ID, "", "", "")
	if err != nil {
		t.Fatalf("GetClassTimetableGrid() failed in real postgres: %v", err)
	}
	if len(grid.Schedule[domain.DayMonday]) != 1 {
		t.Errorf("Expected 1 slot on Monday in grid, got %d", len(grid.Schedule[domain.DayMonday]))
	}

	// 11. Test Slot Deletion
	if err := svc.DeleteSlot(ctx, schoolID, "actor-1", slot1.ID); err != nil {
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
			_, err := svc.CreateSection(ctx, "b", "actor-1", service.CreateSectionDTO{ClassID: "b-class", Name: "New", HeadTeacherID: "b-user"})
			return err
		},
		"mapping": func() error {
			_, err := svc.AssignClassSubject(ctx, "b", "actor-1", service.AssignClassSubjectDTO{ClassID: "b-class", SectionID: &section, SubjectID: "b-subject", TeacherID: &teacher})
			return err
		},
		"slot": func() error {
			_, err := svc.AssignSlot(ctx, "b", "actor-1", service.AssignSlotDTO{AcademicYearID: "b-year", ClassID: "b-class", SubjectID: "b-subject", PeriodID: "b-period", TeacherID: teacher})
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

// seedStack is the academic service on real PostgreSQL, for the demo seed.
func seedStack(t *testing.T) (*service.AcademicService, *pgxpool.Pool) {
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
	return service.NewAcademicService(repo, repo, outbox.NewStore(), service.WithStaffDirectory(&mockStaffDirectory{})), pool
}

func countRows(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

// The seed's calendar is all or nothing: a failing term insert leaves no year, the error is returned,
// and the next run seeds the whole calendar and the classes.
func TestDemoSeed_FailedTermInsertLeavesNoYearAndTheRerunCompletes(t *testing.T) {
	svc, pool := seedStack(t)
	ctx := context.Background()
	for _, sql := range []string{
		`CREATE FUNCTION refuse_term() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'term refused'; END $$`,
		`CREATE TRIGGER refuse_term BEFORE INSERT ON academic_terms FOR EACH ROW EXECUTE FUNCTION refuse_term()`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.SyncInitialAcademicStructures(ctx, "seed"); err == nil {
		t.Fatal("the seed returned no error")
	}
	if n := countRows(t, pool, `SELECT count(*) FROM academic_years WHERE school_id = 'seed'`); n != 0 {
		t.Errorf("%d years kept after the failed seed, want 0", n)
	}

	if _, err := pool.Exec(ctx, `DROP TRIGGER refuse_term ON academic_terms`); err != nil {
		t.Fatal(err)
	}
	if err := svc.SyncInitialAcademicStructures(ctx, "seed"); err != nil {
		t.Fatalf("rerun: %v", err)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM academic_years WHERE school_id = 'seed' AND is_current`); n != 1 {
		t.Errorf("%d current years after the rerun, want 1", n)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM academic_terms t JOIN academic_years y ON y.id = t.academic_year_id
		WHERE t.school_id = 'seed' AND y.is_current AND t.is_current`); n != 1 {
		t.Errorf("%d current terms in the current year, want 1", n)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM classes WHERE school_id = 'seed'`); n == 0 {
		t.Error("the rerun seeded no class")
	}
}

// A school with any academic year gets no seeded year or term. When its only year is not current it
// keeps no current year: the seed never chooses for the admin.
func TestDemoSeed_LeavesAnExistingCalendarAsItWas(t *testing.T) {
	for _, current := range []bool{false, true} {
		t.Run(map[bool]string{false: "year not current", true: "current year"}[current], func(t *testing.T) {
			svc, pool := seedStack(t)
			ctx := context.Background()
			if _, err := pool.Exec(ctx, `INSERT INTO academic_years (id, school_id, name, start_date, end_date, is_current)
				VALUES ('admin-year', 'seed', 'Admin', '2026-09-01', '2027-08-31', $1)`, current); err != nil {
				t.Fatal(err)
			}
			state := func() string {
				var got string
				if err := pool.QueryRow(ctx, `SELECT string_agg(id || ':' || is_current || ':' || updated_at, ',') FROM academic_years`).Scan(&got); err != nil {
					t.Fatal(err)
				}
				return got
			}
			before := state()
			if err := svc.SyncInitialAcademicStructures(ctx, "seed"); err != nil {
				t.Fatal(err)
			}
			if got := state(); got != before {
				t.Errorf("years = %s, want %s", got, before)
			}
			if n := countRows(t, pool, `SELECT count(*) FROM academic_terms`); n != 0 {
				t.Errorf("%d terms seeded, want 0", n)
			}
			_, err := svc.GetActiveAcademicYear(ctx, "seed")
			if !current && !errors.Is(err, domain.ErrAcademicYearNotFound) {
				t.Errorf("active year: %v, want none", err)
			}
			if current && err != nil {
				t.Errorf("active year: %v", err)
			}
		})
	}
}

// The seed waits for the school's calendar lock before it reads the school's years, so it cannot
// add a calendar next to one an admin is creating. Removing its lock fails this test.
func TestDemoSeed_WaitsForTheCalendarLock(t *testing.T) {
	svc, pool := seedStack(t)
	ctx := context.Background()
	holder, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(ctx) }()
	if _, err := holder.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('academic.calendar:' || $1, 0))`, "seed"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- svc.SyncInitialAcademicStructures(ctx, "seed") }()
	deadline := time.Now().Add(8 * time.Second)
	for waiting := false; !waiting; {
		select {
		case err := <-done:
			t.Fatalf("the seed did not wait: %v", err)
		case <-time.After(5 * time.Millisecond):
		}
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted)`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("the seed neither finished nor waited")
		}
	}
	if err := holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("after the lock: %v", err)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM academic_years WHERE school_id = 'seed' AND is_current`); n != 1 {
		t.Errorf("%d current years, want 1", n)
	}
}

// On a database with the one-current rule (migration 000006), a fresh demo seed returns no error and
// leaves the school one current year and one current term; seeding again changes neither.
func TestDemoSeed_FreshSchoolGetsOneCurrentYearAndTermUnderTheOneCurrentRule(t *testing.T) {
	svc, pool := seedStack(t)
	ctx := context.Background()
	if n := countRows(t, pool, `SELECT count(*) FROM pg_indexes WHERE indexname IN ('uq_academic_years_one_current', 'uq_academic_terms_one_current')`); n != 2 {
		t.Fatalf("%d one-current indexes, want 2", n)
	}
	for run := range 2 {
		if err := svc.SyncInitialAcademicStructures(ctx, "seed"); err != nil {
			t.Fatalf("seed run %d: %v", run+1, err)
		}
		if n := countRows(t, pool, `SELECT count(*) FROM academic_years WHERE school_id = 'seed' AND is_current`); n != 1 {
			t.Errorf("run %d: %d current years, want 1", run+1, n)
		}
		if n := countRows(t, pool, `SELECT count(*) FROM academic_terms WHERE school_id = 'seed' AND is_current`); n != 1 {
			t.Errorf("run %d: %d current terms, want 1", run+1, n)
		}
	}
}

// timetableStack is newParentStack with schools "a" and "b", each with a current year, and the service
// and teacher-scope service over the same database. Each school's teacher is "<school>-staff", whose
// login is "<school>-user".
func timetableStack(t *testing.T) (*parentStack, *service.AcademicService, *service.TeacherScopeService) {
	t.Helper()
	s := newParentStack(t)
	for _, school := range []string{"a", "b"} {
		s.addSchool(t, school)
		s.exec(t, `UPDATE academic_years SET is_current = TRUE WHERE id = $1::text || '-year'`, school)
	}
	staff := &mockStaffDirectory{exists: func(schoolID string, staffID string) bool { return staffID == schoolID+"-staff" },
		byUser: func(schoolID string, userID string) string {
			if userID == schoolID+"-user" {
				return schoolID + "-staff"
			}
			return ""
		}}
	svc := service.NewAcademicService(s.repo, s.repo, outbox.NewStore(), service.WithStaffDirectory(staff))
	return s, svc, service.NewTeacherScopeService(s.repo, s.repo, staff)
}

// lesson is a Monday first-period slot of school's class section and subject, taught by its teacher.
func lesson(school string, subject string, room string) service.AssignSlotDTO {
	return service.AssignSlotDTO{AcademicYearID: school + "-year", AcademicTermID: school + "-term", ClassID: school + "-class",
		SectionID: school + "-section", SubjectID: school + subject, TeacherID: school + "-staff", PeriodID: school + "-period",
		DayOfWeek: domain.DayMonday, RoomNumber: room}
}

// A timetable lesson gives its teacher the class and subject (ADR-004); removing the lesson takes that
// access away again unless something else still grants it, and no school can remove another's lesson.
func TestTimetableSlotRemovalRevokesTheTeachersAccess(t *testing.T) {
	s, svc, scopes := timetableStack(t)
	ctx := context.Background()
	canTeach := func(school string, classID string) bool {
		t.Helper()
		scope, err := scopes.ResolveTeacherScope(ctx, school, school+"-user")
		if err != nil {
			t.Fatal(err)
		}
		return scope.CanTeach(classID, school+"-section", school+"-subject")
	}
	if canTeach("a", "a-class") {
		t.Fatal("the teacher can teach the class before any lesson")
	}
	slot, err := svc.AssignSlot(ctx, "a", "actor", lesson("a", "-subject", "R1"))
	if err != nil {
		t.Fatal(err)
	}
	if !canTeach("a", "a-class") {
		t.Fatal("the lesson did not give its teacher the class")
	}
	if canTeach("b", "a-class") {
		t.Error("another school's teacher gained school a's class")
	}

	t.Run("another school cannot remove the lesson", func(t *testing.T) {
		if err := svc.DeleteSlot(ctx, "b", "actor", slot.ID); !errors.Is(err, domain.ErrSlotNotFound) {
			t.Errorf("delete from school b = %v, want %v", err, domain.ErrSlotNotFound)
		}
		if !canTeach("a", "a-class") {
			t.Error("school b's delete took school a's teacher's access")
		}
	})
	t.Run("removing the only grant removes the access", func(t *testing.T) {
		if err := svc.DeleteSlot(ctx, "a", "actor", slot.ID); err != nil {
			t.Fatal(err)
		}
		if canTeach("a", "a-class") {
			t.Error("the teacher still teaches the class after its only lesson was removed")
		}
	})
	t.Run("a mapping that still grants the class keeps the access", func(t *testing.T) {
		s.exec(t, `INSERT INTO class_subject_mappings (id, school_id, class_id, subject_id, teacher_id)
			VALUES ('a-mapping', 'a', 'a-class', 'a-subject', 'a-staff')`)
		slot, err := svc.AssignSlot(ctx, "a", "actor", lesson("a", "-subject", "R1"))
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.DeleteSlot(ctx, "a", "actor", slot.ID); err != nil {
			t.Fatal(err)
		}
		if !canTeach("a", "a-class") {
			t.Error("removing the lesson took the access the mapping grants")
		}
	})
}

// A lesson that replaces another is booked in one step: the old lesson goes and the new one stays, and
// when the booking is refused the old lesson stays as it was.
func TestAssignSlot_ReplacingKeepsTheOldLessonOnFailure(t *testing.T) {
	s, svc, _ := timetableStack(t)
	ctx := context.Background()
	slots := func(school string) string {
		t.Helper()
		var got string
		if err := s.pool.QueryRow(ctx, `SELECT COALESCE(string_agg(subject_id || ':' || COALESCE(room_number, ''), ',' ORDER BY subject_id, room_number), '')
			FROM timetable_slots WHERE school_id = $1`, school).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	old, err := svc.AssignSlot(ctx, "a", "actor", lesson("a", "-subject", "R1"))
	if err != nil {
		t.Fatal(err)
	}
	other, err := svc.AssignSlot(ctx, "b", "actor", lesson("b", "-subject", "R1"))
	if err != nil {
		t.Fatal(err)
	}
	// Another class of school a holds room R2 in the same period.
	busy := lesson("a", "-subject", "R2")
	busy.ClassID, busy.SectionID, busy.TeacherID = "a-class2", "a-section2", ""
	if _, err := svc.AssignSlot(ctx, "a", "actor", busy); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		replaces string
		dto      service.AssignSlotDTO
		want     error
	}{
		{"a clash keeps the old lesson", old.ID, lesson("a", "-subject2", "R2"), domain.ErrRoomConflict},
		{"a missing lesson changes nothing", "none", lesson("a", "-subject2", "R1"), domain.ErrSlotNotFound},
		{"another school's lesson changes nothing", other.ID, lesson("a", "-subject2", "R3"), domain.ErrSlotNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := slots("a") + "|" + slots("b")
			tt.dto.ReplacesSlotID = tt.replaces
			if _, err := svc.AssignSlot(ctx, "a", "actor", tt.dto); !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if after := slots("a") + "|" + slots("b"); after != before {
				t.Errorf("slots changed on a refused replace: %s, want %s", after, before)
			}
		})
	}
	t.Run("the same cell with another subject replaces the lesson", func(t *testing.T) {
		dto := lesson("a", "-subject2", "R1")
		dto.ReplacesSlotID = old.ID
		if _, err := svc.AssignSlot(ctx, "a", "actor", dto); err != nil {
			t.Fatal(err)
		}
		if got, want := slots("a"), "a-subject:R2,a-subject2:R1"; got != want {
			t.Errorf("school a's slots = %s, want %s", got, want)
		}
		if got, want := slots("b"), "b-subject:R1"; got != want {
			t.Errorf("school b's slots = %s, want %s", got, want)
		}
	})
}

// The grid of a year and term holds that term's lessons and the year's whole-year lessons only, and
// never another school's.
func TestClassTimetableGrid_KeepsTheChosenYearAndTerm(t *testing.T) {
	s, svc, _ := timetableStack(t)
	ctx := context.Background()
	for _, row := range [][]string{
		{"a-in-term", "a", "a-year", "a-term", "MONDAY"},
		{"a-whole-year", "a", "a-year", "", "TUESDAY"},
		{"a-other-year", "a", "a-year2", "a-term2", "WEDNESDAY"},
		{"b-in-term", "b", "b-year", "b-term", "MONDAY"},
	} {
		s.exec(t, `INSERT INTO timetable_slots (id, school_id, academic_year_id, academic_term_id, class_id, section_id, subject_id, period_id, day_of_week)
			VALUES ($1::text, $2::text, $3::text, NULLIF($4::text, ''), $2::text || '-class', $2::text || '-section', $2::text || '-subject', $2::text || '-period', $5::text)`,
			row[0], row[1], row[2], row[3], row[4])
	}
	ids := func(grid *domain.TimetableGrid) []string {
		var got []string
		for _, day := range grid.Days {
			for _, slot := range grid.Schedule[day] {
				got = append(got, slot.ID)
			}
		}
		return got
	}
	for _, tt := range []struct {
		name, year, term string
		want             []string
	}{
		{"year and term", "a-year", "a-term", []string{"a-in-term", "a-whole-year"}},
		{"year only", "a-year", "", []string{"a-in-term", "a-whole-year"}},
		{"another year", "a-year2", "a-term2", []string{"a-other-year"}},
		{"another school's year", "b-year", "b-term", nil},
		{"no filter", "", "", []string{"a-in-term", "a-whole-year", "a-other-year"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			grid, err := svc.GetClassTimetableGrid(ctx, "a", "a-class", "a-section", tt.year, tt.term)
			if err != nil {
				t.Fatal(err)
			}
			if got := ids(grid); !slices.Equal(got, tt.want) {
				t.Errorf("grid slots = %v, want %v", got, tt.want)
			}
		})
	}
}
