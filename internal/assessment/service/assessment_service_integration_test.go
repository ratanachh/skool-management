package service_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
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
	assessSvc := service.NewAssessmentService(repo, attRepo, repo, outboxStore).UseSubjectLookup(&fakeSubjectLookup{})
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

// TestStaffResubmissionReadsBackStoredRow covers the staff resubmission read-back: the upsert keeps the first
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

// TestGradePrecondition_RaceWithResubmission_Integration races a guarded grade (carrying the
// submitted_at the teacher saw) against the student's resubmission, many times. Whatever the
// interleaving, exactly one side wins and the row is consistent: either GRADED with the original
// submitted_at and text (the resubmission refused as already graded), or the new SUBMITTED work
// with no marks (the grade refused with ErrSubmissionChanged and no graded event). A grade on work
// the teacher never saw is the failure this guards against.
func TestGradePrecondition_RaceWithResubmission_Integration(t *testing.T) {
	e := newSubmissionEnv(t)
	ctx := context.Background()
	e.assignment(t, submissionSchoolA, "asg-race", time.Now().Add(48*time.Hour))

	const rounds = 40
	outcomes := map[string]int{}
	for i := range rounds {
		student := fmt.Sprintf("std-race-%d", i)
		first, err := e.assessSvc.SubmitAssignment(ctx, adminCaller(submissionSchoolA), "asg-race", service.SubmitAssignmentDTO{StudentID: student, SubmissionText: "v1"})
		if err != nil {
			t.Fatalf("round %d first submit: %v", i, err)
		}
		seen := first.SubmittedAt

		var gradeErr, resubmitErr error
		var wg sync.WaitGroup
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, gradeErr = e.assessSvc.GradeSubmission(ctx, adminCaller(submissionSchoolA), first.ID, service.GradeSubmissionDTO{MarksObtained: 15, Feedback: "ok", GradedBy: "stf-1", ExpectedSubmittedAt: &seen})
		}()
		go func() {
			defer wg.Done()
			<-start
			_, resubmitErr = e.assessSvc.SubmitAssignment(ctx, adminCaller(submissionSchoolA), "asg-race", service.SubmitAssignmentDTO{StudentID: student, SubmissionText: "v2"})
		}()
		close(start)
		wg.Wait()

		row := e.stored(t, submissionSchoolA, first.ID)
		events := e.gradedEvents(t, first.ID)
		switch {
		case gradeErr == nil && errors.Is(resubmitErr, domain.ErrSubmissionAlreadyGraded):
			outcomes["grade first"]++
			if row.status != "GRADED" || !row.submittedAt.Equal(seen) || row.text != "v1" || row.marks == nil || *row.marks != 15 || events != 1 {
				t.Errorf("round %d grade won but row = %+v, graded events %d; want GRADED v1 at %v with 15 marks and 1 event", i, row, events, seen)
			}
		case errors.Is(gradeErr, domain.ErrSubmissionChanged) && resubmitErr == nil:
			outcomes["resubmit first"]++
			if row.status != "SUBMITTED" || row.submittedAt.Equal(seen) || row.text != "v2" || row.marks != nil || events != 0 {
				t.Errorf("round %d resubmission won but row = %+v, graded events %d; want SUBMITTED v2, no marks, no event", i, row, events)
			}
		default:
			t.Errorf("round %d: grade err %v, resubmit err %v; want exactly one side to win (row %+v)", i, gradeErr, resubmitErr, row)
		}
	}
	t.Logf("race outcomes over %d rounds: %v", rounds, outcomes)
}

// TestGradePrecondition_ResubmitCommitsWhileGradeWaits_Integration forces the worst interleaving
// deterministically: a resubmission holds the row lock, the guarded grade starts and blocks on it,
// then the resubmission commits a new submitted_at. The grade must re-check its precondition on
// the committed row (409, nothing written, no event). A read-then-write check would grade the new
// work here.
func TestGradePrecondition_ResubmitCommitsWhileGradeWaits_Integration(t *testing.T) {
	e := newSubmissionEnv(t)
	ctx := context.Background()
	e.assignment(t, submissionSchoolA, "asg-lock", time.Now().Add(48*time.Hour))
	first, err := e.assessSvc.SubmitAssignment(ctx, adminCaller(submissionSchoolA), "asg-lock", service.SubmitAssignmentDTO{StudentID: "std-1", SubmissionText: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	seen := first.SubmittedAt

	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE assignment_submissions SET submitted_at = submitted_at + interval '1 second', submission_text = 'v2', updated_at = NOW() WHERE id = $1 AND school_id = $2`, first.ID, submissionSchoolA); err != nil {
		t.Fatal(err)
	}

	gradeDone := make(chan error, 1)
	go func() {
		_, err := e.assessSvc.GradeSubmission(ctx, adminCaller(submissionSchoolA), first.ID, service.GradeSubmissionDTO{MarksObtained: 18, GradedBy: "stf-1", ExpectedSubmittedAt: &seen})
		gradeDone <- err
	}()

	// Wait until the grade's UPDATE is blocked on the row lock.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting int
		if err := e.pool.QueryRow(ctx, `SELECT COUNT(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND query ILIKE '%UPDATE assignment_submissions%'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		select {
		case err := <-gradeDone:
			t.Fatalf("grade finished before the resubmission committed (err %v): it did not wait on the row", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the grade never blocked on the row lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	select {
	case err := <-gradeDone:
		if !errors.Is(err, domain.ErrSubmissionChanged) {
			t.Fatalf("grade after a resubmission committed under it = %v, want ErrSubmissionChanged", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("grade did not finish after the resubmission committed")
	}
	row := e.stored(t, submissionSchoolA, first.ID)
	if row.status != "SUBMITTED" || row.text != "v2" || row.marks != nil || e.gradedEvents(t, first.ID) != 0 {
		t.Errorf("after the refused grade: row %+v, graded events %d; want SUBMITTED v2 untouched", row, e.gradedEvents(t, first.ID))
	}
}

func TestPostgresAssessmentIntegration_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	defer cleanup()

	attRepo, err := infrastructure.NewPostgresAttendanceRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresAttendanceRepository() failed: %v", err)
	}

	assessRepo, err := infrastructure.NewPostgresAssessmentRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresAssessmentRepository() failed: %v", err)
	}

	outboxStore := outbox.NewStore()
	attSvc := service.NewAttendanceService(attRepo, attRepo, outboxStore).UseSubjectLookup(&fakeSubjectLookup{})
	assessSvc := service.NewAssessmentService(assessRepo, attRepo, assessRepo, outboxStore).UseSubjectLookup(&fakeSubjectLookup{})

	schoolID := "tenant-greenwood-uuid-001"

	// 1. Test Attendance Batch Entry
	res, err := attSvc.RecordBatchAttendance(ctx, adminCaller(schoolID), service.RecordBatchAttendanceDTO{
		ClassID:        "cls-g10",
		SectionID:      "sec-10a",
		Date:           "2026-09-01",
		AttendanceMode: domain.ModeDaily,
		Records: []service.BatchStudentStatusDTO{
			{StudentID: "std-01", Status: domain.StatusPresent},
			{StudentID: "std-02", Status: domain.StatusLate, ArrivalTime: "08:10", Remarks: "Tardy traffic"},
		},
	})
	if err != nil {
		t.Fatalf("RecordBatchAttendance() failed in real postgres: %v", err)
	}
	if res.TotalProcessed != 2 {
		t.Errorf("Expected 2 attendance records, got %d", res.TotalProcessed)
	}

	// 2. Test Homework Assignment Creation & Submission in Real Postgres
	asgn, err := assessSvc.CreateAssignment(ctx, adminCaller(schoolID), service.CreateAssignmentDTO{
		ClassID:       "cls-g10",
		SectionID:     "sec-10a",
		SubjectID:     "subj-chem",
		TeacherID:     "staff-curie",
		Title:         "Lab Report #1: Acid-Base Titration",
		Description:   "Calculate molarity and equivalence point from titration data.",
		DueDate:       time.Now().AddDate(0, 0, 7),
		MaxMarks:      100.0,
		AttachmentURL: "https://cdn.greenwood.edu/asgn/titration.pdf",
	})
	if err != nil {
		t.Fatalf("CreateAssignment() failed in real postgres: %v", err)
	}
	if asgn.Title != "Lab Report #1: Acid-Base Titration" {
		t.Errorf("Unexpected assignment title: %s", asgn.Title)
	}

	sub, err := assessSvc.SubmitAssignment(ctx, adminCaller(schoolID), asgn.ID, service.SubmitAssignmentDTO{
		StudentID:         "std-01",
		SubmissionFileURL: "https://cdn.greenwood.edu/subs/std01_titration.pdf",
		SubmissionText:    "Calculated standard deviation < 0.05",
	})
	if err != nil {
		t.Fatalf("SubmitAssignment() failed in real postgres: %v", err)
	}
	if sub.Status != domain.SubmissionStatusSubmitted {
		t.Errorf("Expected SUBMITTED status, got %s", sub.Status)
	}

	graded, err := assessSvc.GradeSubmission(ctx, adminCaller(schoolID), sub.ID, service.GradeSubmissionDTO{
		MarksObtained: 96.0,
		Feedback:      "Masterful titration curve analysis.",
		GradedBy:      "staff-curie",
	})
	if err != nil || *graded.MarksObtained != 96.0 {
		t.Fatalf("GradeSubmission() failed in real postgres: %+v (err: %v)", graded, err)
	}

	// 2b. Test Student Portal submission lookups (ListSubmissionsByStudent / GetSubmissionByStudent) in Real Postgres
	studentSubs, err := assessSvc.ListSubmissionsByStudent(ctx, schoolID, "std-01")
	if err != nil || len(studentSubs) != 1 || studentSubs[0].ID != sub.ID {
		t.Fatalf("ListSubmissionsByStudent() failed in real postgres: %+v (err: %v)", studentSubs, err)
	}
	mySub, err := assessSvc.GetSubmissionByStudent(ctx, schoolID, asgn.ID, "std-01")
	if err != nil || mySub.ID != sub.ID || mySub.MarksObtained == nil || *mySub.MarksObtained != 96.0 {
		t.Fatalf("GetSubmissionByStudent() failed in real postgres: %+v (err: %v)", mySub, err)
	}
	if _, err := assessSvc.GetSubmissionByStudent(ctx, schoolID, asgn.ID, "std-nonexistent"); err == nil {
		t.Error("expected GetSubmissionByStudent() to fail for a student with no submission")
	}

	// 3. Test Exam Creation & Scheduling in Real Postgres
	exam, err := assessSvc.CreateExam(ctx, schoolID, service.CreateExamDTO{
		AcademicYearID: "year-2026",
		Name:           "First Semester Final Exam 2026",
		ExamType:       domain.ExamTypeFinal,
		StartDate:      "2026-12-10",
		EndDate:        "2026-12-20",
	})
	if err != nil {
		t.Fatalf("CreateExam() failed in real postgres: %v", err)
	}

	paper, err := assessSvc.CreateExamSchedule(ctx, schoolID, exam.ID, service.CreateExamScheduleDTO{
		ClassID:   "cls-g10",
		SubjectID: "subj-chem",
		ExamDate:  "2026-12-12",
		StartTime: "09:00",
		EndTime:   "12:00",
		MaxMarks:  100.0,
		PassMarks: 40.0,
	})
	if err != nil {
		t.Fatalf("CreateExamSchedule() failed in real postgres: %v", err)
	}

	// 4. Test Batch Marksheet Recording in Real Postgres
	count, err := assessSvc.RecordBatchMarksheet(ctx, adminCaller(schoolID), exam.ID, service.BatchMarksheetEntryDTO{
		ExamScheduleID: paper.ID,
		Entries: []service.StudentMarkEntryDTO{
			{StudentID: "std-01", MarksObtained: 94.0},
			{StudentID: "std-02", MarksObtained: 82.0},
		},
	})
	if err != nil || count != 2 {
		t.Fatalf("RecordBatchMarksheet() failed in real postgres: count=%d (err: %v)", count, err)
	}

	// 5. Test Automated Report Card Generation in Real Postgres
	card, err := assessSvc.GenerateStudentReportCard(ctx, adminCaller(schoolID), exam.ID, "std-01")
	if err != nil {
		t.Fatalf("GenerateStudentReportCard() failed in real postgres: %v", err)
	}
	if card.TotalMarksObtained != 94.0 || card.OverallGrade != "A+" {
		t.Errorf("Expected 94.0 total marks and A+ grade, got %f (%s)", card.TotalMarksObtained, card.OverallGrade)
	}
}

// TestAssessmentService_StaffSubmitPathUnchanged checks that the student portal scoping does not
// narrow the staff SubmitAssignment path: it records a submission for any assignment of the school,
// whatever its class or status, and rejects an assignment of another school.
func TestAssessmentService_StaffSubmitPathUnchanged(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	e := newScopeEnv(t, nil)
	e.seed(t, "scope-staff-other-class", scopeClass11, "sub-math", domain.AssignmentStatusPublished)
	e.seed(t, "scope-staff-draft", scopeClass10, "sub-math", domain.AssignmentStatusDraft)
	ctx := context.Background()

	for _, id := range []string{"scope-staff-other-class", "scope-staff-draft"} {
		sub, err := e.assessSvc.SubmitAssignment(ctx, adminCaller(scopeSchool), id, service.SubmitAssignmentDTO{StudentID: "scope-std-x", SubmissionText: "staff entered"})
		if err != nil {
			t.Errorf("staff SubmitAssignment(%s) error = %v, want nil", id, err)
			continue
		}
		if sub.AssignmentID != id || sub.StudentID != "scope-std-x" {
			t.Errorf("staff SubmitAssignment(%s) = %+v", id, sub)
		}
	}
	if _, err := e.assessSvc.SubmitAssignment(ctx, adminCaller("scope-school-b"), "scope-staff-draft", service.SubmitAssignmentDTO{StudentID: "scope-std-x", SubmissionText: "x"}); !errors.Is(err, domain.ErrAssignmentNotFound) {
		t.Errorf("cross-school staff SubmitAssignment error = %v, want ErrAssignmentNotFound", err)
	}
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
	assessSvc := service.NewAssessmentService(repo, attRepo, repo, outboxStore).UseSubjectLookup(&fakeSubjectLookup{})
	portalSvc := service.NewPortalService(assessSvc, service.NewAttendanceService(attRepo, attRepo, outboxStore).UseSubjectLookup(&fakeSubjectLookup{}), lookup)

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
