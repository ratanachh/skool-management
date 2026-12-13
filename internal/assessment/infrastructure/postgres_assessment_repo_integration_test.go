package infrastructure_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/handler"
	"github.com/ratanachh/skool-management/internal/assessment/infrastructure"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	assessmentMigrations "github.com/ratanachh/skool-management/migrations/assessment"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// Integration tests against real PostgreSQL with the assessment migrations applied.

const (
	submissionSchoolA = "tenant-submission-a"
	submissionSchoolB = "tenant-submission-b"
)

type submissionEnv struct {
	pool      *pgxpool.Pool
	repo      *infrastructure.PostgresAssessmentRepository
	assessSvc *service.AssessmentService
	portalSvc *service.PortalService
	app       *fiber.App
}

func newSubmissionEnv(t *testing.T) *submissionEnv {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	t.Cleanup(cleanup)
	repo, err := infrastructure.NewPostgresAssessmentRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	attRepo, err := infrastructure.NewPostgresAttendanceRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	outboxStore := outbox.NewStore()
	assessSvc := service.NewAssessmentService(repo, attRepo, repo, outboxStore)
	portalSvc := service.NewPortalService(assessSvc, service.NewAttendanceService(attRepo, attRepo, outboxStore), nil)

	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("tenant_id", c.Get("X-Tenant-ID"))
		c.Locals("user_id", "usr-admin")
		c.Locals("user_role", "SCHOOL_ADMIN")
		return c.Next()
	})
	handler.NewAssessmentHTTPHandler(assessSvc).RegisterRoutes(app.Group("/api/v1"))
	return &submissionEnv{pool: pool, repo: repo, assessSvc: assessSvc, portalSvc: portalSvc, app: app}
}

func (e *submissionEnv) assignment(t *testing.T, school string, id string, due time.Time) {
	t.Helper()
	a := &domain.Assignment{
		ID: id, SchoolID: school, ClassID: "cls-1", SubjectID: "sub-math", TeacherID: "stf-1",
		Title: "Title " + id, DueDate: due, MaxMarks: 20, Status: domain.AssignmentStatusPublished,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := e.repo.CreateAssignment(context.Background(), a); err != nil {
		t.Fatalf("CreateAssignment(%s): %v", id, err)
	}
}

// submission inserts a submission row directly; marks are set on every row so a non-GRADED row
// carries stale grade data, which no view may show.
func (e *submissionEnv) submission(t *testing.T, school string, id string, assignmentID string, student string, status domain.SubmissionStatus) {
	t.Helper()
	_, err := e.pool.Exec(context.Background(), `
		INSERT INTO assignment_submissions (id, school_id, assignment_id, student_id, submission_text, status,
			marks_obtained, feedback, graded_by, graded_at)
		VALUES ($1, $2, $3, $4, 'work', $5, 12, 'stale', 'stf-1', NOW())`,
		id, school, assignmentID, student, string(status))
	if err != nil {
		t.Fatalf("insert submission %s: %v", id, err)
	}
}

func (e *submissionEnv) call(t *testing.T, school string, method string, path string, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tenant-ID", school)
	resp, err := e.app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s %s: decode %q: %v", method, path, raw, err)
	}
	return resp.StatusCode, out
}

// TestAssignmentCountsAreSchoolScoped covers the school-scoped counts: GetAssignment and
// ListAssignments count submissions by status only within the assignment's own school, even when
// another school holds a submission row with the same assignment ID.
func TestAssignmentCountsAreSchoolScoped(t *testing.T) {
	e := newSubmissionEnv(t)
	ctx := context.Background()
	e.assignment(t, submissionSchoolA, "asg-count", time.Now().Add(48*time.Hour))
	e.submission(t, submissionSchoolA, "sb-a1", "asg-count", "std-1", domain.SubmissionStatusSubmitted)
	e.submission(t, submissionSchoolA, "sb-a2", "asg-count", "std-2", domain.SubmissionStatusLate)
	e.submission(t, submissionSchoolA, "sb-a3", "asg-count", "std-3", domain.SubmissionStatusGraded)
	e.submission(t, submissionSchoolA, "sb-a4", "asg-count", "std-4", domain.SubmissionStatusSubmitted)
	// Same-ID-shaped rows in school B: the same assignment ID, student IDs and statuses.
	e.submission(t, submissionSchoolB, "sb-b1", "asg-count", "std-1", domain.SubmissionStatusSubmitted)
	e.submission(t, submissionSchoolB, "sb-b2", "asg-count", "std-2", domain.SubmissionStatusLate)
	e.submission(t, submissionSchoolB, "sb-b3", "asg-count", "std-3", domain.SubmissionStatusGraded)

	want := [4]int{4, 2, 1, 1} // total, submitted, late, graded
	counts := func(a *domain.Assignment) [4]int {
		return [4]int{a.SubmissionCount, a.SubmittedCount, a.LateCount, a.GradedCount}
	}

	got, err := e.repo.GetAssignment(ctx, submissionSchoolA, "asg-count")
	if err != nil {
		t.Fatal(err)
	}
	if counts(got) != want {
		t.Errorf("GetAssignment counts = %v, want %v", counts(got), want)
	}
	list, err := e.repo.ListAssignments(ctx, submissionSchoolA, "", "", "", "")
	if err != nil || len(list) != 1 {
		t.Fatalf("ListAssignments = %d items, %v", len(list), err)
	}
	if counts(list[0]) != want {
		t.Errorf("ListAssignments counts = %v, want %v", counts(list[0]), want)
	}

	// Through the HTTP route: every item carries the three counts.
	status, out := e.call(t, submissionSchoolA, http.MethodGet, "/api/v1/assignments", "")
	items, _ := out["data"].([]any)
	if status != http.StatusOK || len(items) != 1 {
		t.Fatalf("GET /assignments = %d %v", status, out)
	}
	item := items[0].(map[string]any)
	for key, n := range map[string]float64{"submitted_count": 2, "late_count": 1, "graded_count": 1} {
		if item[key] != n {
			t.Errorf("GET /assignments %s = %v, want %v", key, item[key], n)
		}
	}

	// School B sees nothing of school A's assignment.
	if _, err := e.repo.GetAssignment(ctx, submissionSchoolB, "asg-count"); !errors.Is(err, domain.ErrAssignmentNotFound) {
		t.Errorf("GetAssignment from school B = %v, want not found", err)
	}
	if list, err := e.repo.ListAssignments(ctx, submissionSchoolB, "", "", "", ""); err != nil || len(list) != 0 {
		t.Errorf("ListAssignments from school B = %d items, %v; want none", len(list), err)
	}

	// An assignment with no submissions shows zero counts (keys present, not omitted).
	e.assignment(t, submissionSchoolA, "asg-empty", time.Now().Add(72*time.Hour))
	_, out = e.call(t, submissionSchoolA, http.MethodGet, "/api/v1/assignments/asg-empty", "")
	data, _ := out["data"].(map[string]any)
	for _, key := range []string{"submitted_count", "late_count", "graded_count"} {
		if v, ok := data[key]; !ok || v != float64(0) {
			t.Errorf("empty assignment %s = %v (present %v), want 0", key, v, ok)
		}
	}
}

// TestPortalExamQueries_Integration runs the portal exam join query and the schedule check against
// PostgreSQL with migrations applied, with rows of two schools that share class and exam IDs.
func TestPortalExamQueries_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	defer cleanup()

	repo, err := infrastructure.NewPostgresAssessmentRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresAssessmentRepository() failed: %v", err)
	}
	attRepo, err := infrastructure.NewPostgresAttendanceRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresAttendanceRepository() failed: %v", err)
	}
	outboxStore := outbox.NewStore()
	portalSvc := service.NewPortalService(
		service.NewAssessmentService(repo, attRepo, repo, outboxStore),
		service.NewAttendanceService(attRepo, attRepo, outboxStore),
		nil,
	)

	const (
		schoolA = "tenant-a"
		schoolB = "tenant-b"
		class10 = "cls-10"
		class11 = "cls-11"
	)
	now := time.Now().UTC()
	seed := func(schoolID string, id string, status domain.ExamStatus, start string, classes ...string) {
		t.Helper()
		exam := &domain.Exam{
			ID: id, SchoolID: schoolID, AcademicYearID: "ay-2026", Name: "Exam " + id,
			ExamType: domain.ExamTypeMidTerm, StartDate: start, EndDate: start, Status: status,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := repo.CreateExam(ctx, exam); err != nil {
			t.Fatalf("CreateExam(%s) failed: %v", id, err)
		}
		for i, classID := range classes {
			// Two subjects for the first class prove the EXISTS join never duplicates an exam.
			subjects := []string{"sub-math"}
			if i == 0 {
				subjects = append(subjects, "sub-sci")
			}
			for _, subjectID := range subjects {
				sched := &domain.ExamSchedule{
					ID: id + "-" + classID + "-" + subjectID, SchoolID: schoolID, ExamID: id, ClassID: classID,
					SubjectID: subjectID, ExamDate: start, StartTime: "09:00", EndTime: "11:00",
					MaxMarks: 100, PassMarks: 40, WeightagePercentage: 100, CreatedAt: now, UpdatedAt: now,
				}
				if err := repo.CreateExamSchedule(ctx, sched); err != nil {
					t.Fatalf("CreateExamSchedule(%s) failed: %v", sched.ID, err)
				}
			}
		}
	}

	seed(schoolA, "a-pub-new", domain.ExamStatusPublished, "2026-10-01", class10, class11)
	seed(schoolA, "a-pub-old", domain.ExamStatusPublished, "2026-03-01", class10)
	seed(schoolA, "a-scheduled", domain.ExamStatusScheduled, "2026-11-01", class10)
	seed(schoolA, "a-ongoing", domain.ExamStatusOngoing, "2026-11-02", class10)
	seed(schoolA, "a-completed", domain.ExamStatusCompleted, "2026-11-03", class10)
	seed(schoolA, "a-pub-class11", domain.ExamStatusPublished, "2026-10-05", class11)
	seed(schoolA, "a-pub-unscheduled", domain.ExamStatusPublished, "2026-10-06")
	// School B: same class ID, a published exam of its own, and an exam of school A's shape.
	seed(schoolB, "b-pub", domain.ExamStatusPublished, "2026-10-07", class10)
	seed(schoolB, "b-draft", domain.ExamStatusScheduled, "2026-10-08", class10)

	// A schedule row in school B that points at school A's unscheduled exam must not make it
	// visible to school A (the join filters school_id on both sides).
	if _, err := pool.Exec(ctx, `
		INSERT INTO exam_schedules (id, school_id, exam_id, class_id, subject_id, exam_date, start_time, end_time)
		VALUES ('cross-tenant-row', $1, 'a-pub-unscheduled', $2, 'sub-math', '2026-10-06', '09:00', '11:00')`,
		schoolB, class10); err != nil {
		t.Fatalf("insert cross-tenant schedule: %v", err)
	}

	t.Run("ListPublishedExamsForClass", func(t *testing.T) {
		tests := []struct {
			name     string
			schoolID string
			classID  string
			want     []string
		}{
			{name: "school A class 10: published only, newest first, no duplicates", schoolID: schoolA, classID: class10, want: []string{"a-pub-new", "a-pub-old"}},
			{name: "school A class 11", schoolID: schoolA, classID: class11, want: []string{"a-pub-class11", "a-pub-new"}},
			{name: "school B class 10 sees only school B", schoolID: schoolB, classID: class10, want: []string{"b-pub"}},
			{name: "class without exams", schoolID: schoolA, classID: "cls-empty", want: []string{}},
			{name: "unknown school", schoolID: "tenant-c", classID: class10, want: []string{}},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				exams, err := repo.ListPublishedExamsForClass(ctx, tt.schoolID, tt.classID)
				if err != nil {
					t.Fatalf("ListPublishedExamsForClass() failed: %v", err)
				}
				if exams == nil {
					t.Fatal("got nil, want a non-nil slice")
				}
				ids := make([]string, 0, len(exams))
				for _, e := range exams {
					if e.SchoolID != tt.schoolID || e.Status != domain.ExamStatusPublished {
						t.Errorf("exam %s: school %s status %s", e.ID, e.SchoolID, e.Status)
					}
					ids = append(ids, e.ID)
				}
				if !reflect.DeepEqual(ids, tt.want) {
					t.Errorf("exams = %v, want %v", ids, tt.want)
				}
			})
		}
	})

	t.Run("IsExamScheduledForClass", func(t *testing.T) {
		tests := []struct {
			name     string
			schoolID string
			examID   string
			classID  string
			want     bool
		}{
			{name: "scheduled", schoolID: schoolA, examID: "a-pub-new", classID: class10, want: true},
			{name: "other class", schoolID: schoolA, examID: "a-pub-class11", classID: class10},
			{name: "only another school's schedule row", schoolID: schoolA, examID: "a-pub-unscheduled", classID: class10},
			{name: "exam of another school", schoolID: schoolA, examID: "b-pub", classID: class10},
			{name: "unknown exam", schoolID: schoolA, examID: "nope", classID: class10},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				got, err := repo.IsExamScheduledForClass(ctx, tt.schoolID, tt.examID, tt.classID)
				if err != nil {
					t.Fatalf("IsExamScheduledForClass() failed: %v", err)
				}
				if got != tt.want {
					t.Errorf("IsExamScheduledForClass() = %v, want %v", got, tt.want)
				}
			})
		}
	})

	t.Run("EnsureExamVisible against PostgreSQL", func(t *testing.T) {
		tests := []struct {
			name     string
			schoolID string
			examID   string
			classID  string
			visible  bool
		}{
			{name: "published, scheduled", schoolID: schoolA, examID: "a-pub-new", classID: class10, visible: true},
			{name: "draft", schoolID: schoolA, examID: "a-scheduled", classID: class10},
			{name: "completed", schoolID: schoolA, examID: "a-completed", classID: class10},
			{name: "other class", schoolID: schoolA, examID: "a-pub-class11", classID: class10},
			{name: "cross-tenant exam", schoolID: schoolB, examID: "a-pub-new", classID: class10},
			{name: "cross-tenant schedule row", schoolID: schoolA, examID: "a-pub-unscheduled", classID: class10},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				err := portalSvc.EnsureExamVisible(ctx, tt.schoolID, tt.examID, tt.classID)
				if tt.visible && err != nil {
					t.Fatalf("EnsureExamVisible() = %v, want visible", err)
				}
				if !tt.visible && !errors.Is(err, domain.ErrExamNotFound) {
					t.Fatalf("EnsureExamVisible() = %v, want ErrExamNotFound", err)
				}
			})
		}
	})
}
