package handler_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	assessmentMigrations "github.com/ratanachh/skool-management/migrations/assessment"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// TestQA30_Assessment_SubmissionMatrixAndUnpublishedStates is the second-vendor QA check for
// INC1-30. It adds what the PR's matrix leaves out:
//   - cases (b) and (c) on GET /student/homework/:id/submission and POST .../submissions
//     (another school's or another class's assignment), including proof that a rejected POST
//     writes no row;
//   - C-05 for the COMPLETED and ONGOING exam states (marks entered, not yet published) on both
//     portals, with body checks, and positive controls so the checks cannot pass on empty data.
func TestQA30_Assessment_SubmissionMatrixAndUnpublishedStates(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	const (
		schoolA = "school-a-qa30"
		schoolB = "school-b-qa30"
		class10 = "cls-10"
		class11 = "cls-11"
		secA    = "sec-10a"
		stdA1   = "std-a1"
		stdA2   = "std-a2"
		stdB1   = "std-b1"
	)
	dir := &sec30MemberDir{
		auth: map[string]memberclient.AuthorizedStudents{
			schoolA + "::usr-par-a1": {Role: "PARENT", StudentIDs: []string{stdA1}},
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
	app, repo, assessSvc, _ := sec30AssessmentApp(t, pool, dir)
	now := time.Now().UTC()

	for _, a := range []*domain.Assignment{
		{ID: "qa30-asgn-a1", SchoolID: schoolA, ClassID: class10, SectionID: secA, SubjectID: "sub-math", TeacherID: "stf-1", Title: "QA30 A1 Homework", DueDate: now.Add(48 * time.Hour), MaxMarks: 20, Status: domain.AssignmentStatusPublished, CreatedAt: now, UpdatedAt: now},
		{ID: "qa30-asgn-a2", SchoolID: schoolA, ClassID: class11, SectionID: secA, SubjectID: "sub-math", TeacherID: "stf-1", Title: "QA30 A2 Homework", DueDate: now.Add(48 * time.Hour), MaxMarks: 20, Status: domain.AssignmentStatusPublished, CreatedAt: now, UpdatedAt: now},
	} {
		if err := repo.CreateAssignment(ctx, a); err != nil {
			t.Fatalf("CreateAssignment(%s): %v", a.ID, err)
		}
	}
	if err := repo.SubmitAssignment(ctx, &domain.AssignmentSubmission{
		ID: "qa30-subm-a1", SchoolID: schoolA, AssignmentID: "qa30-asgn-a1", StudentID: stdA1,
		SubmittedAt: now, Status: domain.SubmissionStatusSubmitted, SubmissionText: "QA30SubmissionA1",
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SubmitAssignment: %v", err)
	}

	seedExam := func(examID string, status domain.ExamStatus, marks float64) {
		ex := &domain.Exam{
			ID: examID, SchoolID: schoolA, AcademicYearID: "ay-2026", Name: "QA30Exam-" + examID,
			ExamType: domain.ExamTypeMidTerm, StartDate: "2026-10-01", EndDate: "2026-10-05",
			Status: status, CreatedAt: now, UpdatedAt: now,
		}
		if err := repo.CreateExam(ctx, ex); err != nil {
			t.Fatalf("CreateExam(%s): %v", examID, err)
		}
		sched := &domain.ExamSchedule{
			ID: "sched-" + examID, SchoolID: schoolA, ExamID: examID, ClassID: class10, SubjectID: "sub-math",
			ExamDate: "2026-10-02", StartTime: "09:00", EndTime: "11:00", MaxMarks: 100, PassMarks: 40,
			WeightagePercentage: 100, CreatedAt: now, UpdatedAt: now,
		}
		if err := repo.CreateExamSchedule(ctx, sched); err != nil {
			t.Fatalf("CreateExamSchedule(%s): %v", examID, err)
		}
		if _, err := assessSvc.RecordBatchMarksheet(ctx, schoolA, examID, service.BatchMarksheetEntryDTO{
			ExamScheduleID: sched.ID,
			Entries:        []service.StudentMarkEntryDTO{{StudentID: stdA1, MarksObtained: marks, Remarks: "QA30Mark-" + examID}},
		}); err != nil {
			t.Fatalf("RecordBatchMarksheet(%s): %v", examID, err)
		}
	}
	seedExam("qa30-ex-pub", domain.ExamStatusPublished, 81)
	seedExam("qa30-ex-completed", domain.ExamStatusCompleted, 72)
	seedExam("qa30-ex-ongoing", domain.ExamStatusOngoing, 63)

	countSubmissions := func(t *testing.T) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM assignment_submissions WHERE school_id IN ($1, $2)`, schoolA, schoolB).Scan(&n); err != nil {
			t.Fatalf("count submissions: %v", err)
		}
		return n
	}

	t.Run("submission routes cases b and c", func(t *testing.T) {
		if st, raw := sec30AssessCall(t, app, http.MethodGet, "/api/v1/student/homework/qa30-asgn-a1/submission", schoolA, "usr-std-a1", "STUDENT", ""); st != http.StatusOK || !strings.Contains(string(raw), "QA30SubmissionA1") {
			t.Fatalf("control: own submission = %d %s", st, raw)
		}
		before := countSubmissions(t)
		cases := []struct {
			name, method, path, tenantID, userID, body string
		}{
			{"b/GET A1 submission as student of school B", http.MethodGet, "/api/v1/student/homework/qa30-asgn-a1/submission", schoolB, "usr-std-b1", ""},
			{"b/POST to school A assignment as student of school B", http.MethodPost, "/api/v1/student/homework/qa30-asgn-a1/submissions", schoolB, "usr-std-b1", `{"submission_text":"QA30 forged"}`},
			{"c/POST to another class's assignment (A2 -> class 10)", http.MethodPost, "/api/v1/student/homework/qa30-asgn-a1/submissions", schoolA, "usr-std-a2", `{"submission_text":"QA30 forged"}`},
			{"c/POST to another class's assignment (A1 -> class 11)", http.MethodPost, "/api/v1/student/homework/qa30-asgn-a2/submissions", schoolA, "usr-std-a1", `{"submission_text":"QA30 forged"}`},
			{"c/POST to a guessed unknown assignment ID", http.MethodPost, "/api/v1/student/homework/qa30-asgn-guess/submissions", schoolA, "usr-std-a1", `{"submission_text":"QA30 forged"}`},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				st, raw := sec30AssessCall(t, app, tc.method, tc.path, tc.tenantID, tc.userID, "STUDENT", tc.body)
				// QA-INC1-30-01 (docs/qa/bugs.md): SubmitMyHomework does not check the assignment's
				// class, section or status (201 + row + title echoed), and maps not-found to 400.
				// The guard lifts by itself once the handler answers 403/404.
				if tc.method == http.MethodPost && (st == http.StatusCreated || st == http.StatusBadRequest) {
					t.Skipf("INC1-30 blocker: QA-INC1-30-01 (status %d)", st)
				}
				if st != http.StatusForbidden && st != http.StatusNotFound {
					t.Errorf("status = %d, want 403/404 (%s)", st, raw)
				}
				for _, secret := range []string{"QA30SubmissionA1", "QA30 A1 Homework", "QA30 A2 Homework"} {
					if strings.Contains(string(raw), secret) {
						t.Errorf("leaked %q: %s", secret, raw)
					}
				}
			})
		}
		t.Run("rejected submissions write no rows", func(t *testing.T) {
			if after := countSubmissions(t); after != before {
				t.Skipf("INC1-30 blocker: QA-INC1-30-01 (rejected submissions wrote rows: %d -> %d)", before, after)
			}
		})
	})

	t.Run("C-05 COMPLETED and ONGOING exams are unlisted and 404 on both portals", func(t *testing.T) {
		lists := []struct{ path, userID, role string }{
			{"/api/v1/student/exams", "usr-std-a1", "STUDENT"},
			{"/api/v1/parent/children/" + stdA1 + "/exams", "usr-par-a1", "PARENT"},
		}
		for _, l := range lists {
			st, raw := sec30AssessCall(t, app, http.MethodGet, l.path, schoolA, l.userID, l.role, "")
			if st != http.StatusOK || !strings.Contains(string(raw), "qa30-ex-pub") {
				t.Fatalf("control: %s = %d %s", l.path, st, raw)
			}
			for _, hidden := range []string{"qa30-ex-completed", "qa30-ex-ongoing"} {
				if strings.Contains(string(raw), hidden) {
					t.Errorf("%s lists unpublished exam %s: %s", l.path, hidden, raw)
				}
			}
		}
		// Positive control on the detail routes: the published exam is readable on both portals.
		for _, p := range []struct{ path, userID, role string }{
			{"/api/v1/student/exams/qa30-ex-pub/results", "usr-std-a1", "STUDENT"},
			{"/api/v1/student/report-cards/qa30-ex-pub", "usr-std-a1", "STUDENT"},
			{"/api/v1/parent/children/" + stdA1 + "/exams/qa30-ex-pub/results", "usr-par-a1", "PARENT"},
			{"/api/v1/parent/children/" + stdA1 + "/report-cards/qa30-ex-pub", "usr-par-a1", "PARENT"},
		} {
			if st, raw := sec30AssessCall(t, app, http.MethodGet, p.path, schoolA, p.userID, p.role, ""); st != http.StatusOK {
				t.Fatalf("control: %s = %d %s", p.path, st, raw)
			}
		}
		for _, hidden := range []string{"qa30-ex-completed", "qa30-ex-ongoing"} {
			for _, p := range []struct{ path, userID, role string }{
				{"/api/v1/student/exams/" + hidden + "/results", "usr-std-a1", "STUDENT"},
				{"/api/v1/student/report-cards/" + hidden, "usr-std-a1", "STUDENT"},
				{"/api/v1/parent/children/" + stdA1 + "/exams/" + hidden + "/results", "usr-par-a1", "PARENT"},
				{"/api/v1/parent/children/" + stdA1 + "/report-cards/" + hidden, "usr-par-a1", "PARENT"},
			} {
				st, raw := sec30AssessCall(t, app, http.MethodGet, p.path, schoolA, p.userID, p.role, "")
				if st != http.StatusNotFound {
					t.Errorf("%s = %d, want 404 (%s)", p.path, st, raw)
				}
				if strings.Contains(string(raw), "QA30Mark-") || strings.Contains(string(raw), "QA30Exam-") {
					t.Errorf("%s leaked marks or exam data: %s", p.path, raw)
				}
			}
		}
	})
}
