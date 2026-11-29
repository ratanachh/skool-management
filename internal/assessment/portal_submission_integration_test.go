package assessment_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/handler"
	"github.com/ratanachh/skool-management/internal/assessment/infrastructure"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	assessmentMigrations "github.com/ratanachh/skool-management/migrations/assessment"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// TestPortalSubmission_Integration drives the Student Portal submission routes against
// PostgreSQL with migrations applied (QA-INC1-30-01, FU-W4-18): only a PUBLISHED assignment of the
// student's own class and section accepts a submission, and every rejection writes no row.
func TestPortalSubmission_Integration(t *testing.T) {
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
	assessSvc := service.NewAssessmentService(repo, attRepo, repo, outboxStore)
	portalSvc := service.NewPortalService(assessSvc, service.NewAttendanceService(attRepo, attRepo, outboxStore), nil)

	const (
		schoolA = "tenant-a"
		schoolB = "tenant-b"
		class10 = "cls-10"
		class11 = "cls-11"
		secA    = "sec-a"
		secB    = "sec-b"
		student = "std-1"
		user    = "kc-std-1"
	)
	members := newFakeMembers()
	members.students[schoolA+"/"+student] = memberclient.Student{ID: student, SchoolID: schoolA, ClassID: class10, SectionID: secA}
	members.students[schoolB+"/"+student] = memberclient.Student{ID: student, SchoolID: schoolB, ClassID: class10, SectionID: secA}
	members.link(schoolA, user, "STUDENT", student)
	members.link(schoolB, user, "STUDENT", student)
	srv := memberclienttest.NewServer(t, members.serve)

	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("tenant_id", c.Get("X-Tenant-ID"))
		c.Locals("user_id", c.Get("X-User-ID"))
		c.Locals("user_role", c.Get("X-User-Role"))
		return c.Next()
	})
	handler.NewPortalHTTPHandler(assessSvc, portalSvc, memberclienttest.NewClient(srv.URL)).RegisterRoutes(app.Group("/api/v1"))

	due := time.Now().UTC().Add(48 * time.Hour)
	seed := func(schoolID string, id string, classID string, sectionID string, status domain.AssignmentStatus) {
		t.Helper()
		a := &domain.Assignment{
			ID: id, SchoolID: schoolID, ClassID: classID, SectionID: sectionID, SubjectID: "sub-math",
			TeacherID: "stf-1", Title: "Title " + id, DueDate: due, MaxMarks: 20, Status: status,
			CreatedAt: due, UpdatedAt: due,
		}
		if err := repo.CreateAssignment(ctx, a); err != nil {
			t.Fatalf("CreateAssignment(%s) failed: %v", id, err)
		}
	}
	pub := domain.AssignmentStatusPublished
	seed(schoolA, "a-class-wide", class10, "", pub)
	seed(schoolA, "a-sec-a", class10, secA, pub)
	seed(schoolA, "a-sec-b", class10, secB, pub)
	seed(schoolA, "a-draft", class10, "", domain.AssignmentStatusDraft)
	seed(schoolA, "a-closed", class10, "", domain.AssignmentStatusClosed)
	seed(schoolA, "a-class11", class11, "", pub)
	seed(schoolB, "b-only", class10, "", pub)

	countRows := func(t *testing.T) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM assignment_submissions WHERE school_id IN ($1, $2)`, schoolA, schoolB).Scan(&n); err != nil {
			t.Fatalf("count submissions: %v", err)
		}
		return n
	}

	valid := `{"submission_text":"integration answer","student_id":"std-spoofed"}`
	tests := []struct {
		name       string
		tenant     string
		id         string
		body       string
		wantStatus int
	}{
		{name: "own class PUBLISHED class-wide", tenant: schoolA, id: "a-class-wide", body: valid, wantStatus: 201},
		{name: "own section PUBLISHED", tenant: schoolA, id: "a-sec-a", body: valid, wantStatus: 201},
		{name: "resubmission", tenant: schoolA, id: "a-sec-a", body: `{"submission_text":"second answer"}`, wantStatus: 201},
		{name: "other section", tenant: schoolA, id: "a-sec-b", body: valid, wantStatus: 404},
		{name: "other class", tenant: schoolA, id: "a-class11", body: valid, wantStatus: 404},
		{name: "DRAFT", tenant: schoolA, id: "a-draft", body: valid, wantStatus: 404},
		{name: "CLOSED", tenant: schoolA, id: "a-closed", body: valid, wantStatus: 404},
		{name: "cross-school assignment", tenant: schoolA, id: "b-only", body: valid, wantStatus: 404},
		{name: "cross-school caller", tenant: schoolB, id: "a-class-wide", body: valid, wantStatus: 404},
		{name: "guessed ID", tenant: schoolA, id: "a-guessed", body: valid, wantStatus: 404},
		{name: "malformed JSON", tenant: schoolA, id: "a-class-wide", body: `{"submission_text":`, wantStatus: 400},
		{name: "empty payload", tenant: schoolA, id: "a-class-wide", body: `{}`, wantStatus: 400},
	}
	// Subtests run in order: the resubmission case relies on the own-section case before it.
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := countRows(t)
			got := doSubmissionRequest(t, app, submissionReq{method: http.MethodPost, path: submitPath(tt.id), user: user, tenant: tt.tenant, body: tt.body})
			if got.status != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", got.status, tt.wantStatus, got.body)
			}
			after := countRows(t)
			if tt.wantStatus != 201 {
				if after != before {
					t.Errorf("rejected submission wrote rows: %d -> %d", before, after)
				}
				if strings.Contains(got.body, "Title ") {
					t.Errorf("rejection leaked the assignment title: %s", got.body)
				}
				return
			}
			var obj map[string]any
			if err := json.Unmarshal(got.env.Data, &obj); err != nil {
				t.Fatalf("decode: %v; body %s", err, got.body)
			}
			assertKeySet(t, obj, []string{"assignment_id", "max_marks", "status", "submission_text", "submitted_at"})
			if obj["assignment_id"] != tt.id {
				t.Errorf("assignment_id = %v, want %s", obj["assignment_id"], tt.id)
			}
		})
	}

	t.Run("rows belong to the resolved student, resubmission updated in place", func(t *testing.T) {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM assignment_submissions WHERE school_id = $1 AND student_id = $2`, schoolA, student).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 2 {
			t.Errorf("rows for %s = %d, want 2", student, n)
		}
		if total := countRows(t); total != 2 {
			t.Errorf("total rows = %d, want 2 (no spoofed or cross-school rows)", total)
		}
		got := doSubmissionRequest(t, app, submissionReq{method: http.MethodGet, path: "/api/v1/student/homework/a-sec-a/submission", user: user, tenant: schoolA})
		if got.status != 200 || !strings.Contains(got.body, "second answer") {
			t.Errorf("GET own submission = %d %s, want 200 with the resubmitted text", got.status, got.body)
		}
		for _, leak := range []string{schoolA, student, "Title "} {
			if strings.Contains(got.body, leak) {
				t.Errorf("GET response contains %q: %s", leak, got.body)
			}
		}
	})
}

// scopeEnv is one PostgreSQL-backed Student Portal stack for submission-scoping tests.
type scopeEnv struct {
	pool      *pgxpool.Pool
	repo      *infrastructure.PostgresAssessmentRepository
	assessSvc *service.AssessmentService
	app       *fiber.App
}

const (
	scopeSchool  = "scope-school-a"
	scopeClass10 = "scope-cls-10"
	scopeClass11 = "scope-cls-11"
	scopeSection = "scope-sec-a"
	scopeStudent = "scope-std-1"
	scopeUser    = "scope-kc-std-1"
)

func newScopeEnv(t *testing.T, lookup service.SubjectLookup) *scopeEnv {
	t.Helper()
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	t.Cleanup(cleanup)
	repo, err := infrastructure.NewPostgresAssessmentRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresAssessmentRepository() failed: %v", err)
	}
	attRepo, err := infrastructure.NewPostgresAttendanceRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresAttendanceRepository() failed: %v", err)
	}
	outboxStore := outbox.NewStore()
	assessSvc := service.NewAssessmentService(repo, attRepo, repo, outboxStore)
	portalSvc := service.NewPortalService(assessSvc, service.NewAttendanceService(attRepo, attRepo, outboxStore), lookup)

	members := newFakeMembers()
	members.students[scopeSchool+"/"+scopeStudent] = memberclient.Student{ID: scopeStudent, SchoolID: scopeSchool, ClassID: scopeClass10, SectionID: scopeSection}
	members.link(scopeSchool, scopeUser, "STUDENT", scopeStudent)
	srv := memberclienttest.NewServer(t, members.serve)

	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("tenant_id", c.Get("X-Tenant-ID"))
		c.Locals("user_id", c.Get("X-User-ID"))
		c.Locals("user_role", c.Get("X-User-Role"))
		return c.Next()
	})
	handler.NewPortalHTTPHandler(assessSvc, portalSvc, memberclienttest.NewClient(srv.URL)).RegisterRoutes(app.Group("/api/v1"))
	return &scopeEnv{pool: pool, repo: repo, assessSvc: assessSvc, app: app}
}

func (e *scopeEnv) seed(t *testing.T, id string, classID string, subjectID string, status domain.AssignmentStatus) {
	t.Helper()
	due := time.Now().UTC().Add(48 * time.Hour)
	a := &domain.Assignment{
		ID: id, SchoolID: scopeSchool, ClassID: classID, SubjectID: subjectID,
		TeacherID: "stf-1", Title: "Title " + id, DueDate: due, MaxMarks: 20, Status: status,
		CreatedAt: due, UpdatedAt: due,
	}
	if err := e.repo.CreateAssignment(context.Background(), a); err != nil {
		t.Fatalf("CreateAssignment(%s) failed: %v", id, err)
	}
}

func (e *scopeEnv) rows(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM assignment_submissions WHERE school_id = $1`, scopeSchool).Scan(&n); err != nil {
		t.Fatalf("count submissions: %v", err)
	}
	return n
}

// homework returns the student's homework list keyed by assignment ID.
func (e *scopeEnv) homework(t *testing.T) map[string]domain.PortalHomeworkItem {
	t.Helper()
	got := doSubmissionRequest(t, e.app, submissionReq{method: http.MethodGet, path: "/api/v1/student/homework", user: scopeUser, tenant: scopeSchool})
	if got.status != http.StatusOK {
		t.Fatalf("GET /student/homework = %d, want 200; body %s", got.status, got.body)
	}
	var items []domain.PortalHomeworkItem
	if err := json.Unmarshal(got.env.Data, &items); err != nil {
		t.Fatalf("decode homework: %v; body %s", err, got.body)
	}
	out := make(map[string]domain.PortalHomeworkItem, len(items))
	for _, it := range items {
		out[it.Assignment.ID] = it
	}
	return out
}

// TestPortalSubmission_MergedSubjectNamesAndScoping checks that homework subject names and
// submission scoping hold together in one flow, with the subject lookup working and failing: only
// the own-class PUBLISHED assignment accepts a submission and is listed, with its subject name.
func TestPortalSubmission_MergedSubjectNamesAndScoping(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	tests := []struct {
		name     string
		lookup   *fakeSubjectLookup
		wantName string
	}{
		{name: "subject lookup ok", lookup: &fakeSubjectLookup{}, wantName: "Mathematics"},
		{name: "subject lookup fails", lookup: &fakeSubjectLookup{err: errors.New("academic down")}, wantName: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newScopeEnv(t, tt.lookup)
			e.seed(t, "scope-own", scopeClass10, "sub-math", domain.AssignmentStatusPublished)
			e.seed(t, "scope-other", scopeClass11, "sub-math", domain.AssignmentStatusPublished)
			e.seed(t, "scope-draft", scopeClass10, "sub-math", domain.AssignmentStatusDraft)

			body := `{"submission_text":"scope answer"}`
			for id, want := range map[string]int{"scope-own": 201, "scope-other": 404, "scope-draft": 404} {
				got := doSubmissionRequest(t, e.app, submissionReq{method: http.MethodPost, path: submitPath(id), user: scopeUser, tenant: scopeSchool, body: body})
				if got.status != want {
					t.Errorf("POST %s = %d, want %d; body %s", id, got.status, want, got.body)
				}
			}
			if n := e.rows(t); n != 1 {
				t.Errorf("submission rows = %d, want 1 (own class only)", n)
			}

			items := e.homework(t)
			if len(items) != 1 {
				t.Fatalf("homework items = %d, want 1 (own PUBLISHED only): %v", len(items), items)
			}
			own, ok := items["scope-own"]
			if !ok {
				t.Fatalf("own assignment missing from homework list: %v", items)
			}
			if own.Assignment.SubjectName != tt.wantName {
				t.Errorf("subject_name = %q, want %q", own.Assignment.SubjectName, tt.wantName)
			}
			if own.Submission == nil || own.Submission.Status != domain.SubmissionStatusSubmitted {
				t.Errorf("own submission = %+v, want SUBMITTED", own.Submission)
			}
		})
	}
}

// TestSubmission_GradedGuard_Integration proves FU-W7-1 against PostgreSQL with migrations
// applied: once a submission is GRADED, a resubmission through the Student Portal or the staff
// submit-on-behalf route answers 409 and leaves the row (content, status and grade) and the
// outbox untouched. An ungraded submission is still replaced in place.
func TestSubmission_GradedGuard_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	defer cleanup()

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

	const (
		school  = "tenant-graded"
		student = "std-g"
		user    = "kc-std-g"
	)
	members := newFakeMembers()
	members.students[school+"/"+student] = memberclient.Student{ID: student, SchoolID: school, ClassID: "cls-10"}
	members.link(school, user, "STUDENT", student)
	srv := memberclienttest.NewServer(t, members.serve)

	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("tenant_id", c.Get("X-Tenant-ID"))
		c.Locals("user_id", c.Get("X-User-ID"))
		role := c.Get("X-Staff-Role")
		if role == "" {
			role = c.Get("X-User-Role")
		}
		c.Locals("user_role", role)
		return c.Next()
	})
	api := app.Group("/api/v1")
	handler.NewPortalHTTPHandler(assessSvc, portalSvc, memberclienttest.NewClient(srv.URL)).RegisterRoutes(api)
	handler.NewAssessmentHTTPHandler(assessSvc).RegisterRoutes(api)

	due := time.Now().UTC().Add(48 * time.Hour)
	for _, id := range []string{"g-student", "g-staff", "u-student", "u-staff"} {
		a := &domain.Assignment{
			ID: id, SchoolID: school, ClassID: "cls-10", SubjectID: "sub-math", TeacherID: "stf-1",
			Title: "Title " + id, DueDate: due, MaxMarks: 20, Status: domain.AssignmentStatusPublished,
			CreatedAt: due, UpdatedAt: due,
		}
		if err := repo.CreateAssignment(ctx, a); err != nil {
			t.Fatalf("CreateAssignment(%s): %v", id, err)
		}
	}

	type row struct {
		ID, Status, Text, Feedback, GradedBy string
		Marks                                *float64
		GradedAt                             *time.Time
		SubmittedAt, UpdatedAt               time.Time
	}
	load := func(t *testing.T, assignmentID string) row {
		t.Helper()
		var r row
		err := pool.QueryRow(ctx, `
			SELECT id, status, COALESCE(submission_text, ''), COALESCE(feedback, ''), COALESCE(graded_by, ''),
				marks_obtained, graded_at, submitted_at, updated_at
			FROM assignment_submissions
			WHERE school_id = $1 AND assignment_id = $2 AND student_id = $3`,
			school, assignmentID, student).Scan(&r.ID, &r.Status, &r.Text, &r.Feedback, &r.GradedBy, &r.Marks, &r.GradedAt, &r.SubmittedAt, &r.UpdatedAt)
		if err != nil {
			t.Fatalf("load submission %s: %v", assignmentID, err)
		}
		return r
	}
	outboxRows := func(t *testing.T) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	submitStudent := func(t *testing.T, assignmentID string, text string) portalResp {
		t.Helper()
		return doSubmissionRequest(t, app, submissionReq{method: http.MethodPost, path: submitPath(assignmentID), user: user, tenant: school, body: `{"submission_text":"` + text + `"}`})
	}
	submitStaff := func(t *testing.T, assignmentID string, text string) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/assignments/"+assignmentID+"/submissions",
			strings.NewReader(`{"student_id":"`+student+`","submission_text":"`+text+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Tenant-ID", school)
		req.Header.Set("X-User-ID", "kc-teacher")
		// The staff path as SCHOOL_ADMIN: this test is about the graded guard; teacher scope
		// on this route is covered by teacher_scope_integration_test.go.
		req.Header.Set("X-Staff-Role", "SCHOOL_ADMIN")
		resp, err := app.Test(req, 10000)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	// Every assignment gets a first submission from the student; the g-* ones are then graded.
	for _, id := range []string{"g-student", "g-staff", "u-student", "u-staff"} {
		if got := submitStudent(t, id, "first answer"); got.status != http.StatusCreated {
			t.Fatalf("first submit %s = %d %s", id, got.status, got.body)
		}
	}
	for _, id := range []string{"g-student", "g-staff"} {
		if err := repo.GradeSubmission(ctx, school, load(t, id).ID, 17, "well done", "stf-1"); err != nil {
			t.Fatalf("GradeSubmission(%s): %v", id, err)
		}
	}

	tests := []struct {
		name       string
		id         string
		submit     func(t *testing.T) int
		wantStatus int
	}{
		{name: "student resubmits graded", id: "g-student", wantStatus: http.StatusConflict, submit: func(t *testing.T) int {
			got := submitStudent(t, "g-student", "second answer")
			if got.status == http.StatusConflict && (got.env.Success || !strings.Contains(got.body, "already been graded")) {
				t.Errorf("409 body must carry the domain message: %s", got.body)
			}
			return got.status
		}},
		{name: "staff resubmits graded", id: "g-staff", wantStatus: http.StatusConflict, submit: func(t *testing.T) int {
			return submitStaff(t, "g-staff", "second answer")
		}},
		{name: "student resubmits ungraded", id: "u-student", wantStatus: http.StatusCreated, submit: func(t *testing.T) int {
			return submitStudent(t, "u-student", "second answer").status
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := load(t, tt.id)
			events := outboxRows(t)
			if got := tt.submit(t); got != tt.wantStatus {
				t.Fatalf("status = %d, want %d", got, tt.wantStatus)
			}
			after := load(t, tt.id)
			if tt.wantStatus == http.StatusConflict {
				if !after.SubmittedAt.Equal(before.SubmittedAt) || !after.UpdatedAt.Equal(before.UpdatedAt) ||
					after.Text != before.Text || after.Status != string(domain.SubmissionStatusGraded) ||
					after.Marks == nil || *after.Marks != 17 || after.Feedback != "well done" || after.GradedBy != "stf-1" ||
					after.GradedAt == nil || !after.GradedAt.Equal(*before.GradedAt) {
					t.Errorf("graded row changed:\nbefore %+v\nafter  %+v", before, after)
				}
				if n := outboxRows(t); n != events {
					t.Errorf("outbox events %d -> %d, want none written", events, n)
				}
				return
			}
			if after.Text != "second answer" || after.ID != before.ID || after.Status == string(domain.SubmissionStatusGraded) {
				t.Errorf("ungraded row not replaced in place: %+v", after)
			}
			if n := outboxRows(t); n != events+1 {
				t.Errorf("outbox events %d -> %d, want one more", events, n)
			}
		})
	}

	// The staff path on an ungraded row: the write goes through (the read-back after a resubmission
	// is FU-W7-4 (1), out of scope here), so only the stored row is asserted.
	t.Run("staff resubmits ungraded", func(t *testing.T) {
		if got := submitStaff(t, "u-staff", "second answer"); got == http.StatusConflict {
			t.Fatalf("ungraded staff resubmission answered 409")
		}
		if r := load(t, "u-staff"); r.Text != "second answer" {
			t.Errorf("ungraded row not rewritten by staff: %+v", r)
		}
	})
}

// changeAfterRead runs a change right after the service read the assignment, so it always falls
// between that read and the write.
type changeAfterRead struct {
	*infrastructure.PostgresAssessmentRepository
	change func()
}

func (r *changeAfterRead) GetAssignment(ctx context.Context, schoolID string, id string) (*domain.Assignment, error) {
	a, err := r.PostgresAssessmentRepository.GetAssignment(ctx, schoolID, id)
	r.change()
	return a, err
}

func (e *guardEnv) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := e.pool.Exec(context.Background(), sql, args...); err != nil {
		t.Errorf("%s: %v", sql, err)
	}
}

func TestHandInRefusedWhenHomeworkChangesBetweenReadAndWrite_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	e := newGuardEnv(t)
	ctx := context.Background()
	tests := []struct {
		name   string
		change string
		want   error
	}{
		{"closed", `UPDATE assignments SET status = 'CLOSED' WHERE id = $1 AND school_id = $2`, domain.ErrAssignmentClosed},
		{"unpublished", `UPDATE assignments SET status = 'DRAFT' WHERE id = $1 AND school_id = $2`, domain.ErrAssignmentClosed},
		{"moved to another class", `UPDATE assignments SET class_id = 'cls-else' WHERE id = $1 AND school_id = $2`, domain.ErrAssignmentClosed},
		{"moved to another section", `UPDATE assignments SET section_id = 'sec-else' WHERE id = $1 AND school_id = $2`, domain.ErrAssignmentClosed},
		{"moved to another school", `UPDATE assignments SET school_id = 'school-else' WHERE id = $1 AND school_id = $2`, domain.ErrAssignmentClosed},
		{"deleted", `DELETE FROM assignments WHERE id = $1 AND school_id = $2`, domain.ErrAssignmentClosed},
		{"still open, class-wide as an empty section", `UPDATE assignments SET section_id = '' WHERE id = $1 AND school_id = $2`, nil},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := fmt.Sprintf("between-%d", i)
			e.assignment(t, guardSchoolA, id, time.Now().Add(48*time.Hour))
			repo := &changeAfterRead{PostgresAssessmentRepository: e.repo, change: func() { e.exec(t, tt.change, id, guardSchoolA) }}
			svc := service.NewAssessmentService(repo, nil, e.repo, outbox.NewStore())
			portal := service.NewPortalService(svc, nil, nil)
			events := e.count(t, `SELECT count(*) FROM outbox_events`)

			_, err := portal.SubmitStudentHomework(ctx, guardSchoolA, guardStudent, guardClass, "", id, service.SubmitAssignmentDTO{SubmissionText: "answer"})
			if !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
			wantRows := 0
			if tt.want == nil {
				wantRows = 1
			}
			if n := e.count(t, `SELECT count(*) FROM assignment_submissions WHERE assignment_id = $1`, id); n != wantRows {
				t.Errorf("rows = %d, want %d", n, wantRows)
			}
			if n := e.count(t, `SELECT count(*) FROM outbox_events`) - events; n != wantRows {
				t.Errorf("events = %d, want %d", n, wantRows)
			}
		})
	}

	t.Run("late is decided by the due date of the locked row", func(t *testing.T) {
		e.assignment(t, guardSchoolA, "between-due", time.Now().Add(48*time.Hour))
		repo := &changeAfterRead{PostgresAssessmentRepository: e.repo, change: func() {
			e.exec(t, `UPDATE assignments SET due_date = NOW() - INTERVAL '1 day' WHERE id = 'between-due'`)
		}}
		portal := service.NewPortalService(service.NewAssessmentService(repo, nil, e.repo, outbox.NewStore()), nil, nil)
		sub, err := portal.SubmitStudentHomework(ctx, guardSchoolA, guardStudent, guardClass, "", "between-due", service.SubmitAssignmentDTO{SubmissionText: "answer"})
		if err != nil || sub.Status != domain.SubmissionStatusLate {
			t.Errorf("submission = %+v, %v, want LATE", sub, err)
		}
	})
}

// TestClosedAndGradedGuardsHoldInBothLockOrders_Integration overlaps a hand-in with a close and a
// grade in both orders: each guard holds and nobody deadlocks.
func TestClosedAndGradedGuardsHoldInBothLockOrders_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	e := newGuardEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	handIn := func(id string, text string) error {
		_, err := e.portalSvc.SubmitStudentHomework(ctx, guardSchoolA, guardStudent, guardClass, "", id, service.SubmitAssignmentDTO{SubmissionText: text})
		return err
	}
	closeHomework := func(id string) error {
		a, err := e.repo.GetAssignment(ctx, guardSchoolA, id)
		if err != nil {
			return err
		}
		a.Status = domain.AssignmentStatusClosed
		return e.repo.UpdateAssignment(ctx, a)
	}
	begin := func(t *testing.T) pgx.Tx {
		t.Helper()
		tx, err := e.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
		return tx
	}

	t.Run("close takes the lock first", func(t *testing.T) {
		for _, graded := range []bool{false, true} {
			id := fmt.Sprintf("close-first-%v", graded)
			e.assignment(t, guardSchoolA, id, time.Now().Add(48*time.Hour))
			var before guardRow
			if graded {
				before = e.submitAndGrade(t, id)
			}
			tx := begin(t)
			if _, err := tx.Exec(ctx, `UPDATE assignments SET status = 'CLOSED' WHERE id = $1 AND school_id = $2`, id, guardSchoolA); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- handIn(id, "sneaky") }()
			waitBlocked(t, e.pool, 1)
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-done; !errors.Is(err, domain.ErrAssignmentClosed) {
				t.Errorf("graded=%v: hand-in err = %v, want ErrAssignmentClosed", graded, err)
			}
			if graded {
				assertGradedUnchanged(t, before, e.load(t, guardSchoolA, id))
			} else if n := e.count(t, `SELECT count(*) FROM assignment_submissions WHERE assignment_id = $1`, id); n != 0 {
				t.Errorf("rows = %d, want 0", n)
			}
		}
	})

	// The hand-in holds the assignment row and waits for the submission row; the close then waits
	// for the hand-in.
	t.Run("hand-in takes the lock first", func(t *testing.T) {
		for _, graded := range []bool{false, true} {
			id := fmt.Sprintf("hand-in-first-%v", graded)
			e.assignment(t, guardSchoolA, id, time.Now().Add(48*time.Hour))
			if err := handIn(id, "first"); err != nil {
				t.Fatal(err)
			}
			tx := begin(t)
			if _, err := tx.Exec(ctx, `UPDATE assignment_submissions SET status = 'GRADED', marks_obtained = 17 WHERE assignment_id = $1 AND school_id = $2`, id, guardSchoolA); err != nil {
				t.Fatal(err)
			}
			submitted, closed := make(chan error, 1), make(chan error, 1)
			go func() { submitted <- handIn(id, "second") }()
			waitBlocked(t, e.pool, 1)
			go func() { closed <- closeHomework(id) }()
			waitBlocked(t, e.pool, 2)
			wantErr, wantText := error(nil), "second"
			var err error
			if graded {
				wantErr, wantText = domain.ErrSubmissionAlreadyGraded, "first"
				err = tx.Commit(ctx)
			} else {
				err = tx.Rollback(ctx)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := <-submitted; !errors.Is(err, wantErr) {
				t.Errorf("graded=%v: hand-in err = %v, want %v", graded, err, wantErr)
			}
			if err := <-closed; err != nil {
				t.Errorf("graded=%v: close err = %v", graded, err)
			}
			if r := e.load(t, guardSchoolA, id); r.Text != wantText {
				t.Errorf("graded=%v: text = %q, want %q", graded, r.Text, wantText)
			}
		}
	})

	t.Run("hand-in, grade, close and delete together never deadlock", func(t *testing.T) {
		for i := range 25 {
			id := fmt.Sprintf("together-%02d", i)
			e.assignment(t, guardSchoolA, id, time.Now().Add(48*time.Hour))
			if err := handIn(id, "first"); err != nil {
				t.Fatal(err)
			}
			subID := e.load(t, guardSchoolA, id).ID
			ops := []func() error{
				func() error { return handIn(id, "second") },
				func() error { return closeHomework(id) },
				func() error {
					_, err := e.assessSvc.GradeSubmission(ctx, adminCaller(guardSchoolA), subID, service.GradeSubmissionDTO{MarksObtained: 17})
					return err
				},
			}
			if i%2 == 1 {
				ops = append(ops, func() error { return e.repo.DeleteAssignment(ctx, guardSchoolA, id) })
			}
			errs := make([]error, len(ops))
			var wg sync.WaitGroup
			start := make(chan struct{})
			for n, op := range ops {
				wg.Add(1)
				go func() { defer wg.Done(); <-start; errs[n] = op() }()
			}
			close(start)
			wg.Wait()
			for _, err := range errs {
				known := err == nil || errors.Is(err, domain.ErrAssignmentClosed) || errors.Is(err, domain.ErrAssignmentNotFound) ||
					errors.Is(err, domain.ErrSubmissionAlreadyGraded) || errors.Is(err, domain.ErrSubmissionNotFound)
				if !known {
					t.Errorf("%s: unexpected error %v", id, err)
				}
			}
			if len(ops) == 3 {
				if r := e.load(t, guardSchoolA, id); r.Status != "GRADED" || r.Marks == nil || *r.Marks != 17 {
					t.Errorf("%s: grade lost: %+v", id, r)
				}
			}
		}
	})
}

func (e *guardEnv) handInAs(ctx context.Context, student string, id string, section string) error {
	_, err := e.portalSvc.SubmitStudentHomework(ctx, guardSchoolA, student, guardClass, section, id, service.SubmitAssignmentDTO{SubmissionText: "answer"})
	return err
}

func (e *guardEnv) submissionEvents(t *testing.T, id string) int {
	t.Helper()
	return e.count(t, `SELECT count(*) FROM outbox_events WHERE event_type = $2 AND payload::text LIKE '%"' || $1::text || '"%'`, id, domain.EventSubmissionCreated)
}

// A change that is committed while the hand-in waits for the row must be judged on the new row.
func TestHandInWaitingForAnUncommittedChangeIsJudgedOnTheCommittedRow_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	e := newGuardEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	tests := []struct {
		name     string
		change   string
		rollback bool
		want     error
	}{
		{"unpublished", `UPDATE assignments SET status = 'DRAFT' WHERE id = $1`, false, domain.ErrAssignmentClosed},
		{"closed", `UPDATE assignments SET status = 'CLOSED' WHERE id = $1`, false, domain.ErrAssignmentClosed},
		{"closed but rolled back", `UPDATE assignments SET status = 'CLOSED' WHERE id = $1`, true, nil},
		{"class moved", `UPDATE assignments SET class_id = 'cls-else' WHERE id = $1`, false, domain.ErrAssignmentClosed},
		{"section moved", `UPDATE assignments SET section_id = 'sec-else' WHERE id = $1`, false, domain.ErrAssignmentClosed},
		{"section set to the pupil's", `UPDATE assignments SET section_id = 'sec-mine' WHERE id = $1`, false, nil},
		{"school moved", `UPDATE assignments SET school_id = 'school-else' WHERE id = $1`, false, domain.ErrAssignmentClosed},
		{"deleted", `DELETE FROM assignments WHERE id = $1`, false, domain.ErrAssignmentClosed},
		{"made class-wide with an empty section", `UPDATE assignments SET section_id = '' WHERE id = $1`, false, nil},
		{"unrelated edit", `UPDATE assignments SET title = 'new' WHERE id = $1`, false, nil},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := fmt.Sprintf("waiting-%d", i)
			e.assignment(t, guardSchoolA, id, time.Now().Add(48*time.Hour))
			tx, err := e.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(context.Background()) }()
			if _, err := tx.Exec(ctx, tt.change, id); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- e.handInAs(ctx, guardStudent, id, "sec-mine") }()
			waitBlocked(t, e.pool, 1)
			if tt.rollback {
				err = tx.Rollback(ctx)
			} else {
				err = tx.Commit(ctx)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := <-done; !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
			want := 0
			if tt.want == nil {
				want = 1
			}
			if n := e.count(t, `SELECT count(*) FROM assignment_submissions WHERE assignment_id = $1`, id); n != want {
				t.Errorf("rows = %d, want %d", n, want)
			}
			if n := e.submissionEvents(t, id); n != want {
				t.Errorf("events = %d, want %d", n, want)
			}
		})
	}
}

// Graded work that is refused, for either reason, publishes no event.
func TestRefusedHandInOfGradedWorkPublishesNothing_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	e := newGuardEnv(t)
	e.assignment(t, guardSchoolA, "graded-quiet", time.Now().Add(48*time.Hour))
	before := e.submitAndGrade(t, "graded-quiet")
	events := e.count(t, `SELECT count(*) FROM outbox_events`)
	if err := e.handInAs(context.Background(), guardStudent, "graded-quiet", ""); !errors.Is(err, domain.ErrSubmissionAlreadyGraded) {
		t.Errorf("graded: err = %v", err)
	}
	e.exec(t, `UPDATE assignments SET status = 'CLOSED' WHERE id = 'graded-quiet'`)
	if err := e.handInAs(context.Background(), guardStudent, "graded-quiet", ""); !errors.Is(err, domain.ErrAssignmentNotFound) {
		t.Errorf("graded and closed: err = %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM outbox_events`); n != events {
		t.Errorf("events = %d, want %d", n, events)
	}
	assertGradedUnchanged(t, before, e.load(t, guardSchoolA, "graded-quiet"))
}

// Many pupils hand in while the teacher closes: the close gets through, and nothing that starts
// after it is written.
func TestCloseGetsThroughManyHandIns_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	e := newGuardEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	e.assignment(t, guardSchoolA, "busy", time.Now().Add(48*time.Hour))
	var closed atomic.Bool
	var accepted, refused, late atomic.Int64
	var wg sync.WaitGroup
	for w := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; ctx.Err() == nil; n++ {
				after := closed.Load()
				err := e.handInAs(ctx, fmt.Sprintf("std-%d-%d", w, n), "busy", "")
				switch {
				case err == nil && after:
					late.Add(1)
				case err == nil:
					accepted.Add(1)
				case errors.Is(err, domain.ErrAssignmentClosed), errors.Is(err, domain.ErrAssignmentNotFound):
					refused.Add(1)
					return
				default:
					t.Errorf("hand-in: %v", err)
					return
				}
			}
		}()
	}
	time.Sleep(500 * time.Millisecond)
	start := time.Now()
	e.exec(t, `UPDATE assignments SET status = 'CLOSED' WHERE id = $1 AND school_id = $2`, "busy", guardSchoolA)
	took := time.Since(start)
	closed.Store(true)
	wg.Wait()
	t.Logf("accepted %d, refused %d, close took %s", accepted.Load(), refused.Load(), took)
	if took > 10*time.Second {
		t.Errorf("close waited %s", took)
	}
	if late.Load() != 0 {
		t.Errorf("%d hand-ins accepted after the close", late.Load())
	}
	rows := e.count(t, `SELECT count(*) FROM assignment_submissions WHERE assignment_id = 'busy'`)
	if rows != int(accepted.Load()) || e.submissionEvents(t, "busy") != rows {
		t.Errorf("rows %d, events %d, accepted %d", rows, e.submissionEvents(t, "busy"), accepted.Load())
	}
}

// Publish, close, edit, grade, delete and several pupils (one of them twice) all at once.
func TestHandInsAndTeacherActionsTogetherKeepRowsAndEventsEqual_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	e := newGuardEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	for i := range 40 {
		id := fmt.Sprintf("mixed-%02d", i)
		deletes := i%4 == 3
		e.assignment(t, guardSchoolA, id, time.Now().Add(48*time.Hour))
		if err := e.handInAs(ctx, guardStudent, id, ""); err != nil {
			t.Fatal(err)
		}
		subID := e.load(t, guardSchoolA, id).ID
		set := func(status domain.AssignmentStatus) error {
			a, err := e.repo.GetAssignment(ctx, guardSchoolA, id)
			if err != nil {
				return err
			}
			a.Status = status
			return e.repo.UpdateAssignment(ctx, a)
		}
		var accepted atomic.Int64
		accepted.Store(1)
		submit := func(student string) func() error {
			return func() error {
				err := e.handInAs(ctx, student, id, "")
				// The answer is read back after the commit, so a delete in between makes a written
				// hand-in answer "not found". The event count below still has to match exactly.
				if err == nil || (deletes && errors.Is(err, domain.ErrSubmissionNotFound)) {
					accepted.Add(1)
				}
				return err
			}
		}
		ops := []func() error{
			submit(guardStudent), submit(guardStudent), submit("std-b"), submit("std-c"),
			func() error { return set(domain.AssignmentStatusClosed) },
			func() error { return set(domain.AssignmentStatusPublished) },
			func() error { return set(domain.AssignmentStatusDraft) },
			func() error {
				_, err := e.assessSvc.GradeSubmission(ctx, adminCaller(guardSchoolA), subID, service.GradeSubmissionDTO{MarksObtained: 17})
				return err
			},
		}
		if deletes {
			ops = append(ops, func() error { return e.repo.DeleteAssignment(ctx, guardSchoolA, id) })
		}
		var wg sync.WaitGroup
		for _, op := range ops {
			wg.Add(1)
			go func() {
				defer wg.Done()
				err := op()
				if err != nil && !errors.Is(err, domain.ErrAssignmentClosed) && !errors.Is(err, domain.ErrAssignmentNotFound) &&
					!errors.Is(err, domain.ErrSubmissionAlreadyGraded) && (!deletes || !errors.Is(err, domain.ErrSubmissionNotFound)) {
					t.Errorf("%s: unexpected error %v", id, err)
				}
			}()
		}
		wg.Wait()
		if n := e.submissionEvents(t, id); n != int(accepted.Load()) {
			t.Errorf("%s: events = %d, accepted = %d", id, n, accepted.Load())
		}
		if !deletes {
			if r := e.load(t, guardSchoolA, id); r.Status != "GRADED" || r.Marks == nil || *r.Marks != 17 {
				t.Errorf("%s: grade lost: %+v", id, r)
			}
		}
	}

	// The rounds above overlap by luck. These overlaps are forced, so each guard is proved every run.
	refused := func(name string, id string, want error, handIn func() error) {
		t.Helper()
		graded := e.load(t, guardSchoolA, id)
		rows, events := e.count(t, `SELECT count(*) FROM assignment_submissions WHERE assignment_id = $1`, id), e.submissionEvents(t, id)
		if err := handIn(); !errors.Is(err, want) {
			t.Errorf("%s: err = %v, want %v", name, err, want)
		}
		if n := e.count(t, `SELECT count(*) FROM assignment_submissions WHERE assignment_id = $1`, id); n != rows {
			t.Errorf("%s: rows = %d, want %d", name, n, rows)
		}
		if n := e.submissionEvents(t, id); n != events {
			t.Errorf("%s: events = %d, want %d", name, n, events)
		}
		assertGradedUnchanged(t, graded, e.load(t, guardSchoolA, id))
	}
	graded := func(id string) string {
		e.assignment(t, guardSchoolA, id, time.Now().Add(48*time.Hour))
		e.submitAndGrade(t, id)
		return id
	}

	id := graded("forced-graded")
	refused("graded", id, domain.ErrSubmissionAlreadyGraded, func() error { return e.handInAs(ctx, guardStudent, id, "") })

	id = graded("forced-closed")
	refused("closed between the read and the write", id, domain.ErrAssignmentClosed, func() error {
		repo := &changeAfterRead{PostgresAssessmentRepository: e.repo, change: func() {
			e.exec(t, `UPDATE assignments SET status = 'CLOSED' WHERE id = $1`, id)
		}}
		portal := service.NewPortalService(service.NewAssessmentService(repo, nil, e.repo, outbox.NewStore()), nil, nil)
		_, err := portal.SubmitStudentHomework(ctx, guardSchoolA, "std-b", guardClass, "", id, service.SubmitAssignmentDTO{SubmissionText: "late"})
		return err
	})

	id = graded("forced-wait")
	refused("close not committed yet", id, domain.ErrAssignmentClosed, func() error {
		tx, err := e.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(context.Background()) }()
		if _, err := tx.Exec(ctx, `UPDATE assignments SET status = 'CLOSED' WHERE id = $1`, id); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- e.handInAs(ctx, "std-b", id, "") }()
		waitBlocked(t, e.pool, 1)
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		return <-done
	})
}

// Two pupils of one class never wait for each other, and the HTTP answer to a late close is a 409
// that says so and nothing else.
func TestHandInLockIsSharedAndLateCloseAnswersConflict_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	e := newGuardEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	e.assignment(t, guardSchoolA, "shared", time.Now().Add(48*time.Hour))
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, `SELECT 1 FROM assignments WHERE id = 'shared' FOR SHARE`); err != nil {
		t.Fatal(err)
	}
	short, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	if err := e.handInAs(short, guardStudent, "shared", ""); err != nil {
		t.Errorf("a hand-in waits for another pupil's: %v", err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}

	e.assignment(t, guardSchoolA, "late-close", time.Now().Add(48*time.Hour))
	closing, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closing.Rollback(context.Background()) }()
	if _, err := closing.Exec(ctx, `UPDATE assignments SET status = 'CLOSED' WHERE id = 'late-close'`); err != nil {
		t.Fatal(err)
	}
	done := make(chan portalResp, 1)
	go func() { done <- e.submitStudent(t, guardUserA, guardSchoolA, "late-close", "x") }()
	waitBlocked(t, e.pool, 1)
	if err := closing.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if got := <-done; got.status != http.StatusConflict || !strings.Contains(got.body, `"this homework is closed"`) || strings.Contains(got.body, "record submission") {
		t.Errorf("late close answers %d %s", got.status, got.body)
	}
}
