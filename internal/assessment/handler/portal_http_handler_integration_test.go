package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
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

// TestAssessmentSecurity_PortalIsolation_WithTestcontainers verifies tenant isolation,
// cross-family matrix across all portal assessment routes, unlink revocation,
// and unpublished exams and other-class exams hidden / 404.
func TestAssessmentSecurity_PortalIsolation_WithTestcontainers(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	const (
		schoolA = "school-a-isolation"
		schoolB = "school-b-isolation"
		class10 = "cls-10"
		class11 = "cls-11"
		secA    = "sec-10a"
		stdA1   = "std-a1"
		stdA2   = "std-a2"
		stdB1   = "std-b1"
	)
	dir := &fakeMemberDirectory{
		auth: map[string]memberclient.AuthorizedStudents{
			schoolA + "::usr-par-a1": {Role: "PARENT", StudentIDs: []string{stdA1}},
			schoolA + "::usr-par-a2": {Role: "PARENT", StudentIDs: []string{stdA2}},
			schoolB + "::usr-par-b1": {Role: "PARENT", StudentIDs: []string{stdB1}},
			schoolA + "::usr-std-a1": {Role: "STUDENT", StudentIDs: []string{stdA1}},
			schoolA + "::usr-std-a2": {Role: "STUDENT", StudentIDs: []string{stdA2}},
			schoolB + "::usr-std-b1": {Role: "STUDENT", StudentIDs: []string{stdB1}},
		},
		students: map[string]memberclient.Student{
			schoolA + "::" + stdA1: {ID: stdA1, SchoolID: schoolA, ClassID: class10, SectionID: secA},
			schoolA + "::" + stdA2: {ID: stdA2, SchoolID: schoolA, ClassID: class11, SectionID: secA},
			schoolB + "::" + stdB1: {ID: stdB1, SchoolID: schoolB, ClassID: class10, SectionID: secA},
		},
	}

	app, repo, assessSvc, attSvc := newAssessmentSecurityApp(t, pool, dir)
	now := time.Now().UTC()

	// Seed attendance, homework + submissions, and published/unpublished/other-class exams in A and B.
	if _, err := attSvc.RecordBatchAttendance(ctx, adminCaller(schoolA), service.RecordBatchAttendanceDTO{
		ClassID: class10, SectionID: secA, Date: "2026-10-01",
		Records: []service.BatchStudentStatusDTO{{StudentID: stdA1, Status: domain.StatusPresent, Remarks: "SecretNoteA1"}},
	}); err != nil {
		t.Fatalf("RecordBatchAttendance(A1): %v", err)
	}

	asgnA1 := &domain.Assignment{
		ID: "asgn-a1", SchoolID: schoolA, ClassID: class10, SectionID: secA, SubjectID: "sub-math",
		TeacherID: "stf-1", Title: "A1 Algebra Homework", DueDate: now.Add(48 * time.Hour), MaxMarks: 20,
		Status: domain.AssignmentStatusPublished, CreatedAt: now, UpdatedAt: now,
	}
	asgnA2 := &domain.Assignment{
		ID: "asgn-a2", SchoolID: schoolA, ClassID: class11, SectionID: secA, SubjectID: "sub-math",
		TeacherID: "stf-1", Title: "A2 Secret Homework", DueDate: now.Add(48 * time.Hour), MaxMarks: 20,
		Status: domain.AssignmentStatusPublished, CreatedAt: now, UpdatedAt: now,
	}
	for _, a := range []*domain.Assignment{asgnA1, asgnA2} {
		if err := repo.CreateAssignment(ctx, a); err != nil {
			t.Fatalf("CreateAssignment(%s): %v", a.ID, err)
		}
	}
	if err := repo.SubmitAssignment(ctx, &domain.AssignmentSubmission{
		ID: "subm-a1", SchoolID: schoolA, AssignmentID: asgnA1.ID, StudentID: stdA1,
		SubmittedAt: now, Status: domain.SubmissionStatusSubmitted, SubmissionText: "A1SubmissionSecret",
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SubmitAssignment(A1): %v", err)
	}

	seedExam := func(schoolID, examID, classID string, status domain.ExamStatus, studentID string, marks float64) {
		// Marks are locked once an exam is published, so a published exam is seeded
		// as ongoing, given its marks, then published.
		createStatus := status
		if status == domain.ExamStatusPublished {
			createStatus = domain.ExamStatusOngoing
		}
		ex := &domain.Exam{
			ID: examID, SchoolID: schoolID, AcademicYearID: "ay-2026", Name: "Exam-" + examID,
			ExamType: domain.ExamTypeMidTerm, StartDate: "2026-10-01", EndDate: "2026-10-05",
			Status: createStatus, CreatedAt: now, UpdatedAt: now,
		}
		if err := repo.CreateExam(ctx, ex); err != nil {
			t.Fatalf("CreateExam(%s): %v", examID, err)
		}
		sched := &domain.ExamSchedule{
			ID: "sched-" + examID, SchoolID: schoolID, ExamID: examID, ClassID: classID, SubjectID: "sub-math",
			ExamDate: "2026-10-02", StartTime: "09:00", EndTime: "11:00", MaxMarks: 100, PassMarks: 40,
			WeightagePercentage: 100, CreatedAt: now, UpdatedAt: now,
		}
		if err := repo.CreateExamSchedule(ctx, sched); err != nil {
			t.Fatalf("CreateExamSchedule(%s): %v", examID, err)
		}
		if studentID != "" {
			if _, err := assessSvc.RecordBatchMarksheet(ctx, adminCaller(schoolID), examID, service.BatchMarksheetEntryDTO{
				ExamScheduleID: sched.ID,
				Entries:        []service.StudentMarkEntryDTO{{StudentID: studentID, MarksObtained: marks, Remarks: "SecretMark-" + examID}},
			}); err != nil {
				t.Fatalf("RecordBatchMarksheet(%s): %v", examID, err)
			}
		}
		if status == domain.ExamStatusPublished {
			if _, err := repo.PublishExam(ctx, schoolID, examID); err != nil {
				t.Fatalf("PublishExam(%s): %v", examID, err)
			}
		}
	}

	seedExam(schoolA, "ex-a-pub-c10", class10, domain.ExamStatusPublished, stdA1, 88)
	seedExam(schoolA, "ex-a-draft-c10", class10, domain.ExamStatusScheduled, stdA1, 77)
	seedExam(schoolA, "ex-a-pub-c11", class11, domain.ExamStatusPublished, stdA2, 91)
	seedExam(schoolB, "ex-b-pub-c10", class10, domain.ExamStatusPublished, stdB1, 95)

	t.Run("portal and staff assessment routes are isolated across tenants", func(t *testing.T) {
		// School B parent / student / teacher cannot read School A's exam or assignment.
		if st, raw := assessmentCall(t, app, http.MethodGet, "/api/v1/student/exams", schoolB, "usr-std-b1", "STUDENT", ""); st != http.StatusOK || strings.Contains(string(raw), "ex-a-pub-c10") {
			t.Errorf("student B /student/exams leaked A: %d %s", st, raw)
		}
		if st, raw := assessmentCall(t, app, http.MethodGet, "/api/v1/student/exams/ex-a-pub-c10/results", schoolB, "usr-std-b1", "STUDENT", ""); st != http.StatusNotFound {
			t.Errorf("student B cross-tenant exam results = %d, want 404 (%s)", st, raw)
		}
		if st, raw := assessmentCall(t, app, http.MethodGet, "/api/v1/student/report-cards/ex-a-pub-c10", schoolB, "usr-std-b1", "STUDENT", ""); st != http.StatusNotFound {
			t.Errorf("student B cross-tenant report card = %d, want 404 (%s)", st, raw)
		}
		if st, _ := assessmentCall(t, app, http.MethodGet, "/api/v1/exams/ex-a-pub-c10", schoolB, "usr-teacher-b", "TEACHER", ""); st != http.StatusNotFound {
			t.Errorf("teacher B cross-tenant GET /exams/:id = %d, want 404", st)
		}
		if st, _ := assessmentCall(t, app, http.MethodGet, "/api/v1/assignments/"+asgnA1.ID, schoolB, "usr-teacher-b", "TEACHER", ""); st != http.StatusNotFound {
			t.Errorf("teacher B cross-tenant GET /assignments/:id = %d, want 404", st)
		}
	})

	t.Run("portal assessment routes deny other families, other schools, guessed ids and unlinked users", func(t *testing.T) {
		matrix := []struct {
			name     string
			method   string
			path     string
			tenantID string
			userID   string
			role     string
			body     string
		}{
			// (a) Another family in same school (parent A2 -> child A1)
			{name: "a/attendance", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/attendance", tenantID: schoolA, userID: "usr-par-a2", role: "PARENT"},
			{name: "a/homework", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/homework", tenantID: schoolA, userID: "usr-par-a2", role: "PARENT"},
			{name: "a/exams", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/exams", tenantID: schoolA, userID: "usr-par-a2", role: "PARENT"},
			{name: "a/results", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/exams/ex-a-pub-c10/results", tenantID: schoolA, userID: "usr-par-a2", role: "PARENT"},
			{name: "a/report-card", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/report-cards/ex-a-pub-c10", tenantID: schoolA, userID: "usr-par-a2", role: "PARENT"},
			// (b) Child in another school (parent B1 -> child A1)
			{name: "b/attendance", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/attendance", tenantID: schoolB, userID: "usr-par-b1", role: "PARENT"},
			{name: "b/homework", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/homework", tenantID: schoolB, userID: "usr-par-b1", role: "PARENT"},
			{name: "b/exams", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/exams", tenantID: schoolB, userID: "usr-par-b1", role: "PARENT"},
			{name: "b/results", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/exams/ex-a-pub-c10/results", tenantID: schoolB, userID: "usr-par-b1", role: "PARENT"},
			{name: "b/report-card", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/report-cards/ex-a-pub-c10", tenantID: schoolB, userID: "usr-par-b1", role: "PARENT"},
			// (c) Guessed exam / assignment ID of another child
			{name: "c/student-submission-other-asgn", method: http.MethodGet, path: "/api/v1/student/homework/" + asgnA2.ID + "/submission", tenantID: schoolA, userID: "usr-std-a1", role: "STUDENT"},
			{name: "c/student-submission-a1-by-a2", method: http.MethodGet, path: "/api/v1/student/homework/" + asgnA1.ID + "/submission", tenantID: schoolA, userID: "usr-std-a2", role: "STUDENT"},
			{name: "c/student-results-other-exam", method: http.MethodGet, path: "/api/v1/student/exams/ex-a-pub-c11/results", tenantID: schoolA, userID: "usr-std-a1", role: "STUDENT"},
			{name: "c/student-report-other-exam", method: http.MethodGet, path: "/api/v1/student/report-cards/ex-a-pub-c11", tenantID: schoolA, userID: "usr-std-a1", role: "STUDENT"},
			{name: "c/parent-results-other-exam", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/exams/ex-a-pub-c11/results", tenantID: schoolA, userID: "usr-par-a1", role: "PARENT"},
			{name: "c/parent-report-other-exam", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/report-cards/ex-a-pub-c11", tenantID: schoolA, userID: "usr-par-a1", role: "PARENT"},
			// (d) Parent/student with no record
			{name: "d/parent-attendance", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/attendance", tenantID: schoolA, userID: "usr-orphan", role: "PARENT"},
			{name: "d/parent-homework", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/homework", tenantID: schoolA, userID: "usr-orphan", role: "PARENT"},
			{name: "d/parent-exams", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/exams", tenantID: schoolA, userID: "usr-orphan", role: "PARENT"},
			{name: "d/parent-results", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/exams/ex-a-pub-c10/results", tenantID: schoolA, userID: "usr-orphan", role: "PARENT"},
			{name: "d/parent-report-card", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/report-cards/ex-a-pub-c10", tenantID: schoolA, userID: "usr-orphan", role: "PARENT"},
			{name: "d/student-attendance", method: http.MethodGet, path: "/api/v1/student/attendance", tenantID: schoolA, userID: "usr-orphan", role: "STUDENT"},
			{name: "d/student-homework", method: http.MethodGet, path: "/api/v1/student/homework", tenantID: schoolA, userID: "usr-orphan", role: "STUDENT"},
			{name: "d/student-submission-get", method: http.MethodGet, path: "/api/v1/student/homework/" + asgnA1.ID + "/submission", tenantID: schoolA, userID: "usr-orphan", role: "STUDENT"},
			{name: "d/student-submission-post", method: http.MethodPost, path: "/api/v1/student/homework/" + asgnA1.ID + "/submissions", tenantID: schoolA, userID: "usr-orphan", role: "STUDENT", body: `{"submission_text":"hi"}`},
			{name: "d/student-exams", method: http.MethodGet, path: "/api/v1/student/exams", tenantID: schoolA, userID: "usr-orphan", role: "STUDENT"},
			{name: "d/student-results", method: http.MethodGet, path: "/api/v1/student/exams/ex-a-pub-c10/results", tenantID: schoolA, userID: "usr-orphan", role: "STUDENT"},
			{name: "d/student-report-card", method: http.MethodGet, path: "/api/v1/student/report-cards/ex-a-pub-c10", tenantID: schoolA, userID: "usr-orphan", role: "STUDENT"},
			// SUPER_ADMIN with no student/guardian record cannot read child data
			{name: "superadmin-without-record/parent-exams", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/exams", tenantID: schoolA, userID: "usr-sa", role: "SUPER_ADMIN"},
			{name: "superadmin-without-record/student-exams", method: http.MethodGet, path: "/api/v1/student/exams", tenantID: schoolA, userID: "usr-sa", role: "SUPER_ADMIN"},
		}
		for _, tc := range matrix {
			t.Run(tc.name, func(t *testing.T) {
				st, raw := assessmentCall(t, app, tc.method, tc.path, tc.tenantID, tc.userID, tc.role, tc.body)
				if st != http.StatusForbidden && st != http.StatusNotFound {
					t.Errorf("%s: status = %d, want 403/404 (body=%s)", tc.name, st, raw)
				}
				for _, secret := range []string{"SecretNoteA1", "A1 Algebra Homework", "A1SubmissionSecret", "SecretMark-ex-a-pub-c10", "SecretMark-ex-a-pub-c11"} {
					if strings.Contains(string(raw), secret) {
						t.Errorf("%s leaked %q: %s", tc.name, secret, raw)
					}
				}
			})
		}
	})

	t.Run("unpublished exam and other-class exam return 404 and are unlisted", func(t *testing.T) {
		for _, call := range []struct {
			path, userID, role string
		}{
			{"/api/v1/student/exams", "usr-std-a1", "STUDENT"},
			{"/api/v1/parent/children/" + stdA1 + "/exams", "usr-par-a1", "PARENT"},
		} {
			st, raw := assessmentCall(t, app, http.MethodGet, call.path, schoolA, call.userID, call.role, "")
			if st != http.StatusOK {
				t.Fatalf("%s status = %d (%s)", call.path, st, raw)
			}
			if !strings.Contains(string(raw), "ex-a-pub-c10") {
				t.Errorf("%s missing published class10 exam: %s", call.path, raw)
			}
			if strings.Contains(string(raw), "ex-a-draft-c10") || strings.Contains(string(raw), "ex-a-pub-c11") || strings.Contains(string(raw), "ex-b-pub-c10") {
				t.Errorf("%s leaked unpublished/other-class/other-tenant exam: %s", call.path, raw)
			}
		}

		for _, hiddenExam := range []string{"ex-a-draft-c10", "ex-a-pub-c11", "ex-b-pub-c10"} {
			for _, p := range []string{
				"/api/v1/student/exams/" + hiddenExam + "/results",
				"/api/v1/student/report-cards/" + hiddenExam,
			} {
				st, raw := assessmentCall(t, app, http.MethodGet, p, schoolA, "usr-std-a1", "STUDENT", "")
				if st != http.StatusNotFound {
					t.Errorf("student %s status = %d, want 404 (%s)", p, st, raw)
				}
			}
			for _, p := range []string{
				"/api/v1/parent/children/" + stdA1 + "/exams/" + hiddenExam + "/results",
				"/api/v1/parent/children/" + stdA1 + "/report-cards/" + hiddenExam,
			} {
				st, raw := assessmentCall(t, app, http.MethodGet, p, schoolA, "usr-par-a1", "PARENT", "")
				if st != http.StatusNotFound {
					t.Errorf("parent %s status = %d, want 404 (%s)", p, st, raw)
				}
			}
		}
	})

	t.Run("unlinking guardian in directory revokes assessment portal access immediately", func(t *testing.T) {
		if st, _ := assessmentCall(t, app, http.MethodGet, "/api/v1/parent/children/"+stdA1+"/exams", schoolA, "usr-par-a1", "PARENT", ""); st != http.StatusOK {
			t.Fatalf("pre-unlink status = %d, want 200", st)
		}
		dir.mu.Lock()
		delete(dir.auth, schoolA+"::usr-par-a1")
		dir.mu.Unlock()
		if st, raw := assessmentCall(t, app, http.MethodGet, "/api/v1/parent/children/"+stdA1+"/exams", schoolA, "usr-par-a1", "PARENT", ""); st != http.StatusForbidden {
			t.Fatalf("post-unlink status = %d, want 403 (%s)", st, raw)
		}
	})
}

// TestPortalSubmission_Integration drives the Student Portal submission routes against
// PostgreSQL with migrations applied: only a PUBLISHED assignment of the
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
	assessSvc := service.NewAssessmentService(repo, attRepo, repo, outboxStore).UseSubjectLookup(&fakeSubjectLookup{})
	portalSvc := service.NewPortalService(assessSvc, service.NewAttendanceService(attRepo, attRepo, outboxStore).UseSubjectLookup(&fakeSubjectLookup{}), nil)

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

// TestSubmission_GradedGuard_Integration proves the graded-submission guard against PostgreSQL with migrations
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
	assessSvc := service.NewAssessmentService(repo, attRepo, repo, outboxStore).UseSubjectLookup(&fakeSubjectLookup{})
	portalSvc := service.NewPortalService(assessSvc, service.NewAttendanceService(attRepo, attRepo, outboxStore).UseSubjectLookup(&fakeSubjectLookup{}), nil)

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
		// on this route is covered by service/teacher_scope_integration_test.go.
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
	// is tested elsewhere), so only the stored row is asserted.
	t.Run("staff resubmits ungraded", func(t *testing.T) {
		if got := submitStaff(t, "u-staff", "second answer"); got == http.StatusConflict {
			t.Fatalf("ungraded staff resubmission answered 409")
		}
		if r := load(t, "u-staff"); r.Text != "second answer" {
			t.Errorf("ungraded row not rewritten by staff: %+v", r)
		}
	})
}
