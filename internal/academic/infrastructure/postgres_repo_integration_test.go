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
			optional: []string{"section_id", "teacher_id"}},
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
