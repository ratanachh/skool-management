package assessment_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v2"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
)

// -------------------------------------------------------------
// Mock repository: portal exam queries (INC1-05)
// -------------------------------------------------------------

func (m *mockAssessmentRepository) ListPublishedExamsForClass(ctx context.Context, schoolID string, classID string) ([]*domain.Exam, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := make([]*domain.Exam, 0)
	for _, e := range m.exams {
		if e.SchoolID != schoolID || e.Status != domain.ExamStatusPublished {
			continue
		}
		if m.scheduledLocked(schoolID, e.ID, classID) {
			copyE := *e
			list = append(list, &copyE)
		}
	}
	sort.Slice(list, func(i int, j int) bool {
		if list[i].StartDate != list[j].StartDate {
			return list[i].StartDate > list[j].StartDate
		}
		return list[i].ID < list[j].ID
	})
	return list, nil
}

func (m *mockAssessmentRepository) IsExamScheduledForClass(ctx context.Context, schoolID string, examID string, classID string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.scheduledLocked(schoolID, examID, classID), nil
}

func (m *mockAssessmentRepository) scheduledLocked(schoolID string, examID string, classID string) bool {
	for _, s := range m.schedules {
		if s.SchoolID == schoolID && s.ExamID == examID && s.ClassID == classID {
			return true
		}
	}
	return false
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

// scheduleOnlyFailingRepo finds exams but fails the class-schedule check.
type scheduleOnlyFailingRepo struct {
	*mockAssessmentRepository
	err error
}

func (f *scheduleOnlyFailingRepo) IsExamScheduledForClass(ctx context.Context, schoolID string, examID string, classID string) (bool, error) {
	return false, f.err
}

// -------------------------------------------------------------
// Fixtures
// -------------------------------------------------------------

const (
	examSchoolA = testAssessmentSchoolID
	examSchoolB = "tenant-oakridge-uuid-002"
	classMine   = "cls-g10"
	classOther  = "cls-g11"

	examPublished      = "exam-published"
	examPublishedOld   = "exam-published-old"
	examScheduled      = "exam-scheduled"
	examOngoing        = "exam-ongoing"
	examCompleted      = "exam-completed"
	examOtherClass     = "exam-other-class"
	examOtherSchool    = "exam-other-school"
	examNoSchedule     = "exam-no-schedule"
	studentMine        = "std-mine"
	studentOtherFamily = "std-other-family"
)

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

func newPortalServiceForExamTest(repo domain.AssessmentRepository) *service.PortalService {
	attendanceRepo := newMockAttendanceRepository()
	return service.NewPortalService(newAssessmentServiceForTest(repo, attendanceRepo), newAttendanceServiceForTest(attendanceRepo), nil)
}

func examIDs(views []domain.PortalExam) []string {
	ids := make([]string, 0, len(views))
	for _, v := range views {
		ids = append(ids, v.ID)
	}
	return ids
}

// -------------------------------------------------------------
// Domain
// -------------------------------------------------------------

func TestExam_IsPublished(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		exam *domain.Exam
		want bool
	}{
		{name: "published", exam: &domain.Exam{Status: domain.ExamStatusPublished}, want: true},
		{name: "scheduled", exam: &domain.Exam{Status: domain.ExamStatusScheduled}},
		{name: "ongoing", exam: &domain.Exam{Status: domain.ExamStatusOngoing}},
		{name: "completed", exam: &domain.Exam{Status: domain.ExamStatusCompleted}},
		{name: "empty status", exam: &domain.Exam{}},
		{name: "lower-case lookalike", exam: &domain.Exam{Status: "published"}},
		{name: "nil exam", exam: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.exam.IsPublished(); got != tt.want {
				t.Errorf("IsPublished() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestNewPortalExam_AllowListedKeys(t *testing.T) {
	t.Parallel()
	exam := &domain.Exam{
		ID: "e1", SchoolID: "school-secret", AcademicYearID: "ay", TermID: "t", Name: "Midterm",
		ExamType: domain.ExamTypeMidTerm, StartDate: "2026-10-01", EndDate: "2026-10-07",
		GradingScaleID: "scale-secret", Status: domain.ExamStatusPublished,
	}
	raw, err := json.Marshal(domain.NewPortalExam(exam))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	assertKeySet(t, got, portalExamKeys)
	if got["name"] != "Midterm" || got["status"] != "PUBLISHED" || got["start_date"] != "2026-10-01" {
		t.Errorf("unexpected values: %v", got)
	}
}

var portalExamKeys = []string{"academic_year_id", "end_date", "exam_type", "id", "name", "start_date", "status", "term_id"}

func assertKeySet(t *testing.T, obj map[string]any, want []string) {
	t.Helper()
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if !reflect.DeepEqual(keys, want) {
		t.Errorf("JSON keys = %v, want exactly %v", keys, want)
	}
}

// -------------------------------------------------------------
// Service
// -------------------------------------------------------------

func TestPortalService_ListPublishedExamsForStudent(t *testing.T) {
	t.Parallel()
	repoErr := errors.New("connection reset")
	tests := []struct {
		name     string
		repo     domain.AssessmentRepository
		schoolID string
		classID  string
		want     []string
		wantErr  error
	}{
		{
			name: "only published exams of the class, newest first", repo: newExamFixtureRepo(t),
			schoolID: examSchoolA, classID: classMine, want: []string{examPublished, examPublishedOld},
		},
		{
			name: "other class sees its own published exams only", repo: newExamFixtureRepo(t),
			schoolID: examSchoolA, classID: classOther, want: []string{examOtherClass, examPublished},
		},
		{
			name: "other school with the same class ID sees only its own exam", repo: newExamFixtureRepo(t),
			schoolID: examSchoolB, classID: classMine, want: []string{examOtherSchool},
		},
		{
			name: "class without exams gets an empty list", repo: newExamFixtureRepo(t),
			schoolID: examSchoolA, classID: "cls-empty", want: []string{},
		},
		{
			name: "school without exams gets an empty list", repo: newMockAssessmentRepository(),
			schoolID: examSchoolA, classID: classMine, want: []string{},
		},
		{
			name: "student without a class gets an empty list", repo: newExamFixtureRepo(t),
			schoolID: examSchoolA, classID: "", want: []string{},
		},
		{
			name: "repository error is wrapped", repo: &failingExamRepo{mockAssessmentRepository: newMockAssessmentRepository(), err: repoErr},
			schoolID: examSchoolA, classID: classMine, wantErr: repoErr,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := newPortalServiceForExamTest(tt.repo).ListPublishedExamsForStudent(context.Background(), tt.schoolID, tt.classID)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want wrapping %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got == nil {
				t.Fatal("got a nil slice, want a non-nil slice so the JSON is []")
			}
			if ids := examIDs(got); !reflect.DeepEqual(ids, tt.want) {
				t.Errorf("exams = %v, want %v", ids, tt.want)
			}
			for _, v := range got {
				if v.Status != domain.ExamStatusPublished {
					t.Errorf("exam %s has status %s", v.ID, v.Status)
				}
			}
		})
	}
}

func TestPortalService_EnsureExamVisible(t *testing.T) {
	t.Parallel()
	repoErr := errors.New("connection reset")
	tests := []struct {
		name     string
		repo     domain.AssessmentRepository
		schoolID string
		examID   string
		classID  string
		wantErr  error
	}{
		{name: "published and scheduled for the class", schoolID: examSchoolA, examID: examPublished, classID: classMine},
		{name: "published exam shared by two classes", schoolID: examSchoolA, examID: examPublished, classID: classOther},
		{name: "scheduled status is hidden", schoolID: examSchoolA, examID: examScheduled, classID: classMine, wantErr: domain.ErrExamNotFound},
		{name: "ongoing status is hidden", schoolID: examSchoolA, examID: examOngoing, classID: classMine, wantErr: domain.ErrExamNotFound},
		{name: "completed status is hidden", schoolID: examSchoolA, examID: examCompleted, classID: classMine, wantErr: domain.ErrExamNotFound},
		{name: "published exam of another class", schoolID: examSchoolA, examID: examOtherClass, classID: classMine, wantErr: domain.ErrExamNotFound},
		{name: "published exam without any schedule", schoolID: examSchoolA, examID: examNoSchedule, classID: classMine, wantErr: domain.ErrExamNotFound},
		{name: "exam of another school", schoolID: examSchoolA, examID: examOtherSchool, classID: classMine, wantErr: domain.ErrExamNotFound},
		{name: "unknown exam", schoolID: examSchoolA, examID: "exam-unknown", classID: classMine, wantErr: domain.ErrExamNotFound},
		{name: "empty exam ID", schoolID: examSchoolA, examID: "", classID: classMine, wantErr: domain.ErrExamNotFound},
		{name: "student without a class", schoolID: examSchoolA, examID: examPublished, classID: "", wantErr: domain.ErrExamNotFound},
		{
			name: "exam lookup error is wrapped, not a not-found", schoolID: examSchoolA, examID: examPublished, classID: classMine,
			repo: &failingExamRepo{mockAssessmentRepository: newExamFixtureRepo(t), err: repoErr}, wantErr: repoErr,
		},
		{
			name: "schedule check error is wrapped", schoolID: examSchoolA, examID: examPublished, classID: classMine,
			repo: &scheduleOnlyFailingRepo{mockAssessmentRepository: newExamFixtureRepo(t), err: repoErr}, wantErr: repoErr,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := tt.repo
			if repo == nil {
				repo = newExamFixtureRepo(t)
			}
			err := newPortalServiceForExamTest(repo).EnsureExamVisible(context.Background(), tt.schoolID, tt.examID, tt.classID)
			if tt.wantErr == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr == repoErr && errors.Is(err, domain.ErrExamNotFound) {
				t.Errorf("a repository failure must not look like a missing exam: %v", err)
			}
		})
	}
}

// -------------------------------------------------------------
// Handler: fake member-service that knows schools
// -------------------------------------------------------------

// fakeMembers is a tenant-aware member-service: authorized students and student records are keyed
// by the tenant of the verified service token, as in the real service.
type fakeMembers struct {
	mu         sync.Mutex
	authorized map[string]memberclient.AuthorizedStudents // tenant + "/" + userID
	students   map[string]memberclient.Student            // tenant + "/" + studentID
	studentErr int                                        // when set, the student lookup answers this status
}

func (f *fakeMembers) link(tenantID string, userID string, role string, studentIDs ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.authorized[tenantID+"/"+userID] = memberclient.AuthorizedStudents{Role: role, StudentIDs: studentIDs}
}

func (f *fakeMembers) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	tenantID := memberclienttest.TenantID(r)
	w.Header().Set("Content-Type", "application/json")
	notFound := func() {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(fiber.Map{"success": false, "error": "not found"})
	}
	if r.URL.Path == "/students/authorized" {
		authorized, ok := f.authorized[tenantID+"/"+r.URL.Query().Get("user_id")]
		if !ok {
			notFound()
			return
		}
		_ = json.NewEncoder(w).Encode(fiber.Map{"success": true, "data": authorized})
		return
	}
	if id, ok := strings.CutPrefix(r.URL.Path, "/students/"); ok {
		if f.studentErr != 0 {
			w.WriteHeader(f.studentErr)
			return
		}
		student, ok := f.students[tenantID+"/"+id]
		if !ok {
			notFound()
			return
		}
		_ = json.NewEncoder(w).Encode(fiber.Map{"success": true, "data": student})
		return
	}
	notFound()
}

const (
	userStudent     = "kc-student"
	userParent      = "kc-parent"
	userOtherParent = "kc-other-parent"
	userParentB     = "kc-parent-school-b"
	userStudentB    = "kc-student-school-b"
	userTeacher     = "kc-teacher"
	userAdmin       = "kc-admin"
)

func newFakeMembers() *fakeMembers {
	f := &fakeMembers{
		authorized: map[string]memberclient.AuthorizedStudents{},
		students: map[string]memberclient.Student{
			examSchoolA + "/" + studentMine:        {ID: studentMine, SchoolID: examSchoolA, ClassID: classMine},
			examSchoolA + "/" + studentOtherFamily: {ID: studentOtherFamily, SchoolID: examSchoolA, ClassID: classMine},
			examSchoolA + "/std-no-class":          {ID: "std-no-class", SchoolID: examSchoolA},
			examSchoolA + "/std-empty-class":       {ID: "std-empty-class", SchoolID: examSchoolA, ClassID: "cls-empty"},
			// School B has a student with the same ID in a class with the same ID.
			examSchoolB + "/" + studentMine: {ID: studentMine, SchoolID: examSchoolB, ClassID: classMine},
		},
	}
	f.link(examSchoolA, userStudent, "STUDENT", studentMine)
	f.link(examSchoolA, userParent, "PARENT", studentMine)
	f.link(examSchoolA, userOtherParent, "PARENT", studentOtherFamily)
	f.link(examSchoolA, "kc-student-no-class", "STUDENT", "std-no-class")
	f.link(examSchoolA, "kc-student-empty-class", "STUDENT", "std-empty-class")
	f.link(examSchoolB, userStudentB, "STUDENT", studentMine)
	// A guardian in school B with a stale link to a child ID that member-service does not hold
	// in school B: the student lookup is scoped to the caller's school and answers 404.
	f.link(examSchoolB, userParentB, "PARENT", "std-only-in-school-a")
	return f
}

type portalReq struct {
	path   string
	user   string
	role   string
	tenant string
}

type portalResp struct {
	status int
	body   string
	env    struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
		Error   string          `json:"error"`
	}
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
