package academic_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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

// post sends body as school and role, and returns the status and body of the answer.
func (s *parentStack) post(t *testing.T, school string, role string, path string, body map[string]any) (int, string) {
	t.Helper()
	status, answer, err := s.send(school, role, path, body)
	if err != nil {
		t.Fatal(err)
	}
	return status, answer
}

func (s *parentStack) send(school string, role string, path string, body map[string]any) (int, string, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, "", err
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/academic"+path, strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tenant-ID", school)
	req.Header.Set("X-Test-Role", role)
	resp, err := s.app.Test(req, -1)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(resp.Body)
	return resp.StatusCode, string(answer), err
}

// stored counts every row of every school that a create could have added, and every stored event.
func (s *parentStack) stored(t *testing.T) (rows int, events int) {
	t.Helper()
	err := s.pool.QueryRow(context.Background(), `SELECT
		(SELECT count(*) FROM academic_terms) + (SELECT count(*) FROM sections) + (SELECT count(*) FROM class_subject_mappings)
		+ (SELECT count(*) FROM timetable_slots) + (SELECT count(*) FROM lesson_plans) + (SELECT count(*) FROM study_materials),
		(SELECT count(*) FROM outbox_events)`).Scan(&rows, &events)
	if err != nil {
		t.Fatal(err)
	}
	return rows, events
}

// parentCreate is one create route: the value of each ID field is the suffix of the school's own row.
type parentCreate struct {
	name     string
	path     string
	role     string
	fields   map[string]any
	ids      map[string]string
	optional []string
}

func (c parentCreate) body(school string) map[string]any {
	body := maps.Clone(c.fields)
	for field, suffix := range c.ids {
		body[field] = school + suffix
	}
	return body
}

// parentMessages is the refusal for each ID field when the ID is not one of the school's.
var parentMessages = map[string]string{
	"academic_year_id": "academic year not found",
	"academic_term_id": "academic term not found",
	"class_id":         "class not found",
	"section_id":       "section not found",
	"subject_id":       "subject not found",
	"period_id":        "timetable period not found",
	"lesson_plan_id":   "lesson plan not found",
	"teacher_id":       "staff member not found",
	"head_teacher_id":  "staff member not found",
}

func parentCreates() []parentCreate {
	return []parentCreate{
		{name: "term", path: "/terms", role: "SCHOOL_ADMIN",
			fields: map[string]any{"name": "New", "start_date": "2027-01-01T00:00:00Z", "end_date": "2027-03-31T00:00:00Z"},
			ids:    map[string]string{"academic_year_id": "-year"}},
		{name: "section", path: "/sections", role: "SCHOOL_ADMIN",
			fields:   map[string]any{"name": "New"},
			ids:      map[string]string{"class_id": "-class", "head_teacher_id": "-staff"},
			optional: []string{"head_teacher_id"}},
		{name: "mapping", path: "/curriculum/mappings", role: "SCHOOL_ADMIN",
			ids:      map[string]string{"class_id": "-class", "section_id": "-section", "subject_id": "-subject", "teacher_id": "-staff"},
			fields:   map[string]any{},
			optional: []string{"section_id", "teacher_id"}},
		{name: "slot", path: "/timetable/slots", role: "SCHOOL_ADMIN",
			fields: map[string]any{"day_of_week": "MONDAY", "room_number": "R1"},
			ids: map[string]string{"academic_year_id": "-year", "academic_term_id": "-term", "class_id": "-class", "section_id": "-section",
				"subject_id": "-subject", "teacher_id": "-staff", "period_id": "-period"},
			optional: []string{"academic_term_id", "section_id", "teacher_id"}},
		{name: "lesson plan", path: "/lesson-plans", role: "TEACHER",
			fields: map[string]any{"title": "New"},
			ids: map[string]string{"academic_year_id": "-year", "class_id": "-class", "section_id": "-section",
				"subject_id": "-subject", "teacher_id": "-staff"},
			optional: []string{"section_id"}},
		{name: "material", path: "/materials", role: "TEACHER",
			fields: map[string]any{"title": "New", "file_url": "https://example.test/a.pdf"},
			ids: map[string]string{"class_id": "-class", "section_id": "-section", "subject_id": "-subject",
				"lesson_plan_id": "-plan", "teacher_id": "-staff"},
			optional: []string{"section_id", "lesson_plan_id"}},
	}
}

func TestAcademicCreates_AcceptOnlyOwnParents(t *testing.T) {
	s := newParentStack(t)
	s.addSchool(t, "a")
	s.addSchool(t, "b")

	for _, create := range parentCreates() {
		refuse := func(t *testing.T, body map[string]any, message string) string {
			t.Helper()
			rows, events := s.stored(t)
			status, answer := s.post(t, "b", create.role, create.path, body)
			if status != http.StatusBadRequest || !strings.Contains(answer, `"`+message+`"`) {
				t.Errorf("answer = %d %s, want 400 %q", status, answer, message)
			}
			if r, e := s.stored(t); r != rows || e != events {
				t.Errorf("stored rows %d -> %d, events %d -> %d, want no change", rows, r, events, e)
			}
			return fmt.Sprint(status, answer)
		}
		for field, suffix := range create.ids {
			t.Run(create.name+"/"+field, func(t *testing.T) {
				with := func(id string) map[string]any {
					body := create.body("b")
					body[field] = id
					return body
				}
				unknown := refuse(t, with("00000000-0000-4000-8000-000000000000"), parentMessages[field])
				for name, id := range map[string]string{
					"another school's": "a" + suffix,
					"upper case":       strings.ToUpper("a" + suffix),
					"padded":           " b" + suffix,
					"zero byte":        "b" + suffix + "\x00",
					"too long":         strings.Repeat("x", 300),
					"not a uuid":       "' OR '1'='1",
					"dots":             "..",
					"slash":            "a/b",
				} {
					if got := refuse(t, with(id), parentMessages[field]); got != unknown {
						t.Errorf("%s id: %s, want the unknown id's %s", name, got, unknown)
					}
				}
			})
			if strings.HasSuffix(field, "teacher_id") {
				t.Run(create.name+"/"+field+" by user id", func(t *testing.T) {
					body := create.body("b")
					body[field], body["name"] = "b-user", "By user id"
					if field == "teacher_id" {
						refuse(t, body, parentMessages[field])
						return
					}
					if status, answer := s.post(t, "b", create.role, create.path, body); status != http.StatusOK && status != http.StatusCreated {
						t.Fatalf("answer = %d %s", status, answer)
					}
					var stored string
					if err := s.pool.QueryRow(context.Background(), `SELECT head_teacher_id FROM sections WHERE name = 'By user id'`).Scan(&stored); err != nil || stored != "b-user" {
						t.Errorf("stored %q (%v), want the user id as sent", stored, err)
					}
					grants, err := s.repo.ListTeacherGrants(context.Background(), "b", "b-staff")
					if err != nil {
						t.Fatal(err)
					}
					for _, grant := range grants {
						if grant.Source == domain.GrantSourceHeadTeacher {
							t.Errorf("the teacher got %+v from a section saved with a user id", grant)
						}
					}
					foreign := create.body("b")
					foreign[field] = "a-user"
					refuse(t, foreign, parentMessages[field])
				})
			}
			if slices.Contains(create.optional, field) {
				continue
			}
			t.Run(create.name+"/"+field+" without the optional ids", func(t *testing.T) {
				body := create.body("b")
				for _, optional := range create.optional {
					delete(body, optional)
				}
				body[field] = "a" + suffix
				refuse(t, body, parentMessages[field])
			})
		}
	}

	disagree := []struct {
		create  string
		field   string
		id      any
		message string
	}{
		{"mapping", "section_id", "b-section2", "section does not belong to this class"},
		{"mapping", "section_id", "", "section not found"},
		{"slot", "section_id", "b-section2", "section does not belong to this class"},
		{"slot", "academic_term_id", "b-term2", "term does not belong to this academic year"},
		{"lesson plan", "section_id", "b-section2", "section does not belong to this class"},
		{"material", "section_id", "b-section2", "section does not belong to this class"},
		{"material", "class_id", nil, "class is required when a section is given"},
		{"material", "lesson_plan_id", "b-plan2", "lesson plan does not match the class or subject"},
		{"material", "lesson_plan_id", "b-plan3", "lesson plan does not match the class or subject"},
	}
	for _, tt := range disagree {
		t.Run(fmt.Sprintf("%s/%s %v must agree", tt.create, tt.field, tt.id), func(t *testing.T) {
			i := slices.IndexFunc(parentCreates(), func(c parentCreate) bool { return c.name == tt.create })
			create := parentCreates()[i]
			body := create.body("b")
			body[tt.field] = tt.id
			rows, events := s.stored(t)
			status, answer := s.post(t, "b", create.role, create.path, body)
			if status != http.StatusBadRequest || !strings.Contains(answer, `"`+tt.message+`"`) {
				t.Errorf("answer = %d %s, want 400 %q", status, answer, tt.message)
			}
			if r, e := s.stored(t); r != rows || e != events {
				t.Errorf("stored rows %d -> %d, events %d -> %d, want no change", rows, r, events, e)
			}
		})
	}

	t.Run("another school's slots in the period do not change the refusal", func(t *testing.T) {
		slot := parentCreates()[3]
		s.exec(t, `INSERT INTO timetable_slots (id, school_id, academic_year_id, class_id, subject_id, period_id, day_of_week, room_number)
			VALUES ('old', 'b', 'a-year', 'a-class', 'a-subject', 'a-period', 'MONDAY', 'R1')`)
		defer s.exec(t, `DELETE FROM timetable_slots WHERE id = 'old'`)
		body := slot.body("b")
		body["period_id"] = "a-period"
		if status, answer := s.post(t, "b", slot.role, slot.path, body); status != http.StatusBadRequest || !strings.Contains(answer, "timetable period not found") {
			t.Errorf("answer = %d %s, want 400 timetable period not found", status, answer)
		}
	})

	for _, create := range parentCreates() {
		t.Run(create.name+"/own parents are stored with one event", func(t *testing.T) {
			rows, events := s.stored(t)
			if status, answer := s.post(t, "b", create.role, create.path, create.body("b")); status != http.StatusOK && status != http.StatusCreated {
				t.Fatalf("answer = %d %s", status, answer)
			}
			if r, e := s.stored(t); r != rows+1 || e != events+1 {
				t.Errorf("stored rows %d -> %d, events %d -> %d, want one more of each", rows, r, events, e)
			}
		})
		t.Run(create.name+"/optional ids stay optional", func(t *testing.T) {
			body := create.body("b")
			for _, field := range create.optional {
				delete(body, field)
			}
			if create.name == "material" {
				delete(body, "class_id")
			}
			if create.name == "section" {
				body["name"] = "Without head teacher"
			}
			if create.name == "slot" {
				body["day_of_week"], body["room_number"] = "TUESDAY", ""
			}
			if status, answer := s.post(t, "b", create.role, create.path, body); status != http.StatusOK && status != http.StatusCreated {
				t.Fatalf("answer = %d %s", status, answer)
			}
		})
	}

	t.Run("a section name is not blocked and a parent's delete removes nothing in another school", func(t *testing.T) {
		section := parentCreates()[1]
		body := section.body("b")
		body["class_id"], body["name"] = "a-class", "Shared name"
		if status, answer := s.post(t, "b", section.role, section.path, body); status != http.StatusBadRequest {
			t.Errorf("another school's class: answer = %d %s, want 400", status, answer)
		}
		body = section.body("a")
		body["name"] = "Shared name"
		if status, answer := s.post(t, "a", section.role, section.path, body); status != http.StatusOK && status != http.StatusCreated {
			t.Errorf("own class: answer = %d %s", status, answer)
		}

		slot := parentCreates()[3]
		body = slot.body("b")
		body["period_id"], body["day_of_week"] = "a-period", "FRIDAY"
		s.post(t, "b", slot.role, slot.path, body)
		rows, _ := s.stored(t)
		if err := s.repo.DeletePeriod(context.Background(), "a", "a-period"); err != nil {
			t.Fatal(err)
		}
		if r, _ := s.stored(t); r != rows {
			t.Errorf("rows %d -> %d after the delete, want no change", rows, r)
		}
	})
}

// parentTables maps each ID field that names an academic record to its table.
var parentTables = map[string]string{
	"academic_year_id": "academic_years",
	"academic_term_id": "academic_terms",
	"class_id":         "classes",
	"section_id":       "sections",
	"subject_id":       "subjects",
	"period_id":        "timetable_periods",
	"lesson_plan_id":   "lesson_plans",
}

// parentMoves puts a parent under another parent of the same school.
var parentMoves = map[string]struct{ change, message string }{
	"academic_term_id": {`UPDATE academic_terms SET academic_year_id = school_id || '-year2' WHERE id = $1`, "term does not belong to this academic year"},
	"section_id":       {`UPDATE sections SET class_id = school_id || '-class2', name = 'Moved' WHERE id = $1`, "section does not belong to this class"},
	"lesson_plan_id":   {`UPDATE lesson_plans SET class_id = school_id || '-class2' WHERE id = $1`, "lesson plan does not match the class or subject"},
}

func TestAcademicCreates_ParentRemovedOrMovedDuringCreate(t *testing.T) {
	s := newParentStack(t)
	s.addSchool(t, "other")
	ctx := context.Background()
	n := 0
	for _, create := range parentCreates() {
		for field, suffix := range create.ids {
			table, ok := parentTables[field]
			if !ok {
				continue // staff IDs live in member-service
			}
			changes := map[string]string{
				"deleted": `DELETE FROM ` + table + ` WHERE id = $1`,
				"moved":   `UPDATE ` + table + ` SET school_id = 'other' WHERE id = $1`,
			}
			messages := map[string]string{}
			if moved, ok := parentMoves[field]; ok {
				changes["moved to another parent"], messages["moved to another parent"] = moved.change, moved.message
			}
			for how, change := range changes {
				message := cmp.Or(messages[how], parentMessages[field])
				n++
				school := fmt.Sprintf("race%d", n)
				t.Run(create.name+"/"+field+" "+how, func(t *testing.T) {
					s.addSchool(t, school)
					tx, err := s.pool.Begin(ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer func() { _ = tx.Rollback(ctx) }()
					if _, err := tx.Exec(ctx, change, school+suffix); err != nil {
						t.Fatal(err)
					}

					type result struct {
						status int
						answer string
						err    error
					}
					done := make(chan result, 1)
					go func() {
						status, answer, err := s.send(school, create.role, create.path, create.body(school))
						done <- result{status, answer, err}
					}()
					// The create must wait for the change; one that answers now did not see it.
					deadline := time.Now().Add(8 * time.Second)
					for waiting := false; !waiting; {
						select {
						case got := <-done:
							t.Fatalf("the create did not wait: %d %s %v", got.status, got.answer, got.err)
						case <-time.After(5 * time.Millisecond):
						}
						if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted)`).Scan(&waiting); err != nil {
							t.Fatal(err)
						}
						if time.Now().After(deadline) {
							t.Fatal("the create neither answered nor waited")
						}
					}
					if err := tx.Commit(ctx); err != nil {
						t.Fatal(err)
					}
					got := <-done
					if got.err != nil || got.status != http.StatusBadRequest || !strings.Contains(got.answer, `"`+message+`"`) {
						t.Errorf("answer = %d %s %v, want 400 %q", got.status, got.answer, got.err, message)
					}
					var events int
					if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events`).Scan(&events); err != nil || events != 0 {
						t.Errorf("events = %d (%v), want 0", events, err)
					}
				})
			}
		}
	}
}

func TestPostgresLockParents_HoldsParentsUntilCommit(t *testing.T) {
	s := newParentStack(t)
	ctx := context.Background()
	refs := domain.ParentRefs{AcademicYearID: "a-year", TermID: "a-term", ClassID: "a-class", SectionID: "a-section",
		SubjectID: "a-subject", PeriodID: "a-period", LessonPlanID: "a-plan"}
	s.addSchool(t, "a")

	if err := s.repo.LockParents(ctx, "a", refs); err == nil {
		t.Error("expected an error outside a transaction, where no lock would be held")
	}
	err := s.repo.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, _ pgx.Tx) error {
		if err := txRepo.LockParents(ctx, "a", refs); err != nil {
			return err
		}
		for field, table := range parentTables {
			suffix := map[string]string{"academic_year_id": "-year", "academic_term_id": "-term", "class_id": "-class", "section_id": "-section",
				"subject_id": "-subject", "period_id": "-period", "lesson_plan_id": "-plan"}[field]
			for _, change := range []string{`DELETE FROM ` + table + ` WHERE id = $1`, `UPDATE ` + table + ` SET school_id = 'b' WHERE id = $1`, parentMoves[field].change} {
				if change == "" {
					continue
				}
				other, err := s.pool.Begin(ctx)
				if err != nil {
					return err
				}
				_, err = other.Exec(ctx, `SET LOCAL lock_timeout = '100ms'`)
				if err == nil {
					_, err = other.Exec(ctx, change, "a"+suffix)
				}
				_ = other.Rollback(ctx)
				var pgErr *pgconn.PgError
				if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
					t.Errorf("%s: err = %v, want a lock timeout", change, err)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestAcademicCreates_SlotAndSetActiveDoNotDeadlock(t *testing.T) {
	s := newParentStack(t)
	s.addSchool(t, "a")
	slot := parentCreates()[3]
	for round := range 20 {
		s.exec(t, `DELETE FROM timetable_slots`)
		done := make(chan error, 2)
		go func() {
			status, answer, err := s.send("a", slot.role, slot.path, slot.body("a"))
			if err == nil && status != http.StatusOK && status != http.StatusCreated {
				err = fmt.Errorf("slot: %d %s", status, answer)
			}
			done <- err
		}()
		go func() {
			status, answer, err := s.send("a", slot.role, "/years/"+[]string{"a-year", "a-year2"}[round%2]+"/set-active", nil)
			if err == nil && status != http.StatusOK {
				err = fmt.Errorf("set-active: %d %s", status, answer)
			}
			done <- err
		}()
		for range 2 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
	}
}

// Every ID a create accepts must be in parentCreates, so a new ID field cannot go unchecked unnoticed.
func TestAcademicCreates_EveryIDFieldIsCovered(t *testing.T) {
	inputs := map[string]any{
		"term": service.CreateTermDTO{}, "section": service.CreateSectionDTO{}, "mapping": service.AssignClassSubjectDTO{},
		"slot": service.AssignSlotDTO{}, "lesson plan": service.CreateLessonPlanDTO{}, "material": service.CreateStudyMaterialDTO{},
	}
	idFields := func(input any) []string {
		var fields []string
		for _, field := range reflect.VisibleFields(reflect.TypeOf(input)) {
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if strings.HasSuffix(name, "_id") || strings.HasSuffix(name, "_ids") {
				fields = append(fields, name)
			}
		}
		slices.Sort(fields)
		return fields
	}
	for _, create := range parentCreates() {
		if got, want := idFields(inputs[create.name]), slices.Sorted(maps.Keys(create.ids)); !slices.Equal(got, want) {
			t.Errorf("%s accepts %v, the tests cover %v", create.name, got, want)
		}
	}
	for _, input := range []any{
		service.CreateAcademicYearDTO{}, service.CreateClassDTO{}, service.CreateSubjectDTO{}, service.CreatePeriodDTO{},
		service.UpdatePeriodDTO{}, service.UpdateLessonPlanDTO{}, service.UpdateStudyMaterialDTO{},
	} {
		if got := idFields(input); len(got) != 0 {
			t.Errorf("%T accepts %v, which no test covers", input, got)
		}
	}
}

func TestAcademicCreates_MatchIDsExactly(t *testing.T) {
	s := newParentStack(t)
	s.addSchool(t, "b")
	for _, create := range parentCreates() {
		for field, suffix := range create.ids {
			for name, id := range map[string]string{
				"own in upper case": strings.ToUpper("b" + suffix),
				"percent":           "%",
				"own prefix":        "b-%",
				"underscore":        "b_" + strings.TrimPrefix(suffix, "-"),
				"trailing space":    "b" + suffix + " ",
				"trailing newline":  "b" + suffix + "\n",
			} {
				t.Run(create.name+"/"+field+" "+name, func(t *testing.T) {
					body := create.body("b")
					body[field] = id
					rows, events := s.stored(t)
					status, answer := s.post(t, "b", create.role, create.path, body)
					if status != http.StatusBadRequest || !strings.Contains(answer, `"`+parentMessages[field]+`"`) {
						t.Errorf("answer = %d %s, want 400 %q", status, answer, parentMessages[field])
					}
					if r, e := s.stored(t); r != rows || e != events {
						t.Errorf("stored rows %d -> %d, events %d -> %d, want no change", rows, r, events, e)
					}
				})
			}
		}
	}
}

func TestAcademicCreates_AcceptEveryAgreeingCombination(t *testing.T) {
	s := newParentStack(t)
	s.addSchool(t, "b")
	for _, tt := range []struct {
		create string
		set    map[string]any
	}{
		{"slot", map[string]any{"academic_year_id": "b-year2", "academic_term_id": "b-term2"}},
		{"slot", map[string]any{"class_id": "b-class2", "section_id": "b-section2"}},
		{"slot", map[string]any{"subject_id": "b-subject2"}},
		{"lesson plan", map[string]any{"academic_year_id": "b-year2"}},
		{"lesson plan", map[string]any{"class_id": "b-class2", "section_id": ""}},
		{"material", map[string]any{"class_id": "", "section_id": ""}},
		{"material", map[string]any{"class_id": "", "section_id": "", "lesson_plan_id": "b-plan2"}},
		{"material", map[string]any{"subject_id": "b-subject2", "lesson_plan_id": "b-plan3"}},
		{"material", map[string]any{"class_id": "b-class2", "section_id": "b-section2", "lesson_plan_id": "b-plan2"}},
	} {
		t.Run(fmt.Sprint(tt.create, " ", tt.set), func(t *testing.T) {
			s.exec(t, `DELETE FROM timetable_slots`)
			i := slices.IndexFunc(parentCreates(), func(c parentCreate) bool { return c.name == tt.create })
			create := parentCreates()[i]
			body := create.body("b")
			maps.Copy(body, tt.set)
			rows, events := s.stored(t)
			if status, answer := s.post(t, "b", create.role, create.path, body); status != http.StatusOK && status != http.StatusCreated {
				t.Fatalf("answer = %d %s", status, answer)
			}
			if r, e := s.stored(t); r != rows+1 || e != events+1 {
				t.Errorf("stored rows %d -> %d, events %d -> %d, want one more of each", rows, r, events, e)
			}
		})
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
			_, err := svc.CreateLessonPlan(ctx, "b", service.CreateLessonPlanDTO{AcademicYearID: "b-year", ClassID: "b-class", SubjectID: "b-subject", TeacherID: teacher, Title: "New"})
			return err
		},
		"material": func() error {
			_, err := svc.CreateStudyMaterial(ctx, "b", service.CreateStudyMaterialDTO{SubjectID: "b-subject", TeacherID: teacher, Title: "New", FileURL: "https://example.test/a.pdf"})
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

// A staff answer counts only if it names the staff member asked for.
func TestAcademicCreates_StaffAnswerForAnotherIDIsNotUsed(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := service.NewAcademicService(repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{}, service.WithStaffDirectory(otherStaffDirectory{}))
	_, err := svc.CreateSection(context.Background(), "b", service.CreateSectionDTO{ClassID: "b-class", Name: "New", HeadTeacherID: "b-staff"})
	if !errors.Is(err, domain.ErrStaffNotFound) || len(repo.sections) != 0 {
		t.Errorf("err = %v, sections = %d, want %v and none", err, len(repo.sections), domain.ErrStaffNotFound)
	}
}

// otherStaffDirectory answers every lookup with staff members nobody asked for.
type otherStaffDirectory struct{}

func (otherStaffDirectory) ExistingStaff(context.Context, string, []string) ([]string, error) {
	return []string{"a-staff", "B-STAFF", "b-staff "}, nil
}

func (otherStaffDirectory) StaffByUser(context.Context, string, string) (string, error) {
	return "", nil
}

func TestAcademicYears_OneCalendarChangePerSchool(t *testing.T) {
	s := newParentStack(t)
	ctx := context.Background()
	newYear := map[string]any{"name": "New", "start_date": "2028-09-01T00:00:00Z", "end_date": "2029-08-31T00:00:00Z", "is_current": true}
	for i, change := range []struct {
		name, path string
		body       map[string]any
	}{
		{"set-active", "/years/%s-year/set-active", nil},
		{"create current year", "/years", newYear},
	} {
		t.Run(change.name, func(t *testing.T) {
			school, other := fmt.Sprintf("cal%d", i), fmt.Sprintf("calother%d", i)
			s.addSchool(t, school)
			s.addSchool(t, other)
			path := func(school string) string {
				if strings.Contains(change.path, "%s") {
					return fmt.Sprintf(change.path, school)
				}
				return change.path
			}
			holder, err := s.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = holder.Rollback(ctx) }()
			if _, err := holder.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('academic.calendar:' || $1, 0))`, school); err != nil {
				t.Fatal(err)
			}

			type result struct {
				status int
				answer string
				err    error
			}
			done := make(chan result, 1)
			go func() {
				status, answer, err := s.send(school, "SCHOOL_ADMIN", path(school), change.body)
				done <- result{status, answer, err}
			}()
			deadline := time.Now().Add(8 * time.Second)
			for waiting := false; !waiting; {
				select {
				case got := <-done:
					t.Fatalf("the change did not wait: %d %s %v", got.status, got.answer, got.err)
				case <-time.After(5 * time.Millisecond):
				}
				if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted)`).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				if time.Now().After(deadline) {
					t.Fatal("the change neither answered nor waited")
				}
			}

			probe, err := s.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = probe.Rollback(ctx) }()
			for _, year := range []string{"-year", "-year2"} {
				if _, err := probe.Exec(ctx, `SELECT id FROM academic_years WHERE id = $1 FOR UPDATE NOWAIT`, school+year); err != nil {
					t.Fatalf("the waiting change holds %s: %v", year, err)
				}
			}
			if err := probe.Rollback(ctx); err != nil {
				t.Fatal(err)
			}

			// The holder still has the school's lock: another school's change must not need it.
			otherDone := make(chan result, 1)
			go func() {
				status, answer, err := s.send(other, "SCHOOL_ADMIN", path(other), change.body)
				otherDone <- result{status, answer, err}
			}()
			select {
			case got := <-otherDone:
				if got.err != nil || got.status != http.StatusOK && got.status != http.StatusCreated {
					t.Errorf("another school: %d %s %v", got.status, got.answer, got.err)
				}
			case <-time.After(5 * time.Second):
				t.Error("another school's change waited")
			}

			if err := holder.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			if got := <-done; got.err != nil || got.status != http.StatusOK && got.status != http.StatusCreated {
				t.Errorf("after the lock: %d %s %v", got.status, got.answer, got.err)
			}
		})
	}
}

// Two set-actives of one school, with creates that share its years, must never deadlock.
func TestAcademicYears_ConcurrentSetActiveWithCreates(t *testing.T) {
	const runs, setActives = 3, 120
	s := newParentStack(t)
	for _, creators := range []int{2, 20} {
		for run := range runs {
			t.Run(fmt.Sprintf("%d creates/run %d", creators, run+1), func(t *testing.T) {
				school := fmt.Sprintf("stress%d-%d", creators, run)
				s.addSchool(t, school)
				stop := make(chan struct{})
				var creating, setting sync.WaitGroup
				var left, changed, created, refused, failed atomic.Int64
				left.Store(setActives)
				for w := range creators {
					creating.Go(func() {
						for n := 0; ; n++ {
							select {
							case <-stop:
								return
							default:
							}
							create := parentCreates()[(w+n)%6]
							body := create.body(school)
							if _, ok := body["academic_year_id"]; ok && n%2 == 1 {
								body["academic_year_id"] = school + "-year2"
							}
							if create.name == "section" {
								body["name"] = fmt.Sprintf("S%d-%d", w, n)
							}
							status, answer, err := s.send(school, create.role, create.path, body)
							switch {
							case err == nil && (status == http.StatusOK || status == http.StatusCreated):
								created.Add(1)
							case err == nil && status == http.StatusBadRequest:
								refused.Add(1)
							default:
								failed.Add(1)
								t.Errorf("%s: %d %s %v", create.name, status, answer, err)
							}
						}
					})
				}
				start := time.Now()
				for w := range 2 {
					setting.Go(func() {
						for n := w; left.Add(-1) >= 0; n++ {
							year := []string{"-year", "-year2"}[n%2]
							status, answer, err := s.send(school, "SCHOOL_ADMIN", "/years/"+school+year+"/set-active", nil)
							if err != nil || status != http.StatusOK {
								failed.Add(1)
								t.Errorf("set-active: %d %s %v", status, answer, err)
							}
							changed.Add(1)
						}
					})
				}
				setting.Wait()
				close(stop)
				creating.Wait()
				t.Logf("set-actives %d, creates %d, refused %d, failed %d in %s", changed.Load(), created.Load(), refused.Load(), failed.Load(), time.Since(start).Round(time.Millisecond))
			})
		}
	}
	time.Sleep(1500 * time.Millisecond) // the server publishes its counters with a delay
	var deadlocks int
	if err := s.pool.QueryRow(context.Background(), `SELECT deadlocks FROM pg_stat_database WHERE datname = current_database()`).Scan(&deadlocks); err != nil || deadlocks != 0 {
		t.Errorf("deadlocks = %d (%v), want 0", deadlocks, err)
	}
}
