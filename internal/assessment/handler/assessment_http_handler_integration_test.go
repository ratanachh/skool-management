package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/handler"
	"github.com/ratanachh/skool-management/internal/assessment/infrastructure"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	assessmentMigrations "github.com/ratanachh/skool-management/migrations/assessment"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/rbac"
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
	assessSvc := service.NewAssessmentService(repo, attRepo, repo, outboxStore).UseSubjectLookup(&fakeSubjectLookup{}).UseTermLookup(&fakeTermLookup{})
	portalSvc := service.NewPortalService(assessSvc, service.NewAttendanceService(attRepo, attRepo, outboxStore).UseSubjectLookup(&fakeSubjectLookup{}), nil)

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

// TestGradePreconditionAndGradedOnlyViews covers the grade precondition (expected_submitted_at → 409, nothing
// written; re-grading allowed) and the graded-only views (no grade keys on SUBMITTED or LATE in the staff list or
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

func jsonKeys(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// TestGradeMarksBoundedByMaxMarks_Integration checks the grade status table against real
// PostgreSQL: marks above the assignment's max_marks (20 in the fixture) answer 400 with the
// apperr message and write nothing; marks equal to max_marks grade.
func TestGradeMarksBoundedByMaxMarks_Integration(t *testing.T) {
	e := newSubmissionEnv(t)
	ctx := context.Background()
	e.assignment(t, submissionSchoolA, "asg-max", time.Now().Add(48*time.Hour))

	tests := []struct {
		name    string
		student string
		body    string
		want    int
	}{
		{name: "above max_marks", student: "std-max-1", body: `{"marks_obtained": 20.5}`, want: http.StatusBadRequest},
		{name: "far above max_marks", student: "std-max-2", body: `{"marks_obtained": 100}`, want: http.StatusBadRequest},
		{name: "equal to max_marks", student: "std-max-3", body: `{"marks_obtained": 20}`, want: http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sub, err := e.assessSvc.SubmitAssignment(ctx, adminCaller(submissionSchoolA), "asg-max", service.SubmitAssignmentDTO{StudentID: tt.student, SubmissionText: "work"})
			if err != nil {
				t.Fatal(err)
			}
			status, out := e.call(t, submissionSchoolA, http.MethodPut, "/api/v1/assignments/submissions/"+sub.ID+"/grade", tt.body)
			if status != tt.want {
				t.Fatalf("grade = %d %v, want %d", status, out, tt.want)
			}
			row := e.stored(t, submissionSchoolA, sub.ID)
			events := e.gradedEvents(t, sub.ID)
			if tt.want == http.StatusBadRequest {
				if out["error"] != domain.ErrMarksAboveMax.Error() {
					t.Errorf("400 body = %v, want the apperr message", out)
				}
				if row.status != "SUBMITTED" || row.marks != nil || events != 0 {
					t.Errorf("after the 400: row %+v, graded events %d; want untouched, no event", row, events)
				}
				return
			}
			if row.status != "GRADED" || events != 1 {
				t.Errorf("after the 200: row %+v, graded events %d; want GRADED and 1 event", row, events)
			}
		})
	}
}

// Independent tests of the grade precondition against real PostgreSQL: the expected_submitted_at
// precondition under concurrency, its timestamp semantics, tenant isolation of the 409, the outbox
// on a refused grade, and stale marks on the staff submit response.

// gradedEvents counts the submission-graded outbox rows for one submission.
func (e *submissionEnv) gradedEvents(t *testing.T, submissionID string) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT COUNT(*) FROM outbox_events WHERE event_type = $1 AND payload->>'submission_id' = $2`,
		domain.EventSubmissionGraded, submissionID).Scan(&n); err != nil {
		t.Fatalf("count graded events: %v", err)
	}
	return n
}

type storedSubmission struct {
	status      string
	submittedAt time.Time
	text        string
	marks       *float64
}

func (e *submissionEnv) stored(t *testing.T, school string, id string) storedSubmission {
	t.Helper()
	var s storedSubmission
	if err := e.pool.QueryRow(context.Background(),
		`SELECT status, submitted_at, COALESCE(submission_text, ''), marks_obtained
		   FROM assignment_submissions WHERE id = $1 AND school_id = $2`, id, school,
	).Scan(&s.status, &s.submittedAt, &s.text, &s.marks); err != nil {
		t.Fatalf("read submission %s: %v", id, err)
	}
	return s
}

// TestGradePrecondition_TimestampSemantics_Integration pins down how expected_submitted_at is
// compared over HTTP: the same instant written with another UTC offset matches (200), digits
// below the microsecond PostgreSQL stores are ignored, and one microsecond off is a 409 with
// nothing written and no graded event.
func TestGradePrecondition_TimestampSemantics_Integration(t *testing.T) {
	e := newSubmissionEnv(t)
	ctx := context.Background()
	e.assignment(t, submissionSchoolA, "asg-ts", time.Now().Add(48*time.Hour))

	submit := func(student string) *domain.AssignmentSubmission {
		sub, err := e.assessSvc.SubmitAssignment(ctx, adminCaller(submissionSchoolA), "asg-ts", service.SubmitAssignmentDTO{StudentID: student, SubmissionText: "work"})
		if err != nil {
			t.Fatalf("submit %s: %v", student, err)
		}
		return sub
	}
	grade := func(id string, expected string) (int, map[string]any) {
		return e.call(t, submissionSchoolA, http.MethodPut, "/api/v1/assignments/submissions/"+id+"/grade",
			`{"marks_obtained": 10, "feedback": "f", "expected_submitted_at": "`+expected+`"}`)
	}
	phnomPenh := time.FixedZone("ICT", 7*3600)

	tests := []struct {
		name     string
		expected func(at time.Time) string
		want     int
	}{
		{"same instant, UTC", func(at time.Time) string { return at.UTC().Format(time.RFC3339Nano) }, http.StatusOK},
		{"same instant, +07:00 offset", func(at time.Time) string { return at.In(phnomPenh).Format(time.RFC3339Nano) }, http.StatusOK},
		{"sub-microsecond digits added", func(at time.Time) string { return at.Add(999 * time.Nanosecond).UTC().Format(time.RFC3339Nano) }, http.StatusOK},
		{"one microsecond later", func(at time.Time) string { return at.Add(time.Microsecond).UTC().Format(time.RFC3339Nano) }, http.StatusConflict},
		{"one second earlier", func(at time.Time) string { return at.Add(-time.Second).UTC().Format(time.RFC3339Nano) }, http.StatusConflict},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sub := submit(fmt.Sprintf("std-ts-%d", i))
			status, out := grade(sub.ID, tt.expected(sub.SubmittedAt))
			if status != tt.want {
				t.Fatalf("grade = %d %v, want %d", status, out, tt.want)
			}
			row := e.stored(t, submissionSchoolA, sub.ID)
			events := e.gradedEvents(t, sub.ID)
			if tt.want == http.StatusConflict {
				if out["error"] != domain.ErrSubmissionChanged.Error() {
					t.Errorf("409 body = %v, want the apperr message only", out)
				}
				if row.status != "SUBMITTED" || row.marks != nil || events != 0 {
					t.Errorf("after the 409: row %+v, graded events %d; want untouched, no event", row, events)
				}
				return
			}
			if row.status != "GRADED" || events != 1 {
				t.Errorf("after the 200: row %+v, graded events %d; want GRADED and 1 event", row, events)
			}
		})
	}

	// A malformed expected_submitted_at is a 400 for the payload, never a grade.
	sub := submit("std-ts-bad")
	if status, out := grade(sub.ID, "yesterday"); status != http.StatusBadRequest {
		t.Errorf("malformed expected_submitted_at = %d %v, want 400", status, out)
	}
	if row := e.stored(t, submissionSchoolA, sub.ID); row.status != "SUBMITTED" || row.marks != nil {
		t.Errorf("after a malformed precondition: row %+v, want untouched", row)
	}
}

// TestGradePrecondition_NoCrossTenantOracle_Integration checks that the 409 is never an
// existence oracle across schools: school B grading school A's submission ID with a wrong
// expected_submitted_at gets the same not-found answer as for an unknown ID, never the 409, and
// school A's row and outbox stay untouched.
func TestGradePrecondition_NoCrossTenantOracle_Integration(t *testing.T) {
	e := newSubmissionEnv(t)
	ctx := context.Background()
	e.assignment(t, submissionSchoolA, "asg-oracle", time.Now().Add(48*time.Hour))
	sub, err := e.assessSvc.SubmitAssignment(ctx, adminCaller(submissionSchoolA), "asg-oracle", service.SubmitAssignmentDTO{StudentID: "std-1", SubmissionText: "work"})
	if err != nil {
		t.Fatal(err)
	}
	wrong := sub.SubmittedAt.Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	body := `{"marks_obtained": 20, "expected_submitted_at": "` + wrong + `"}`

	crossStatus, crossOut := e.call(t, submissionSchoolB, http.MethodPut, "/api/v1/assignments/submissions/"+sub.ID+"/grade", body)
	unknownStatus, unknownOut := e.call(t, submissionSchoolB, http.MethodPut, "/api/v1/assignments/submissions/sb-does-not-exist/grade", body)
	if crossStatus == http.StatusConflict || crossStatus != unknownStatus || crossOut["error"] != unknownOut["error"] {
		t.Errorf("school B on school A's ID = %d %v, unknown ID = %d %v; want the same non-409 answer", crossStatus, crossOut, unknownStatus, unknownOut)
	}
	// The grade status table: "Other school / unknown" is 404.
	if crossStatus != http.StatusNotFound || unknownStatus != http.StatusNotFound {
		t.Errorf("grade from school B on school A's ID = %d, unknown ID = %d; want 404 for both", crossStatus, unknownStatus)
	}
	// Without a precondition too: the plain grade path is the same route.
	if status, out := e.call(t, submissionSchoolB, http.MethodPut, "/api/v1/assignments/submissions/"+sub.ID+"/grade", `{"marks_obtained": 20}`); status != http.StatusNotFound {
		t.Errorf("unguarded grade from school B on school A's ID = %d %v, want 404", status, out)
	}
	if row := e.stored(t, submissionSchoolA, sub.ID); row.status != "SUBMITTED" || row.marks != nil {
		t.Errorf("school A's row after school B's attempt = %+v, want untouched", row)
	}
	if n := e.gradedEvents(t, sub.ID); n != 0 {
		t.Errorf("graded events after school B's attempt = %d, want 0", n)
	}
}

// TestStaffSubmitResponse_NoStaleMarks_Integration covers the staff submit path: a
// resubmission over a SUBMITTED row that still carries a stale pre-#46 grade answers 201 with no
// grade keys, and so does the staff list afterwards.
func TestStaffSubmitResponse_NoStaleMarks_Integration(t *testing.T) {
	e := newSubmissionEnv(t)
	e.assignment(t, submissionSchoolA, "asg-stale", time.Now().Add(48*time.Hour))
	e.submission(t, submissionSchoolA, "sb-stale", "asg-stale", "std-1", domain.SubmissionStatusSubmitted)

	status, out := e.call(t, submissionSchoolA, http.MethodPost, "/api/v1/assignments/asg-stale/submissions", `{"student_id":"std-1","submission_text":"again"}`)
	data, _ := out["data"].(map[string]any)
	if status != http.StatusCreated || data["id"] != "sb-stale" {
		t.Fatalf("staff resubmission = %d %v, want 201 with the stored id", status, out)
	}
	for _, key := range gradeOnlyKeys {
		if _, has := data[key]; has {
			t.Errorf("staff submit response on a SUBMITTED row carries %q = %v", key, data[key])
		}
	}
	_, out = e.call(t, submissionSchoolA, http.MethodGet, "/api/v1/assignments/asg-stale/submissions", "")
	for _, it := range out["data"].([]any) {
		for _, key := range gradeOnlyKeys {
			if v, has := it.(map[string]any)[key]; has {
				t.Errorf("staff list on a SUBMITTED row carries %q = %v", key, v)
			}
		}
	}
}

type fakeMemberDirectory struct {
	mu       sync.RWMutex
	auth     map[string]memberclient.AuthorizedStudents
	students map[string]memberclient.Student
}

func (d *fakeMemberDirectory) key(schoolID, id string) string { return schoolID + "::" + id }

func (d *fakeMemberDirectory) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		schoolID := memberclienttest.TenantID(r)
		w.Header().Set("Content-Type", "application/json")
		d.mu.RLock()
		defer d.mu.RUnlock()
		switch {
		case r.URL.Path == "/students/authorized":
			uid := r.URL.Query().Get("user_id")
			a, ok := d.auth[d.key(schoolID, uid)]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(fiber.Map{"success": false, "error": "not found"})
				return
			}
			_ = json.NewEncoder(w).Encode(fiber.Map{"success": true, "data": a})
		case strings.HasPrefix(r.URL.Path, "/students/"):
			sid := strings.TrimPrefix(r.URL.Path, "/students/")
			s, ok := d.students[d.key(schoolID, sid)]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(fiber.Map{"success": false, "error": "not found"})
				return
			}
			_ = json.NewEncoder(w).Encode(fiber.Map{"success": true, "data": s})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	t.Cleanup(srv.Close)
	return srv
}

// emptyTeacherScope answers every teacher-scope lookup with a staff ID and no grants.
type emptyTeacherScope struct{}

func (emptyTeacherScope) TeacherScope(ctx context.Context, schoolID string, userID string) (*academicclient.TeacherScope, error) {
	return &academicclient.TeacherScope{StaffID: "stf-" + userID}, nil
}

func (emptyTeacherScope) PeriodSlots(ctx context.Context, schoolID string, periodID string, classID string, sectionID string, date string) (*academicclient.PeriodSlots, error) {
	return &academicclient.PeriodSlots{}, nil
}

func newAssessmentSecurityApp(t *testing.T, pool *pgxpool.Pool, dir *fakeMemberDirectory) (*fiber.App, *infrastructure.PostgresAssessmentRepository, *service.AssessmentService, *service.AttendanceService) {
	t.Helper()
	repo, err := infrastructure.NewPostgresAssessmentRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresAssessmentRepository: %v", err)
	}
	attRepo, err := infrastructure.NewPostgresAttendanceRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresAttendanceRepository: %v", err)
	}
	outboxStore := outbox.NewStore()
	srv := dir.server(t)
	mc := memberclienttest.NewClient(srv.URL)

	// Teachers here hold no grants (teacher scope has its own suite); their requests are decided by
	// tenant scoping and the empty scope, never by an unavailable resolver.
	noGrants := service.NewTeacherScopeResolver(emptyTeacherScope{}, mc)
	assessSvc := service.NewAssessmentService(repo, attRepo, repo, outboxStore).UseSubjectLookup(&fakeSubjectLookup{}).UseTeacherScope(noGrants).UseTermLookup(&fakeTermLookup{})
	attSvc := service.NewAttendanceService(attRepo, attRepo, outboxStore).UseSubjectLookup(&fakeSubjectLookup{}).UseTeacherScope(noGrants)
	portalSvc := service.NewPortalService(assessSvc, attSvc, nil)

	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		if v := c.Get("X-Test-Tenant"); v != "" {
			c.Locals(middleware.LocalTenantID, v)
		}
		if v := c.Get("X-Test-User"); v != "" {
			c.Locals(middleware.LocalUserID, v)
		}
		if v := c.Get("X-Test-Role"); v != "" {
			c.Locals(middleware.LocalUserRole, v)
		}
		return c.Next()
	})
	api := app.Group("/api/v1")
	handler.NewAssessmentHTTPHandler(assessSvc).RegisterRoutes(api)
	handler.NewAttendanceHTTPHandler(attSvc).RegisterRoutes(api)
	handler.NewPortalHTTPHandler(assessSvc, portalSvc, mc).RegisterRoutes(api)
	return app, repo, assessSvc, attSvc
}

func assessmentCall(t *testing.T, app *fiber.App, method, path, tenantID, userID, role, body string) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, r)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if tenantID != "" {
		req.Header.Set("X-Test-Tenant", tenantID)
	}
	if userID != "" {
		req.Header.Set("X-Test-User", userID)
	}
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

// TestExamSetupRejectsTeacherWithTestcontainers checks against a real database that a teacher's
// setup writes change nothing, the admin's succeed, and the teacher can still read.
func TestExamSetupRejectsTeacherWithTestcontainers(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	defer cleanup()
	app, repo, _, _ := newAssessmentSecurityApp(t, pool, &fakeMemberDirectory{})
	ctx := context.Background()
	const school = "school-exam-setup"

	call := func(role string, method string, path string, body string) (int, map[string]any) {
		t.Helper()
		status, raw := assessmentCall(t, app, method, path, school, "usr-"+strings.ToLower(role), role, body)
		var envelope map[string]any
		_ = json.Unmarshal(raw, &envelope)
		return status, envelope
	}

	// A teacher can't create an exam; nothing is stored.
	if status, _ := call("TEACHER", http.MethodPost, "/api/v1/exams", examSetupWrites[0].body); status != http.StatusForbidden {
		t.Fatalf("teacher create exam: status %d, want 403", status)
	}
	if exams, err := repo.ListExams(ctx, school, "", ""); err != nil || len(exams) != 0 {
		t.Fatalf("teacher created an exam: %v %v", exams, err)
	}

	// The admin can.
	status, envelope := call("SCHOOL_ADMIN", http.MethodPost, "/api/v1/exams", examSetupWrites[0].body)
	if status != http.StatusCreated {
		t.Fatalf("admin create exam: status %d %v", status, envelope)
	}
	examID, _ := envelope["data"].(map[string]any)["id"].(string)
	if examID == "" {
		t.Fatalf("no exam id in %v", envelope)
	}
	examPath := "/api/v1/exams/" + examID

	// A teacher can't rename it, add a schedule, or make a grading scale.
	if status, _ := call("TEACHER", http.MethodPut, examPath, `{"name":"Teacher rename"}`); status != http.StatusForbidden {
		t.Errorf("teacher update exam: status %d, want 403", status)
	}
	if exam, err := repo.GetExam(ctx, school, examID); err != nil || exam.Name != "Mid" {
		t.Errorf("exam changed by a teacher: %+v %v", exam, err)
	}
	if status, _ := call("TEACHER", http.MethodPost, examPath+"/schedules", examSetupWrites[2].body); status != http.StatusForbidden {
		t.Errorf("teacher create schedule: status %d, want 403", status)
	}
	if schedules, err := repo.ListExamSchedules(ctx, school, examID, ""); err != nil || len(schedules) != 0 {
		t.Errorf("teacher added a schedule: %v %v", schedules, err)
	}
	if status, _ := call("TEACHER", http.MethodPost, "/api/v1/exams/grading-scales", examSetupWrites[3].body); status != http.StatusForbidden {
		t.Errorf("teacher create grading scale: status %d, want 403", status)
	}
	if scales, err := repo.ListGradingScales(ctx, school); err != nil || len(scales) != 0 {
		t.Errorf("teacher made a grading scale: %v %v", scales, err)
	}

	// The admin's writes succeed.
	if status, envelope := call("SCHOOL_ADMIN", http.MethodPut, examPath, `{"name":"Mid-term"}`); status != http.StatusOK {
		t.Errorf("admin update exam: status %d %v", status, envelope)
	}
	if status, envelope := call("SCHOOL_ADMIN", http.MethodPost, examPath+"/schedules", examSetupWrites[2].body); status != http.StatusCreated {
		t.Errorf("admin create schedule: status %d %v", status, envelope)
	}
	// A duplicate (class, subject) is a conflict.
	if status, _ := call("SCHOOL_ADMIN", http.MethodPost, examPath+"/schedules", examSetupWrites[2].body); status != http.StatusConflict {
		t.Errorf("duplicate schedule: status %d, want 409", status)
	}
	scaleBody := `{"name":"A-F","scale_type":"LETTER","rules":[{"min_score":50,"max_score":100,"grade":"A"},{"min_score":0,"max_score":49.99,"grade":"F"}]}`
	if status, envelope := call("SCHOOL_ADMIN", http.MethodPost, "/api/v1/exams/grading-scales", scaleBody); status != http.StatusCreated {
		t.Errorf("admin create grading scale: status %d %v", status, envelope)
	}

	// Reads stay open to the teacher.
	for _, path := range []string{"/api/v1/exams", examPath, examPath + "/schedules", "/api/v1/exams/grading-scales"} {
		if status, _ := call("TEACHER", http.MethodGet, path, ""); status != http.StatusOK {
			t.Errorf("teacher GET %s: status %d, want 200", path, status)
		}
	}
}

// Exam setup writes across schools. An admin of one school must not reach another
// school's exam through an ID taken from the URL or the body, and the answer must not tell a
// foreign exam apart from an exam that does not exist (no existence oracle).

const (
	isolationSchoolA = "school-exam-a"
	isolationSchoolB = "school-exam-b"
	isolationExamA   = `{"name":"School A secret mid-term","academic_year_id":"yr-a","exam_type":"MID_TERM","start_date":"2026-12-01","end_date":"2026-12-05"}`
	isolationExamB   = `{"name":"School B mid-term","academic_year_id":"yr-b","exam_type":"MID_TERM","start_date":"2026-12-01","end_date":"2026-12-05"}`
	isolationSched   = `{"class_id":"cls-b","subject_id":"sub-b","exam_date":"2026-12-02"}`
	isolationScale   = `{"name":"A-F","scale_type":"LETTER","rules":[{"min_score":50,"max_score":100,"grade":"A"},{"min_score":0,"max_score":49.99,"grade":"F"}]}`
	unknownExamID    = "00000000-0000-4000-8000-000000000000"
)

// isolationCall sends one admin request for a school and returns the status and the raw body.
func isolationCall(t *testing.T, call func(method, path, school, body string) (int, []byte), method string, path string, school string, body string) (int, string) {
	t.Helper()
	status, raw := call(method, path, school, body)
	return status, string(raw)
}

// createdID posts a create request and reads data.id from its 201 envelope.
func createdID(t *testing.T, call func(method, path, school, body string) (int, []byte), path string, school string, body string) string {
	t.Helper()
	status, raw := isolationCall(t, call, http.MethodPost, path, school, body)
	if status != http.StatusCreated {
		t.Fatalf("create: status %d %s", status, raw)
	}
	var envelope struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(raw), &envelope); err != nil || envelope.Data.ID == "" {
		t.Fatalf("no id in %s (%v)", raw, err)
	}
	return envelope.Data.ID
}

// TestExamSetupWritesCannotReachAnotherSchoolsExam checks, against a real database, that an admin of
// school B gets the same not-found answer for school A's exam as for an unknown exam on every setup
// write, that nothing of school A's exam changes or leaks, and that school A's grading scale cannot be
// attached to school B's exam.
func TestExamSetupWritesCannotReachAnotherSchoolsExam(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	defer cleanup()
	app, repo, _, _ := newAssessmentSecurityApp(t, pool, &fakeMemberDirectory{})
	ctx := context.Background()
	call := func(method, path, school, body string) (int, []byte) {
		return assessmentCall(t, app, method, path, school, "usr-admin-"+school, "SCHOOL_ADMIN", body)
	}

	examA := createdID(t, call, "/api/v1/exams", isolationSchoolA, isolationExamA)
	scaleA := createdID(t, call, "/api/v1/exams/grading-scales", isolationSchoolA, isolationScale)
	examB := createdID(t, call, "/api/v1/exams", isolationSchoolB, isolationExamB)

	writes := []struct {
		name, method, suffix, body string
	}{
		{"update exam", http.MethodPut, "", `{"name":"Renamed by school B"}`},
		{"create schedule", http.MethodPost, "/schedules", isolationSched},
	}
	for _, w := range writes {
		t.Run(w.name+" on another school's exam answers like an unknown exam", func(t *testing.T) {
			foreignStatus, foreignBody := isolationCall(t, call, w.method, "/api/v1/exams/"+examA+w.suffix, isolationSchoolB, w.body)
			unknownStatus, _ := isolationCall(t, call, w.method, "/api/v1/exams/"+unknownExamID+w.suffix, isolationSchoolB, w.body)
			if foreignStatus != http.StatusNotFound {
				t.Errorf("foreign exam: status %d, want 404; body %s", foreignStatus, foreignBody)
			}
			if foreignStatus != unknownStatus {
				t.Errorf("existence oracle: foreign exam %d, unknown exam %d", foreignStatus, unknownStatus)
			}
			if strings.Contains(foreignBody, "School A secret") {
				t.Errorf("school A's exam name leaked to school B: %s", foreignBody)
			}
		})
	}

	t.Run("school A's exam and its schedules are unchanged", func(t *testing.T) {
		exam, err := repo.GetExam(ctx, isolationSchoolA, examA)
		if err != nil || exam.Name != "School A secret mid-term" {
			t.Errorf("school A's exam changed: %+v %v", exam, err)
		}
		var rows int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM exam_schedules WHERE exam_id = $1`, examA).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		if rows != 0 {
			t.Errorf("school B stored %d schedule row(s) that point at school A's exam", rows)
		}
	})

	t.Run("school A's grading scale cannot be attached to school B's exam", func(t *testing.T) {
		status, body := isolationCall(t, call, http.MethodPut, "/api/v1/exams/"+examB, isolationSchoolB, `{"grading_scale_id":"`+scaleA+`"}`)
		exam, err := repo.GetExam(ctx, isolationSchoolB, examB)
		if err != nil {
			t.Fatal(err)
		}
		if exam.GradingScaleID == scaleA {
			t.Errorf("school B's exam now uses school A's grading scale (status %d %s)", status, body)
		}
	})
}

// TestExamUpdateSavesYearAndTerm checks that the edit form's academic year and term (ui-spec
// S-AD-EXAMS edit modal) are stored by PUT /exams/:id, like the other fields.
func TestExamUpdateSavesYearAndTerm(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	defer cleanup()
	app, repo, _, _ := newAssessmentSecurityApp(t, pool, &fakeMemberDirectory{})
	call := func(method, path, school, body string) (int, []byte) {
		return assessmentCall(t, app, method, path, school, "usr-admin", "SCHOOL_ADMIN", body)
	}

	examID := createdID(t, call, "/api/v1/exams", isolationSchoolA, `{"name":"Mid","academic_year_id":"yr-1","term_id":"term-1","exam_type":"MID_TERM","start_date":"2026-12-01","end_date":"2026-12-05"}`)
	status, body := isolationCall(t, call, http.MethodPut, "/api/v1/exams/"+examID, isolationSchoolA,
		`{"name":"Mid","academic_year_id":"yr-2","term_id":"term-2","exam_type":"MID_TERM","start_date":"2026-12-01","end_date":"2026-12-05"}`)
	if status != http.StatusOK {
		t.Fatalf("update: status %d %s", status, body)
	}
	exam, err := repo.GetExam(context.Background(), isolationSchoolA, examID)
	if err != nil {
		t.Fatal(err)
	}
	if exam.AcademicYearID != "yr-2" || exam.TermID != "term-2" {
		t.Errorf("year/term not saved: academic_year_id %q term_id %q, want yr-2 term-2", exam.AcademicYearID, exam.TermID)
	}
}

// scheduleID posts a schedule to the school's exam and returns its id.
func scheduleID(t *testing.T, call func(method, path, school, body string) (int, []byte), school string, examID string, body string) string {
	t.Helper()
	return createdID(t, call, "/api/v1/exams/"+examID+"/schedules", school, body)
}

// TestExamScheduleDeleteRemovesOnlyTheSchoolsOwnPaper checks DELETE /exams/:id/schedules/:sid against
// a real database: the admin removes their own paper; another school's paper, a paper of another
// exam and unknown ids all answer the same 404 and remove nothing; a paper with marks answers 409
// and is kept; a teacher gets 403.
func TestExamScheduleDeleteRemovesOnlyTheSchoolsOwnPaper(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	defer cleanup()
	app, _, _, _ := newAssessmentSecurityApp(t, pool, &fakeMemberDirectory{})
	ctx := context.Background()
	call := func(method, path, school, body string) (int, []byte) {
		return assessmentCall(t, app, method, path, school, "usr-admin-"+school, "SCHOOL_ADMIN", body)
	}
	countSchedule := func(t *testing.T, id string) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM exam_schedules WHERE id = $1`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	examA := createdID(t, call, "/api/v1/exams", isolationSchoolA, isolationExamA)
	otherExamA := createdID(t, call, "/api/v1/exams", isolationSchoolA, isolationExamA)
	examB := createdID(t, call, "/api/v1/exams", isolationSchoolB, isolationExamB)
	schedA := scheduleID(t, call, isolationSchoolA, examA, `{"class_id":"cls-a","subject_id":"sub-a","exam_date":"2026-12-02"}`)
	markedA := scheduleID(t, call, isolationSchoolA, examA, `{"class_id":"cls-a","subject_id":"sub-m","exam_date":"2026-12-03"}`)
	schedB := scheduleID(t, call, isolationSchoolB, examB, isolationSched)
	if _, err := pool.Exec(ctx, `INSERT INTO exam_results (id, school_id, exam_id, exam_schedule_id, student_id, marks_obtained)
		VALUES ('res-1', $1, $2, $3, 'stu-1', 70)`, isolationSchoolA, examA, markedA); err != nil {
		t.Fatal(err)
	}

	notFound := []struct {
		name, school, path, kept string
	}{
		{"another school's paper through its own exam", isolationSchoolB, "/api/v1/exams/" + examA + "/schedules/" + schedA, schedA},
		{"another school's paper through the caller's exam", isolationSchoolB, "/api/v1/exams/" + examB + "/schedules/" + schedA, schedA},
		{"a paper of another exam of the same school", isolationSchoolA, "/api/v1/exams/" + otherExamA + "/schedules/" + schedA, schedA},
		{"an unknown paper", isolationSchoolA, "/api/v1/exams/" + examA + "/schedules/" + unknownExamID, schedA},
		{"an unknown exam", isolationSchoolB, "/api/v1/exams/" + unknownExamID + "/schedules/" + schedB, schedB},
	}
	var firstBody string
	for _, tc := range notFound {
		t.Run(tc.name+" answers 404 and removes nothing", func(t *testing.T) {
			status, body := isolationCall(t, call, http.MethodDelete, tc.path, tc.school, "")
			if status != http.StatusNotFound {
				t.Errorf("status %d, want 404; body %s", status, body)
			}
			if firstBody == "" {
				firstBody = body
			} else if body != firstBody {
				t.Errorf("body %s differs from %s (existence oracle)", body, firstBody)
			}
			if countSchedule(t, tc.kept) != 1 {
				t.Errorf("schedule %s was removed", tc.kept)
			}
		})
	}

	t.Run("a teacher is refused with 403", func(t *testing.T) {
		status, raw := assessmentCall(t, app, http.MethodDelete, "/api/v1/exams/"+examA+"/schedules/"+schedA, isolationSchoolA, "usr-teacher", "TEACHER", "")
		if status != http.StatusForbidden {
			t.Errorf("status %d, want 403; body %s", status, raw)
		}
		if countSchedule(t, schedA) != 1 {
			t.Error("teacher removed the schedule")
		}
	})

	t.Run("a paper with marks answers 409 and keeps the marks", func(t *testing.T) {
		status, body := isolationCall(t, call, http.MethodDelete, "/api/v1/exams/"+examA+"/schedules/"+markedA, isolationSchoolA, "")
		if status != http.StatusConflict {
			t.Errorf("status %d, want 409; body %s", status, body)
		}
		if countSchedule(t, markedA) != 1 {
			t.Error("schedule with marks was removed")
		}
	})

	t.Run("the admin removes their own paper", func(t *testing.T) {
		status, body := isolationCall(t, call, http.MethodDelete, "/api/v1/exams/"+examA+"/schedules/"+schedA, isolationSchoolA, "")
		if status != http.StatusOK {
			t.Fatalf("status %d, want 200; body %s", status, body)
		}
		if countSchedule(t, schedA) != 0 {
			t.Error("schedule is still stored")
		}
	})
}

// TestExamWritesRejectInvalidNameAndForeignScale checks the exam create and update validation that
// needs the database: a name longer than the 150-character column and a grading scale that is not
// the school's answer 400 with an apperr message, and an unknown and a foreign scale answer alike.
func TestExamWritesRejectInvalidNameAndForeignScale(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	defer cleanup()
	app, _, _, _ := newAssessmentSecurityApp(t, pool, &fakeMemberDirectory{})
	call := func(method, path, school, body string) (int, []byte) {
		return assessmentCall(t, app, method, path, school, "usr-admin-"+school, "SCHOOL_ADMIN", body)
	}
	scaleA := createdID(t, call, "/api/v1/exams/grading-scales", isolationSchoolA, isolationScale)
	examB := createdID(t, call, "/api/v1/exams", isolationSchoolB, isolationExamB)
	examBody := func(name string, scale string) string {
		b, _ := json.Marshal(map[string]string{
			"name": name, "academic_year_id": "yr-b", "exam_type": "MID_TERM",
			"start_date": "2026-12-01", "end_date": "2026-12-05", "grading_scale_id": scale,
		})
		return string(b)
	}
	khmer150 := strings.Repeat("ក", 150)

	tests := []struct {
		name, method, path, body string
		wantStatus               int
		wantError                string
	}{
		{"create with a 150-character Khmer name", http.MethodPost, "/api/v1/exams", examBody(khmer150, ""), http.StatusCreated, ""},
		{"create with a 151-character name", http.MethodPost, "/api/v1/exams", examBody(khmer150+"x", ""), http.StatusBadRequest, "exam name must be at most 150 characters"},
		{"update to a 151-character name", http.MethodPut, "/api/v1/exams/" + examB, `{"name":"` + strings.Repeat("a", 151) + `"}`, http.StatusBadRequest, "exam name must be at most 150 characters"},
		{"create with another school's scale", http.MethodPost, "/api/v1/exams", examBody("Final", scaleA), http.StatusBadRequest, "grading scale not found"},
		{"create with an unknown scale", http.MethodPost, "/api/v1/exams", examBody("Final", unknownExamID), http.StatusBadRequest, "grading scale not found"},
		{"update with another school's scale", http.MethodPut, "/api/v1/exams/" + examB, `{"grading_scale_id":"` + scaleA + `"}`, http.StatusBadRequest, "grading scale not found"},
		{"update with an unknown scale", http.MethodPut, "/api/v1/exams/" + examB, `{"grading_scale_id":"` + unknownExamID + `"}`, http.StatusBadRequest, "grading scale not found"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			status, raw := call(tc.method, tc.path, isolationSchoolB, tc.body)
			if status != tc.wantStatus {
				t.Fatalf("status %d, want %d; body %s", status, tc.wantStatus, raw)
			}
			if tc.wantError == "" {
				return
			}
			var envelope struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal(raw, &envelope); err != nil {
				t.Fatal(err)
			}
			if envelope.Error != tc.wantError {
				t.Errorf("error %q, want %q", envelope.Error, tc.wantError)
			}
		})
	}
}

type integrationScopeSource struct {
	scopes map[string]*academicclient.TeacherScope
}

func (s *integrationScopeSource) TeacherScope(_ context.Context, _ string, userID string) (*academicclient.TeacherScope, error) {
	if sc, ok := s.scopes[userID]; ok {
		return sc, nil
	}
	return &academicclient.TeacherScope{}, nil
}

func (s *integrationScopeSource) PeriodSlots(_ context.Context, _ string, _ string, _ string, _ string, _ string) (*academicclient.PeriodSlots, error) {
	return &academicclient.PeriodSlots{}, nil
}

// TestExamPublish_TeacherScopeAndPortal_Integration verifies teacher-scope publish authorization, outbox event
// emission, locked-once-published 409s, and portal exam visibility against real PostgreSQL.
func TestExamPublish_TeacherScopeAndPortal_Integration(t *testing.T) {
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

	scopeSrc := &integrationScopeSource{
		scopes: map[string]*academicclient.TeacherScope{
			"usr-whole": {
				StaffID:   "stf-whole",
				Grants:    []academicclient.TeacherGrant{{ClassID: "cls-1", SubjectID: "sub-math", Source: "mapping"}},
				ClassWide: []academicclient.ClassSubject{{ClassID: "cls-1", SubjectID: "sub-math"}},
			},
			"usr-one-sec": {
				StaffID: "stf-one-sec",
				Grants:  []academicclient.TeacherGrant{{ClassID: "cls-1", SectionID: "sec-a", SubjectID: "sub-math", Source: "mapping"}},
			},
		},
	}
	assessSvc := service.NewAssessmentService(repo, attRepo, repo, outboxStore).UseSubjectLookup(&fakeSubjectLookup{}).
		UseTeacherScope(service.NewTeacherScopeResolver(scopeSrc, nil)).
		UseTermLookup(&fakeTermLookup{})
	portalSvc := service.NewPortalService(assessSvc, service.NewAttendanceService(attRepo, attRepo, outboxStore).UseSubjectLookup(&fakeSubjectLookup{}), nil)

	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals(middleware.LocalTenantID, c.Get("X-Tenant-ID"))
		c.Locals(middleware.LocalUserID, c.Get("X-User-ID"))
		c.Locals(middleware.LocalUserRole, c.Get("X-User-Role"))
		return c.Next()
	})
	handler.NewAssessmentHTTPHandler(assessSvc).RegisterRoutes(app.Group("/api/v1"))

	call := func(tenant, user string, role rbac.Role, method, path, body string) int {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Tenant-ID", tenant)
		req.Header.Set("X-User-ID", user)
		req.Header.Set("X-User-Role", string(role))
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	const schoolA = "tenant-pub-a"
	const schoolB = "tenant-pub-b"
	ctx := context.Background()

	// Seed exams: exWhole (1 schedule), exMulti (2 schedules), exEmpty (0 schedules).
	exWhole, err := assessSvc.CreateExam(ctx, schoolA, service.CreateExamDTO{
		AcademicYearID: "ay-1", Name: "Math Midterm", ExamType: domain.ExamTypeMidTerm, StartDate: "2026-06-01", EndDate: "2026-06-02",
	})
	if err != nil {
		t.Fatal(err)
	}
	scWhole, err := assessSvc.CreateExamSchedule(ctx, schoolA, exWhole.ID, service.CreateExamScheduleDTO{
		ClassID: "cls-1", SubjectID: "sub-math", ExamDate: "2026-06-01", StartTime: "09:00", EndTime: "11:00", MaxMarks: 100, PassMarks: 40,
	})
	if err != nil {
		t.Fatal(err)
	}

	exMulti, err := assessSvc.CreateExam(ctx, schoolA, service.CreateExamDTO{
		AcademicYearID: "ay-1", Name: "Combined Final", ExamType: domain.ExamTypeFinal, StartDate: "2026-11-01", EndDate: "2026-11-02",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"sub-math", "sub-eng"} {
		if _, err := assessSvc.CreateExamSchedule(ctx, schoolA, exMulti.ID, service.CreateExamScheduleDTO{
			ClassID: "cls-1", SubjectID: sub, ExamDate: "2026-11-01", StartTime: "09:00", EndTime: "11:00", MaxMarks: 100, PassMarks: 40,
		}); err != nil {
			t.Fatal(err)
		}
	}

	exEmpty, err := assessSvc.CreateExam(ctx, schoolA, service.CreateExamDTO{
		AcademicYearID: "ay-1", Name: "Unscheduled", ExamType: domain.ExamTypeUnitTest, StartDate: "2026-07-01", EndDate: "2026-07-02",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Portal does not see exWhole before publish.
	beforePortal, err := portalSvc.ListPublishedExamsForStudent(ctx, schoolA, "cls-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(beforePortal) != 0 {
		t.Fatalf("portal saw %d exams before publish, want 0", len(beforePortal))
	}

	// Teacher-scope publish authorization:
	// 1. One schedule of another teacher's subject -> 403
	if st := call(schoolA, "usr-whole", rbac.RoleTeacher, http.MethodPost, "/api/v1/exams/"+exMulti.ID+"/publish", ""); st != http.StatusForbidden {
		t.Errorf("teacher missing one schedule: status = %d, want 403", st)
	}
	// 2. Teacher holds subject in only one section of a two-section class -> 403
	if st := call(schoolA, "usr-one-sec", rbac.RoleTeacher, http.MethodPost, "/api/v1/exams/"+exWhole.ID+"/publish", ""); st != http.StatusForbidden {
		t.Errorf("single-section teacher: status = %d, want 403", st)
	}
	// 3. No schedules -> 400
	if st := call(schoolA, "usr-admin", rbac.RoleSchoolAdmin, http.MethodPost, "/api/v1/exams/"+exEmpty.ID+"/publish", ""); st != http.StatusBadRequest {
		t.Errorf("no-schedules publish: status = %d, want 400", st)
	}
	// 4. Cross-tenant -> 404
	if st := call(schoolB, "usr-admin-b", rbac.RoleSchoolAdmin, http.MethodPost, "/api/v1/exams/"+exWhole.ID+"/publish", ""); st != http.StatusNotFound {
		t.Errorf("cross-tenant publish: status = %d, want 404", st)
	}

	// Verify 0 published events so far.
	var pubCount int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM outbox_events WHERE event_type = $1`, domain.EventExamPublished).Scan(&pubCount); err != nil {
		t.Fatal(err)
	}
	if pubCount != 0 {
		t.Fatalf("outbox published count before success = %d, want 0", pubCount)
	}

	// 5. Whole-class teacher publishes exWhole -> 200 and exactly 1 outbox event.
	if st := call(schoolA, "usr-whole", rbac.RoleTeacher, http.MethodPost, "/api/v1/exams/"+exWhole.ID+"/publish", ""); st != http.StatusOK {
		t.Fatalf("whole-class teacher publish: status = %d, want 200", st)
	}
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM outbox_events WHERE event_type = $1`, domain.EventExamPublished).Scan(&pubCount); err != nil {
		t.Fatal(err)
	}
	if pubCount != 1 {
		t.Fatalf("outbox published count = %d, want 1", pubCount)
	}

	// 6. Already published -> 409, no second event.
	if st := call(schoolA, "usr-admin", rbac.RoleSchoolAdmin, http.MethodPost, "/api/v1/exams/"+exWhole.ID+"/publish", ""); st != http.StatusConflict {
		t.Errorf("re-publish: status = %d, want 409", st)
	}
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM outbox_events WHERE event_type = $1`, domain.EventExamPublished).Scan(&pubCount); err != nil {
		t.Fatal(err)
	}
	if pubCount != 1 {
		t.Errorf("outbox published count after re-publish = %d, want 1", pubCount)
	}

	// 7. Locked once published -> 409 on PUT, POST schedule, DELETE schedule, POST marksheet.
	for _, r := range []struct{ method, path, body string }{
		{http.MethodPut, "/api/v1/exams/" + exWhole.ID, `{"name":"Edited"}`},
		{http.MethodPost, "/api/v1/exams/" + exWhole.ID + "/schedules", `{"class_id":"cls-1","subject_id":"sub-eng","exam_date":"2026-06-02"}`},
		{http.MethodDelete, "/api/v1/exams/" + exWhole.ID + "/schedules/" + scWhole.ID, ""},
		{http.MethodPost, "/api/v1/exams/" + exWhole.ID + "/marksheet", `{"exam_schedule_id":"` + scWhole.ID + `","entries":[{"student_id":"st-1","marks_obtained":90}]}`},
	} {
		if st := call(schoolA, "usr-admin", rbac.RoleSchoolAdmin, r.method, r.path, r.body); st != http.StatusConflict {
			t.Errorf("%s %s on published exam = %d, want 409", r.method, r.path, st)
		}
	}

	// 8. Portal now sees exWhole.
	afterPortal, err := portalSvc.ListPublishedExamsForStudent(ctx, schoolA, "cls-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(afterPortal) != 1 || afterPortal[0].ID != exWhole.ID {
		t.Errorf("portal after publish = %+v, want [%s]", afterPortal, exWhole.ID)
	}
}
