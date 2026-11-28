package assessment_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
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

// INC2-02 integration tests against real PostgreSQL with the assessment migrations applied.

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

// TestAssignmentCountsAreSchoolScoped covers FU-W7-2 and AC6: GetAssignment and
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

// TestStaffResubmissionReadsBackStoredRow covers FU-W7-4 part 1: the upsert keeps the first
// submission's ID, and the staff submit path returns that stored row rather than a not-found.
func TestStaffResubmissionReadsBackStoredRow(t *testing.T) {
	e := newSubmissionEnv(t)
	ctx := context.Background()
	e.assignment(t, submissionSchoolA, "asg-resub", time.Now().Add(48*time.Hour))

	first, err := e.assessSvc.SubmitAssignment(ctx, adminCaller(submissionSchoolA), "asg-resub", service.SubmitAssignmentDTO{StudentID: "std-1", SubmissionText: "v1"})
	if err != nil {
		t.Fatalf("first submit: %v", err)
	}
	second, err := e.assessSvc.SubmitAssignment(ctx, adminCaller(submissionSchoolA), "asg-resub", service.SubmitAssignmentDTO{StudentID: "std-1", SubmissionText: "v2"})
	if err != nil {
		t.Fatalf("resubmission: %v, want the stored submission", err)
	}
	if second.ID != first.ID || second.SubmissionText != "v2" {
		t.Errorf("resubmission = {id %s, text %q}, want {id %s, text v2}", second.ID, second.SubmissionText, first.ID)
	}

	// Through the HTTP route the second POST is 201 with the stored ID.
	status, out := e.call(t, submissionSchoolA, http.MethodPost, "/api/v1/assignments/asg-resub/submissions", `{"student_id":"std-1","submission_text":"v3"}`)
	data, _ := out["data"].(map[string]any)
	if status != http.StatusCreated || data["id"] != first.ID || data["submission_text"] != "v3" {
		t.Errorf("POST resubmission = %d %v, want 201 with id %s", status, out, first.ID)
	}
	var n int
	if err := e.pool.QueryRow(ctx, `SELECT COUNT(*) FROM assignment_submissions WHERE school_id = $1 AND assignment_id = $2`, submissionSchoolA, "asg-resub").Scan(&n); err != nil || n != 1 {
		t.Errorf("stored rows = %d (%v), want 1", n, err)
	}
}

// TestGradePreconditionAndGradedOnlyViews covers AC7 (expected_submitted_at → 409, nothing
// written; re-grading allowed) and AC3 (no grade keys on SUBMITTED or LATE in the staff list or
// the portal view) on real PostgreSQL timestamps.
func TestGradePreconditionAndGradedOnlyViews(t *testing.T) {
	e := newSubmissionEnv(t)
	ctx := context.Background()
	e.assignment(t, submissionSchoolA, "asg-grade", time.Now().Add(48*time.Hour))

	first, err := e.assessSvc.SubmitAssignment(ctx, adminCaller(submissionSchoolA), "asg-grade", service.SubmitAssignmentDTO{StudentID: "std-1", SubmissionText: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	// The teacher loads the list and keeps the submitted_at it shows.
	_, out := e.call(t, submissionSchoolA, http.MethodGet, "/api/v1/assignments/asg-grade/submissions", "")
	items, _ := out["data"].([]any)
	if len(items) != 1 {
		t.Fatalf("list = %v", out)
	}
	seenAt := items[0].(map[string]any)["submitted_at"].(string)

	// The student resubmits meanwhile.
	time.Sleep(5 * time.Millisecond)
	if _, err := e.assessSvc.SubmitAssignment(ctx, adminCaller(submissionSchoolA), "asg-grade", service.SubmitAssignmentDTO{StudentID: "std-1", SubmissionText: "v2"}); err != nil {
		t.Fatal(err)
	}
	gradePath := "/api/v1/assignments/submissions/" + first.ID + "/grade"
	status, out := e.call(t, submissionSchoolA, http.MethodPut, gradePath, `{"marks_obtained": 17, "feedback": "Good", "expected_submitted_at": "`+seenAt+`"}`)
	if status != http.StatusConflict || out["error"] != "this submission changed while you were grading" {
		t.Fatalf("grade after a resubmission = %d %v, want 409", status, out)
	}
	var st string
	var marks *float64
	if err := e.pool.QueryRow(ctx, `SELECT status, marks_obtained FROM assignment_submissions WHERE id = $1 AND school_id = $2`, first.ID, submissionSchoolA).Scan(&st, &marks); err != nil {
		t.Fatal(err)
	}
	if st != string(domain.SubmissionStatusSubmitted) || marks != nil {
		t.Fatalf("after the 409: status %s, marks %v; want SUBMITTED with no marks", st, marks)
	}

	// Reloaded, the teacher grades with the current submitted_at, then edits the grade.
	_, out = e.call(t, submissionSchoolA, http.MethodGet, "/api/v1/assignments/asg-grade/submissions", "")
	current := out["data"].([]any)[0].(map[string]any)
	for _, key := range gradeOnlyKeys {
		if _, has := current[key]; has {
			t.Errorf("SUBMITTED submission in the staff list carries %q", key)
		}
	}
	nowAt := current["submitted_at"].(string)
	for _, m := range []string{"17", "19"} {
		status, out = e.call(t, submissionSchoolA, http.MethodPut, gradePath, `{"marks_obtained": `+m+`, "feedback": "Good", "expected_submitted_at": "`+nowAt+`"}`)
		data, _ := out["data"].(map[string]any)
		if status != http.StatusOK || data["status"] != "GRADED" || data["marks_obtained"] == nil {
			t.Fatalf("grade %s with the current submitted_at = %d %v, want 200 GRADED", m, status, out)
		}
	}
	if err := e.pool.QueryRow(ctx, `SELECT marks_obtained FROM assignment_submissions WHERE id = $1`, first.ID).Scan(&marks); err != nil || marks == nil || *marks != 19 {
		t.Fatalf("stored marks after the re-grade = %v (%v), want 19", marks, err)
	}

	// Another school, or an unknown ID, is not found and never graded.
	if _, err := e.assessSvc.GradeSubmission(ctx, adminCaller(submissionSchoolB), first.ID, service.GradeSubmissionDTO{MarksObtained: 1, ExpectedSubmittedAt: &first.SubmittedAt}); !errors.Is(err, domain.ErrSubmissionNotFound) {
		t.Errorf("grade from school B = %v, want not found", err)
	}
	if _, err := e.assessSvc.GradeSubmission(ctx, adminCaller(submissionSchoolA), "sb-missing", service.GradeSubmissionDTO{MarksObtained: 1, ExpectedSubmittedAt: &first.SubmittedAt}); !errors.Is(err, domain.ErrSubmissionNotFound) {
		t.Errorf("grade of an unknown ID = %v, want not found", err)
	}

	// Stale grade data on SUBMITTED and LATE rows reaches neither the staff list nor the portal.
	e.submission(t, submissionSchoolA, "sb-stale-s", "asg-grade", "std-2", domain.SubmissionStatusSubmitted)
	e.submission(t, submissionSchoolA, "sb-stale-l", "asg-grade", "std-3", domain.SubmissionStatusLate)
	_, out = e.call(t, submissionSchoolA, http.MethodGet, "/api/v1/assignments/asg-grade/submissions", "")
	for _, it := range out["data"].([]any) {
		item := it.(map[string]any)
		_, hasMarks := item["marks_obtained"]
		if graded := item["status"] == "GRADED"; hasMarks != graded {
			t.Errorf("staff list %v submission: marks_obtained present = %v", item["status"], hasMarks)
		}
	}
	for student, wantMarks := range map[string]bool{"std-1": true, "std-2": false, "std-3": false} {
		view, err := e.portalSvc.GetStudentSubmission(ctx, submissionSchoolA, student, "asg-grade")
		if err != nil {
			t.Fatalf("portal view %s: %v", student, err)
		}
		keys := jsonKeys(t, view)
		for _, key := range []string{"marks_obtained", "feedback", "graded_at"} {
			if _, has := keys[key]; has != wantMarks {
				t.Errorf("portal view %s (%v): %q present = %v, want %v", student, keys["status"], key, has, wantMarks)
			}
		}
	}
}
