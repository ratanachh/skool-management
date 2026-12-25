package infrastructure_test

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
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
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

// mockStaffDirectory is a member-service where every staff ID exists unless exists says otherwise.
type mockStaffDirectory struct {
	exists func(schoolID string, staffID string) bool
	err    error
	// teachers says who is an active teacher; nil makes every existing staff member one.
	teachers func(schoolID string, staffID string) bool
	// byUser answers StaffByUser; nil knows no user. byUserErr fails it.
	byUser    func(schoolID string, userID string) string
	byUserErr error
	mu        sync.Mutex
	calls     int
}

func (d *mockStaffDirectory) StaffByUser(_ context.Context, schoolID string, userID string) (string, error) {
	d.mu.Lock()
	d.calls++
	d.mu.Unlock()
	if d.byUserErr != nil {
		return "", d.byUserErr
	}
	if d.byUser == nil {
		return "", nil
	}
	return d.byUser(schoolID, userID), nil
}

func (d *mockStaffDirectory) ActiveTeachers(ctx context.Context, schoolID string, staffIDs []string) ([]string, error) {
	existing, err := d.ExistingStaff(ctx, schoolID, staffIDs)
	if err != nil || d.teachers == nil {
		return existing, err
	}
	var teachers []string
	for _, id := range existing {
		if d.teachers(schoolID, id) {
			teachers = append(teachers, id)
		}
	}
	return teachers, nil
}

func (d *mockStaffDirectory) ExistingStaff(_ context.Context, schoolID string, staffIDs []string) ([]string, error) {
	d.mu.Lock()
	d.calls++
	d.mu.Unlock()
	if d.err != nil {
		return nil, d.err
	}
	var existing []string
	for _, id := range staffIDs {
		if d.exists == nil || d.exists(schoolID, id) {
			existing = append(existing, id)
		}
	}
	return existing, nil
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
		SELECT $1::text || x, $1, $1::text || x, '2026-09-01', '2027-08-31' FROM unnest(ARRAY['-year', '-year2']) x`, school)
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

// put sends body as JSON in a PUT to the academic route path, as role of school.
func (s *parentStack) put(t *testing.T, school string, role string, path string, body map[string]any) (int, string) {
	t.Helper()
	status, answer, err := s.request(http.MethodPut, school, role, path, body)
	if err != nil {
		t.Fatal(err)
	}
	return status, answer
}

func (s *parentStack) send(school string, role string, path string, body map[string]any) (int, string, error) {
	return s.request(http.MethodPost, school, role, path, body)
}

func (s *parentStack) request(method string, school string, role string, path string, body map[string]any) (int, string, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, "", err
	}
	req := httptest.NewRequest(method, "/api/v1/academic"+path, strings.NewReader(string(raw)))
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
	// messages replaces parentMessages for this create's fields that refuse differently.
	messages map[string]string
}

// message is the refusal of field when it names no row of the school.
func (c parentCreate) message(field string) string {
	return cmp.Or(c.messages[field], parentMessages[field])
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

// parentCreates are posted as a school admin, who may name any teacher of the school: a teacher's
// own-name and grant checks come first and are proven in the handler and service tests, while these
// prove the parent checks every caller goes through.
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
			optional: []string{"section_id", "teacher_id"},
			// A mapping names a teacher: a staff ID it cannot find is not an active teacher.
			messages: map[string]string{"teacher_id": "teacher must be an active teacher of the school"}},
		{name: "slot", path: "/timetable/slots", role: "SCHOOL_ADMIN",
			fields: map[string]any{"day_of_week": "MONDAY", "room_number": "R1"},
			ids: map[string]string{"academic_year_id": "-year", "academic_term_id": "-term", "class_id": "-class", "section_id": "-section",
				"subject_id": "-subject", "teacher_id": "-staff", "period_id": "-period"},
			optional: []string{"academic_term_id", "section_id", "teacher_id"}},
		{name: "lesson plan", path: "/lesson-plans", role: "SCHOOL_ADMIN",
			fields: map[string]any{"title": "New"},
			ids: map[string]string{"academic_year_id": "-year", "class_id": "-class", "section_id": "-section",
				"subject_id": "-subject", "teacher_id": "-staff"},
			optional: []string{"section_id"}},
		{name: "material", path: "/materials", role: "SCHOOL_ADMIN",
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
				unknown := refuse(t, with("00000000-0000-4000-8000-000000000000"), create.message(field))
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
					if got := refuse(t, with(id), create.message(field)); got != unknown {
						t.Errorf("%s id: %s, want the unknown id's %s", name, got, unknown)
					}
				}
			})
			if strings.HasSuffix(field, "teacher_id") {
				t.Run(create.name+"/"+field+" by user id", func(t *testing.T) {
					body := create.body("b")
					body[field], body["name"] = "b-user", "By user id"
					if field == "teacher_id" {
						refuse(t, body, create.message(field))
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
					refuse(t, foreign, create.message(field))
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
				refuse(t, body, create.message(field))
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
			if create.name == "term" { // after the term the subtest above stored
				body["start_date"], body["end_date"] = "2027-04-01T00:00:00Z", "2027-06-30T00:00:00Z"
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
			if field == "subject_id" {
				// A used subject cannot be deleted (RESTRICT, M-arch); it is archived instead. The
				// create waits for the archive and then refuses the subject: archive first, create 400.
				delete(changes, "deleted")
				changes["archived"] = `UPDATE subjects SET archived_at = NOW() WHERE id = $1`
				messages["archived"] = "subject is archived"
			}
			if moved, ok := parentMoves[field]; ok {
				changes["moved to another parent"], messages["moved to another parent"] = moved.change, moved.message
			}
			for how, change := range changes {
				message := cmp.Or(messages[how], create.message(field))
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
			// The slot a booking replaces is no parent: TestAssignSlot_ReplacingKeepsTheOldLessonOnFailure
			// proves it must be the school's own.
			if name == "replaces_slot_id" {
				continue
			}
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
					if status != http.StatusBadRequest || !strings.Contains(answer, `"`+create.message(field)+`"`) {
						t.Errorf("answer = %d %s, want 400 %q", status, answer, create.message(field))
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

// addTeaching stores, for a school added with addSchool, what a teacher is given: a current year, a
// mapping, a head-teacher section, a Monday slot in room R1, and a study material, all for the
// school's "-staff" teacher. Every school uses room R1, so a room clash across schools would show.
func (s *parentStack) addTeaching(t *testing.T, school string) {
	t.Helper()
	s.exec(t, `UPDATE academic_years SET is_current = TRUE WHERE id = $1::text || '-year'`, school)
	s.exec(t, `UPDATE sections SET head_teacher_id = $1::text || '-staff' WHERE id = $1::text || '-section'`, school)
	s.exec(t, `INSERT INTO class_subject_mappings (id, school_id, class_id, section_id, subject_id, teacher_id)
		VALUES ($1::text || '-mapping', $1, $1::text || '-class', $1::text || '-section', $1::text || '-subject', $1::text || '-staff')`, school)
	s.exec(t, `INSERT INTO timetable_slots (id, school_id, academic_year_id, class_id, section_id, subject_id, teacher_id, period_id, day_of_week, room_number)
		VALUES ($1::text || '-slot', $1, $1::text || '-year', $1::text || '-class', $1::text || '-section', $1::text || '-subject',
			$1::text || '-staff', $1::text || '-period', 'MONDAY', 'R1')`, school)
	s.exec(t, `INSERT INTO study_materials (id, school_id, teacher_id, class_id, subject_id, title, file_url)
		VALUES ($1::text || '-material', $1, $1::text || '-staff', $1::text || '-class', $1::text || '-subject', 'Material', 'https://example.test/m')`, school)
}

// twoSchools is a stack holding schools "a" and "b", each with every parent and teaching row.
func twoSchools(t *testing.T) *parentStack {
	t.Helper()
	s := newParentStack(t)
	for _, school := range []string{"a", "b"} {
		s.addSchool(t, school)
		s.addTeaching(t, school)
	}
	return s
}

// assertOnlySchool fails unless every ID is one of school's ("<school>-...").
func assertOnlySchool(t *testing.T, what string, school string, ids []string) {
	t.Helper()
	if len(ids) == 0 {
		t.Errorf("%s: none listed, want school %s's", what, school)
	}
	for _, id := range ids {
		if !strings.HasPrefix(id, school+"-") {
			t.Errorf("%s: %s listed for school %s", what, id, school)
		}
	}
}

// count returns the number of rows a query counts.
func (s *parentStack) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := s.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

// Migration 000005 upper-cases the days already stored, and adds the unique rules for a teacher,
// room or class booked twice in one period and day, and for a year name used twice in a school.
// Its down migration removes them again.
func TestTimetableAndYearUniqueRulesMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, academicMigrations.MigrationFiles)
	defer cleanup()
	source, err := iofs.New(academicMigrations.MigrationFiles, ".")
	if err != nil {
		t.Fatal(err)
	}
	m, err := migrate.NewWithSourceInstance("iofs", source, pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.Close() }()
	exec := func(t *testing.T, sql string) error {
		t.Helper()
		_, err := pool.Exec(ctx, sql)
		return err
	}
	if err := m.Migrate(4); err != nil {
		t.Fatalf("down to 4: %v", err)
	}
	if err := exec(t, `
		INSERT INTO academic_years (id, school_id, name, start_date, end_date) VALUES ('y1', 's', 'Year', '2026-09-01', '2027-08-31');
		INSERT INTO classes (id, school_id, name, code, grade_level) VALUES ('c1', 's', 'C1', 'C1', 1), ('c2', 's', 'C2', 'C2', 1);
		INSERT INTO subjects (id, school_id, code, name) VALUES ('sub', 's', 'SUB', 'Sub');
		INSERT INTO timetable_periods (id, school_id, name, period_number, start_time, end_time, day_of_week)
			VALUES ('p1', 's', 'P1', 1, '08:00', '08:50', 'monday');
		INSERT INTO timetable_slots (id, school_id, academic_year_id, class_id, subject_id, teacher_id, period_id, day_of_week, room_number)
			VALUES ('old', 's', 'y1', 'c1', 'sub', 't1', 'p1', 'monday', 'R1');`); err != nil {
		t.Fatal(err)
	}
	if err := m.Up(); err != nil {
		t.Fatalf("up: %v", err)
	}
	var periodDay, slotDay string
	if err := pool.QueryRow(ctx, `SELECT p.day_of_week, s.day_of_week FROM timetable_periods p, timetable_slots s
		WHERE p.id = 'p1' AND s.id = 'old'`).Scan(&periodDay, &slotDay); err != nil {
		t.Fatal(err)
	}
	if periodDay != "MONDAY" || slotDay != "MONDAY" {
		t.Errorf("days after up = %q, %q, want MONDAY", periodDay, slotDay)
	}

	slot := func(id string, class string, teacher string, room string) string {
		return fmt.Sprintf(`INSERT INTO timetable_slots (id, school_id, academic_year_id, class_id, subject_id, teacher_id, period_id, day_of_week, room_number)
			VALUES ('%s', 's', 'y1', '%s', 'sub', NULLIF('%s', ''), 'p1', 'MONDAY', NULLIF('%s', ''))`, id, class, teacher, room)
	}
	duplicates := []struct {
		name, sql, constraint string
	}{
		{"the same teacher", slot("dup-teacher", "c2", "t1", ""), "uq_timetable_slots_teacher"},
		{"the same room", slot("dup-room", "c2", "", "R1"), "uq_timetable_slots_room"},
		{"the same class", slot("dup-class", "c1", "t2", "R2"), "uq_timetable_slots_class"},
		{"the same year name, in other case and spacing", `INSERT INTO academic_years (id, school_id, name, start_date, end_date)
			VALUES ('y2', 's', ' YEAR ', '2027-09-01', '2028-08-31')`, "uq_academic_years_school_name"},
	}
	for _, d := range duplicates {
		t.Run("up refuses "+d.name, func(t *testing.T) {
			var pgErr *pgconn.PgError
			if err := exec(t, d.sql); !errors.As(err, &pgErr) || pgErr.Code != "23505" || pgErr.ConstraintName != d.constraint {
				t.Errorf("insert = %v, want a unique violation of %s", err, d.constraint)
			}
		})
	}
	t.Run("up keeps slots without a teacher or room apart", func(t *testing.T) {
		if err := exec(t, slot("free", "c2", "", "")); err != nil {
			t.Errorf("a second class with no teacher or room: %v", err)
		}
		if err := exec(t, `INSERT INTO academic_years (id, school_id, name, start_date, end_date)
			VALUES ('y-other', 'other-school', 'Year', '2026-09-01', '2027-08-31')`); err != nil {
			t.Errorf("the same year name in another school: %v", err)
		}
	})

	if err := m.Migrate(4); err != nil {
		t.Fatalf("down to 4: %v", err)
	}
	for _, d := range duplicates {
		t.Run("down allows "+d.name+" again", func(t *testing.T) {
			if err := exec(t, d.sql); err != nil {
				t.Errorf("insert after down = %v, want nil", err)
			}
		})
	}
}

// migrator is the migration runner a service starts with, on the stack's database.
func (s *parentStack) migrator(t *testing.T) *migrate.Migrate {
	t.Helper()
	source, err := iofs.New(academicMigrations.MigrationFiles, ".")
	if err != nil {
		t.Fatal(err)
	}
	m, err := migrate.NewWithSourceInstance("iofs", source, s.pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = m.Close() })
	return m
}

// text returns the one text value a query selects ("" for NULL).
func (s *parentStack) text(t *testing.T, sql string, args ...any) string {
	t.Helper()
	var got *string
	if err := s.pool.QueryRow(context.Background(), sql, args...).Scan(&got); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	if got == nil {
		return ""
	}
	return *got
}

// calendarState lists every year and term with its flag and both stamps, to show what a step changed.
func (s *parentStack) calendarState(t *testing.T) string {
	t.Helper()
	return s.text(t, `SELECT string_agg(k || ':' || id || ':' || is_current || ':' || created_at || ':' || updated_at, ',' ORDER BY k, id)
		FROM (SELECT 'y' k, id, is_current, created_at, updated_at FROM academic_years
		      UNION ALL SELECT 't', id, is_current, created_at, updated_at FROM academic_terms) r`)
}

// Migration 000006 (M1) leaves at most one current year per school and one current term per year.
// The survivors are the school's last choices: the year set active or created as current last (by
// updated_at, never created_at), and the term created as current last (by created_at, never
// updated_at). It stamps nothing and keeps every cleared ID. Up, down, up; a failure part-way leaves
// every flag as it was and the version dirty, which Force clears.
func TestOneCurrentYearAndTermMigration(t *testing.T) {
	s := newParentStack(t)
	ctx := context.Background()
	m := s.migrator(t)
	if err := m.Migrate(5); err != nil {
		t.Fatalf("down to 5: %v", err)
	}
	ok := func(status int, answer string) {
		t.Helper()
		if status != http.StatusOK && status != http.StatusCreated {
			t.Fatalf("%d %s", status, answer)
		}
	}
	for _, school := range []string{"a", "b", "c", "d", "e"} {
		s.addSchool(t, school)
	}
	// a: year chosen by set-active; the other forced current with a later created_at. Two terms
	// created as current in one year, the older forced back with a later updated_at.
	ok(s.post(t, "a", "SCHOOL_ADMIN", "/years/a-year/set-active", nil))
	s.exec(t, `UPDATE academic_years SET is_current = TRUE, created_at = NOW() + interval '1 day' WHERE id = 'a-year2'`)
	for _, term := range []struct{ name, start, end string }{{"A-T1", "2027-01-01", "2027-03-31"}, {"A-T2", "2027-04-01", "2027-06-30"}} {
		ok(s.post(t, "a", "SCHOOL_ADMIN", "/terms", map[string]any{"academic_year_id": "a-year", "name": term.name,
			"start_date": term.start + "T00:00:00Z", "end_date": term.end + "T00:00:00Z", "is_current": true}))
	}
	s.exec(t, `UPDATE academic_terms SET is_current = TRUE, updated_at = NOW() + interval '1 day' WHERE name = 'A-T1'`)
	s.exec(t, `UPDATE academic_terms SET is_current = TRUE WHERE id = 'a-term2'`) // another year: kept
	// b: one current year and term. c: none. d: a year created as current, the older forced back.
	ok(s.post(t, "b", "SCHOOL_ADMIN", "/years/b-year/set-active", nil))
	s.exec(t, `UPDATE academic_terms SET is_current = TRUE WHERE id = 'b-term'`)
	ok(s.post(t, "d", "SCHOOL_ADMIN", "/years", map[string]any{"name": "D-New", "start_date": "2027-09-01T00:00:00Z",
		"end_date": "2028-08-31T00:00:00Z", "is_current": true}))
	s.exec(t, `UPDATE academic_years SET is_current = TRUE WHERE id = 'd-year'`)
	// e: two current years; the demo seed adds nothing to a school that has years, and fails nothing.
	s.exec(t, `UPDATE academic_years SET is_current = TRUE, updated_at = '2026-05-01' WHERE id = 'e-year'`)
	s.exec(t, `UPDATE academic_years SET is_current = TRUE, updated_at = '2026-04-01' WHERE id = 'e-year2'`)
	seeder := service.NewAcademicService(s.repo, s.repo, outbox.NewStore(), service.WithStaffDirectory(&mockStaffDirectory{}))
	if err := seeder.SyncInitialAcademicStructures(ctx, "e"); err != nil {
		t.Fatalf("seed on two current years: %v", err)
	}
	if n := s.count(t, `SELECT count(*) FROM academic_years WHERE school_id = 'e'`); n != 2 {
		t.Fatalf("the seed left %d years in a school that had 2", n)
	}

	dNew := s.text(t, `SELECT id FROM academic_years WHERE name = 'D-New'`)
	aT1 := s.text(t, `SELECT id FROM academic_terms WHERE name = 'A-T1'`)
	aT2 := s.text(t, `SELECT id FROM academic_terms WHERE name = 'A-T2'`)
	stamps := func() string {
		return s.text(t, `SELECT string_agg(id || ':' || created_at || ':' || updated_at, ',' ORDER BY id)
			FROM (SELECT id, created_at, updated_at FROM academic_years UNION ALL SELECT id, created_at, updated_at FROM academic_terms) r`)
	}
	stampsBefore := stamps()
	currents := func() string {
		return s.text(t, `SELECT (SELECT string_agg(school_id || '=' || id, ',' ORDER BY school_id) FROM academic_years WHERE is_current)
			|| ' / ' || (SELECT string_agg(academic_year_id || '=' || id, ',' ORDER BY academic_year_id) FROM academic_terms WHERE is_current)`)
	}
	cleared := func() string {
		return s.text(t, `SELECT string_agg(row_kind || ':' || school_id || ':' || row_id || '>' || kept_id, ',' ORDER BY row_kind DESC, school_id, row_id)
			FROM academic_current_flags_cleared`)
	}
	wantCurrents := fmt.Sprintf("a=a-year,b=b-year,d=%s,e=e-year / a-year=%s,a-year2=a-term2,b-year=b-term", dNew, aT2)
	wantCleared := fmt.Sprintf("year:a:a-year2>a-year,year:d:d-year>%s,year:e:e-year2>e-year,term:a:%s>%s", dNew, aT1, aT2)
	indexes := func() int {
		return s.count(t, `SELECT count(*) FROM pg_indexes WHERE indexname IN ('uq_academic_years_one_current', 'uq_academic_terms_one_current')`)
	}

	if err := m.Migrate(6); err != nil {
		t.Fatalf("up to 6: %v", err)
	}
	t.Run("up keeps each school's last choice, stamps nothing and keeps the cleared IDs", func(t *testing.T) {
		if got := currents(); got != wantCurrents {
			t.Errorf("current after up:\n got %s\nwant %s", got, wantCurrents)
		}
		if got := cleared(); got != wantCleared {
			t.Errorf("cleared IDs kept:\n got %s\nwant %s", got, wantCleared)
		}
		if got := stamps(); got != stampsBefore {
			t.Error("the migration changed a created_at or updated_at")
		}
		if n := indexes(); n != 2 {
			t.Errorf("%d one-current indexes, want 2", n)
		}
	})

	t.Run("the database refuses a second current year or term", func(t *testing.T) {
		for _, tt := range []struct{ name, sql, index string }{
			{"second current year", `UPDATE academic_years SET is_current = TRUE WHERE id = 'b-year2'`, "uq_academic_years_one_current"},
			{"second current term of a year", `UPDATE academic_terms SET is_current = TRUE WHERE id = '` + aT1 + `'`, "uq_academic_terms_one_current"},
		} {
			_, err := s.pool.Exec(ctx, tt.sql)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "23505" || pgErr.ConstraintName != tt.index {
				t.Errorf("%s: %v, want a unique violation of %s", tt.name, err, tt.index)
			}
		}
		// Another school's current year, and another year's current term, are allowed.
		s.exec(t, `UPDATE academic_years SET is_current = TRUE WHERE id = 'c-year'`)
		s.exec(t, `UPDATE academic_terms SET is_current = TRUE WHERE id = 'c-term'`)
		s.exec(t, `UPDATE academic_years SET is_current = FALSE WHERE id = 'c-year'`)
		s.exec(t, `UPDATE academic_terms SET is_current = FALSE WHERE id = 'c-term'`)
	})

	afterUp := s.calendarState(t)
	if err := m.Steps(-1); err != nil {
		t.Fatalf("down: %v", err)
	}
	t.Run("down drops the rule, restores no flag and keeps the cleared IDs", func(t *testing.T) {
		if n := indexes(); n != 0 {
			t.Errorf("%d one-current indexes after down, want 0", n)
		}
		if got := s.calendarState(t); got != afterUp {
			t.Error("down changed a year or term")
		}
		if got := cleared(); got != wantCleared {
			t.Errorf("cleared IDs after down:\n got %s\nwant %s", got, wantCleared)
		}
	})

	if err := m.Migrate(6); err != nil {
		t.Fatalf("up again to 6: %v", err)
	}
	t.Run("up again finds nothing to clear", func(t *testing.T) {
		if got := cleared(); got != wantCleared {
			t.Errorf("cleared IDs after up again:\n got %s\nwant %s", got, wantCleared)
		}
		if got := currents(); got != wantCurrents {
			t.Errorf("current after up again: %s", got)
		}
		if n := indexes(); n != 2 {
			t.Errorf("%d one-current indexes, want 2", n)
		}
	})

	t.Run("a failed up changes no flag and leaves the version dirty until forced back", func(t *testing.T) {
		if err := m.Migrate(5); err != nil {
			t.Fatalf("down to 5: %v", err)
		}
		s.exec(t, `UPDATE academic_years SET is_current = TRUE WHERE id = 'c-year' OR id = 'c-year2'`)
		s.exec(t, `UPDATE academic_terms SET is_current = TRUE WHERE id = '`+aT1+`'`)
		s.exec(t, `CREATE TABLE uq_academic_terms_one_current (blocker INT)`) // the second index cannot be made
		before, clearedBefore := s.calendarState(t), cleared()

		if err := m.Up(); err == nil {
			t.Fatal("up succeeded with the second index blocked")
		}
		if got := s.calendarState(t); got != before {
			t.Error("the failed up changed a year or term")
		}
		if got := cleared(); got != clearedBefore {
			t.Errorf("the failed up kept cleared IDs: %s", got)
		}
		if n := indexes(); n != 0 {
			t.Errorf("%d one-current indexes after the failed up, want 0", n)
		}
		version, dirty, err := m.Version()
		if err != nil || version != 6 || !dirty {
			t.Fatalf("version = %d dirty = %v (%v), want 6 dirty", version, dirty, err)
		}

		// The runbook: remove the cause, force the last clean version, run up again.
		s.exec(t, `DROP TABLE uq_academic_terms_one_current`)
		if err := m.Force(5); err != nil {
			t.Fatal(err)
		}
		if err := m.Up(); err != nil {
			t.Fatalf("up after force: %v", err)
		}
		if n := s.count(t, `SELECT count(*) FROM academic_years WHERE school_id = 'c' AND is_current`); n != 1 {
			t.Errorf("school c has %d current years, want 1", n)
		}
		if n := s.count(t, `SELECT count(*) FROM academic_terms WHERE academic_year_id = 'a-year' AND is_current`); n != 1 {
			t.Errorf("a-year has %d current terms, want 1", n)
		}
	})
}

// Writers that skip the calendar lock and the clear (direct SQL, or the repository outside the
// service) still cannot leave two current years in a school or two current terms in a year: one
// wins and every other is refused with an application error.
func TestOneCurrentRule_ConcurrentWritersWithoutTheLock(t *testing.T) {
	const rounds, writers = 10, 6
	s := newParentStack(t)
	s.addSchool(t, "a")
	ctx := context.Background()
	for round := range rounds {
		s.exec(t, `UPDATE academic_years SET is_current = FALSE WHERE school_id = 'a'`)
		s.exec(t, `UPDATE academic_terms SET is_current = FALSE WHERE school_id = 'a'`)
		var wg sync.WaitGroup
		var mu sync.Mutex
		results := map[string]int{}
		record := func(kind string, err error) {
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				results[kind+" ok"]++
			case errors.Is(err, domain.ErrCurrentCalendarConflict):
				results[kind+" refused"]++
			default:
				var pgErr *pgconn.PgError
				if errors.As(err, &pgErr) && pgErr.Code == "23505" {
					results[kind+" refused"]++
					return
				}
				t.Errorf("%s: %v", kind, err)
			}
		}
		for i := range writers {
			wg.Go(func() {
				now := time.Now()
				record("year", s.repo.CreateAcademicYear(ctx, &domain.AcademicYear{ID: fmt.Sprintf("y-%d-%d", round, i), SchoolID: "a",
					Name: fmt.Sprintf("Y%d-%d", round, i), StartDate: now, EndDate: now.AddDate(1, 0, 0), IsCurrent: true, CreatedAt: now, UpdatedAt: now}))
			})
			wg.Go(func() {
				now := time.Now()
				record("term", s.repo.CreateAcademicTerm(ctx, &domain.AcademicTerm{ID: fmt.Sprintf("t-%d-%d", round, i), SchoolID: "a",
					AcademicYearID: "a-year", Name: "T", StartDate: now, EndDate: now.AddDate(0, 1, 0), IsCurrent: true, CreatedAt: now, UpdatedAt: now}))
			})
			wg.Go(func() {
				_, err := s.pool.Exec(ctx, `UPDATE academic_years SET is_current = TRUE WHERE id = $1`, []string{"a-year", "a-year2"}[i%2])
				record("sql", err)
			})
		}
		wg.Wait()
		if n := s.count(t, `SELECT count(*) FROM academic_years WHERE school_id = 'a' AND is_current`); n != 1 {
			t.Fatalf("round %d: %d current years, want 1 (%v)", round, n, results)
		}
		if n := s.count(t, `SELECT count(*) FROM academic_terms WHERE academic_year_id = 'a-year' AND is_current`); n != 1 {
			t.Fatalf("round %d: %d current terms in the year, want 1 (%v)", round, n, results)
		}
		if results["term ok"] != 1 || results["term refused"] != writers-1 {
			t.Errorf("round %d: terms %v, want one created and the rest refused", round, results)
		}
	}
}

// Migration 000007 (M-km) adds subjects.name_km: existing subjects read "" and keep working. Down drops
// the column and every Khmer name with it, and keeps every subject; up again adds it back empty.
func TestSubjectNameKmMigration(t *testing.T) {
	s := newParentStack(t)
	ctx := context.Background()
	m := s.migrator(t)
	column := func() int {
		return s.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'subjects' AND column_name = 'name_km'`)
	}
	if err := m.Migrate(6); err != nil {
		t.Fatalf("down to 6: %v", err)
	}
	if n := column(); n != 0 {
		t.Fatalf("name_km exists at version 6")
	}
	s.addSchool(t, "a")
	subjects := `SELECT id, school_id, code, name, type, credit_hours, weekly_periods, pass_marks, max_marks, description, created_at, updated_at FROM subjects`
	before := s.rowText(t, subjects)

	if err := m.Up(); err != nil {
		t.Fatalf("up: %v", err)
	}
	t.Run("up gives existing subjects an empty Khmer name and changes nothing else", func(t *testing.T) {
		if got := s.rowText(t, subjects); got != before {
			t.Errorf("up changed a subject:\nbefore %s\nafter  %s", before, got)
		}
		subject, err := s.repo.GetSubject(ctx, "a", "a-subject")
		if err != nil || subject.NameKm != "" || subject.Name != "-subject" {
			t.Fatalf("existing subject after up = %+v, %v; want name_km empty", subject, err)
		}
		if err := s.repo.UpdateSubjectNames(ctx, "a", "a-subject", "a-subject", "-subject", "គណិតវិទ្យា"); err != nil {
			t.Fatal(err)
		}
		_, err = s.pool.Exec(ctx, `UPDATE subjects SET name_km = repeat('ក', 101) WHERE id = 'a-subject2'`)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "22001" {
			t.Errorf("a 101-character Khmer name = %v, want the column to refuse it (22001)", err)
		}
	})

	if err := m.Migrate(6); err != nil {
		t.Fatalf("down: %v", err)
	}
	t.Run("down drops the column and keeps every subject", func(t *testing.T) {
		if n := column(); n != 0 {
			t.Error("name_km still exists after down")
		}
		if got := s.rowText(t, subjects); !strings.Contains(got, "a-subject") || s.count(t, `SELECT count(*) FROM subjects`) != 2 {
			t.Errorf("subjects after down: %s", got)
		}
	})

	if err := m.Up(); err != nil {
		t.Fatalf("up again: %v", err)
	}
	t.Run("up again adds the column back empty", func(t *testing.T) {
		if n := s.count(t, `SELECT count(*) FROM subjects WHERE name_km = ''`); n != 2 {
			t.Errorf("%d subjects with an empty Khmer name after up again, want 2", n)
		}
		if _, err := s.repo.GetSubject(ctx, "a", "a-subject"); err != nil {
			t.Errorf("read after up again: %v", err)
		}
	})
}

// waitUntilBlocked returns nil once some statement waits for a lock, and an error if done answers
// first (a request that answers before it waits did not see the lock) or nothing waits in time. It
// does not stop the test, so a caller inside a transaction can return the error and roll back.
func (s *parentStack) waitUntilBlocked(done <-chan struct{}) error {
	deadline := time.Now().Add(8 * time.Second)
	for {
		select {
		case <-done:
			return errors.New("the request answered without waiting for the lock")
		case <-time.After(5 * time.Millisecond):
		}
		var waiting bool
		if err := s.pool.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted)`).Scan(&waiting); err != nil {
			return err
		}
		if waiting {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("the request neither answered nor waited")
		}
	}
}

// subjectCreates are the creates that make a new use of a subject.
func subjectCreates() []parentCreate {
	var creates []parentCreate
	for _, create := range parentCreates() {
		if _, ok := create.ids["subject_id"]; ok {
			creates = append(creates, create)
		}
	}
	return creates
}

// A new class mapping, timetable slot, lesson plan or study material naming an archived subject is
// refused with 400 "subject is archived", writes nothing and publishes nothing; after a restore the same
// create succeeds.
func TestAcademicCreates_RefuseArchivedSubject(t *testing.T) {
	s := newParentStack(t)
	s.addSchool(t, "a")
	creates := subjectCreates()
	if len(creates) != 4 {
		t.Fatalf("%d creates name a subject, want 4 (mapping, slot, lesson plan, material)", len(creates))
	}
	if status, answer := s.post(t, "a", "SCHOOL_ADMIN", "/subjects/a-subject/archive", nil); status != http.StatusOK {
		t.Fatalf("archive = %d %s", status, answer)
	}
	for _, create := range creates {
		t.Run(create.name, func(t *testing.T) {
			rows, events := s.stored(t)
			status, answer := s.post(t, "a", create.role, create.path, create.body("a"))
			if status != http.StatusBadRequest || !strings.Contains(answer, `"subject is archived"`) {
				t.Errorf("create = %d %s, want 400 \"subject is archived\"", status, answer)
			}
			if r, e := s.stored(t); r != rows || e != events {
				t.Errorf("rows %d -> %d, events %d -> %d; want nothing written", rows, r, events, e)
			}
		})
	}
	if status, answer := s.post(t, "a", "SCHOOL_ADMIN", "/subjects/a-subject/restore", nil); status != http.StatusOK {
		t.Fatalf("restore = %d %s", status, answer)
	}
	for _, create := range creates {
		if status, answer := s.post(t, "a", create.role, create.path, create.body("a")); status != http.StatusCreated {
			t.Errorf("%s after restore = %d %s, want 201", create.name, status, answer)
		}
	}
}

// An archive and a new use of the subject serialise on the subject row (LockParents FOR SHARE against
// the archive's UPDATE). Create first: the archive waits, the use is stored, then the archive succeeds.
// Archive first: each kind of create waits, then is refused and writes nothing.
func TestSubjectArchive_SerialisesWithNewUse(t *testing.T) {
	s := newParentStack(t)
	s.addSchool(t, "a")
	ctx := context.Background()

	t.Run("create first: the use is stored, then the archive succeeds", func(t *testing.T) {
		var status int
		var answer string
		done := make(chan struct{})
		err := s.repo.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, _ pgx.Tx) error {
			if err := txRepo.LockParents(ctx, "a", domain.ParentRefs{ClassID: "a-class", SubjectID: "a-subject"}); err != nil {
				return err
			}
			go func() {
				defer close(done)
				status, answer, _ = s.send("a", "SCHOOL_ADMIN", "/subjects/a-subject/archive", nil)
			}()
			if err := s.waitUntilBlocked(done); err != nil {
				return err
			}
			return txRepo.CreateClassSubjectMapping(ctx, &domain.ClassSubjectMapping{ID: "race-mapping", SchoolID: "a", ClassID: "a-class",
				SubjectID: "a-subject", CreatedAt: time.Now(), UpdatedAt: time.Now()})
		})
		<-done
		if err != nil {
			t.Fatal(err)
		}
		if status != http.StatusOK || !strings.Contains(answer, `"archived_at":"`) {
			t.Errorf("archive = %d %s, want 200 with archived_at", status, answer)
		}
		if n := s.count(t, `SELECT count(*) FROM class_subject_mappings WHERE id = 'race-mapping' AND subject_id = 'a-subject'`); n != 1 {
			t.Error("the create that locked first was not stored")
		}
	})

	for _, create := range subjectCreates() {
		t.Run("archive first: "+create.name+" waits and is refused", func(t *testing.T) {
			s.exec(t, `UPDATE subjects SET archived_at = NULL WHERE id = 'a-subject'`)
			rows, events := s.stored(t)
			var status int
			var answer string
			done := make(chan struct{})
			err := s.repo.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, _ pgx.Tx) error {
				if changed, err := txRepo.SetSubjectArchived(ctx, "a", "a-subject", true); err != nil || !changed {
					return fmt.Errorf("archive: changed %v, %w", changed, err)
				}
				go func() {
					defer close(done)
					status, answer, _ = s.send("a", create.role, create.path, create.body("a"))
				}()
				return s.waitUntilBlocked(done)
			})
			<-done
			if err != nil {
				t.Fatal(err)
			}
			if status != http.StatusBadRequest || !strings.Contains(answer, `"subject is archived"`) {
				t.Errorf("create = %d %s, want 400 \"subject is archived\"", status, answer)
			}
			if r, e := s.stored(t); r != rows || e != events {
				t.Errorf("rows %d -> %d, events %d -> %d; want nothing written", rows, r, events, e)
			}
		})
	}
}

// Migration 000008 (M-arch) adds subjects.archived_at and makes the four subject keys refuse a delete
// of a used subject (RESTRICT) instead of deleting its uses (CASCADE). Down restores CASCADE and drops
// the column; up again restores both. No subject or use changes on the way.
func TestSubjectArchiveMigration(t *testing.T) {
	s := newParentStack(t)
	ctx := context.Background()
	m := s.migrator(t)
	column := func() int {
		return s.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'subjects' AND column_name = 'archived_at'`)
	}
	// Each key to subjects as table:name:delete rule (c cascade, r restrict).
	keys := func(rule string) string {
		var parts []string
		for _, table := range []string{"class_subject_mappings", "lesson_plans", "study_materials", "timetable_slots"} {
			parts = append(parts, "("+table+":"+table+"_subject_id_fkey:"+rule+")")
		}
		return strings.Join(parts, "\n")
	}
	storedKeys := func() string {
		return s.rowText(t, `SELECT conrelid::regclass::text || ':' || conname || ':' || confdeltype::text AS k FROM pg_constraint
			WHERE contype = 'f' AND confrelid = 'subjects'::regclass`)
	}
	if err := m.Migrate(7); err != nil {
		t.Fatalf("down to 7: %v", err)
	}
	if column() != 0 || storedKeys() != keys("c") {
		t.Fatalf("at version 7: archived_at columns %d, keys\n%s", column(), storedKeys())
	}
	s.addSchool(t, "a")
	s.addTeaching(t, "a")
	subjects := `SELECT id, school_id, code, name, name_km, type, credit_hours, weekly_periods, pass_marks, max_marks, description, created_at, updated_at FROM subjects`
	uses := `SELECT (SELECT count(*) FROM class_subject_mappings) + (SELECT count(*) FROM timetable_slots)
		+ (SELECT count(*) FROM lesson_plans) + (SELECT count(*) FROM study_materials)`
	before, usesBefore := s.rowText(t, subjects), s.count(t, uses)

	if err := m.Up(); err != nil {
		t.Fatalf("up: %v", err)
	}
	t.Run("up adds archived_at empty, changes no subject and restricts the four keys", func(t *testing.T) {
		if column() != 1 || s.count(t, `SELECT count(*) FROM subjects WHERE archived_at IS NOT NULL`) != 0 {
			t.Error("archived_at missing or set after up")
		}
		if got := s.rowText(t, subjects); got != before {
			t.Errorf("up changed a subject:\nbefore %s\nafter  %s", before, got)
		}
		if got := storedKeys(); got != keys("r") {
			t.Errorf("keys after up:\n%s\nwant\n%s", got, keys("r"))
		}
	})
	t.Run("a raw delete of a used subject fails with 23503 and an unused one goes", func(t *testing.T) {
		_, err := s.pool.Exec(ctx, `DELETE FROM subjects WHERE id = 'a-subject'`)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23503" {
			t.Errorf("delete of a used subject = %v, want a foreign key violation (23503)", err)
		}
		for _, table := range []string{"class_subject_mappings", "timetable_slots", "lesson_plans", "study_materials"} {
			other, err := s.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			// Only this table still points to the subject: its key alone must refuse the delete.
			for _, clear := range []string{"class_subject_mappings", "timetable_slots", "lesson_plans", "study_materials"} {
				if clear != table {
					if _, err := other.Exec(ctx, `DELETE FROM `+clear+` WHERE subject_id = 'a-subject'`); err != nil {
						t.Fatal(err)
					}
				}
			}
			_, err = other.Exec(ctx, `DELETE FROM subjects WHERE id = 'a-subject'`)
			_ = other.Rollback(ctx)
			if !errors.As(err, &pgErr) || pgErr.Code != "23503" || pgErr.TableName != table {
				t.Errorf("delete with only %s using the subject = %v, want 23503 on %s", table, err, table)
			}
		}
		s.exec(t, `INSERT INTO subjects (id, school_id, code, name) VALUES ('a-unused', 'a', 'UNUSED', 'Unused')`)
		s.exec(t, `DELETE FROM subjects WHERE id = 'a-unused'`)
		if n := s.count(t, uses); n != usesBefore {
			t.Errorf("uses = %d after the refused deletes, want %d", n, usesBefore)
		}
	})

	s.exec(t, `UPDATE subjects SET archived_at = NOW() WHERE id = 'a-subject2'`)
	if err := m.Migrate(7); err != nil {
		t.Fatalf("down: %v", err)
	}
	t.Run("down drops archived_at, restores CASCADE and keeps every subject", func(t *testing.T) {
		if column() != 0 {
			t.Error("archived_at still exists after down")
		}
		if got := storedKeys(); got != keys("c") {
			t.Errorf("keys after down:\n%s\nwant\n%s", got, keys("c"))
		}
		if got := s.rowText(t, subjects); got != before {
			t.Errorf("down changed a subject:\nbefore %s\nafter  %s", before, got)
		}
	})

	if err := m.Up(); err != nil {
		t.Fatalf("up again: %v", err)
	}
	t.Run("up again restricts the keys and every subject is active", func(t *testing.T) {
		if got := storedKeys(); got != keys("r") {
			t.Errorf("keys after up again:\n%s", got)
		}
		if n := s.count(t, `SELECT count(*) FROM subjects WHERE archived_at IS NULL`); n != 2 {
			t.Errorf("%d active subjects after up again, want 2", n)
		}
		if subject, err := s.repo.GetSubject(ctx, "a", "a-subject2"); err != nil || subject.ArchivedAt != nil {
			t.Errorf("read after up again = %+v, %v", subject, err)
		}
	})
}

// Migration 000009 keys class_subject_mappings by school, class, section, subject and teacher. Up
// removes the copies stored before the key (the oldest of each group stays) and keeps every mapping
// that differs in any part, in any school; down drops the key and changes no row.
func TestUniqueClassSubjectMappingMigration(t *testing.T) {
	s := newParentStack(t)
	ctx := context.Background()
	m := s.migrator(t)
	if err := m.Migrate(8); err != nil {
		t.Fatalf("down to 8: %v", err)
	}
	for _, school := range []string{"a", "b"} {
		s.addSchool(t, school)
	}
	// id, school, section ("" for the whole class), subject, teacher ("" for none), created minute.
	for _, row := range [][]any{
		{"a-keep", "a", "a-section", "a-subject", "a-staff", 1},
		{"a-copy", "a", "a-section", "a-subject", "a-staff", 2},
		{"a-copy2", "a", "a-section", "a-subject", "a-staff", 3},
		{"a-whole", "a", "", "a-subject", "a-staff", 4},
		{"a-whole-copy", "a", "", "a-subject", "a-staff", 5},
		{"a-subject2", "a", "a-section", "a-subject2", "a-staff", 6},
		{"a-other-teacher", "a", "a-section", "a-subject", "a-staff2", 7},
		{"a-no-teacher", "a", "a-section", "a-subject", "", 8},
		{"a-no-teacher-copy", "a", "a-section", "a-subject", "", 9},
		{"b-keep", "b", "b-section", "b-subject", "a-staff", 1},
	} {
		s.exec(t, `INSERT INTO class_subject_mappings (id, school_id, class_id, section_id, subject_id, teacher_id, created_at)
			VALUES ($1::text, $2::text, $2::text || '-class', NULLIF($3::text, ''), $4::text, NULLIF($5::text, ''),
				TIMESTAMPTZ '2026-01-01' + make_interval(mins => $6::int))`,
			row...)
	}
	if err := m.Up(); err != nil {
		t.Fatalf("up: %v", err)
	}
	kept := `SELECT string_agg(id, ',' ORDER BY id) FROM class_subject_mappings`
	if got, want := s.text(t, kept), "a-keep,a-no-teacher,a-other-teacher,a-subject2,a-whole,b-keep"; got != want {
		t.Errorf("after up: %s, want %s", got, want)
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO class_subject_mappings (id, school_id, class_id, section_id, subject_id, teacher_id)
		VALUES ('a-again', 'a', 'a-class', 'a-section', 'a-subject', 'a-staff')`)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" || pgErr.ConstraintName != "uq_class_subject_mappings" {
		t.Errorf("a copy after up = %v, want a uq_class_subject_mappings violation", err)
	}
	if err := m.Migrate(8); err != nil {
		t.Fatalf("down to 8: %v", err)
	}
	if got, want := s.text(t, kept), "a-keep,a-no-teacher,a-other-teacher,a-subject2,a-whole,b-keep"; got != want {
		t.Errorf("after down: %s, want %s", got, want)
	}
	s.exec(t, `INSERT INTO class_subject_mappings (id, school_id, class_id, section_id, subject_id, teacher_id)
		VALUES ('a-again', 'a', 'a-class', 'a-section', 'a-subject', 'a-staff')`)
}

// A second identical mapping is refused with 409 and stores nothing, while the same mapping in another
// school, for the whole class, or with another teacher is a new one.
func TestClassSubjectMappings_DuplicateIsAConflict(t *testing.T) {
	s := newParentStack(t)
	for _, school := range []string{"a", "b"} {
		s.addSchool(t, school)
	}
	mapping := func(school string, section string) map[string]any {
		body := map[string]any{"class_id": school + "-class", "subject_id": school + "-subject", "teacher_id": school + "-staff"}
		if section != "" {
			body["section_id"] = section
		}
		return body
	}
	for _, tt := range []struct {
		name   string
		school string
		body   map[string]any
		status int
	}{
		{"first", "a", mapping("a", "a-section"), http.StatusCreated},
		{"the same again", "a", mapping("a", "a-section"), http.StatusConflict},
		{"for the whole class", "a", mapping("a", ""), http.StatusCreated},
		{"for the whole class again", "a", mapping("a", ""), http.StatusConflict},
		{"another school's same mapping", "b", mapping("b", "b-section"), http.StatusCreated},
	} {
		status, answer := s.post(t, tt.school, "SCHOOL_ADMIN", "/curriculum/mappings", tt.body)
		if status != tt.status {
			t.Errorf("%s: %d %s, want %d", tt.name, status, answer, tt.status)
		}
		if tt.status == http.StatusConflict && !strings.Contains(answer, "already mapped") {
			t.Errorf("%s: answer %s does not say the teacher is already mapped", tt.name, answer)
		}
	}
	if got := s.count(t, `SELECT count(*) FROM class_subject_mappings`); got != 3 {
		t.Errorf("mappings stored = %d, want 3", got)
	}
}
