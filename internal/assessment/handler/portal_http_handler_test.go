package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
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
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/handler"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	assessmentMigrations "github.com/ratanachh/skool-management/migrations/assessment"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// TestPortalHTTPHandler_SubmissionMatrixAndUnpublishedStates is the second check of the
// student portal routes. It adds what the PR's matrix leaves out:
//   - cases (b) and (c) on GET /student/homework/:id/submission and POST .../submissions
//     (another school's or another class's assignment), including proof that a rejected POST
//     writes no row;
//   - unpublished exams stay hidden for the COMPLETED and ONGOING exam states (marks entered, not yet published) on both
//     portals, with body checks, and positive controls so the checks cannot pass on empty data.
func TestPortalHTTPHandler_SubmissionMatrixAndUnpublishedStates(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	const (
		schoolA = "school-a-matrix"
		schoolB = "school-b-matrix"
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
	app, repo, assessSvc, _ := newAssessmentSecurityApp(t, pool, dir)
	now := time.Now().UTC()

	for _, a := range []*domain.Assignment{
		{ID: "matrix-asgn-a1", SchoolID: schoolA, ClassID: class10, SectionID: secA, SubjectID: "sub-math", TeacherID: "stf-1", Title: "Matrix A1 Homework", DueDate: now.Add(48 * time.Hour), MaxMarks: 20, Status: domain.AssignmentStatusPublished, CreatedAt: now, UpdatedAt: now},
		{ID: "matrix-asgn-a2", SchoolID: schoolA, ClassID: class11, SectionID: secA, SubjectID: "sub-math", TeacherID: "stf-1", Title: "Matrix A2 Homework", DueDate: now.Add(48 * time.Hour), MaxMarks: 20, Status: domain.AssignmentStatusPublished, CreatedAt: now, UpdatedAt: now},
	} {
		if err := repo.CreateAssignment(ctx, a); err != nil {
			t.Fatalf("CreateAssignment(%s): %v", a.ID, err)
		}
	}
	if err := repo.SubmitAssignment(ctx, &domain.AssignmentSubmission{
		ID: "matrix-subm-a1", SchoolID: schoolA, AssignmentID: "matrix-asgn-a1", StudentID: stdA1,
		SubmittedAt: now, Status: domain.SubmissionStatusSubmitted, SubmissionText: "MatrixSubmissionA1",
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SubmitAssignment: %v", err)
	}

	seedExam := func(examID string, status domain.ExamStatus, marks float64) {
		// Marks are locked once an exam is published, so a published exam is seeded
		// as ongoing, given its marks, then published.
		createStatus := status
		if status == domain.ExamStatusPublished {
			createStatus = domain.ExamStatusOngoing
		}
		ex := &domain.Exam{
			ID: examID, SchoolID: schoolA, AcademicYearID: "ay-2026", Name: "MatrixExam-" + examID,
			ExamType: domain.ExamTypeMidTerm, StartDate: "2026-10-01", EndDate: "2026-10-05",
			Status: createStatus, CreatedAt: now, UpdatedAt: now,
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
		if _, err := assessSvc.RecordBatchMarksheet(ctx, adminCaller(schoolA), examID, service.BatchMarksheetEntryDTO{
			ExamScheduleID: sched.ID,
			Entries:        []service.StudentMarkEntryDTO{{StudentID: stdA1, MarksObtained: marks, Remarks: "MatrixMark-" + examID}},
		}); err != nil {
			t.Fatalf("RecordBatchMarksheet(%s): %v", examID, err)
		}
		if status == domain.ExamStatusPublished {
			if _, err := repo.PublishExam(ctx, schoolA, examID); err != nil {
				t.Fatalf("PublishExam(%s): %v", examID, err)
			}
		}
	}
	seedExam("matrix-ex-pub", domain.ExamStatusPublished, 81)
	seedExam("matrix-ex-completed", domain.ExamStatusCompleted, 72)
	seedExam("matrix-ex-ongoing", domain.ExamStatusOngoing, 63)

	countSubmissions := func(t *testing.T) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM assignment_submissions WHERE school_id IN ($1, $2)`, schoolA, schoolB).Scan(&n); err != nil {
			t.Fatalf("count submissions: %v", err)
		}
		return n
	}

	t.Run("submission routes cases b and c", func(t *testing.T) {
		if st, raw := assessmentCall(t, app, http.MethodGet, "/api/v1/student/homework/matrix-asgn-a1/submission", schoolA, "usr-std-a1", "STUDENT", ""); st != http.StatusOK || !strings.Contains(string(raw), "MatrixSubmissionA1") {
			t.Fatalf("control: own submission = %d %s", st, raw)
		}
		before := countSubmissions(t)
		cases := []struct {
			name, method, path, tenantID, userID, body string
		}{
			{"b/GET A1 submission as student of school B", http.MethodGet, "/api/v1/student/homework/matrix-asgn-a1/submission", schoolB, "usr-std-b1", ""},
			{"b/POST to school A assignment as student of school B", http.MethodPost, "/api/v1/student/homework/matrix-asgn-a1/submissions", schoolB, "usr-std-b1", `{"submission_text":"Matrix forged"}`},
			{"c/POST to another class's assignment (A2 -> class 10)", http.MethodPost, "/api/v1/student/homework/matrix-asgn-a1/submissions", schoolA, "usr-std-a2", `{"submission_text":"Matrix forged"}`},
			{"c/POST to another class's assignment (A1 -> class 11)", http.MethodPost, "/api/v1/student/homework/matrix-asgn-a2/submissions", schoolA, "usr-std-a1", `{"submission_text":"Matrix forged"}`},
			{"c/POST to a guessed unknown assignment ID", http.MethodPost, "/api/v1/student/homework/matrix-asgn-guess/submissions", schoolA, "usr-std-a1", `{"submission_text":"Matrix forged"}`},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				st, raw := assessmentCall(t, app, tc.method, tc.path, tc.tenantID, tc.userID, "STUDENT", tc.body)
				if st != http.StatusForbidden && st != http.StatusNotFound {
					t.Errorf("status = %d, want 403/404 (%s)", st, raw)
				}
				for _, secret := range []string{"MatrixSubmissionA1", "Matrix A1 Homework", "Matrix A2 Homework"} {
					if strings.Contains(string(raw), secret) {
						t.Errorf("leaked %q: %s", secret, raw)
					}
				}
			})
		}
		t.Run("rejected submissions write no rows", func(t *testing.T) {
			if after := countSubmissions(t); after != before {
				t.Errorf("rejected submissions wrote rows: %d -> %d", before, after)
			}
		})
	})

	t.Run("COMPLETED and ONGOING exams are unlisted and 404 on both portals", func(t *testing.T) {
		lists := []struct{ path, userID, role string }{
			{"/api/v1/student/exams", "usr-std-a1", "STUDENT"},
			{"/api/v1/parent/children/" + stdA1 + "/exams", "usr-par-a1", "PARENT"},
		}
		for _, l := range lists {
			st, raw := assessmentCall(t, app, http.MethodGet, l.path, schoolA, l.userID, l.role, "")
			if st != http.StatusOK || !strings.Contains(string(raw), "matrix-ex-pub") {
				t.Fatalf("control: %s = %d %s", l.path, st, raw)
			}
			for _, hidden := range []string{"matrix-ex-completed", "matrix-ex-ongoing"} {
				if strings.Contains(string(raw), hidden) {
					t.Errorf("%s lists unpublished exam %s: %s", l.path, hidden, raw)
				}
			}
		}
		// Positive control on the detail routes: the published exam is readable on both portals.
		for _, p := range []struct{ path, userID, role string }{
			{"/api/v1/student/exams/matrix-ex-pub/results", "usr-std-a1", "STUDENT"},
			{"/api/v1/student/report-cards/matrix-ex-pub", "usr-std-a1", "STUDENT"},
			{"/api/v1/parent/children/" + stdA1 + "/exams/matrix-ex-pub/results", "usr-par-a1", "PARENT"},
			{"/api/v1/parent/children/" + stdA1 + "/report-cards/matrix-ex-pub", "usr-par-a1", "PARENT"},
		} {
			if st, raw := assessmentCall(t, app, http.MethodGet, p.path, schoolA, p.userID, p.role, ""); st != http.StatusOK {
				t.Fatalf("control: %s = %d %s", p.path, st, raw)
			}
		}
		for _, hidden := range []string{"matrix-ex-completed", "matrix-ex-ongoing"} {
			for _, p := range []struct{ path, userID, role string }{
				{"/api/v1/student/exams/" + hidden + "/results", "usr-std-a1", "STUDENT"},
				{"/api/v1/student/report-cards/" + hidden, "usr-std-a1", "STUDENT"},
				{"/api/v1/parent/children/" + stdA1 + "/exams/" + hidden + "/results", "usr-par-a1", "PARENT"},
				{"/api/v1/parent/children/" + stdA1 + "/report-cards/" + hidden, "usr-par-a1", "PARENT"},
			} {
				st, raw := assessmentCall(t, app, http.MethodGet, p.path, schoolA, p.userID, p.role, "")
				if st != http.StatusNotFound {
					t.Errorf("%s = %d, want 404 (%s)", p.path, st, raw)
				}
				if strings.Contains(string(raw), "MatrixMark-") || strings.Contains(string(raw), "MatrixExam-") {
					t.Errorf("%s leaked marks or exam data: %s", p.path, raw)
				}
			}
		}
	})
}

// failingExamRepo fails every exam lookup the portal service makes.
type failingExamRepo struct {
	*mockAssessmentRepository
	err error
}

func (f *failingExamRepo) GetExam(ctx context.Context, schoolID string, id string) (*domain.Exam, error) {
	return nil, f.err
}

func (f *failingExamRepo) ListPublishedExamsForClass(ctx context.Context, schoolID string, classID string) ([]*domain.Exam, error) {
	return nil, f.err
}

func (f *failingExamRepo) IsExamScheduledForClass(ctx context.Context, schoolID string, examID string, classID string) (bool, error) {
	return false, f.err
}

func seedExam(t *testing.T, repo *mockAssessmentRepository, schoolID string, id string, status domain.ExamStatus, startDate string, classIDs ...string) {
	t.Helper()
	ctx := context.Background()
	exam := &domain.Exam{
		ID: id, SchoolID: schoolID, AcademicYearID: "ay-2026", TermID: "term-1", Name: "Exam " + id,
		ExamType: domain.ExamTypeMidTerm, StartDate: startDate, EndDate: startDate,
		GradingScaleID: "scale-x", Status: status,
	}
	if err := repo.CreateExam(ctx, exam); err != nil {
		t.Fatalf("seed exam: %v", err)
	}
	for _, classID := range classIDs {
		sched := &domain.ExamSchedule{
			ID: "sch-" + id + "-" + classID, SchoolID: schoolID, ExamID: id, ClassID: classID,
			SubjectID: "sub-math", ExamDate: startDate, StartTime: "09:00", EndTime: "11:00",
			MaxMarks: 100, PassMarks: 40, WeightagePercentage: 100,
		}
		if err := repo.CreateExamSchedule(ctx, sched); err != nil {
			t.Fatalf("seed schedule: %v", err)
		}
	}
}

func seedResult(t *testing.T, repo *mockAssessmentRepository, schoolID string, examID string, classID string, studentID string) {
	t.Helper()
	err := repo.UpsertBatchExamResults(context.Background(), []*domain.ExamResult{{
		ID: "res-" + examID + "-" + studentID, SchoolID: schoolID, ExamID: examID,
		ExamScheduleID: "sch-" + examID + "-" + classID, StudentID: studentID, SubjectID: "sub-math",
		SubjectName: "Math", MarksObtained: 81, MaxMarks: 100, Percentage: 81, Grade: "A", GPAPoint: 3.7, IsPassed: true,
	}})
	if err != nil {
		t.Fatalf("seed result: %v", err)
	}
}

// newExamFixtureRepo seeds school A with one exam of every status for classMine, an older
// published exam, a published exam of another class, a published exam without a schedule, and
// school B with a published exam whose schedule uses the same class ID.
func newExamFixtureRepo(t *testing.T) *mockAssessmentRepository {
	t.Helper()
	repo := newMockAssessmentRepository()
	seedExam(t, repo, examSchoolA, examPublished, domain.ExamStatusPublished, "2026-10-01", classMine, classOther)
	seedExam(t, repo, examSchoolA, examPublishedOld, domain.ExamStatusPublished, "2026-03-01", classMine)
	seedExam(t, repo, examSchoolA, examScheduled, domain.ExamStatusScheduled, "2026-11-01", classMine)
	seedExam(t, repo, examSchoolA, examOngoing, domain.ExamStatusOngoing, "2026-11-02", classMine)
	seedExam(t, repo, examSchoolA, examCompleted, domain.ExamStatusCompleted, "2026-11-03", classMine)
	seedExam(t, repo, examSchoolA, examOtherClass, domain.ExamStatusPublished, "2026-10-05", classOther)
	seedExam(t, repo, examSchoolA, examNoSchedule, domain.ExamStatusPublished, "2026-10-06")
	seedExam(t, repo, examSchoolB, examOtherSchool, domain.ExamStatusPublished, "2026-10-07", classMine)
	for _, examID := range []string{examPublished, examScheduled, examOngoing, examCompleted} {
		seedResult(t, repo, examSchoolA, examID, classMine, studentMine)
	}
	seedResult(t, repo, examSchoolA, examOtherClass, classOther, studentMine)
	seedResult(t, repo, examSchoolB, examOtherSchool, classMine, studentMine)
	return repo
}

var portalExamKeys = []string{"academic_year_id", "end_date", "exam_type", "id", "name", "start_date", "status", "term_id"}

type portalReq struct {
	path   string
	user   string
	role   string
	tenant string
}

func doPortal(t *testing.T, app *fiber.App, r portalReq) portalResp {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, r.path, nil)
	req.Header.Set("X-User-ID", r.user)
	req.Header.Set("X-User-Role", r.role)
	if r.tenant != "" {
		req.Header.Set("X-Tenant-ID", r.tenant)
	}
	resp, err := app.Test(req, 10000)
	if err != nil {
		t.Fatalf("%s: %v", r.path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	out := portalResp{status: resp.StatusCode, body: string(raw)}
	if err := json.Unmarshal(raw, &out.env); err != nil {
		t.Fatalf("%s: body is not JSON: %s", r.path, raw)
	}
	return out
}

func newExamPortalApp(t *testing.T, repo domain.AssessmentRepository, members *fakeMembers) *fiber.App {
	t.Helper()
	srv := memberclienttest.NewServer(t, members.serve)
	return setupTestPortalAppWithMember(t, repo, newMockAttendanceRepository(), srv.URL)
}

// -------------------------------------------------------------
// Handler: exam lists
// -------------------------------------------------------------

func TestPortalHTTPHandler_ExamLists(t *testing.T) {
	t.Parallel()
	members := newFakeMembers()
	app := newExamPortalApp(t, newExamFixtureRepo(t), members)

	studentList := "/api/v1/student/exams"
	parentList := "/api/v1/parent/children/" + studentMine + "/exams"

	tests := []struct {
		name       string
		req        portalReq
		wantStatus int
		wantIDs    []string
	}{
		{name: "student sees published exams of own class", req: portalReq{path: studentList, user: userStudent, role: "STUDENT"}, wantStatus: 200, wantIDs: []string{examPublished, examPublishedOld}},
		{name: "parent sees published exams of the child's class", req: portalReq{path: parentList, user: userParent, role: "PARENT"}, wantStatus: 200, wantIDs: []string{examPublished, examPublishedOld}},
		{name: "student in a class without exams gets []", req: portalReq{path: studentList, user: "kc-student-empty-class", role: "STUDENT"}, wantStatus: 200, wantIDs: []string{}},
		{name: "student without a class gets []", req: portalReq{path: studentList, user: "kc-student-no-class", role: "STUDENT"}, wantStatus: 200, wantIDs: []string{}},
		{name: "student of school B sees only school B exams (cross-tenant)", req: portalReq{path: studentList, user: userStudentB, role: "STUDENT", tenant: examSchoolB}, wantStatus: 200, wantIDs: []string{examOtherSchool}},
		{name: "parent of another family in the same school is refused", req: portalReq{path: parentList, user: userOtherParent, role: "PARENT"}, wantStatus: 403},
		{name: "parent of school B cannot list a school A child (not linked there)", req: portalReq{path: parentList, user: userParent, role: "PARENT", tenant: examSchoolB}, wantStatus: 403},
		{name: "child not held by the caller's school is not found", req: portalReq{path: "/api/v1/parent/children/std-only-in-school-a/exams", user: userParentB, role: "PARENT", tenant: examSchoolB}, wantStatus: 404},
		{name: "unknown student caller is refused", req: portalReq{path: studentList, user: "kc-nobody", role: "STUDENT"}, wantStatus: 403},
		{name: "teacher cannot use the student route", req: portalReq{path: studentList, user: userTeacher, role: "TEACHER"}, wantStatus: 403},
		{name: "admin cannot use the student route", req: portalReq{path: studentList, user: userAdmin, role: "SCHOOL_ADMIN"}, wantStatus: 403},
		{name: "teacher cannot use the parent route", req: portalReq{path: parentList, user: userTeacher, role: "TEACHER"}, wantStatus: 403},
		{name: "admin cannot use the parent route", req: portalReq{path: parentList, user: userAdmin, role: "SCHOOL_ADMIN"}, wantStatus: 403},
		{name: "parent cannot use the student route", req: portalReq{path: studentList, user: userParent, role: "PARENT"}, wantStatus: 403},
		{name: "student cannot use the parent route", req: portalReq{path: parentList, user: userStudent, role: "STUDENT"}, wantStatus: 403},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := doPortal(t, app, tt.req)
			if got.status != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", got.status, tt.wantStatus, got.body)
			}
			if tt.wantStatus != 200 {
				if len(got.env.Data) != 0 {
					t.Errorf("error response carries data: %s", got.body)
				}
				return
			}
			if string(got.env.Data) == "null" || len(got.env.Data) == 0 {
				t.Fatalf("data = %q, want an array", got.env.Data)
			}
			var items []map[string]any
			if err := json.Unmarshal(got.env.Data, &items); err != nil {
				t.Fatalf("data is not an array: %s", got.env.Data)
			}
			ids := make([]string, 0, len(items))
			for _, item := range items {
				assertKeySet(t, item, portalExamKeys)
				if item["status"] != "PUBLISHED" {
					t.Errorf("listed exam %v is not PUBLISHED", item["id"])
				}
				ids = append(ids, item["id"].(string))
			}
			if !reflect.DeepEqual(ids, tt.wantIDs) {
				t.Errorf("exam IDs = %v, want %v", ids, tt.wantIDs)
			}
		})
	}
}

func TestPortalHTTPHandler_ExamList_EmptyIsArrayLiteral(t *testing.T) {
	t.Parallel()
	app := newExamPortalApp(t, newMockAssessmentRepository(), newFakeMembers())
	for _, r := range []portalReq{
		{path: "/api/v1/student/exams", user: userStudent, role: "STUDENT"},
		{path: "/api/v1/parent/children/" + studentMine + "/exams", user: userParent, role: "PARENT"},
	} {
		got := doPortal(t, app, r)
		if got.status != 200 || !strings.Contains(got.body, `"data":[]`) {
			t.Errorf("%s: status %d body %s, want 200 with \"data\":[]", r.path, got.status, got.body)
		}
	}
}

func TestPortalHTTPHandler_ExamList_RemovedGuardianLink(t *testing.T) {
	t.Parallel()
	members := newFakeMembers()
	app := newExamPortalApp(t, newExamFixtureRepo(t), members)
	path := "/api/v1/parent/children/" + studentMine + "/exams"
	results := "/api/v1/parent/children/" + studentMine + "/exams/" + examPublished + "/results"

	if got := doPortal(t, app, portalReq{path: path, user: userParent, role: "PARENT"}); got.status != 200 {
		t.Fatalf("linked guardian: status %d, want 200", got.status)
	}
	// The school removes the guardian link: the guardian keeps an account with no children.
	members.link(examSchoolA, userParent, "PARENT")
	for _, p := range []string{path, results} {
		got := doPortal(t, app, portalReq{path: p, user: userParent, role: "PARENT"})
		if got.status != 403 && got.status != 404 {
			t.Errorf("%s after link removal: status %d, want 403 or 404", p, got.status)
		}
		if len(got.env.Data) != 0 {
			t.Errorf("%s after link removal leaked data: %s", p, got.body)
		}
	}
}

func TestPortalHTTPHandler_ExamRoutes_MemberServiceDown(t *testing.T) {
	t.Parallel()
	down := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	app := setupTestPortalAppWithMember(t, newExamFixtureRepo(t), newMockAttendanceRepository(), down.URL)

	// Student lookup fails while the access check succeeds.
	members := newFakeMembers()
	members.studentErr = http.StatusInternalServerError
	appLookupDown := newExamPortalApp(t, newExamFixtureRepo(t), members)

	tests := []struct {
		name string
		app  *fiber.App
		req  portalReq
	}{
		{name: "student list, access check down", app: app, req: portalReq{path: "/api/v1/student/exams", user: userStudent, role: "STUDENT"}},
		{name: "parent list, access check down", app: app, req: portalReq{path: "/api/v1/parent/children/" + studentMine + "/exams", user: userParent, role: "PARENT"}},
		{name: "student list, student lookup down", app: appLookupDown, req: portalReq{path: "/api/v1/student/exams", user: userStudent, role: "STUDENT"}},
		{name: "parent list, student lookup down", app: appLookupDown, req: portalReq{path: "/api/v1/parent/children/" + studentMine + "/exams", user: userParent, role: "PARENT"}},
		{name: "parent results, student lookup down", app: appLookupDown, req: portalReq{path: "/api/v1/parent/children/" + studentMine + "/exams/" + examPublished + "/results", user: userParent, role: "PARENT"}},
		{name: "student report card, student lookup down", app: appLookupDown, req: portalReq{path: "/api/v1/student/report-cards/" + examPublished, user: userStudent, role: "STUDENT"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := doPortal(t, tt.app, tt.req)
			if got.status != fiber.StatusServiceUnavailable {
				t.Errorf("status = %d, want 503; body %s", got.status, got.body)
			}
		})
	}
}

func TestPortalHTTPHandler_ExamList_RepositoryErrorIsGeneric(t *testing.T) {
	t.Parallel()
	repo := &failingExamRepo{mockAssessmentRepository: newMockAssessmentRepository(), err: errors.New("pq: secret table detail")}
	app := newExamPortalApp(t, repo, newFakeMembers())
	got := doPortal(t, app, portalReq{path: "/api/v1/student/exams", user: userStudent, role: "STUDENT"})
	if got.status != fiber.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", got.status)
	}
	if strings.Contains(got.body, "secret table") {
		t.Errorf("Go error text reached the client: %s", got.body)
	}
}

// -------------------------------------------------------------
// Handler: results and report cards are published-only
// -------------------------------------------------------------

func TestPortalHTTPHandler_ResultsAndReportCards_PublishedOnly(t *testing.T) {
	t.Parallel()
	app := newExamPortalApp(t, newExamFixtureRepo(t), newFakeMembers())

	type route struct {
		name string
		path func(examID string) string
		user string
		role string
	}
	routes := []route{
		{name: "student results", path: func(e string) string { return "/api/v1/student/exams/" + e + "/results" }, user: userStudent, role: "STUDENT"},
		{name: "student report card", path: func(e string) string { return "/api/v1/student/report-cards/" + e }, user: userStudent, role: "STUDENT"},
		{name: "parent results", path: func(e string) string { return "/api/v1/parent/children/" + studentMine + "/exams/" + e + "/results" }, user: userParent, role: "PARENT"},
		{name: "parent report card", path: func(e string) string { return "/api/v1/parent/children/" + studentMine + "/report-cards/" + e }, user: userParent, role: "PARENT"},
	}
	exams := []struct {
		name       string
		examID     string
		wantStatus int
	}{
		{name: "published", examID: examPublished, wantStatus: 200},
		{name: "scheduled", examID: examScheduled, wantStatus: 404},
		{name: "ongoing", examID: examOngoing, wantStatus: 404},
		{name: "completed", examID: examCompleted, wantStatus: 404},
		{name: "published, other class", examID: examOtherClass, wantStatus: 404},
		{name: "published, other school", examID: examOtherSchool, wantStatus: 404},
		{name: "unknown", examID: "exam-unknown", wantStatus: 404},
	}
	for _, rt := range routes {
		for _, ex := range exams {
			t.Run(rt.name+"/"+ex.name, func(t *testing.T) {
				t.Parallel()
				got := doPortal(t, app, portalReq{path: rt.path(ex.examID), user: rt.user, role: rt.role})
				if got.status != ex.wantStatus {
					t.Fatalf("status = %d, want %d; body %s", got.status, ex.wantStatus, got.body)
				}
				if ex.wantStatus == 404 {
					if got.env.Error != "exam not found" || len(got.env.Data) != 0 {
						t.Errorf("404 body = %s, want the shared \"exam not found\" body", got.body)
					}
					return
				}
				if !got.env.Success || len(got.env.Data) == 0 || string(got.env.Data) == "null" {
					t.Errorf("published exam: body %s, want data", got.body)
				}
			})
		}
	}
}

func TestPortalHTTPHandler_ResultsAndReportCards_AccessChecks(t *testing.T) {
	t.Parallel()
	app := newExamPortalApp(t, newExamFixtureRepo(t), newFakeMembers())
	childPath := "/api/v1/parent/children/" + studentMine
	tests := []struct {
		name       string
		req        portalReq
		wantStatus int
	}{
		{name: "parent of another family: results", req: portalReq{path: childPath + "/exams/" + examPublished + "/results", user: userOtherParent, role: "PARENT"}, wantStatus: 403},
		{name: "parent of another family: report card", req: portalReq{path: childPath + "/report-cards/" + examPublished, user: userOtherParent, role: "PARENT"}, wantStatus: 403},
		{name: "child not held by the caller's school: results", req: portalReq{path: "/api/v1/parent/children/std-only-in-school-a/exams/" + examPublished + "/results", user: userParentB, role: "PARENT", tenant: examSchoolB}, wantStatus: 404},
		{name: "student of school B cannot read a school A exam", req: portalReq{path: "/api/v1/student/exams/" + examPublished + "/results", user: userStudentB, role: "STUDENT", tenant: examSchoolB}, wantStatus: 404},
		{name: "teacher cannot use the student results route", req: portalReq{path: "/api/v1/student/exams/" + examPublished + "/results", user: userTeacher, role: "TEACHER"}, wantStatus: 403},
		{name: "admin cannot use the parent report card route", req: portalReq{path: childPath + "/report-cards/" + examPublished, user: userAdmin, role: "SCHOOL_ADMIN"}, wantStatus: 403},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := doPortal(t, app, tt.req)
			if got.status != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", got.status, tt.wantStatus, got.body)
			}
			if len(got.env.Data) != 0 {
				t.Errorf("refused request carries data: %s", got.body)
			}
		})
	}
}

// failingAssignmentRepo fails the homework query.
type failingAssignmentRepo struct {
	*mockAssessmentRepository
	err error
}

func (f *failingAssignmentRepo) ListPublishedAssignmentsForStudent(ctx context.Context, schoolID string, classID string, sectionID string, subjectID string) ([]*domain.Assignment, error) {
	return nil, f.err
}

// -------------------------------------------------------------
// Fixture
// -------------------------------------------------------------

const (
	hwSection      = "sec-a"
	hwOtherSection = "sec-b"

	hwClassWide      = "asgn-class-wide"
	hwOwnSection     = "asgn-own-section"
	hwOtherSectionID = "asgn-other-section"
	hwDraft          = "asgn-draft"
	hwClosed         = "asgn-closed"
	hwOtherClass     = "asgn-other-class"
	hwOtherSchool    = "asgn-other-school"
	hwScience        = "asgn-science"

	studentSectioned = "std-sectioned"
	userSectioned    = "kc-student-sectioned"
)

func seedAssignment(t *testing.T, repo *mockAssessmentRepository, schoolID string, id string, classID string, sectionID string, subjectID string, status domain.AssignmentStatus, due time.Time) {
	t.Helper()
	err := repo.CreateAssignment(context.Background(), &domain.Assignment{
		ID: id, SchoolID: schoolID, ClassID: classID, SectionID: sectionID, SubjectID: subjectID,
		TeacherID: "stf-1", Title: "Title " + id, Description: "secret description", DueDate: due,
		MaxMarks: 50, AttachmentURL: "https://files.example/secret", Status: status,
	})
	if err != nil {
		t.Fatalf("seed assignment %s: %v", id, err)
	}
}

func newHomeworkFixtureRepo(t *testing.T) *mockAssessmentRepository {
	t.Helper()
	repo := newMockAssessmentRepository()
	// Due dates stay in the future so submitting stays allowed whenever the test runs.
	base := time.Now().UTC().Truncate(time.Hour).Add(24 * time.Hour)
	pub := domain.AssignmentStatusPublished
	seedAssignment(t, repo, examSchoolA, hwClassWide, classMine, "", "sub-math", pub, base)
	seedAssignment(t, repo, examSchoolA, hwOwnSection, classMine, hwSection, "sub-math", pub, base.Add(24*time.Hour))
	seedAssignment(t, repo, examSchoolA, hwOtherSectionID, classMine, hwOtherSection, "sub-math", pub, base.Add(48*time.Hour))
	seedAssignment(t, repo, examSchoolA, hwScience, classMine, "", "sub-sci", pub, base.Add(72*time.Hour))
	seedAssignment(t, repo, examSchoolA, hwDraft, classMine, "", "sub-math", domain.AssignmentStatusDraft, base)
	seedAssignment(t, repo, examSchoolA, hwClosed, classMine, "", "sub-math", domain.AssignmentStatusClosed, base)
	seedAssignment(t, repo, examSchoolA, hwOtherClass, classOther, "", "sub-math", pub, base)
	seedAssignment(t, repo, examSchoolB, hwOtherSchool, classMine, "", "sub-math", pub, base)

	marks := 42.0
	graded := base.Add(time.Hour)
	subs := []*domain.AssignmentSubmission{
		{ID: "sub-mine", SchoolID: examSchoolA, AssignmentID: hwClassWide, StudentID: studentMine, SubmittedAt: base,
			Status: domain.SubmissionStatusGraded, MarksObtained: &marks, MaxMarks: 50, Feedback: "Well done",
			GradedBy: "stf-1", GradedAt: &graded, SubmissionText: "my answer", SubmissionFileURL: "https://files.example/mine"},
		// Another student's submission to the same assignment must never be attached.
		{ID: "sub-other", SchoolID: examSchoolA, AssignmentID: hwScience, StudentID: studentOtherFamily, SubmittedAt: base,
			Status: domain.SubmissionStatusSubmitted},
	}
	for _, sub := range subs {
		if err := repo.SubmitAssignment(context.Background(), sub); err != nil {
			t.Fatalf("seed submission %s: %v", sub.ID, err)
		}
	}
	return repo
}

func homeworkIDs(items []domain.PortalHomeworkItem) []string {
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.Assignment.ID)
	}
	return ids
}

func equalIDs(got []string, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// -------------------------------------------------------------
// Handler
// -------------------------------------------------------------

func newHomeworkPortalApp(t *testing.T, repo domain.AssessmentRepository) (*fiber.App, *fakeMembers) {
	t.Helper()
	members := newFakeMembers()
	members.students[examSchoolA+"/"+studentSectioned] = memberclient.Student{ID: studentSectioned, SchoolID: examSchoolA, ClassID: classMine, SectionID: hwSection}
	members.link(examSchoolA, userSectioned, "STUDENT", studentSectioned)
	return newExamPortalApp(t, repo, members), members
}

func TestPortalHTTPHandler_Homework(t *testing.T) {
	t.Parallel()
	app, _ := newHomeworkPortalApp(t, newHomeworkFixtureRepo(t))
	studentPath := "/api/v1/student/homework"
	childPath := func(id string) string { return "/api/v1/parent/children/" + id + "/homework" }

	tests := []struct {
		name       string
		req        portalReq
		wantStatus int
		wantIDs    []string
	}{
		{name: "student own class", req: portalReq{path: studentPath, user: userStudent, role: "STUDENT"}, wantStatus: 200, wantIDs: []string{hwClassWide, hwScience}},
		{name: "student own section", req: portalReq{path: studentPath, user: userSectioned, role: "STUDENT"}, wantStatus: 200, wantIDs: []string{hwClassWide, hwOwnSection, hwScience}},
		{name: "class_id and section_id query ignored", req: portalReq{path: studentPath + "?class_id=" + classOther + "&section_id=" + hwOtherSection, user: userStudent, role: "STUDENT"}, wantStatus: 200, wantIDs: []string{hwClassWide, hwScience}},
		{name: "subject filter", req: portalReq{path: studentPath + "?subject_id=sub-sci", user: userStudent, role: "STUDENT"}, wantStatus: 200, wantIDs: []string{hwScience}},
		{name: "student without class gets empty list", req: portalReq{path: studentPath, user: "kc-student-no-class", role: "STUDENT"}, wantStatus: 200, wantIDs: []string{}},
		{name: "student in other school", req: portalReq{path: studentPath, user: userStudentB, role: "STUDENT", tenant: examSchoolB}, wantStatus: 200, wantIDs: []string{hwOtherSchool}},
		{name: "linked guardian", req: portalReq{path: childPath(studentMine), user: userParent, role: "PARENT"}, wantStatus: 200, wantIDs: []string{hwClassWide, hwScience}},
		{name: "guardian not linked", req: portalReq{path: childPath(studentMine), user: userOtherParent, role: "PARENT"}, wantStatus: 403},
		{name: "guardian with stale link to unknown student", req: portalReq{path: childPath("std-only-in-school-a"), user: userParentB, role: "PARENT", tenant: examSchoolB}, wantStatus: 404},
		{name: "teacher on student route", req: portalReq{path: studentPath, user: userTeacher, role: "TEACHER"}, wantStatus: 403},
		{name: "admin on student route", req: portalReq{path: studentPath, user: userAdmin, role: "SCHOOL_ADMIN"}, wantStatus: 403},
		{name: "parent on student route", req: portalReq{path: studentPath, user: userParent, role: "PARENT"}, wantStatus: 403},
		{name: "student on parent route", req: portalReq{path: childPath(studentMine), user: userStudent, role: "STUDENT"}, wantStatus: 403},
		{name: "teacher on parent route", req: portalReq{path: childPath(studentMine), user: userTeacher, role: "TEACHER"}, wantStatus: 403},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := doPortal(t, app, tt.req)
			if got.status != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", got.status, tt.wantStatus, got.body)
			}
			if tt.wantStatus != 200 {
				if len(got.env.Data) != 0 && string(got.env.Data) != "null" {
					t.Errorf("error response carried data: %s", got.body)
				}
				return
			}
			if strings.TrimSpace(string(got.env.Data)) == "null" {
				t.Fatalf("data is null, want an array")
			}
			var items []domain.PortalHomeworkItem
			if err := json.Unmarshal(got.env.Data, &items); err != nil {
				t.Fatalf("decode: %v; body %s", err, got.body)
			}
			if ids := homeworkIDs(items); !equalIDs(ids, tt.wantIDs) {
				t.Errorf("assignments = %v, want %v", ids, tt.wantIDs)
			}
		})
	}
}

func TestPortalHTTPHandler_Homework_ResponseHasNoExtraFields(t *testing.T) {
	t.Parallel()
	app, _ := newHomeworkPortalApp(t, newHomeworkFixtureRepo(t))
	got := doPortal(t, app, portalReq{path: "/api/v1/student/homework", user: userStudent, role: "STUDENT"})
	if got.status != 200 {
		t.Fatalf("status = %d; body %s", got.status, got.body)
	}
	for _, leak := range []string{"school_id", "class_id", "section_id", "teacher_id", "student_id", "graded_by", "secret", examSchoolA, "stf-1", "sub-mine"} {
		if strings.Contains(got.body, leak) {
			t.Errorf("response contains %q: %s", leak, got.body)
		}
	}
	var items []map[string]any
	if err := json.Unmarshal(got.env.Data, &items); err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		assignment, _ := it["assignment"].(map[string]any)
		assertKeySet(t, assignment, []string{"due_date", "id", "status", "subject_id", "title"})
		if sub, ok := it["submission"].(map[string]any); ok {
			assertKeySet(t, sub, []string{"feedback", "graded_at", "marks_obtained", "max_marks", "status", "submitted_at"})
		}
	}
}

func TestPortalHTTPHandler_Homework_RemovedGuardianLink(t *testing.T) {
	t.Parallel()
	app, members := newHomeworkPortalApp(t, newHomeworkFixtureRepo(t))
	path := "/api/v1/parent/children/" + studentMine + "/homework"
	if got := doPortal(t, app, portalReq{path: path, user: userParent, role: "PARENT"}); got.status != 200 {
		t.Fatalf("linked guardian: status %d, want 200", got.status)
	}
	members.link(examSchoolA, userParent, "PARENT")
	if got := doPortal(t, app, portalReq{path: path, user: userParent, role: "PARENT"}); got.status != 403 {
		t.Errorf("after link removal: status %d, want 403; body %s", got.status, got.body)
	}
}

func TestPortalHTTPHandler_Homework_Failures(t *testing.T) {
	t.Parallel()
	lookupDown := newFakeMembers()
	lookupDown.studentErr = http.StatusInternalServerError
	appLookupDown := newExamPortalApp(t, newHomeworkFixtureRepo(t), lookupDown)

	repoErr := &failingAssignmentRepo{mockAssessmentRepository: newMockAssessmentRepository(), err: errors.New("pq: secret table detail")}
	appRepoErr := newExamPortalApp(t, repoErr, newFakeMembers())

	tests := []struct {
		name       string
		app        *fiber.App
		req        portalReq
		wantStatus int
	}{
		{name: "student, student lookup down", app: appLookupDown, req: portalReq{path: "/api/v1/student/homework", user: userStudent, role: "STUDENT"}, wantStatus: 503},
		{name: "parent, student lookup down", app: appLookupDown, req: portalReq{path: "/api/v1/parent/children/" + studentMine + "/homework", user: userParent, role: "PARENT"}, wantStatus: 503},
		{name: "repository error is generic", app: appRepoErr, req: portalReq{path: "/api/v1/student/homework", user: userStudent, role: "STUDENT"}, wantStatus: 500},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := doPortal(t, tt.app, tt.req)
			if got.status != tt.wantStatus {
				t.Errorf("status = %d, want %d; body %s", got.status, tt.wantStatus, got.body)
			}
			if strings.Contains(got.body, "secret table") {
				t.Errorf("Go error text reached the client: %s", got.body)
			}
		})
	}
}

// -------------------------------------------------------------
// Web client compatibility
// -------------------------------------------------------------

// portalHomeworkWebAssignment mirrors client/web/internal/domain.PortalAssignment
// to verify wire compatibility between the assessment portal handler and what
// client/web portal_client.go ListMyHomework parses.
type portalHomeworkWebAssignment struct {
	ID            string    `json:"id"`
	ClassID       string    `json:"class_id,omitempty"`
	ClassName     string    `json:"class_name,omitempty"`
	SectionID     string    `json:"section_id,omitempty"`
	SectionName   string    `json:"section_name,omitempty"`
	SubjectID     string    `json:"subject_id,omitempty"`
	SubjectName   string    `json:"subject_name,omitempty"`
	TeacherID     string    `json:"teacher_id,omitempty"`
	TeacherName   string    `json:"teacher_name,omitempty"`
	Title         string    `json:"title"`
	Description   string    `json:"description,omitempty"`
	DueDate       time.Time `json:"due_date"`
	MaxMarks      float64   `json:"max_marks"`
	AttachmentURL string    `json:"attachment_url,omitempty"`
	Status        string    `json:"status"`
}

// portalHomeworkWebSubmission mirrors client/web/internal/domain.PortalSubmission.
type portalHomeworkWebSubmission struct {
	ID                string     `json:"id"`
	AssignmentID      string     `json:"assignment_id"`
	AssignmentTitle   string     `json:"assignment_title,omitempty"`
	StudentID         string     `json:"student_id"`
	StudentName       string     `json:"student_name,omitempty"`
	SubmittedAt       time.Time  `json:"submitted_at"`
	SubmissionFileURL string     `json:"submission_file_url,omitempty"`
	SubmissionText    string     `json:"submission_text,omitempty"`
	Status            string     `json:"status"`
	MarksObtained     *float64   `json:"marks_obtained,omitempty"`
	MaxMarks          float64    `json:"max_marks,omitempty"`
	Feedback          string     `json:"feedback,omitempty"`
	GradedBy          string     `json:"graded_by,omitempty"`
	GradedAt          *time.Time `json:"graded_at,omitempty"`
}

// portalHomeworkWebItem mirrors client/web/internal/domain.PortalHomeworkItem.
type portalHomeworkWebItem struct {
	Assignment *portalHomeworkWebAssignment `json:"assignment"`
	Submission *portalHomeworkWebSubmission `json:"submission,omitempty"`
}

func TestPortalHTTPHandler_Homework_DecodesIntoWebDomainType(t *testing.T) {
	t.Parallel()
	app, _ := newHomeworkPortalApp(t, newHomeworkFixtureRepo(t))

	tests := []struct {
		name string
		req  portalReq
	}{
		{name: "student route", req: portalReq{path: "/api/v1/student/homework", user: userStudent, role: "STUDENT"}},
		{name: "parent child route", req: portalReq{path: "/api/v1/parent/children/" + studentMine + "/homework", user: userParent, role: "PARENT"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := doPortal(t, app, tt.req)
			if got.status != 200 {
				t.Fatalf("status = %d, want 200; body %s", got.status, got.body)
			}

			var webItems []portalHomeworkWebItem
			if err := json.Unmarshal(got.env.Data, &webItems); err != nil {
				t.Fatalf("failed to decode response data into web domain PortalHomeworkItem slice: %v; data: %s", err, string(got.env.Data))
			}

			if len(webItems) != 2 {
				t.Fatalf("expected 2 items, got %d", len(webItems))
			}

			var gradedItem *portalHomeworkWebItem
			var pendingItem *portalHomeworkWebItem
			for i := range webItems {
				if webItems[i].Assignment == nil {
					t.Fatalf("item[%d].Assignment is nil", i)
				}
				switch webItems[i].Assignment.ID {
				case hwClassWide:
					gradedItem = &webItems[i]
				case hwScience:
					pendingItem = &webItems[i]
				}
			}

			if gradedItem == nil {
				t.Fatalf("expected item for %s", hwClassWide)
			}
			if gradedItem.Assignment.Title != "Title "+hwClassWide {
				t.Errorf("assignment title = %q, want %q", gradedItem.Assignment.Title, "Title "+hwClassWide)
			}
			if gradedItem.Assignment.SubjectID != "sub-math" {
				t.Errorf("assignment subject_id = %q, want %q", gradedItem.Assignment.SubjectID, "sub-math")
			}
			if gradedItem.Assignment.Status != "PUBLISHED" {
				t.Errorf("assignment status = %q, want PUBLISHED", gradedItem.Assignment.Status)
			}
			if gradedItem.Assignment.DueDate.IsZero() {
				t.Errorf("assignment due_date is zero")
			}
			if gradedItem.Submission == nil {
				t.Fatalf("expected submission for %s", hwClassWide)
			}
			if gradedItem.Submission.Status != "GRADED" {
				t.Errorf("submission status = %q, want GRADED", gradedItem.Submission.Status)
			}
			if gradedItem.Submission.MarksObtained == nil || *gradedItem.Submission.MarksObtained != 42.0 {
				t.Errorf("submission marks = %v, want 42.0", gradedItem.Submission.MarksObtained)
			}
			if gradedItem.Submission.MaxMarks != 50.0 {
				t.Errorf("submission max_marks = %v, want 50.0", gradedItem.Submission.MaxMarks)
			}
			if gradedItem.Submission.Feedback != "Well done" {
				t.Errorf("submission feedback = %q, want 'Well done'", gradedItem.Submission.Feedback)
			}
			if gradedItem.Submission.SubmittedAt.IsZero() || gradedItem.Submission.GradedAt == nil || gradedItem.Submission.GradedAt.IsZero() {
				t.Errorf("submission timestamps missing or zero: %+v", gradedItem.Submission)
			}

			if pendingItem == nil {
				t.Fatalf("expected item for %s", hwScience)
			}
			if pendingItem.Submission != nil {
				t.Errorf("expected nil submission for pending item, got %+v", pendingItem.Submission)
			}
		})
	}
}

// -------------------------------------------------------------
// Handler: subject names on the portal routes
// -------------------------------------------------------------

func TestPortalHTTPHandler_SubjectNames(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		lookupErr error
		wantName  string
	}{
		{name: "lookup up", wantName: "Mathematics"},
		{name: "lookup down", lookupErr: errors.New("breaker open"), wantName: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			for _, route := range []struct {
				path string
				user string
				role string
			}{
				{"/api/v1/student/homework", userStudent, "STUDENT"},
				{"/api/v1/parent/children/" + studentMine + "/homework", userParent, "PARENT"},
				{"/api/v1/student/exams/" + examPublished + "/results", userStudent, "STUDENT"},
				{"/api/v1/parent/children/" + studentMine + "/exams/" + examPublished + "/results", userParent, "PARENT"},
				{"/api/v1/student/report-cards/" + examPublished, userStudent, "STUDENT"},
				{"/api/v1/parent/children/" + studentMine + "/report-cards/" + examPublished, userParent, "PARENT"},
			} {
				repo := newHomeworkFixtureRepo(t)
				seedExam(t, repo, examSchoolA, examPublished, domain.ExamStatusPublished, "2026-10-01", classMine)
				if err := repo.UpsertBatchExamResults(context.Background(), []*domain.ExamResult{{
					ID: "res-1", SchoolID: examSchoolA, ExamID: examPublished, ExamScheduleID: "sch-" + examPublished + "-" + classMine,
					StudentID: studentMine, SubjectID: "sub-math", MarksObtained: 81, MaxMarks: 100, Percentage: 81, Grade: "A", GPAPoint: 3.7, IsPassed: true,
				}}); err != nil {
					t.Fatal(err)
				}
				lookup := &fakeSubjectLookup{err: tt.lookupErr}
				srv := newFakeMembersServer(t)
				app := setupTestPortalAppWithLookup(t, repo, newMockAttendanceRepository(), srv, lookup)

				got := doPortal(t, app, portalReq{path: route.path, user: route.user, role: route.role, tenant: examSchoolA})
				if got.status != 200 {
					t.Fatalf("%s: status = %d, body %s", route.path, got.status, got.body)
				}
				if len(lookup.calls) != 1 {
					t.Errorf("%s: lookup calls = %d, want 1", route.path, len(lookup.calls))
				}
				names := subjectNamesIn(t, route.path, got.env.Data)
				if len(names) == 0 {
					t.Fatalf("%s: no subjects in %s", route.path, got.body)
				}
				for _, n := range names {
					if strings.Contains(route.path, "homework") && n.subjectID == "sub-sci" {
						if want := map[bool]string{true: "Science", false: ""}[tt.lookupErr == nil]; n.name != want {
							t.Errorf("%s: sub-sci name = %q, want %q", route.path, n.name, want)
						}
						continue
					}
					if n.name != tt.wantName {
						t.Errorf("%s: %s name = %q, want %q", route.path, n.subjectID, n.name, tt.wantName)
					}
				}
			}
		})
	}
}

type subjectName struct{ subjectID, name string }

// subjectNamesIn pulls (subject_id, subject_name) out of a homework, results or report-card body.
func subjectNamesIn(t *testing.T, path string, data json.RawMessage) []subjectName {
	t.Helper()
	var out []subjectName
	switch {
	case strings.Contains(path, "homework"):
		var items []struct {
			Assignment struct {
				SubjectID   string `json:"subject_id"`
				SubjectName string `json:"subject_name"`
			} `json:"assignment"`
		}
		if err := json.Unmarshal(data, &items); err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			out = append(out, subjectName{it.Assignment.SubjectID, it.Assignment.SubjectName})
		}
	case strings.Contains(path, "results"):
		var items []struct {
			SubjectID   string `json:"subject_id"`
			SubjectName string `json:"subject_name"`
		}
		if err := json.Unmarshal(data, &items); err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			out = append(out, subjectName{it.SubjectID, it.SubjectName})
		}
	default:
		var card struct {
			Subjects []struct {
				SubjectID   string `json:"subject_id"`
				SubjectName string `json:"subject_name"`
			} `json:"subjects"`
		}
		if err := json.Unmarshal(data, &card); err != nil {
			t.Fatal(err)
		}
		for _, s := range card.Subjects {
			out = append(out, subjectName{s.SubjectID, s.SubjectName})
		}
	}
	return out
}

// The homework DTO's key set includes subject_name, and subject_name_km when the subject has a Khmer
// name; nothing else changed.
func TestPortalHTTPHandler_Homework_KeySetWithSubjectNames(t *testing.T) {
	t.Parallel()
	srv := newFakeMembersServer(t)
	app := setupTestPortalAppWithLookup(t, newHomeworkFixtureRepo(t), newMockAttendanceRepository(), srv, &fakeSubjectLookup{})
	got := doPortal(t, app, portalReq{path: "/api/v1/student/homework", user: userStudent, role: "STUDENT"})
	if got.status != 200 {
		t.Fatalf("status = %d; body %s", got.status, got.body)
	}
	var items []map[string]any
	if err := json.Unmarshal(got.env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) == 0 {
		t.Fatal("no homework items")
	}
	for _, it := range items {
		assignment, _ := it["assignment"].(map[string]any)
		want := []string{"due_date", "id", "status", "subject_id", "subject_name", "title"}
		if km := subjectCatalog[assignment["subject_id"].(string)].NameKm; km != "" {
			want = []string{"due_date", "id", "status", "subject_id", "subject_name", "subject_name_km", "title"}
			if assignment["subject_name_km"] != km {
				t.Errorf("subject_name_km = %v, want %q", assignment["subject_name_km"], km)
			}
		}
		assertKeySet(t, assignment, want)
	}
}

// A school B caller never gets school A's names: the lookup is asked with the caller's tenant.
func TestPortalHTTPHandler_SubjectNames_UseCallerTenant(t *testing.T) {
	t.Parallel()
	repo := newHomeworkFixtureRepo(t)
	lookup := &fakeSubjectLookup{}
	app := setupTestPortalAppWithLookup(t, repo, newMockAttendanceRepository(), newFakeMembersServer(t), lookup)
	got := doPortal(t, app, portalReq{path: "/api/v1/student/homework", user: userStudentB, role: "STUDENT", tenant: examSchoolB})
	if got.status != 200 {
		t.Fatalf("status = %d; body %s", got.status, got.body)
	}
	for _, tenant := range lookup.tenants {
		if tenant != examSchoolB {
			t.Errorf("lookup tenant = %q, want %q", tenant, examSchoolB)
		}
	}
}

func newFakeMembersServer(t *testing.T) string {
	t.Helper()
	return memberclienttest.NewServer(t, newFakeMembers().serve).URL
}

// TestPortalHTTPHandler_SubjectNames_EndToEndWithAcademicClient exercises PortalHTTPHandler ->
// PortalService -> real academicclient.Client -> httptest academic /api/v1/internal/subjects with
// signed service-token verification, tenant isolation, and graceful 200 fallback when down.
func TestPortalHTTPHandler_SubjectNames_EndToEndWithAcademicClient(t *testing.T) {
	t.Parallel()

	type academicCall struct {
		tenant string
		ids    string
	}
	var (
		mu       sync.Mutex
		calls    []academicCall
		downMode bool
	)
	verifier := servicetokentest.ServiceVerifier("academic-service", "assessment-service")
	academicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/internal/subjects" {
			http.NotFound(w, r)
			return
		}
		claims, err := verifier.Verify(r.Header.Get(servicetoken.Header))
		if err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mu.Lock()
		calls = append(calls, academicCall{tenant: claims.TenantID, ids: r.URL.Query().Get("ids")})
		isDown := downMode
		mu.Unlock()

		if isDown {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		// Return only subjects belonging to the token's tenant.
		type row struct {
			ID   string `json:"id"`
			Code string `json:"code"`
			Name string `json:"name"`
		}
		bySchool := map[string]map[string]row{
			examSchoolA: {
				"sub-math": {ID: "sub-math", Code: "MATH-101", Name: "Mathematics"},
				"sub-sci":  {ID: "sub-sci", Code: "SCI-101", Name: "Science"},
			},
			examSchoolB: {
				"sub-math": {ID: "sub-math", Code: "MATH-B", Name: "School B Maths"},
			},
		}
		var data []row
		for _, id := range strings.Split(r.URL.Query().Get("ids"), ",") {
			if sub, ok := bySchool[claims.TenantID][id]; ok {
				data = append(data, sub)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
	}))
	t.Cleanup(academicSrv.Close)

	repo := newHomeworkFixtureRepo(t)
	seedExam(t, repo, examSchoolA, examPublished, domain.ExamStatusPublished, "2026-10-01", classMine)
	if err := repo.UpsertBatchExamResults(context.Background(), []*domain.ExamResult{{
		ID: "res-qa-e2e", SchoolID: examSchoolA, ExamID: examPublished, ExamScheduleID: "sch-" + examPublished + "-" + classMine,
		StudentID: studentMine, SubjectID: "sub-math", MarksObtained: 92, MaxMarks: 100, Percentage: 92, Grade: "A", GPAPoint: 4.0, IsPassed: true,
	}}); err != nil {
		t.Fatalf("seed result: %v", err)
	}

	client := academicclient.NewClient(academicSrv.URL, servicetokentest.ServiceSigner("assessment-service"),
		academicclient.WithRetryDelays(time.Millisecond))
	app := setupTestPortalAppWithLookup(t, repo, newMockAttendanceRepository(), newFakeMembersServer(t), client)

	routes := []struct {
		path string
		user string
		role string
	}{
		{"/api/v1/student/homework", userStudent, "STUDENT"},
		{"/api/v1/parent/children/" + studentMine + "/homework", userParent, "PARENT"},
		{"/api/v1/student/exams/" + examPublished + "/results", userStudent, "STUDENT"},
		{"/api/v1/parent/children/" + studentMine + "/exams/" + examPublished + "/results", userParent, "PARENT"},
		{"/api/v1/student/report-cards/" + examPublished, userStudent, "STUDENT"},
		{"/api/v1/parent/children/" + studentMine + "/report-cards/" + examPublished, userParent, "PARENT"},
	}

	// Academic up: 200 with batched lookup (1 call per request) and populated names.
	for _, rt := range routes {
		mu.Lock()
		calls = nil
		mu.Unlock()

		got := doPortal(t, app, portalReq{path: rt.path, user: rt.user, role: rt.role, tenant: examSchoolA})
		if got.status != 200 {
			t.Fatalf("%s status = %d, body %s", rt.path, got.status, got.body)
		}
		mu.Lock()
		gotCalls := slices.Clone(calls)
		mu.Unlock()
		if len(gotCalls) != 1 {
			t.Fatalf("%s academic calls = %d, want 1", rt.path, len(gotCalls))
		}
		if gotCalls[0].tenant != examSchoolA {
			t.Errorf("%s token tenant = %q, want %q", rt.path, gotCalls[0].tenant, examSchoolA)
		}
		for _, item := range subjectNamesIn(t, rt.path, got.env.Data) {
			if item.subjectID == "sub-math" && item.name != "Mathematics" {
				t.Errorf("%s sub-math name = %q, want Mathematics", rt.path, item.name)
			}
			if item.subjectID == "sub-sci" && item.name != "Science" {
				t.Errorf("%s sub-sci name = %q, want Science", rt.path, item.name)
			}
		}
	}

	// Academic down (503): 200 with data intact and empty subject names.
	mu.Lock()
	downMode = true
	mu.Unlock()
	for _, rt := range routes {
		got := doPortal(t, app, portalReq{path: rt.path, user: rt.user, role: rt.role, tenant: examSchoolA})
		if got.status != 200 {
			t.Fatalf("%s while academic down: status = %d, body %s", rt.path, got.status, got.body)
		}
		items := subjectNamesIn(t, rt.path, got.env.Data)
		if len(items) == 0 {
			t.Fatalf("%s while academic down: expected data rows", rt.path)
		}
		for _, item := range items {
			if item.name != "" {
				t.Errorf("%s while academic down: %s name = %q, want empty", rt.path, item.subjectID, item.name)
			}
		}
	}
}

var portalSubmissionKeys = []string{
	"assignment_id", "feedback", "graded_at", "marks_obtained", "max_marks", "status",
	"submission_file_url", "submission_text", "submitted_at",
}

func countStudentSubmissions(t *testing.T, repo *mockAssessmentRepository, schoolID string, studentID string) int {
	t.Helper()
	subs, err := repo.ListSubmissionsByStudent(context.Background(), schoolID, studentID)
	if err != nil {
		t.Fatal(err)
	}
	return len(subs)
}

func TestPortalHTTPHandler_SubmitMyHomework(t *testing.T) {
	t.Parallel()
	valid := `{"submission_text":"my homework"}`
	tests := []struct {
		name       string
		req        submissionReq
		wantStatus int
		// student whose submission count must change by wantWritten
		countSchool  string
		countStudent string
		wantWritten  int
	}{
		{name: "own class PUBLISHED class-wide", req: submissionReq{path: submitPath(hwScience), user: userStudent, body: valid}, wantStatus: 201, countSchool: examSchoolA, countStudent: studentMine, wantWritten: 1},
		{name: "own section PUBLISHED", req: submissionReq{path: submitPath(hwOwnSection), user: userSectioned, body: valid}, wantStatus: 201, countSchool: examSchoolA, countStudent: studentSectioned, wantWritten: 1},
		{name: "file only is a valid payload", req: submissionReq{path: submitPath(hwScience), user: userSectioned, body: `{"submission_file_url":"https://files.example/hw.pdf"}`}, wantStatus: 201, countSchool: examSchoolA, countStudent: studentSectioned, wantWritten: 1},
		{name: "other class", req: submissionReq{path: submitPath(hwOtherClass), user: userStudent, body: valid}, wantStatus: 404, countSchool: examSchoolA, countStudent: studentMine},
		{name: "other section", req: submissionReq{path: submitPath(hwOtherSectionID), user: userSectioned, body: valid}, wantStatus: 404, countSchool: examSchoolA, countStudent: studentSectioned},
		{name: "sectioned assignment, student without section", req: submissionReq{path: submitPath(hwOwnSection), user: userStudent, body: valid}, wantStatus: 404, countSchool: examSchoolA, countStudent: studentMine},
		{name: "DRAFT", req: submissionReq{path: submitPath(hwDraft), user: userStudent, body: valid}, wantStatus: 404, countSchool: examSchoolA, countStudent: studentMine},
		{name: "CLOSED", req: submissionReq{path: submitPath(hwClosed), user: userStudent, body: valid}, wantStatus: 404, countSchool: examSchoolA, countStudent: studentMine},
		{name: "cross-school assignment", req: submissionReq{path: submitPath(hwOtherSchool), user: userStudent, body: valid}, wantStatus: 404, countSchool: examSchoolA, countStudent: studentMine},
		{name: "cross-school caller", req: submissionReq{path: submitPath(hwClassWide), user: userStudentB, tenant: examSchoolB, body: valid}, wantStatus: 404, countSchool: examSchoolB, countStudent: studentMine},
		{name: "guessed assignment ID", req: submissionReq{path: submitPath("asgn-guessed"), user: userStudent, body: valid}, wantStatus: 404, countSchool: examSchoolA, countStudent: studentMine},
		{name: "student without class", req: submissionReq{path: submitPath(hwClassWide), user: "kc-student-no-class", body: valid}, wantStatus: 404, countSchool: examSchoolA, countStudent: "std-no-class"},
		{name: "malformed JSON", req: submissionReq{path: submitPath(hwClassWide), user: userStudent, body: `{"submission_text":`}, wantStatus: 400, countSchool: examSchoolA, countStudent: studentMine},
		{name: "empty payload", req: submissionReq{path: submitPath(hwClassWide), user: userStudent, body: `{"submission_text":"  "}`}, wantStatus: 400, countSchool: examSchoolA, countStudent: studentMine},
		{name: "unlinked caller", req: submissionReq{path: submitPath(hwClassWide), user: "kc-unknown", body: valid}, wantStatus: 403, countSchool: examSchoolA, countStudent: studentMine},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newHomeworkFixtureRepo(t)
			app, _ := newHomeworkPortalApp(t, repo)
			before := countStudentSubmissions(t, repo, tt.countSchool, tt.countStudent)
			tt.req.method = http.MethodPost
			got := doSubmissionRequest(t, app, tt.req)
			if got.status != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", got.status, tt.wantStatus, got.body)
			}
			if after := countStudentSubmissions(t, repo, tt.countSchool, tt.countStudent); after-before != tt.wantWritten {
				t.Errorf("submissions written = %d, want %d", after-before, tt.wantWritten)
			}
			if tt.wantStatus != 201 {
				if len(got.env.Data) != 0 && string(got.env.Data) != "null" {
					t.Errorf("error response carried data: %s", got.body)
				}
				for _, leak := range []string{"Title ", "secret"} {
					if strings.Contains(got.body, leak) {
						t.Errorf("error response leaked %q: %s", leak, got.body)
					}
				}
				return
			}
			var obj map[string]any
			if err := json.Unmarshal(got.env.Data, &obj); err != nil {
				t.Fatalf("decode: %v; body %s", err, got.body)
			}
			for key := range obj {
				if !slices.Contains(portalSubmissionKeys, key) {
					t.Errorf("unexpected key %q in %s", key, got.body)
				}
			}
			if obj["status"] != string(domain.SubmissionStatusSubmitted) {
				t.Errorf("status field = %v, want SUBMITTED", obj["status"])
			}
		})
	}
}

func TestPortalHTTPHandler_SubmitMyHomework_ResubmissionReturnsStoredRow(t *testing.T) {
	t.Parallel()
	repo := newHomeworkFixtureRepo(t)
	app, _ := newHomeworkPortalApp(t, repo)
	for i, text := range []string{"first", "second"} {
		got := doSubmissionRequest(t, app, submissionReq{method: http.MethodPost, path: submitPath(hwScience), user: userStudent, body: `{"submission_text":"` + text + `"}`})
		if got.status != 201 {
			t.Fatalf("submit #%d: status %d; body %s", i+1, got.status, got.body)
		}
	}
	got := doSubmissionRequest(t, app, submissionReq{method: http.MethodGet, path: "/api/v1/student/homework/" + hwScience + "/submission", user: userStudent})
	if got.status != 200 || !strings.Contains(got.body, "second") {
		t.Errorf("GET after resubmit = %d %s, want 200 with the latest text", got.status, got.body)
	}
}

func TestPortalHTTPHandler_GetMySubmission(t *testing.T) {
	t.Parallel()
	app, _ := newHomeworkPortalApp(t, newHomeworkFixtureRepo(t))
	path := func(id string) string { return "/api/v1/student/homework/" + id + "/submission" }
	tests := []struct {
		name       string
		req        submissionReq
		wantStatus int
	}{
		{name: "own submission", req: submissionReq{path: path(hwClassWide), user: userStudent}, wantStatus: 200},
		{name: "no submission", req: submissionReq{path: path(hwScience), user: userStudent}, wantStatus: 404},
		{name: "another student's submission", req: submissionReq{path: path(hwScience), user: userSectioned}, wantStatus: 404},
		{name: "same student ID in another school", req: submissionReq{path: path(hwClassWide), user: userStudentB, tenant: examSchoolB}, wantStatus: 404},
		{name: "guessed assignment ID", req: submissionReq{path: path("asgn-guessed"), user: userStudent}, wantStatus: 404},
		{name: "unlinked caller", req: submissionReq{path: path(hwClassWide), user: "kc-unknown"}, wantStatus: 403},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.req.method = http.MethodGet
			got := doSubmissionRequest(t, app, tt.req)
			if got.status != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", got.status, tt.wantStatus, got.body)
			}
			if tt.wantStatus != 200 {
				return
			}
			var obj map[string]any
			if err := json.Unmarshal(got.env.Data, &obj); err != nil {
				t.Fatal(err)
			}
			// The fixture submission is graded and has every optional field set.
			assertKeySet(t, obj, portalSubmissionKeys)
			for _, leak := range []string{"sub-mine", examSchoolA, "stf-1", studentMine, "Title "} {
				if strings.Contains(got.body, leak) {
					t.Errorf("response contains %q: %s", leak, got.body)
				}
			}
		})
	}
}

// failingSubmissionRepo makes the repository calls behind the submission routes fail.
type failingSubmissionRepo struct {
	*mockAssessmentRepository
}

var errSubmissionRepoDown = errors.New("db down: pq secret detail")

func (f *failingSubmissionRepo) GetAssignment(ctx context.Context, schoolID string, id string) (*domain.Assignment, error) {
	return nil, errSubmissionRepoDown
}

func (f *failingSubmissionRepo) GetSubmissionByStudent(ctx context.Context, schoolID string, assignmentID string, studentID string) (*domain.AssignmentSubmission, error) {
	return nil, errSubmissionRepoDown
}

func TestPortalHTTPHandler_Submission_RepositoryFailureIs500(t *testing.T) {
	t.Parallel()
	app, _ := newHomeworkPortalApp(t, &failingSubmissionRepo{newHomeworkFixtureRepo(t)})
	for _, r := range []submissionReq{
		{method: http.MethodGet, path: "/api/v1/student/homework/" + hwClassWide + "/submission", user: userStudent},
		{method: http.MethodPost, path: submitPath(hwClassWide), user: userStudent, body: `{"submission_text":"x"}`},
	} {
		got := doSubmissionRequest(t, app, r)
		if got.status != 500 {
			t.Errorf("%s: status = %d, want 500; body %s", r.method, got.status, got.body)
		}
		if strings.Contains(got.body, "secret") || strings.Contains(got.body, "db down") {
			t.Errorf("%s: internal error leaked: %s", r.method, got.body)
		}
	}
}

func TestPortalHTTPHandler_Submit_MemberServiceDownIs503(t *testing.T) {
	t.Parallel()
	repo := newHomeworkFixtureRepo(t)
	app, members := newHomeworkPortalApp(t, repo)
	members.studentErr = http.StatusServiceUnavailable
	got := doSubmissionRequest(t, app, submissionReq{method: http.MethodPost, path: submitPath(hwClassWide), user: userStudent, body: `{"submission_text":"x"}`})
	if got.status != 503 {
		t.Errorf("status = %d, want 503; body %s", got.status, got.body)
	}
	if n := countStudentSubmissions(t, repo, examSchoolA, studentMine); n != 1 {
		t.Errorf("submissions = %d, want the 1 seeded", n)
	}
}

// seedPriorSubmission stores an earlier submission of studentMine to hwScience with the given
// status. A GRADED row carries a grade, as after a teacher's GradeSubmission.
func seedPriorSubmission(repo *mockAssessmentRepository, status domain.SubmissionStatus) {
	sub := &domain.AssignmentSubmission{
		ID: "sub-prior", SchoolID: examSchoolA, AssignmentID: hwScience, StudentID: studentMine,
		SubmittedAt: time.Now().Add(-time.Hour), SubmissionText: "first answer", Status: status,
	}
	if status == domain.SubmissionStatusGraded {
		marks := 17.5
		gradedAt := time.Now().Add(-time.Minute)
		sub.MarksObtained, sub.Feedback, sub.GradedBy, sub.GradedAt = &marks, "well done", "tch-1", &gradedAt
	}
	repo.mu.Lock()
	repo.submissions[sub.ID] = sub
	repo.mu.Unlock()
}

func storedPrior(t *testing.T, repo *mockAssessmentRepository) *domain.AssignmentSubmission {
	t.Helper()
	sub, err := repo.GetSubmissionByStudent(context.Background(), examSchoolA, hwScience, studentMine)
	if err != nil {
		t.Fatal(err)
	}
	return sub
}

func TestPortalHTTPHandler_SubmitMyHomework_GradedIs409(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		prior      domain.SubmissionStatus
		wantStatus int
	}{
		{name: "graded", prior: domain.SubmissionStatusGraded, wantStatus: http.StatusConflict},
		{name: "submitted", prior: domain.SubmissionStatusSubmitted, wantStatus: http.StatusCreated},
		{name: "late", prior: domain.SubmissionStatusLate, wantStatus: http.StatusCreated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newHomeworkFixtureRepo(t)
			seedPriorSubmission(repo, tt.prior)
			app, _ := newHomeworkPortalApp(t, repo)
			before := countStudentSubmissions(t, repo, examSchoolA, studentMine)
			got := doSubmissionRequest(t, app, submissionReq{method: http.MethodPost, path: submitPath(hwScience), user: userStudent, body: `{"submission_text":"second answer"}`})
			if got.status != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", got.status, tt.wantStatus, got.body)
			}
			if tt.wantStatus != http.StatusConflict {
				return
			}
			if got.env.Success || !strings.Contains(got.body, "already been graded") {
				t.Errorf("409 body must carry the domain message: %s", got.body)
			}
			if len(got.env.Data) != 0 && string(got.env.Data) != "null" {
				t.Errorf("409 response carried data: %s", got.body)
			}
			if after := countStudentSubmissions(t, repo, examSchoolA, studentMine); after != before {
				t.Errorf("rejected resubmission wrote rows: %d -> %d", before, after)
			}
			if s := storedPrior(t, repo); s.SubmissionText != "first answer" || s.Status != domain.SubmissionStatusGraded {
				t.Errorf("graded row changed: %+v", s)
			}
		})
	}
}

func TestHandInRefusesLinksThatAreNotPlainHTTPS(t *testing.T) {
	t.Parallel()
	for _, link := range []string{"http://e.example", "HTTPS://e.example", "//e.example", "javascript:alert(1)", "data:text/html,x", "https://a@e.example", `https://e.example\\@x`, " https://e.example", `https://e.example\n`} {
		repo := newHomeworkFixtureRepo(t)
		app, _ := newHomeworkPortalApp(t, repo)
		before := countStudentSubmissions(t, repo, examSchoolA, studentMine)
		got := doSubmissionRequest(t, app, submissionReq{method: http.MethodPost, path: submitPath(hwScience), user: userStudent,
			body: `{"submission_text":"answer","submission_file_url":"` + link + `"}`})
		if got.status != http.StatusBadRequest || !strings.Contains(got.body, domain.ErrInvalidSubmissionLink.Error()) {
			t.Errorf("link %s: %d %s, want 400", link, got.status, got.body)
		}
		if n := countStudentSubmissions(t, repo, examSchoolA, studentMine); n != before {
			t.Errorf("link %s: %d rows written", link, n-before)
		}
	}
}

func TestHandInIgnoresIdentityAndStatusInTheBody(t *testing.T) {
	t.Parallel()
	repo := newHomeworkFixtureRepo(t)
	app, _ := newHomeworkPortalApp(t, repo)
	seeded := map[string]bool{}
	for id := range repo.submissions {
		seeded[id] = true
	}
	got := doSubmissionRequest(t, app, submissionReq{method: http.MethodPost, path: submitPath(hwScience), user: userStudent,
		body: `{"submission_text":"answer","student_id":"other","school_id":"other","status":"GRADED","marks_obtained":20}`})
	if got.status != http.StatusCreated {
		t.Fatalf("status %d %s", got.status, got.body)
	}
	for id, s := range repo.submissions {
		if seeded[id] {
			continue
		}
		if s.AssignmentID != hwScience || (s.StudentID != studentMine || s.SchoolID != examSchoolA || s.Status != domain.SubmissionStatusSubmitted || s.MarksObtained != nil) {
			t.Errorf("stored %+v", s)
		}
	}
}

func TestHandInRefusalsAreIdenticalForEveryForeignHomework(t *testing.T) {
	t.Parallel()
	repo := newHomeworkFixtureRepo(t)
	app, _ := newHomeworkPortalApp(t, repo)
	first := ""
	for _, id := range []string{hwOtherClass, hwOtherSectionID, hwOtherSchool, hwDraft, hwClosed, "unknown"} {
		got := doSubmissionRequest(t, app, submissionReq{method: http.MethodPost, path: submitPath(id), user: userStudent, body: `{"submission_text":"x"}`})
		if first == "" {
			first = got.body
		}
		if got.status != http.StatusNotFound || got.body != first {
			t.Errorf("%s: %d %s, want 404 %s", id, got.status, got.body, first)
		}
	}
}

func TestHandInAPIIsForStudentsOnly(t *testing.T) {
	t.Parallel()
	for user, role := range map[string]string{userTeacher: "TEACHER", userParent: "PARENT", userAdmin: "SCHOOL_ADMIN"} {
		repo := newHomeworkFixtureRepo(t)
		app, _ := newHomeworkPortalApp(t, repo)
		before := len(repo.submissions)
		req := httptest.NewRequest(http.MethodPost, submitPath(hwScience), strings.NewReader(`{"submission_text":"x"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User-ID", user)
		req.Header.Set("X-User-Role", role)
		resp, err := app.Test(req, 10000)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden || len(repo.submissions) != before {
			t.Errorf("%s: status %d, rows written %d", role, resp.StatusCode, len(repo.submissions)-before)
		}
	}
}

// -------------------------------------------------------------
// Fake member-service Internal Ownership Endpoint
// -------------------------------------------------------------

// newFakeMemberService spins up an httptest server standing in for member-service's
// "/api/v1/internal/students/authorized" endpoint, so portal handler tests can exercise
// real ownership-verification HTTP round trips without depending on member-service itself.
func newFakeMemberService(t *testing.T, byUser map[string]memberclient.AuthorizedStudents) *httptest.Server {
	t.Helper()
	srv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		userID := r.URL.Query().Get("user_id")
		authorized, ok := byUser[userID]
		w.Header().Set("Content-Type", "application/json")
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(fiber.Map{"success": false, "error": "not found"})
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(fiber.Map{"success": true, "data": authorized})
	})
	t.Cleanup(srv.Close)
	return srv
}

func setupTestPortalApp(t *testing.T, assessRepo domain.AssessmentRepository, attendanceRepo domain.AttendanceRepository, byUser map[string]memberclient.AuthorizedStudents) *fiber.App {
	t.Helper()
	return setupTestPortalAppWithMember(t, assessRepo, attendanceRepo, newFakeMemberService(t, byUser).URL)
}

func setupTestPortalAppWithMember(t *testing.T, assessRepo domain.AssessmentRepository, attendanceRepo domain.AttendanceRepository, memberURL string) *fiber.App {
	t.Helper()
	return setupTestPortalAppWithLookup(t, assessRepo, attendanceRepo, memberURL, nil)
}

// setupTestPortalAppWithLookup is setupTestPortalAppWithMember with subject names resolved by subjects.
func setupTestPortalAppWithLookup(t *testing.T, assessRepo domain.AssessmentRepository, attendanceRepo domain.AttendanceRepository, memberURL string, subjects service.SubjectLookup) *fiber.App {
	t.Helper()
	app := fiber.New()

	app.Use(func(c *fiber.Ctx) error {
		tenantID := c.Get("X-Tenant-ID")
		if tenantID == "" {
			tenantID = testAssessmentSchoolID
		}
		c.Locals("tenant_id", tenantID)
		userID := c.Get("X-User-ID")
		c.Locals("user_id", userID)
		role := c.Get("X-User-Role")
		c.Locals("user_role", role)
		return c.Next()
	})

	attendanceSvc := newAttendanceServiceForTest(attendanceRepo)
	assessmentSvc := newAssessmentServiceForTest(assessRepo, attendanceRepo)
	portalSvc := service.NewPortalService(assessmentSvc, attendanceSvc, subjects)

	memberClient := memberclienttest.NewClient(memberURL)

	h := handler.NewPortalHTTPHandler(assessmentSvc, portalSvc, memberClient)
	api := app.Group("/api/v1")
	h.RegisterRoutes(api)
	return app
}

// -------------------------------------------------------------
// Attendance & Homework Ownership Tests
// -------------------------------------------------------------

func TestPortalHTTPHandler_StudentAttendance_OwnershipEnforced(t *testing.T) {
	attendanceRepo := newMockAttendanceRepository()
	assessRepo := newMockAssessmentRepository()

	_ = attendanceRepo.UpsertBatchAttendance(context.Background(), []*domain.AttendanceRecord{
		{
			ID: "att-1", SchoolID: testAssessmentSchoolID, StudentID: "std-1",
			ClassID: "cls-g10", SectionID: "sec-10a", Date: time.Now().Format("2006-01-02"),
			AttendanceMode: domain.ModeDaily, Status: domain.StatusPresent,
		},
	})

	byUser := map[string]memberclient.AuthorizedStudents{
		"kc-user-student-1": {Role: "STUDENT", StudentIDs: []string{"std-1"}},
	}
	app := setupTestPortalApp(t, assessRepo, attendanceRepo, byUser)

	t.Run("happy - student views own attendance", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/student/attendance", nil)
		req.Header.Set("X-User-ID", "kc-user-student-1")
		req.Header.Set("X-User-Role", "STUDENT")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusOK {
			t.Fatalf("expected 200 OK, got %d (err: %v)", resp.StatusCode, err)
		}
	})

	t.Run("unhappy - unrecognized caller is denied", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/student/attendance", nil)
		req.Header.Set("X-User-ID", "kc-user-unknown")
		req.Header.Set("X-User-Role", "STUDENT")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for unresolved caller, got %d (err: %v)", resp.StatusCode, err)
		}
	})
}

func TestPortalHTTPHandler_ParentChildAttendance_RejectsUnlinkedChild(t *testing.T) {
	attendanceRepo := newMockAttendanceRepository()
	assessRepo := newMockAssessmentRepository()

	byUser := map[string]memberclient.AuthorizedStudents{
		"kc-user-parent-1": {Role: "PARENT", StudentIDs: []string{"std-linked"}},
	}
	app := setupTestPortalApp(t, assessRepo, attendanceRepo, byUser)

	t.Run("happy - guardian views a linked child's attendance", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/parent/children/std-linked/attendance", nil)
		req.Header.Set("X-User-ID", "kc-user-parent-1")
		req.Header.Set("X-User-Role", "PARENT")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusOK {
			t.Fatalf("expected 200 OK for linked child, got %d (err: %v)", resp.StatusCode, err)
		}
	})

	t.Run("unhappy - guardian is forbidden from viewing an unlinked student", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/parent/children/std-not-mine/attendance", nil)
		req.Header.Set("X-User-ID", "kc-user-parent-1")
		req.Header.Set("X-User-Role", "PARENT")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for an unlinked student, got %d (err: %v)", resp.StatusCode, err)
		}
	})
}

func TestPortalHTTPHandler_SubmitMyHomework_IgnoresSpoofedStudentID(t *testing.T) {
	attendanceRepo := newMockAttendanceRepository()
	assessRepo := newMockAssessmentRepository()

	asgn := &domain.Assignment{
		ID: "asgn-1", SchoolID: testAssessmentSchoolID, ClassID: "cls-g10", SubjectID: "sub-math",
		TeacherID: "stf-1", Title: "Algebra Worksheet", DueDate: time.Now().Add(48 * time.Hour),
		MaxMarks: 100, Status: domain.AssignmentStatusPublished,
	}
	if err := assessRepo.CreateAssignment(context.Background(), asgn); err != nil {
		t.Fatalf("failed to seed assignment: %v", err)
	}

	members := newFakeMembers()
	members.students[testAssessmentSchoolID+"/std-1"] = memberclient.Student{ID: "std-1", SchoolID: testAssessmentSchoolID, ClassID: "cls-g10"}
	members.link(testAssessmentSchoolID, "kc-user-student-1", "STUDENT", "std-1")
	srv := memberclienttest.NewServer(t, members.serve)
	app := setupTestPortalAppWithMember(t, assessRepo, attendanceRepo, srv.URL)

	// The caller (std-1) tries to submit homework claiming to be a DIFFERENT student in the payload;
	// the handler must ignore the client-supplied student_id and force it to the resolved identity.
	payload := []byte(`{"student_id":"std-someone-else","submission_text":"My answer"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/student/homework/asgn-1/submissions", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-ID", "kc-user-student-1")
	req.Header.Set("X-User-Role", "STUDENT")
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != fiber.StatusCreated {
		t.Fatalf("expected 201 Created, got %d (err: %v)", resp.StatusCode, err)
	}

	sub, err := assessRepo.GetSubmissionByStudent(context.Background(), testAssessmentSchoolID, "asgn-1", "std-1")
	if err != nil {
		t.Fatalf("expected submission recorded under the resolved caller identity (std-1): %v", err)
	}
	if sub.StudentID != "std-1" {
		t.Errorf("expected submission student_id to be forced to 'std-1', got %q (spoofing not prevented)", sub.StudentID)
	}
}

func TestPortalHTTPHandler_MemberServiceDownIsServiceUnavailable(t *testing.T) {
	var calls atomic.Int32
	memberSrv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	app := setupTestPortalAppWithMember(t, newMockAssessmentRepository(), newMockAttendanceRepository(), memberSrv.URL)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/parent/children/std-1/attendance", nil)
	req.Header.Set("X-User-ID", "kc-parent-1")
	req.Header.Set("X-User-Role", "PARENT")
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != fiber.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503 when member-service keeps failing", resp.StatusCode)
	}
	if calls.Load() != 3 {
		t.Errorf("member-service called %d times, want 3 (one try and two retries)", calls.Load())
	}
}
