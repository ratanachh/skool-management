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
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/handler"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// Unit tests: GRADED-only marks, the grade precondition expected_submitted_at
// and the staff resubmission read-back.

const unitSchool = "tenant-submission-unit"

var gradeOnlyKeys = []string{"marks_obtained", "feedback", "graded_at", "graded_by"}

// gradedLeftovers builds a submission that still carries marks, feedback and a grade date, as a
// row could before the graded-submission guard, in the given status.
func gradedLeftovers(status domain.SubmissionStatus) *domain.AssignmentSubmission {
	marks := 17.0
	gradedAt := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	return &domain.AssignmentSubmission{
		ID: "sub-1", SchoolID: unitSchool, AssignmentID: "asg-1", StudentID: "std-1",
		SubmittedAt: time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC), SubmissionText: "my work",
		Status: status, MarksObtained: &marks, MaxMarks: 20, Feedback: "Good", GradedBy: "stf-1", GradedAt: &gradedAt,
	}
}

// TestGradeHandler covers the grade route's 409 and the staff list's GRADED-only keys.
func TestGradeHandler(t *testing.T) {
	t.Parallel()
	submittedAt := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	repo := newMockAssessmentRepository()
	submitted := gradedLeftovers(domain.SubmissionStatusSubmitted)
	submitted.SubmittedAt = submittedAt
	late := gradedLeftovers(domain.SubmissionStatusLate)
	late.ID, late.StudentID = "sub-2", "std-2"
	repo.submissions[submitted.ID] = submitted
	repo.submissions[late.ID] = late
	app := setupTestAssessmentApp(newMockAttendanceRepository(), repo)

	call := func(method string, path string, body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Tenant-ID", unitSchool)
		resp, err := app.Test(req, 3000)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return resp.StatusCode, out
	}

	// Stale grade data on SUBMITTED and LATE rows never reaches the staff list.
	status, out := call(http.MethodGet, "/api/v1/assignments/asg-1/submissions", "")
	if status != http.StatusOK {
		t.Fatalf("list submissions = %d", status)
	}
	items, _ := out["data"].([]any)
	if len(items) != 2 {
		t.Fatalf("list submissions returned %d items, want 2", len(items))
	}
	for _, it := range items {
		item := it.(map[string]any)
		for _, key := range gradeOnlyKeys {
			if _, has := item[key]; has {
				t.Errorf("%v submission carries %q", item["status"], key)
			}
		}
	}

	status, out = call(http.MethodPut, "/api/v1/assignments/submissions/sub-1/grade",
		`{"marks_obtained": 17, "expected_submitted_at": "2026-12-02T10:05:00Z"}`)
	if status != http.StatusConflict || out["error"] != "this submission changed while you were grading" {
		t.Fatalf("grade with a stale expected_submitted_at = %d %v, want 409", status, out)
	}
	if repo.submissions["sub-1"].Status != domain.SubmissionStatusSubmitted {
		t.Fatal("a 409 grade wrote the submission")
	}

	for _, marks := range []string{"17", "19"} { // grade, then re-grade the GRADED submission
		status, out = call(http.MethodPut, "/api/v1/assignments/submissions/sub-1/grade",
			`{"marks_obtained": `+marks+`, "feedback": "Good", "expected_submitted_at": "2026-12-02T10:00:00Z"}`)
		data, _ := out["data"].(map[string]any)
		if status != http.StatusOK || data["status"] != "GRADED" || data["marks_obtained"] == nil {
			t.Fatalf("grade %s marks = %d %v, want 200 GRADED", marks, status, out)
		}
	}
}

// TestGradeSubmissionHTTPStatus covers the grade status table on PUT
// /assignments/submissions/:id/grade: an unknown submission and another school's both answer 404
// with the same body, and marks outside 0..max_marks answer 400 with the
// domain message. Nothing is written on a refusal.
func TestGradeSubmissionHTTPStatus(t *testing.T) {
	t.Parallel()
	const ownSchool = "tenant-greenwood-uuid-001"
	const otherSchool = "tenant-riverside-uuid-002"

	tests := []struct {
		name       string
		id         string
		body       string
		wantStatus int
		wantBody   string
	}{
		{name: "in range grades", id: "sub-own", body: `{"marks_obtained":20,"feedback":"ok"}`, wantStatus: http.StatusOK},
		{name: "unknown submission is 404", id: "sub-missing", body: `{"marks_obtained":10}`, wantStatus: http.StatusNotFound, wantBody: domain.ErrSubmissionNotFound.Error()},
		{name: "another school's submission is 404", id: "sub-other", body: `{"marks_obtained":10}`, wantStatus: http.StatusNotFound, wantBody: domain.ErrSubmissionNotFound.Error()},
		{name: "another school's submission with precondition is 404", id: "sub-other", body: `{"marks_obtained":10,"expected_submitted_at":"2026-12-02T10:00:00Z"}`, wantStatus: http.StatusNotFound, wantBody: domain.ErrSubmissionNotFound.Error()},
		{name: "marks above max_marks is 400", id: "sub-own", body: `{"marks_obtained":21}`, wantStatus: http.StatusBadRequest, wantBody: domain.ErrMarksAboveMax.Error()},
		{name: "negative marks is 400", id: "sub-own", body: `{"marks_obtained":-1}`, wantStatus: http.StatusBadRequest, wantBody: domain.ErrInvalidMarks.Error()},
	}
	bodies := map[string]string{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newMockAssessmentRepository()
			own := gradedLeftovers(domain.SubmissionStatusSubmitted)
			own.ID, own.SchoolID, own.MarksObtained, own.Feedback, own.GradedAt, own.GradedBy = "sub-own", ownSchool, nil, "", nil, ""
			other := gradedLeftovers(domain.SubmissionStatusSubmitted)
			other.ID, other.SchoolID, other.MarksObtained, other.Feedback, other.GradedAt, other.GradedBy = "sub-other", otherSchool, nil, "", nil, ""
			repo.submissions[own.ID] = own
			repo.submissions[other.ID] = other
			app := setupTestAssessmentApp(newMockAttendanceRepository(), repo)

			req := httptest.NewRequest(http.MethodPut, "/api/v1/assignments/submissions/"+tt.id+"/grade", strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", resp.StatusCode, tt.wantStatus, raw)
			}
			if tt.wantBody != "" && !strings.Contains(string(raw), tt.wantBody) {
				t.Errorf("body = %s, want it to carry %q", raw, tt.wantBody)
			}
			if tt.wantStatus == http.StatusNotFound {
				bodies[tt.name] = string(raw)
			}
			if tt.wantStatus != http.StatusOK && (repo.submissions[own.ID].MarksObtained != nil || repo.submissions[other.ID].MarksObtained != nil) {
				t.Errorf("marks written on a refused grade")
			}
		})
	}
	// No existence oracle: every 404 has the same body.
	var first string
	for name, b := range bodies {
		if first == "" {
			first = b
			continue
		}
		if b != first {
			t.Errorf("%s: 404 body %s differs from %s", name, b, first)
		}
	}
}

// adminCaller is a SCHOOL_ADMIN of schoolID: the scope check is bypassed, tenant scoping is not.
func adminCaller(schoolID string) service.Caller {
	return service.Caller{SchoolID: schoolID, UserID: "usr-admin-" + schoolID, Role: rbac.RoleSchoolAdmin}
}

// Exam setup writes are SCHOOL_ADMIN only: a teacher gets 403 on every write route.
// Reads keep TEACHER and SCHOOL_ADMIN.

// examSetupWrites are the four setup writes the role guard narrows.
var examSetupWrites = []struct {
	name, method, path, body string
}{
	{"create exam", http.MethodPost, "/api/v1/exams", `{"name":"Mid","academic_year_id":"yr-1","exam_type":"MID_TERM","start_date":"2026-12-01","end_date":"2026-12-05"}`},
	{"update exam", http.MethodPut, "/api/v1/exams/ex-1", `{"name":"Renamed"}`},
	{"create schedule", http.MethodPost, "/api/v1/exams/ex-1/schedules", `{"class_id":"cls-1","subject_id":"sub-1","exam_date":"2026-12-01"}`},
	{"create grading scale", http.MethodPost, "/api/v1/exams/grading-scales", `{"name":"A-F","scale_type":"LETTER","rules":[]}`},
}

// TestExamSetupWritesRejectNonAdminRoles checks the guard alone: it answers before any handler runs,
// so the handler needs no service. SUPER_ADMIN is not listed: RequireRole lets it through by design.
func TestExamSetupWritesRejectNonAdminRoles(t *testing.T) {
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals(middleware.LocalTenantID, "school-a")
		c.Locals(middleware.LocalUserID, "usr-1")
		c.Locals(middleware.LocalUserRole, c.Get("X-Test-Role"))
		return c.Next()
	})
	handler.NewAssessmentHTTPHandler(nil).RegisterRoutes(app.Group("/api/v1"))

	for _, route := range examSetupWrites {
		for _, role := range []string{"TEACHER", "PARENT", "STUDENT", ""} {
			t.Run(route.name+" as "+role, func(t *testing.T) {
				req := httptest.NewRequest(route.method, route.path, strings.NewReader(route.body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-Test-Role", role)
				resp, err := app.Test(req, -1)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				if resp.StatusCode != http.StatusForbidden {
					t.Errorf("status = %d, want 403", resp.StatusCode)
				}
			})
		}
	}
}

func setupTestAssessmentApp(attRepo domain.AttendanceRepository, assessRepo domain.AssessmentRepository) *fiber.App {
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		tenantID := c.Get("X-Tenant-ID")
		if tenantID == "" {
			tenantID = "tenant-greenwood-uuid-001"
		}
		c.Locals("tenant_id", tenantID)
		c.Locals("user_id", "usr-admin")
		role := c.Get("X-Test-Role")
		if role == "" {
			role = "SCHOOL_ADMIN"
		}
		c.Locals("user_role", role)
		return c.Next()
	})

	attSvc := newAttendanceServiceForTest(attRepo)
	assessSvc := newAssessmentServiceForTest(assessRepo, attRepo)

	attHandler := handler.NewAttendanceHTTPHandler(attSvc)
	assessHandler := handler.NewAssessmentHTTPHandler(assessSvc)

	api := app.Group("/api/v1")
	attHandler.RegisterRoutes(api)
	assessHandler.RegisterRoutes(api)
	return app
}

func TestAssessmentHTTPHandler_AssignmentsAndExamsFlow(t *testing.T) {
	attRepo := newMockAttendanceRepository()
	assessRepo := newMockAssessmentRepository()
	app := setupTestAssessmentApp(attRepo, assessRepo)

	// 1. POST /api/v1/assignments
	asgnPayload := service.CreateAssignmentDTO{
		ClassID:   "cls-10",
		SubjectID: "subj-math",
		TeacherID: "staff-sarah",
		Title:     "Algebra Problem Set 1",
		DueDate:   time.Now().AddDate(0, 0, 5),
		MaxMarks:  100.0,
	}
	aBody, _ := json.Marshal(asgnPayload)
	aReq := httptest.NewRequest("POST", "/api/v1/assignments", bytes.NewReader(aBody))
	aReq.Header.Set("Content-Type", "application/json")
	aResp, err := app.Test(aReq)
	if err != nil || aResp.StatusCode != fiber.StatusCreated {
		t.Fatalf("POST /assignments failed with status %d (err: %v)", aResp.StatusCode, err)
	}

	// 2. POST /api/v1/exams
	examPayload := service.CreateExamDTO{
		AcademicYearID: "year-2026",
		Name:           "Mid-Term Exam 2026",
		ExamType:       domain.ExamTypeMidTerm,
		StartDate:      "2026-10-10",
		EndDate:        "2026-10-20",
	}
	eBody, _ := json.Marshal(examPayload)
	eReq := httptest.NewRequest("POST", "/api/v1/exams", bytes.NewReader(eBody))
	eReq.Header.Set("Content-Type", "application/json")
	eResp, err := app.Test(eReq)
	if err != nil || eResp.StatusCode != fiber.StatusCreated {
		t.Fatalf("POST /exams failed with status %d (err: %v)", eResp.StatusCode, err)
	}
}

func TestAssessmentRoutes_RoleChecks(t *testing.T) {
	tests := []struct {
		name   string
		method string
		path   string
		role   string
		want   int
	}{
		{name: "student can't write attendance", method: "POST", path: "/api/v1/attendance/batch", role: "STUDENT", want: fiber.StatusForbidden},
		{name: "parent can't read school-wide attendance", method: "GET", path: "/api/v1/attendance", role: "PARENT", want: fiber.StatusForbidden},
		{name: "student can't read low-attendance alerts", method: "GET", path: "/api/v1/attendance/alerts/low-attendance", role: "STUDENT", want: fiber.StatusForbidden},
		{name: "student can't create an assignment", method: "POST", path: "/api/v1/assignments", role: "STUDENT", want: fiber.StatusForbidden},
		{name: "student can't record marks", method: "POST", path: "/api/v1/exams/ex-1/marksheet", role: "STUDENT", want: fiber.StatusForbidden},
		{name: "teacher passes the role check and fails closed without a scope source", method: "GET", path: "/api/v1/attendance", role: "TEACHER", want: fiber.StatusServiceUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestAssessmentApp(newMockAttendanceRepository(), newMockAssessmentRepository())
			req := httptest.NewRequest(tt.method, tt.path, nil)
			req.Header.Set("X-Test-Role", tt.role)
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			if resp.StatusCode != tt.want {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.want)
			}
		})
	}
}

// The staff submit-on-behalf route answers 409 for a GRADED submission.
func TestAssessmentHTTPHandler_SubmitAssignment_GradedIs409(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		prior     domain.SubmissionStatus
		want409   bool
		wantGrade bool
	}{
		{name: "graded", prior: domain.SubmissionStatusGraded, want409: true, wantGrade: true},
		{name: "submitted", prior: domain.SubmissionStatusSubmitted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo, _, _, asgnID, subID := staffSubmitFixture(t, tt.prior)
			app := setupTestAssessmentApp(newMockAttendanceRepository(), repo)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/assignments/"+asgnID+"/submissions", strings.NewReader(`{"student_id":"std-01","submission_text":"second answer"}`))
			req.Header.Set("Content-Type", "application/json")
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			if got := resp.StatusCode == http.StatusConflict; got != tt.want409 {
				t.Fatalf("status = %d, want409 %v; body %s", resp.StatusCode, tt.want409, raw)
			}
			if tt.want409 && !strings.Contains(string(raw), "already been graded") {
				t.Errorf("409 body must carry the domain message: %s", raw)
			}
			stored, err := repo.GetSubmission(t.Context(), "tenant-greenwood-uuid-001", subID)
			if err != nil {
				t.Fatal(err)
			}
			if tt.wantGrade && (stored.SubmissionText != "first answer" || stored.Status != domain.SubmissionStatusGraded || stored.MarksObtained == nil) {
				t.Errorf("graded row changed: %+v", stored)
			}
			if !tt.wantGrade && stored.SubmissionText != "second answer" {
				t.Errorf("ungraded row not rewritten: %+v", stored)
			}
		})
	}
}

// -------------------------------------------------------------
// Mock repository: portal exam queries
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

type portalResp struct {
	status int
	body   string
	env    struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
		Error   string          `json:"error"`
	}
}

// -------------------------------------------------------------
// Mock repository: portal homework query
// -------------------------------------------------------------

func (m *mockAssessmentRepository) ListPublishedAssignmentsForStudent(ctx context.Context, schoolID string, classID string, sectionID string, subjectID string) ([]*domain.Assignment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := make([]*domain.Assignment, 0)
	for _, a := range m.assignments {
		if a.SchoolID != schoolID || a.ClassID != classID || a.Status != domain.AssignmentStatusPublished {
			continue
		}
		if a.SectionID != "" && a.SectionID != sectionID {
			continue
		}
		if subjectID != "" && a.SubjectID != subjectID {
			continue
		}
		copyA := *a
		list = append(list, &copyA)
	}
	sort.Slice(list, func(i int, j int) bool {
		if !list[i].DueDate.Equal(list[j].DueDate) {
			return list[i].DueDate.Before(list[j].DueDate)
		}
		return list[i].ID < list[j].ID
	})
	return list, nil
}

// fakeSubjectLookup stands in for academic-service: it records every call and answers from names
// (or with err).
type fakeSubjectLookup struct {
	mu      sync.Mutex
	calls   [][]string
	tenants []string
	err     error
}

var subjectCatalog = map[string]academicclient.Subject{
	"sub-math": {Code: "MATH-101", Name: "Mathematics", NameKm: "គណិតវិទ្យា"},
	"sub-sci":  {Code: "SCI-101", Name: "Science"},
	// An archived subject still resolves (its name shows on old rows); new creates refuse it.
	"sub-archived": {Code: "OLD-101", Name: "Old subject", Archived: true},
	// Subjects the other fixtures create rows for: academic-service must know a subject before a
	// new row may name it.
	"subj-math": {Code: "MATH-201", Name: "Mathematics II"},
	"subj-chem": {Code: "CHEM-101", Name: "Chemistry"},
	"subj-sci":  {Code: "SCI-201", Name: "Science II"},
	"sub-eng":   {Code: "ENG-101", Name: "English"},
	"sub-a":     {Code: "A-101", Name: "Subject A"},
	"sub-b":     {Code: "B-101", Name: "Subject B"},
	"sub-1":     {Code: "S1-101", Name: "Subject 1"},
	"sub-m":     {Code: "M-101", Name: "Subject M"},
	"math":      {Code: "MATH-301", Name: "Maths"},
	"eng":       {Code: "ENG-301", Name: "English III"},
	"m1":        {Code: "M1-101", Name: "Module 1"},
	"m2":        {Code: "M2-101", Name: "Module 2"},
	// sub-foreign belongs to foreignSchoolID: like academic-service, the lookup returns it to that
	// school only, so every other school sees an unknown subject.
	foreignSubjectID: {Code: "FOR-101", Name: "Another school's subject"},
}

const (
	foreignSchoolID  = "tenant-foreign-subject-owner"
	foreignSubjectID = "sub-foreign"
)

func (f *fakeSubjectLookup) SubjectNames(ctx context.Context, schoolID string, ids []string) (map[string]academicclient.Subject, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, slices.Clone(ids))
	f.tenants = append(f.tenants, schoolID)
	if f.err != nil {
		return nil, f.err
	}
	out := map[string]academicclient.Subject{}
	for _, id := range ids {
		if id == foreignSubjectID && schoolID != foreignSchoolID {
			continue
		}
		if s, ok := subjectCatalog[id]; ok {
			out[id] = s
		}
	}
	return out, nil
}

type submissionReq struct {
	method string
	path   string
	user   string
	tenant string
	body   string
}

func doSubmissionRequest(t *testing.T, app *fiber.App, r submissionReq) portalResp {
	t.Helper()
	var body io.Reader
	if r.body != "" {
		body = bytes.NewReader([]byte(r.body))
	}
	req := httptest.NewRequest(r.method, r.path, body)
	if r.body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-User-ID", r.user)
	req.Header.Set("X-User-Role", "STUDENT")
	if r.tenant != "" {
		req.Header.Set("X-Tenant-ID", r.tenant)
	}
	resp, err := app.Test(req, 10000)
	if err != nil {
		t.Fatalf("%s %s: %v", r.method, r.path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	out := portalResp{status: resp.StatusCode, body: string(raw)}
	if err := json.Unmarshal(raw, &out.env); err != nil {
		t.Fatalf("%s %s: body is not JSON: %s", r.method, r.path, raw)
	}
	return out
}

func submitPath(assignmentID string) string {
	return "/api/v1/student/homework/" + assignmentID + "/submissions"
}

// -------------------------------------------------------------
// Mock Repository Extensions: Student Portal Submission Lookups
// -------------------------------------------------------------

func (m *mockAssessmentRepository) ListSubmissionsByStudent(ctx context.Context, schoolID string, studentID string) ([]*domain.AssignmentSubmission, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.AssignmentSubmission
	for _, s := range m.submissions {
		if (schoolID == "" || s.SchoolID == schoolID) && s.StudentID == studentID {
			copyS := *s
			list = append(list, &copyS)
		}
	}
	return list, nil
}

func (m *mockAssessmentRepository) GetSubmissionByStudent(ctx context.Context, schoolID string, assignmentID string, studentID string) (*domain.AssignmentSubmission, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, s := range m.submissions {
		if (schoolID == "" || s.SchoolID == schoolID) && s.AssignmentID == assignmentID && s.StudentID == studentID {
			copyS := *s
			return &copyS, nil
		}
	}
	return nil, domain.ErrSubmissionNotFound
}

const testAssessmentSchoolID = "tenant-greenwood-uuid-001"

// mockAttendanceTxRunner / mockAssessmentTxRunner run fn directly against the wrapped mock repo
// with a nil pgx.Tx — the mocks have no real transaction, and mockOutboxAppender below never
// dereferences the tx it's given, so this is safe for these in-memory unit tests.
type mockAttendanceTxRunner struct {
	repo domain.AttendanceRepository
}

func (r *mockAttendanceTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.AttendanceRepository, tx pgx.Tx) error) error {
	return fn(ctx, r.repo, nil)
}

type mockAssessmentTxRunner struct {
	repo domain.AssessmentRepository
}

func (r *mockAssessmentTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.AssessmentRepository, tx pgx.Tx) error) error {
	return fn(ctx, r.repo, nil)
}

// mockOutboxAppender records every event a service method appends.
type mockOutboxAppender struct {
	mu       sync.Mutex
	appended []eventbus.Event
}

func (o *mockOutboxAppender) Append(_ context.Context, _ pgx.Tx, evt eventbus.Event) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.appended = append(o.appended, evt)
	return nil
}

// newAttendanceServiceForTest / newAssessmentServiceForTest wire a service against an in-memory
// repo with no-frills tx/outbox mocks, for tests that only care about repository-visible effects.
func newAttendanceServiceForTest(repo domain.AttendanceRepository) *service.AttendanceService {
	return service.NewAttendanceService(repo, &mockAttendanceTxRunner{repo: repo}, &mockOutboxAppender{}).UseSubjectLookup(&fakeSubjectLookup{})
}

func newAssessmentServiceForTest(repo domain.AssessmentRepository, attendanceRepo domain.AttendanceRepository) *service.AssessmentService {
	return service.NewAssessmentService(repo, attendanceRepo, &mockAssessmentTxRunner{repo: repo}, &mockOutboxAppender{}).
		UseSubjectLookup(&fakeSubjectLookup{}).UseTermLookup(&fakeTermLookup{})
}

// fakeTermLookup stands in for academic-service's term-dates lookup: it counts calls and answers from
// termCatalog (or with err). termForeign belongs to foreignSchoolID only, as academic-service scopes
// the lookup to the token's school.
type fakeTermLookup struct {
	mu    sync.Mutex
	calls int
	err   error
}

const termForeign = "tm-foreign"

var termCatalog = map[string]academicclient.Term{
	"tm-1":      {StartDate: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)},
	"tm-2":      {StartDate: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)},
	"term-1":    {StartDate: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)},
	"term-2":    {StartDate: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)},
	"tm-short":  {StartDate: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)},
	termForeign: {StartDate: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)},
}

func (f *fakeTermLookup) TermDates(ctx context.Context, schoolID string, ids []string) (map[string]academicclient.Term, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	out := map[string]academicclient.Term{}
	for _, id := range ids {
		if id == termForeign && schoolID != foreignSchoolID {
			continue
		}
		if term, ok := termCatalog[id]; ok {
			out[id] = term
		}
	}
	return out, nil
}

func (f *fakeTermLookup) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type mockAttendanceRepository struct {
	mu      sync.RWMutex
	records map[string]*domain.AttendanceRecord
}

func (m *mockAttendanceRepository) ListRegisterStatuses(ctx context.Context, schoolID string, date string, mode domain.AttendanceMode, periodID string, studentIDs []string) (map[string]domain.AttendanceStatus, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	wanted := make(map[string]bool, len(studentIDs))
	for _, id := range studentIDs {
		wanted[id] = true
	}
	out := map[string]domain.AttendanceStatus{}
	for _, r := range m.records {
		if r.SchoolID == schoolID && r.Date == date && strings.EqualFold(string(r.AttendanceMode), string(mode)) && r.PeriodID == periodID && wanted[r.StudentID] {
			out[r.StudentID] = r.Status
		}
	}
	return out, nil
}

func newMockAttendanceRepository() *mockAttendanceRepository {
	return &mockAttendanceRepository{
		records: make(map[string]*domain.AttendanceRecord),
	}
}

func (m *mockAttendanceRepository) UpsertBatchAttendance(ctx context.Context, records []*domain.AttendanceRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range records {
		key := r.SchoolID + ":" + r.StudentID + ":" + r.Date + ":" + r.PeriodID
		m.records[key] = r
	}
	return nil
}

func (m *mockAttendanceRepository) GetAttendanceRecord(ctx context.Context, schoolID string, id string) (*domain.AttendanceRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, r := range m.records {
		if r.ID == id && (schoolID == "" || r.SchoolID == schoolID) {
			copyR := *r
			return &copyR, nil
		}
	}
	return nil, domain.ErrAttendanceRecordNotFound
}

func (m *mockAttendanceRepository) ListAttendanceRecords(ctx context.Context, schoolID string, classID string, sectionID string, date string, periodID string) ([]*domain.AttendanceRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.AttendanceRecord
	for _, r := range m.records {
		if (schoolID == "" || r.SchoolID == schoolID) &&
			(classID == "" || r.ClassID == classID) &&
			(sectionID == "" || r.SectionID == sectionID) &&
			(date == "" || r.Date == date) &&
			(periodID == "" || r.PeriodID == periodID) {
			copyR := *r
			list = append(list, &copyR)
		}
	}
	return list, nil
}

func (m *mockAttendanceRepository) GetStudentAttendanceHistory(ctx context.Context, schoolID string, studentID string, startDate string, endDate string) ([]*domain.AttendanceRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.AttendanceRecord
	for _, r := range m.records {
		if (schoolID == "" || r.SchoolID == schoolID) && r.StudentID == studentID {
			if (startDate == "" || r.Date >= startDate) && (endDate == "" || r.Date <= endDate) {
				copyR := *r
				list = append(list, &copyR)
			}
		}
	}
	return list, nil
}

func (m *mockAttendanceRepository) ListSectionAttendanceSummaries(ctx context.Context, schoolID string, date string) ([]*domain.AttendanceSummary, error) {
	return []*domain.AttendanceSummary{
		{ClassID: "cls-10", SectionID: "sec-a", TotalStudents: 10, PresentCount: 8, AbsentCount: 2},
		{ClassID: "cls-11", SectionID: "sec-a", TotalStudents: 10, PresentCount: 5, LateCount: 2, HalfDayCount: 2, ExcusedCount: 1},
	}, nil
}

func (m *mockAttendanceRepository) GetSectionAttendanceSummary(ctx context.Context, schoolID string, classID string, sectionID string, date string) (*domain.AttendanceSummary, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	summary := &domain.AttendanceSummary{
		SchoolID:  schoolID,
		ClassID:   classID,
		SectionID: sectionID,
		Date:      date,
	}
	for _, r := range m.records {
		if (schoolID == "" || r.SchoolID == schoolID) &&
			(classID == "" || r.ClassID == classID) &&
			(sectionID == "" || r.SectionID == sectionID) &&
			r.Date == date {
			summary.TotalStudents++
			switch r.Status {
			case domain.StatusPresent:
				summary.PresentCount++
			case domain.StatusAbsent:
				summary.AbsentCount++
			case domain.StatusLate:
				summary.LateCount++
			case domain.StatusExcused:
				summary.ExcusedCount++
			case domain.StatusHalfDay:
				summary.HalfDayCount++
			}
		}
	}
	if summary.TotalStudents > 0 {
		effective := float64(summary.PresentCount) + float64(summary.LateCount) + (float64(summary.HalfDayCount) * 0.5)
		summary.AttendancePercentage = (effective / float64(summary.TotalStudents)) * 100.0
	}
	return summary, nil
}

func (m *mockAttendanceRepository) GetLowAttendanceStudents(ctx context.Context, schoolID string, classID string, sectionID string, threshold float64) ([]*domain.LowAttendanceAlert, error) {
	return m.lowAttendance(schoolID, classID, sectionID, threshold, func(*domain.AttendanceRecord) bool { return true })
}

// GetLowAttendanceStudentsInScope counts only the records the grants let a teacher read in the
// sections they may see, as the repository's query does.
func (m *mockAttendanceRepository) GetLowAttendanceStudentsInScope(ctx context.Context, schoolID string, classID string, sectionID string, threshold float64, grants []domain.ScopeGrant) ([]*domain.LowAttendanceAlert, error) {
	scope := domain.NewTeacherScope("mock-staff", grants, nil)
	return m.lowAttendance(schoolID, classID, sectionID, threshold, func(r *domain.AttendanceRecord) bool {
		return scope.CanReadAttendance(r.ClassID, r.SectionID, r.AttendanceMode, r.SubjectID) && scope.CanSeeSection(r.ClassID, r.SectionID)
	})
}

func (m *mockAttendanceRepository) lowAttendance(schoolID string, classID string, sectionID string, threshold float64, readable func(*domain.AttendanceRecord) bool) ([]*domain.LowAttendanceAlert, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	studentTotals := make(map[string]int)
	studentAbsents := make(map[string]int)
	studentClass := make(map[string]string)
	studentSection := make(map[string]string)

	for _, r := range m.records {
		if (schoolID == "" || r.SchoolID == schoolID) &&
			(classID == "" || r.ClassID == classID) &&
			(sectionID == "" || r.SectionID == sectionID) && readable(r) {
			studentTotals[r.StudentID]++
			studentClass[r.StudentID] = r.ClassID
			studentSection[r.StudentID] = r.SectionID
			if r.Status == domain.StatusAbsent {
				studentAbsents[r.StudentID]++
			}
		}
	}

	var alerts []*domain.LowAttendanceAlert
	for sID, total := range studentTotals {
		absent := studentAbsents[sID]
		present := total - absent
		pct := (float64(present) / float64(total)) * 100.0
		if pct < threshold {
			alertLvl := "WARNING"
			if pct < 75.0 {
				alertLvl = "CRITICAL"
			}
			alerts = append(alerts, &domain.LowAttendanceAlert{
				StudentID:            sID,
				ClassID:              studentClass[sID],
				SectionID:            studentSection[sID],
				TotalDays:            total,
				AbsentDays:           absent,
				AttendancePercentage: pct,
				AlertLevel:           alertLvl,
			})
		}
	}
	return alerts, nil
}

func (m *mockAttendanceRepository) DeleteAttendanceRecord(ctx context.Context, schoolID string, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, r := range m.records {
		if r.ID == id && (schoolID == "" || r.SchoolID == schoolID) {
			delete(m.records, k)
			return nil
		}
	}
	return domain.ErrAttendanceRecordNotFound
}

// -------------------------------------------------------------
// Mock Assessment Repository
// -------------------------------------------------------------

type mockAssessmentRepository struct {
	mu          sync.RWMutex
	assignments map[string]*domain.Assignment
	submissions map[string]*domain.AssignmentSubmission
	scales      map[string]*domain.GradingScale
	exams       map[string]*domain.Exam
	schedules   map[string]*domain.ExamSchedule
	results     map[string]*domain.ExamResult
}

func newMockAssessmentRepository() *mockAssessmentRepository {
	return &mockAssessmentRepository{
		assignments: make(map[string]*domain.Assignment),
		submissions: make(map[string]*domain.AssignmentSubmission),
		scales:      make(map[string]*domain.GradingScale),
		exams:       make(map[string]*domain.Exam),
		schedules:   make(map[string]*domain.ExamSchedule),
		results:     make(map[string]*domain.ExamResult),
	}
}

func (m *mockAssessmentRepository) CreateAssignment(ctx context.Context, asgn *domain.Assignment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.assignments[asgn.ID] = asgn
	return nil
}

func (m *mockAssessmentRepository) GetAssignment(ctx context.Context, schoolID string, id string) (*domain.Assignment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	a, ok := m.assignments[id]
	if !ok || (schoolID != "" && a.SchoolID != schoolID) {
		return nil, domain.ErrAssignmentNotFound
	}
	copyA := *a
	return &copyA, nil
}

func (m *mockAssessmentRepository) ListAssignments(ctx context.Context, schoolID string, classID string, sectionID string, subjectID string, teacherID string) ([]*domain.Assignment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.Assignment
	for _, a := range m.assignments {
		if (schoolID == "" || a.SchoolID == schoolID) &&
			(classID == "" || a.ClassID == classID) &&
			(sectionID == "" || a.SectionID == sectionID) &&
			(subjectID == "" || a.SubjectID == subjectID) &&
			(teacherID == "" || a.TeacherID == teacherID) {
			copyA := *a
			list = append(list, &copyA)
		}
	}
	return list, nil
}

func (m *mockAssessmentRepository) UpdateAssignment(ctx context.Context, asgn *domain.Assignment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.assignments[asgn.ID]; !ok {
		return domain.ErrAssignmentNotFound
	}
	m.assignments[asgn.ID] = asgn
	return nil
}

func (m *mockAssessmentRepository) DeleteAssignment(ctx context.Context, schoolID string, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.assignments[id]
	if !ok || (schoolID != "" && a.SchoolID != schoolID) {
		return domain.ErrAssignmentNotFound
	}
	delete(m.assignments, id)
	return nil
}

func (m *mockAssessmentRepository) LockOpenAssignment(ctx context.Context, schoolID string, id string, classID string, sectionID string) (time.Time, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	a, ok := m.assignments[id]
	if !ok || a.SchoolID != schoolID || !a.IsVisibleToStudent(classID, sectionID) {
		return time.Time{}, domain.ErrAssignmentClosed
	}
	return a.DueDate, nil
}

func (m *mockAssessmentRepository) SubmitAssignment(ctx context.Context, sub *domain.AssignmentSubmission) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Like the Postgres upsert on (school_id, assignment_id, student_id): a resubmission
	// replaces the stored row and keeps its original ID.
	for id, existing := range m.submissions {
		if existing.SchoolID == sub.SchoolID && existing.AssignmentID == sub.AssignmentID && existing.StudentID == sub.StudentID {
			// Like the guarded DO UPDATE: a GRADED row is never overwritten.
			if existing.Status == domain.SubmissionStatusGraded {
				return domain.ErrSubmissionAlreadyGraded
			}
			updated := *sub
			updated.ID = id
			m.submissions[id] = &updated
			sub.ID = id // like RETURNING id: the caller learns the stored ID
			return nil
		}
	}
	m.submissions[sub.ID] = sub
	return nil
}

func (m *mockAssessmentRepository) GetSubmission(ctx context.Context, schoolID string, id string) (*domain.AssignmentSubmission, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.submissions[id]
	if !ok || (schoolID != "" && s.SchoolID != schoolID) {
		return nil, domain.ErrSubmissionNotFound
	}
	copyS := *s
	// The real query joins assignments for max_marks.
	if a, ok := m.assignments[s.AssignmentID]; ok {
		copyS.MaxMarks = a.MaxMarks
	}
	return &copyS, nil
}

func (m *mockAssessmentRepository) ListSubmissions(ctx context.Context, schoolID string, assignmentID string) ([]*domain.AssignmentSubmission, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.AssignmentSubmission
	for _, s := range m.submissions {
		if (schoolID == "" || s.SchoolID == schoolID) && s.AssignmentID == assignmentID {
			copyS := *s
			list = append(list, &copyS)
		}
	}
	return list, nil
}

func (m *mockAssessmentRepository) GradeSubmission(ctx context.Context, schoolID string, id string, marks float64, feedback string, gradedBy string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.submissions[id]
	if !ok || (schoolID != "" && s.SchoolID != schoolID) {
		return domain.ErrSubmissionNotFound
	}
	s.MarksObtained = &marks
	s.Feedback = feedback
	s.GradedBy = gradedBy
	now := time.Now()
	s.GradedAt = &now
	s.Status = domain.SubmissionStatusGraded
	return nil
}

func (m *mockAssessmentRepository) GradeSubmissionIfUnchanged(ctx context.Context, schoolID string, id string, marks float64, feedback string, gradedBy string, expectedSubmittedAt time.Time) error {
	m.mu.RLock()
	s, ok := m.submissions[id]
	changed := ok && !s.SubmittedAt.Truncate(time.Microsecond).Equal(expectedSubmittedAt.Truncate(time.Microsecond))
	m.mu.RUnlock()
	if !ok || (schoolID != "" && s.SchoolID != schoolID) {
		return domain.ErrSubmissionNotFound
	}
	if changed {
		return domain.ErrSubmissionChanged
	}
	return m.GradeSubmission(ctx, schoolID, id, marks, feedback, gradedBy)
}

func (m *mockAssessmentRepository) CreateGradingScale(ctx context.Context, scale *domain.GradingScale) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.scales[scale.ID] = scale
	return nil
}

func (m *mockAssessmentRepository) GetGradingScale(ctx context.Context, schoolID string, id string) (*domain.GradingScale, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	gs, ok := m.scales[id]
	if !ok || (schoolID != "" && gs.SchoolID != schoolID) {
		return nil, domain.ErrGradingScaleNotFound
	}
	copyGS := *gs
	return &copyGS, nil
}

func (m *mockAssessmentRepository) GetDefaultGradingScale(ctx context.Context, schoolID string) (*domain.GradingScale, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, gs := range m.scales {
		if (schoolID == "" || gs.SchoolID == schoolID) && gs.IsDefault {
			copyGS := *gs
			return &copyGS, nil
		}
	}
	return &domain.GradingScale{
		ID:        "default-scale",
		SchoolID:  schoolID,
		Name:      "Standard GPA 4.0",
		ScaleType: domain.ScaleTypeLetter,
		Rules: []domain.GradeRule{
			{MinScore: 90.0, MaxScore: 100.0, Grade: "A+", GPAPoint: 4.0},
			{MinScore: 80.0, MaxScore: 89.99, Grade: "A", GPAPoint: 3.7},
			{MinScore: 70.0, MaxScore: 79.99, Grade: "B", GPAPoint: 3.0},
			{MinScore: 60.0, MaxScore: 69.99, Grade: "C", GPAPoint: 2.0},
			{MinScore: 0.0, MaxScore: 59.99, Grade: "F", GPAPoint: 0.0},
		},
		IsDefault: true,
	}, nil
}

func (m *mockAssessmentRepository) ListGradingScales(ctx context.Context, schoolID string) ([]*domain.GradingScale, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.GradingScale
	for _, gs := range m.scales {
		if schoolID == "" || gs.SchoolID == schoolID {
			copyGS := *gs
			list = append(list, &copyGS)
		}
	}
	return list, nil
}

func (m *mockAssessmentRepository) CreateExam(ctx context.Context, exam *domain.Exam) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.exams[exam.ID] = exam
	return nil
}

func (m *mockAssessmentRepository) GetExam(ctx context.Context, schoolID string, id string) (*domain.Exam, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.exams[id]
	if !ok || (schoolID != "" && e.SchoolID != schoolID) {
		return nil, domain.ErrExamNotFound
	}
	copyE := *e
	return &copyE, nil
}

func (m *mockAssessmentRepository) ListExams(ctx context.Context, schoolID string, academicYearID string, termID string) ([]*domain.Exam, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.Exam
	for _, e := range m.exams {
		if (schoolID == "" || e.SchoolID == schoolID) &&
			(academicYearID == "" || e.AcademicYearID == academicYearID) &&
			(termID == "" || e.TermID == termID) {
			copyE := *e
			list = append(list, &copyE)
		}
	}
	return list, nil
}

func (m *mockAssessmentRepository) UpdateExam(ctx context.Context, exam *domain.Exam) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.exams[exam.ID]; !ok {
		return domain.ErrExamNotFound
	}
	m.exams[exam.ID] = exam
	return nil
}

func (m *mockAssessmentRepository) CreateExamSchedule(ctx context.Context, sched *domain.ExamSchedule) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.schedules[sched.ID] = sched
	return nil
}

func (m *mockAssessmentRepository) GetExamSchedule(ctx context.Context, schoolID string, id string) (*domain.ExamSchedule, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	es, ok := m.schedules[id]
	if !ok || (schoolID != "" && es.SchoolID != schoolID) {
		return nil, domain.ErrExamScheduleNotFound
	}
	copyES := *es
	return &copyES, nil
}

func (m *mockAssessmentRepository) DeleteExamSchedule(ctx context.Context, schoolID string, examID string, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	es, ok := m.schedules[id]
	if !ok || es.SchoolID != schoolID || es.ExamID != examID {
		return domain.ErrExamScheduleNotFound
	}
	for _, r := range m.results {
		if r.SchoolID == schoolID && r.ExamScheduleID == id {
			return domain.ErrExamScheduleHasMarks
		}
	}
	delete(m.schedules, id)
	return nil
}

func (m *mockAssessmentRepository) PublishExam(ctx context.Context, schoolID string, id string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.exams[id]
	if !ok || (schoolID != "" && e.SchoolID != schoolID) || e.Status == domain.ExamStatusPublished {
		return false, nil
	}
	e.Status = domain.ExamStatusPublished
	return true, nil
}

func (m *mockAssessmentRepository) ListExamsFiltered(ctx context.Context, schoolID string, academicYearID string, status string) ([]*domain.Exam, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.Exam
	for _, e := range m.exams {
		if (schoolID == "" || e.SchoolID == schoolID) &&
			(academicYearID == "" || e.AcademicYearID == academicYearID) &&
			(status == "" || string(e.Status) == status) {
			copyE := *e
			list = append(list, &copyE)
		}
	}
	return list, nil
}

func (m *mockAssessmentRepository) ListExamSchedulesByExamIDs(ctx context.Context, schoolID string, examIDs []string) ([]*domain.ExamSchedule, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	wanted := make(map[string]struct{}, len(examIDs))
	for _, id := range examIDs {
		wanted[id] = struct{}{}
	}
	var list []*domain.ExamSchedule
	for _, es := range m.schedules {
		if _, ok := wanted[es.ExamID]; !ok {
			continue
		}
		if schoolID == "" || es.SchoolID == schoolID {
			copyES := *es
			list = append(list, &copyES)
		}
	}
	return list, nil
}

func (m *mockAssessmentRepository) ListExamSchedules(ctx context.Context, schoolID string, examID string, classID string) ([]*domain.ExamSchedule, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.ExamSchedule
	for _, es := range m.schedules {
		if (schoolID == "" || es.SchoolID == schoolID) &&
			es.ExamID == examID &&
			(classID == "" || es.ClassID == classID) {
			copyES := *es
			list = append(list, &copyES)
		}
	}
	return list, nil
}

func (m *mockAssessmentRepository) UpsertBatchExamResults(ctx context.Context, results []*domain.ExamResult) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range results {
		key := r.SchoolID + ":" + r.ExamScheduleID + ":" + r.StudentID
		m.results[key] = r
	}
	return nil
}

func (m *mockAssessmentRepository) ListExamResults(ctx context.Context, schoolID string, examID string, examScheduleID string, studentID string) ([]*domain.ExamResult, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.ExamResult
	for _, r := range m.results {
		if (schoolID == "" || r.SchoolID == schoolID) &&
			(examID == "" || r.ExamID == examID) &&
			(examScheduleID == "" || r.ExamScheduleID == examScheduleID) &&
			(studentID == "" || r.StudentID == studentID) {
			copyR := *r
			list = append(list, &copyR)
		}
	}
	return list, nil
}

func (m *mockAssessmentRepository) GetStudentExamResults(ctx context.Context, schoolID string, examID string, studentID string) ([]*domain.ExamResult, error) {
	return m.ListExamResults(ctx, schoolID, examID, "", studentID)
}

func (m *mockAssessmentRepository) GetClassExamResults(ctx context.Context, schoolID string, examID string, classID string) ([]*domain.ExamResult, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.ExamResult
	for _, r := range m.results {
		if (schoolID == "" || r.SchoolID == schoolID) && r.ExamID == examID {
			if sched, ok := m.schedules[r.ExamScheduleID]; ok && sched.ClassID == classID {
				copyR := *r
				list = append(list, &copyR)
			}
		}
	}
	return list, nil
}

// staffSubmitFixture creates a PUBLISHED assignment and a first submission by std-01, then sets
// that submission to prior (GRADED carries a grade, as after GradeSubmission).
func staffSubmitFixture(t *testing.T, prior domain.SubmissionStatus) (*mockAssessmentRepository, *mockOutboxAppender, *service.AssessmentService, string, string) {
	t.Helper()
	repo := newMockAssessmentRepository()
	outbox := &mockOutboxAppender{}
	svc := service.NewAssessmentService(repo, newMockAttendanceRepository(), &mockAssessmentTxRunner{repo: repo}, outbox).UseSubjectLookup(&fakeSubjectLookup{})
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"
	asgn, err := svc.CreateAssignment(ctx, adminCaller(schoolID), service.CreateAssignmentDTO{
		ClassID: "cls-10", SubjectID: "subj-chem", TeacherID: "staff-curie", Title: "Lab report",
		DueDate: time.Now().AddDate(0, 0, 7), MaxMarks: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := svc.SubmitAssignment(ctx, adminCaller(schoolID), asgn.ID, service.SubmitAssignmentDTO{StudentID: "std-01", SubmissionText: "first answer"})
	if err != nil {
		t.Fatal(err)
	}
	if prior == domain.SubmissionStatusGraded {
		if err := repo.GradeSubmission(ctx, schoolID, sub.ID, 42, "well done", "staff-curie"); err != nil {
			t.Fatal(err)
		}
	} else {
		repo.mu.Lock()
		repo.submissions[sub.ID].Status = prior
		repo.mu.Unlock()
	}
	outbox.mu.Lock()
	outbox.appended = nil
	outbox.mu.Unlock()
	return repo, outbox, svc, asgn.ID, sub.ID
}

type stubExamScopeSource struct {
	scopes map[string]*academicclient.TeacherScope
	err    error
}

func (s *stubExamScopeSource) TeacherScope(_ context.Context, _ string, userID string) (*academicclient.TeacherScope, error) {
	if s.err != nil {
		return nil, s.err
	}
	if sc, ok := s.scopes[userID]; ok {
		return sc, nil
	}
	return &academicclient.TeacherScope{}, nil
}

func (s *stubExamScopeSource) PeriodSlots(_ context.Context, _ string, _ string, _ string, _ string, _ string) (*academicclient.PeriodSlots, error) {
	return &academicclient.PeriodSlots{}, nil
}

type stubStudentDir struct {
	byClass map[string][]memberclient.Student
	err     error
}

func (d *stubStudentDir) ListStudents(_ context.Context, _ string, classID string, _ string, _ string) ([]memberclient.Student, error) {
	if d.err != nil {
		return nil, d.err
	}
	return d.byClass[classID], nil
}

func setupExamPublishApp(repo *mockAssessmentRepository, outbox *mockOutboxAppender, scopeSrc service.TeacherScopeSource, students service.StudentDirectory, subjects service.SubjectLookup) *fiber.App {
	svc := service.NewAssessmentService(repo, newMockAttendanceRepository(), &mockAssessmentTxRunner{repo: repo}, outbox).
		UseTeacherScope(service.NewTeacherScopeResolver(scopeSrc, students)).
		UseSubjectLookup(subjects).
		UseTermLookup(&fakeTermLookup{})
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals(middleware.LocalTenantID, c.Get("X-Tenant-ID"))
		c.Locals(middleware.LocalUserID, c.Get("X-User-ID"))
		c.Locals(middleware.LocalUserRole, c.Get("X-User-Role"))
		return c.Next()
	})
	handler.NewAssessmentHTTPHandler(svc).RegisterRoutes(app.Group("/api/v1"))
	return app
}

func callExamApp(t *testing.T, app *fiber.App, tenant string, user string, role string, method string, path string, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tenant-ID", tenant)
	req.Header.Set("X-User-ID", user)
	req.Header.Set("X-User-Role", role)
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// newExamTermApp serves the exam routes with the given term lookup, for school admins and teachers.
func newExamTermApp(repo *mockAssessmentRepository, terms service.TermLookup) *fiber.App {
	svc := service.NewAssessmentService(repo, newMockAttendanceRepository(), &mockAssessmentTxRunner{repo: repo}, &mockOutboxAppender{}).
		UseTeacherScope(service.NewTeacherScopeResolver(&stubExamScopeSource{}, &stubStudentDir{})).
		UseSubjectLookup(&fakeSubjectLookup{}).
		UseTermLookup(terms)
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals(middleware.LocalTenantID, c.Get("X-Tenant-ID"))
		c.Locals(middleware.LocalUserID, c.Get("X-User-ID"))
		c.Locals(middleware.LocalUserRole, c.Get("X-User-Role"))
		return c.Next()
	})
	handler.NewAssessmentHTTPHandler(svc).RegisterRoutes(app.Group("/api/v1"))
	return app
}

// POST /exams and PUT /exams/:id answer 400 with the apperr text for dates outside the term or an
// unknown or other-school term, and 503 when the term's dates cannot be looked up; nothing is written.
func TestExamWritesOutsideTheTermAnswer400AndFailedLookup503(t *testing.T) {
	t.Parallel()
	const school = "school-a"
	body := func(termID string, start string, end string) string {
		return `{"name":"Final","academic_year_id":"yr-1","term_id":"` + termID + `","exam_type":"FINAL","start_date":"` + start + `","end_date":"` + end + `"}`
	}
	tests := []struct {
		name      string
		body      string
		lookupErr error
		want      int
		message   string
	}{
		{"inside, on the term's last day", body("tm-1", "2026-12-15", "2026-12-20"), nil, 0, ""},
		{"end after the term", body("tm-1", "2026-12-15", "2026-12-21"), nil, http.StatusBadRequest, "exam dates must lie within the term"},
		{"start before the term", body("tm-1", "2026-08-31", "2026-09-02"), nil, http.StatusBadRequest, "exam dates must lie within the term"},
		{"an unknown term", body("tm-missing", "2026-10-01", "2026-10-02"), nil, http.StatusBadRequest, "term not found for this school"},
		{"another school's term", body(termForeign, "2026-10-01", "2026-10-02"), nil, http.StatusBadRequest, "term not found for this school"},
		{"a failed lookup", body("tm-1", "2026-10-01", "2026-10-02"), errors.New("dial tcp: connection refused"), http.StatusServiceUnavailable, "The term cannot be checked right now"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockAssessmentRepository()
			repo.exams["ex-1"] = &domain.Exam{ID: "ex-1", SchoolID: school, AcademicYearID: "yr-1", Name: "Mid", ExamType: domain.ExamTypeMidTerm,
				StartDate: "2026-09-10", EndDate: "2026-09-12", Status: domain.ExamStatusScheduled}
			app := newExamTermApp(repo, &fakeTermLookup{err: tt.lookupErr})
			for _, req := range []struct{ method, path string }{{http.MethodPost, "/api/v1/exams"}, {http.MethodPut, "/api/v1/exams/ex-1"}} {
				status, out := callExamApp(t, app, school, "u-admin", string(rbac.RoleSchoolAdmin), req.method, req.path, tt.body)
				if tt.want == 0 {
					if status != http.StatusOK && status != http.StatusCreated {
						t.Errorf("%s %s = %d %v, want it saved", req.method, req.path, status, out)
					}
					continue
				}
				if msg, _ := out["error"].(string); status != tt.want || !strings.Contains(msg, tt.message) {
					t.Errorf("%s %s = %d %v, want %d %q", req.method, req.path, status, out, tt.want, tt.message)
				}
				if msg, _ := out["error"].(string); strings.Contains(msg, "connection refused") {
					t.Errorf("%s %s leaked the lookup error: %q", req.method, req.path, msg)
				}
			}
			if tt.want != 0 {
				repo.mu.RLock()
				n, stored := len(repo.exams), *repo.exams["ex-1"]
				repo.mu.RUnlock()
				if n != 1 || stored.Name != "Mid" || stored.TermID != "" {
					t.Errorf("a refusal wrote: %d exams, ex-1 %+v", n, stored)
				}
			}
		})
	}
}

// GET /exams, /exams/:id and /exams/mine carry outside_term: true on an exam a later term edit left
// outside its term, and leave it out on one inside. A failed lookup leaves it out and the read is a 200.
func TestExamReadsCarryOutsideTerm(t *testing.T) {
	t.Parallel()
	const school = "school-a"
	seed := func() *mockAssessmentRepository {
		repo := newMockAssessmentRepository()
		for _, e := range []*domain.Exam{
			{ID: "ex-in", TermID: "tm-short", StartDate: "2026-11-01", EndDate: "2026-11-30"},
			{ID: "ex-out", TermID: "tm-short", StartDate: "2026-11-28", EndDate: "2026-12-02"},
		} {
			e.SchoolID, e.AcademicYearID, e.Name, e.ExamType, e.Status = school, "yr-1", e.ID, domain.ExamTypeMidTerm, domain.ExamStatusScheduled
			repo.exams[e.ID] = e
			repo.schedules["sc-"+e.ID] = &domain.ExamSchedule{ID: "sc-" + e.ID, SchoolID: school, ExamID: e.ID, ClassID: "c1", SubjectID: "sub-math", ExamDate: e.StartDate, MaxMarks: 100, PassMarks: 40}
		}
		return repo
	}
	flags := func(t *testing.T, app *fiber.App, path string) map[string]any {
		t.Helper()
		status, out := callExamApp(t, app, school, "u-admin", string(rbac.RoleSchoolAdmin), http.MethodGet, path, "")
		if status != http.StatusOK {
			t.Fatalf("GET %s = %d %v, want 200", path, status, out)
		}
		got := map[string]any{}
		items, ok := out["data"].([]any)
		if !ok {
			items = []any{out["data"]}
		}
		for _, item := range items {
			exam := item.(map[string]any)
			got[exam["id"].(string)] = exam["outside_term"]
		}
		return got
	}

	t.Run("flagged when outside", func(t *testing.T) {
		t.Parallel()
		terms := &fakeTermLookup{}
		app := newExamTermApp(seed(), terms)
		for _, path := range []string{"/api/v1/exams", "/api/v1/exams/mine"} {
			got := flags(t, app, path)
			if got["ex-out"] != true || got["ex-in"] != nil {
				t.Errorf("GET %s outside_term = %v, want true on ex-out only (absent on ex-in)", path, got)
			}
		}
		if got := flags(t, app, "/api/v1/exams/ex-out"); got["ex-out"] != true {
			t.Errorf("GET /exams/ex-out outside_term = %v, want true", got["ex-out"])
		}
		if got := flags(t, app, "/api/v1/exams/ex-in"); got["ex-in"] != nil {
			t.Errorf("GET /exams/ex-in outside_term = %v, want absent", got["ex-in"])
		}
		if terms.callCount() != 4 {
			t.Errorf("term lookups = %d, want one per read", terms.callCount())
		}
	})
	t.Run("a failed lookup leaves the flag out", func(t *testing.T) {
		t.Parallel()
		app := newExamTermApp(seed(), &fakeTermLookup{err: errors.New("academic-service down")})
		for _, path := range []string{"/api/v1/exams", "/api/v1/exams/mine", "/api/v1/exams/ex-out"} {
			if got := flags(t, app, path); got["ex-out"] != nil {
				t.Errorf("GET %s outside_term = %v, want absent", path, got["ex-out"])
			}
		}
	})
}

func TestPublishExam_RulesAndGuards(t *testing.T) {
	const schoolA = "school-a"
	const schoolB = "school-b"

	scopeSrc := &stubExamScopeSource{
		scopes: map[string]*academicclient.TeacherScope{
			"u-whole": {
				StaffID:   "stf-whole",
				Grants:    []academicclient.TeacherGrant{{ClassID: "c1", SubjectID: "math", Source: "mapping"}},
				ClassWide: []academicclient.ClassSubject{{ClassID: "c1", SubjectID: "math"}},
			},
			"u-partial": {
				StaffID: "stf-partial",
				Grants:  []academicclient.TeacherGrant{{ClassID: "c1", SectionID: "s1", SubjectID: "math", Source: "mapping"}},
			},
		},
	}

	seed := func() (*mockAssessmentRepository, *mockOutboxAppender, *fiber.App, string, string, string) {
		repo := newMockAssessmentRepository()
		outbox := &mockOutboxAppender{}
		app := setupExamPublishApp(repo, outbox, scopeSrc, &stubStudentDir{}, nil)

		exWhole := &domain.Exam{ID: "ex-whole", SchoolID: schoolA, AcademicYearID: "ay1", Name: "Midterm", ExamType: domain.ExamTypeMidTerm, StartDate: "2026-06-01", EndDate: "2026-06-05", Status: domain.ExamStatusScheduled}
		exMulti := &domain.Exam{ID: "ex-multi", SchoolID: schoolA, AcademicYearID: "ay1", Name: "Final", ExamType: domain.ExamTypeFinal, StartDate: "2026-11-01", EndDate: "2026-11-05", Status: domain.ExamStatusScheduled}
		exEmpty := &domain.Exam{ID: "ex-empty", SchoolID: schoolA, AcademicYearID: "ay1", Name: "Empty", ExamType: domain.ExamTypeUnitTest, StartDate: "2026-07-01", EndDate: "2026-07-02", Status: domain.ExamStatusScheduled}
		repo.exams[exWhole.ID] = exWhole
		repo.exams[exMulti.ID] = exMulti
		repo.exams[exEmpty.ID] = exEmpty

		repo.schedules["sc-1"] = &domain.ExamSchedule{ID: "sc-1", SchoolID: schoolA, ExamID: "ex-whole", ClassID: "c1", SubjectID: "math", MaxMarks: 100}
		repo.schedules["sc-2"] = &domain.ExamSchedule{ID: "sc-2", SchoolID: schoolA, ExamID: "ex-multi", ClassID: "c1", SubjectID: "math", MaxMarks: 100}
		repo.schedules["sc-3"] = &domain.ExamSchedule{ID: "sc-3", SchoolID: schoolA, ExamID: "ex-multi", ClassID: "c1", SubjectID: "eng", MaxMarks: 100}
		return repo, outbox, app, exWhole.ID, exMulti.ID, exEmpty.ID
	}

	t.Run("setup routes reject TEACHER with 403", func(t *testing.T) {
		_, _, app, exWhole, _, _ := seed()
		for _, r := range []struct{ method, path, body string }{
			{http.MethodPost, "/api/v1/exams", `{"academic_year_id":"ay1","name":"T","exam_type":"MIDTERM","start_date":"2026-06-01","end_date":"2026-06-02"}`},
			{http.MethodPut, "/api/v1/exams/" + exWhole, `{"name":"Rename"}`},
			{http.MethodPost, "/api/v1/exams/" + exWhole + "/schedules", `{"class_id":"c1","subject_id":"eng","exam_date":"2026-06-02"}`},
			{http.MethodPost, "/api/v1/exams/grading-scales", `{"name":"S","scale_type":"PERCENTAGE"}`},
		} {
			st, _ := callExamApp(t, app, schoolA, "u-whole", string(rbac.RoleTeacher), r.method, r.path, r.body)
			if st != http.StatusForbidden {
				t.Errorf("%s %s as TEACHER = %d, want 403", r.method, r.path, st)
			}
		}
	})

	t.Run("PUT /exams/:id ignores status PUBLISHED", func(t *testing.T) {
		repo, _, app, exWhole, _, _ := seed()
		st, _ := callExamApp(t, app, schoolA, "u-admin", string(rbac.RoleSchoolAdmin), http.MethodPut, "/api/v1/exams/"+exWhole, `{"name":"Renamed","status":"PUBLISHED"}`)
		if st != http.StatusOK {
			t.Fatalf("PUT /exams/:id = %d, want 200", st)
		}
		if repo.exams[exWhole].Status != domain.ExamStatusScheduled {
			t.Errorf("status = %s, want SCHEDULED (PUT must not publish)", repo.exams[exWhole].Status)
		}
	})

	t.Run("role, scope, cross-tenant, 400, 409, and locked-once-published", func(t *testing.T) {
		repo, outbox, app, exWhole, exMulti, exEmpty := seed()

		// PARENT / STUDENT -> 403
		for _, role := range []rbac.Role{rbac.RoleParent, rbac.RoleStudent} {
			st, _ := callExamApp(t, app, schoolA, "u-1", string(role), http.MethodPost, "/api/v1/exams/"+exWhole+"/publish", "")
			if st != http.StatusForbidden {
				t.Errorf("publish as %s = %d, want 403", role, st)
			}
		}
		// Cross-tenant -> 404
		st, _ := callExamApp(t, app, schoolB, "u-admin-b", string(rbac.RoleSchoolAdmin), http.MethodPost, "/api/v1/exams/"+exWhole+"/publish", "")
		if st != http.StatusNotFound {
			t.Errorf("cross-tenant publish = %d, want 404", st)
		}
		// No schedules -> 400
		st, _ = callExamApp(t, app, schoolA, "u-admin", string(rbac.RoleSchoolAdmin), http.MethodPost, "/api/v1/exams/"+exEmpty+"/publish", "")
		if st != http.StatusBadRequest {
			t.Errorf("no-schedules publish = %d, want 400", st)
		}
		// Partial section teacher -> 403
		st, _ = callExamApp(t, app, schoolA, "u-partial", string(rbac.RoleTeacher), http.MethodPost, "/api/v1/exams/"+exWhole+"/publish", "")
		if st != http.StatusForbidden {
			t.Errorf("partial-section teacher publish = %d, want 403", st)
		}
		// Missing one schedule -> 403
		st, _ = callExamApp(t, app, schoolA, "u-whole", string(rbac.RoleTeacher), http.MethodPost, "/api/v1/exams/"+exMulti+"/publish", "")
		if st != http.StatusForbidden {
			t.Errorf("teacher missing one schedule = %d, want 403", st)
		}

		// Whole-class teacher publishes exWhole -> 200 + 1 outbox event
		st, _ = callExamApp(t, app, schoolA, "u-whole", string(rbac.RoleTeacher), http.MethodPost, "/api/v1/exams/"+exWhole+"/publish", "")
		if st != http.StatusOK {
			t.Fatalf("whole-class teacher publish = %d, want 200", st)
		}
		if len(outbox.appended) != 1 || outbox.appended[0].Type != domain.EventExamPublished {
			t.Fatalf("outbox events = %+v, want 1 EventExamPublished", outbox.appended)
		}
		var payload domain.ExamPublishedPayload
		if err := json.Unmarshal(outbox.appended[0].Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.SchoolID != schoolA || payload.ExamID != exWhole || len(payload.Schedules) != 1 || payload.Schedules[0].ClassID != "c1" || payload.Schedules[0].SubjectID != "math" {
			t.Errorf("unexpected publish payload: %+v", payload)
		}

		// Already published -> 409 and no second event
		st, _ = callExamApp(t, app, schoolA, "u-admin", string(rbac.RoleSchoolAdmin), http.MethodPost, "/api/v1/exams/"+exWhole+"/publish", "")
		if st != http.StatusConflict {
			t.Errorf("second publish = %d, want 409", st)
		}
		if len(outbox.appended) != 1 {
			t.Errorf("outbox count = %d, want 1", len(outbox.appended))
		}

		// Locked once published -> 409 on marksheet, PUT exam, POST schedule, DELETE schedule
		for _, r := range []struct{ method, path, body string }{
			{http.MethodPost, "/api/v1/exams/" + exWhole + "/marksheet", `{"exam_schedule_id":"sc-1","entries":[{"student_id":"st1","marks_obtained":80}]}`},
			{http.MethodPut, "/api/v1/exams/" + exWhole, `{"name":"AfterPublish"}`},
			{http.MethodPost, "/api/v1/exams/" + exWhole + "/schedules", `{"class_id":"c1","subject_id":"eng","exam_date":"2026-06-03"}`},
			{http.MethodDelete, "/api/v1/exams/" + exWhole + "/schedules/sc-1", ""},
		} {
			st, _ := callExamApp(t, app, schoolA, "u-admin", string(rbac.RoleSchoolAdmin), r.method, r.path, r.body)
			if st != http.StatusConflict {
				t.Errorf("%s %s on published exam = %d, want 409", r.method, r.path, st)
			}
		}

		// Admin publishes multi-schedule exam -> 200
		st, _ = callExamApp(t, app, schoolA, "u-admin", string(rbac.RoleSchoolAdmin), http.MethodPost, "/api/v1/exams/"+exMulti+"/publish", "")
		if st != http.StatusOK || repo.exams[exMulti].Status != domain.ExamStatusPublished {
			t.Errorf("admin publish multi = %d (status %s), want 200 PUBLISHED", st, repo.exams[exMulti].Status)
		}
	})

	t.Run("scope lookup failure returns 503", func(t *testing.T) {
		repo, outbox, _, exWhole, _, _ := seed()
		app := setupExamPublishApp(repo, outbox, &stubExamScopeSource{err: context.DeadlineExceeded}, &stubStudentDir{}, nil)
		st, _ := callExamApp(t, app, schoolA, "u-whole", string(rbac.RoleTeacher), http.MethodPost, "/api/v1/exams/"+exWhole+"/publish", "")
		if st != http.StatusServiceUnavailable {
			t.Errorf("publish with scope down = %d, want 503", st)
		}
	})
}

func TestExamsMineAndMarksheet_ScopeAndCanPublish(t *testing.T) {
	const schoolA = "school-a"
	const schoolB = "school-b"

	repo := newMockAssessmentRepository()
	repo.exams["ex-mine"] = &domain.Exam{ID: "ex-mine", SchoolID: schoolA, AcademicYearID: "ay1", Name: "Term 1", ExamType: domain.ExamTypeMidTerm, StartDate: "2026-06-01", EndDate: "2026-06-05", Status: domain.ExamStatusScheduled}
	repo.exams["ex-other-ay"] = &domain.Exam{ID: "ex-other-ay", SchoolID: schoolA, AcademicYearID: "ay2", Name: "Term 2", ExamType: domain.ExamTypeFinal, StartDate: "2026-10-01", EndDate: "2026-10-05", Status: domain.ExamStatusPublished}
	repo.exams["ex-foreign"] = &domain.Exam{ID: "ex-foreign", SchoolID: schoolA, AcademicYearID: "ay1", Name: "Science", ExamType: domain.ExamTypeUnitTest, StartDate: "2026-05-01", EndDate: "2026-05-02", Status: domain.ExamStatusScheduled}
	repo.exams["ex-school-b"] = &domain.Exam{ID: "ex-school-b", SchoolID: schoolB, AcademicYearID: "ay1", Name: "Other School", ExamType: domain.ExamTypeMidTerm, StartDate: "2026-06-01", EndDate: "2026-06-05", Status: domain.ExamStatusScheduled}

	repo.schedules["sc-math"] = &domain.ExamSchedule{ID: "sc-math", SchoolID: schoolA, ExamID: "ex-mine", ClassID: "c1", SubjectID: "sub-math", ExamDate: "2026-06-01", MaxMarks: 100, PassMarks: 40}
	repo.schedules["sc-eng"] = &domain.ExamSchedule{ID: "sc-eng", SchoolID: schoolA, ExamID: "ex-mine", ClassID: "c1", SubjectID: "eng", ExamDate: "2026-06-02", MaxMarks: 100, PassMarks: 40}
	repo.schedules["sc-ay2"] = &domain.ExamSchedule{ID: "sc-ay2", SchoolID: schoolA, ExamID: "ex-other-ay", ClassID: "c1", SubjectID: "sub-math", ExamDate: "2026-10-01", MaxMarks: 100, PassMarks: 40}
	repo.schedules["sc-sci"] = &domain.ExamSchedule{ID: "sc-sci", SchoolID: schoolA, ExamID: "ex-foreign", ClassID: "c1", SubjectID: "sci", ExamDate: "2026-05-01", MaxMarks: 100, PassMarks: 40}
	repo.schedules["sc-b"] = &domain.ExamSchedule{ID: "sc-b", SchoolID: schoolB, ExamID: "ex-school-b", ClassID: "c1", SubjectID: "sub-math", ExamDate: "2026-06-01", MaxMarks: 100, PassMarks: 40}

	repo.results["res-1"] = &domain.ExamResult{ID: "res-1", SchoolID: schoolA, ExamID: "ex-mine", ExamScheduleID: "sc-math", StudentID: "st-1", MarksObtained: 88, Grade: "A"}

	scopeSrc := &stubExamScopeSource{
		scopes: map[string]*academicclient.TeacherScope{
			"u-t1": {
				StaffID: "stf-1",
				Grants:  []academicclient.TeacherGrant{{ClassID: "c1", SectionID: "s1", SubjectID: "sub-math", Source: "mapping"}},
			},
		},
	}
	students := &stubStudentDir{
		byClass: map[string][]memberclient.Student{
			"c1": {
				{ID: "st-1", SchoolID: schoolA, ClassID: "c1", SectionID: "s1", FirstName: "Alice", LastName: "A"},
				{ID: "st-2", SchoolID: schoolA, ClassID: "c1", SectionID: "s1", FirstName: "Bob", LastName: "B"},
				{ID: "st-3", SchoolID: schoolA, ClassID: "c1", SectionID: "s2", FirstName: "Carl", LastName: "C"},
			},
		},
	}
	subjects := &fakeSubjectLookup{}
	app := setupExamPublishApp(repo, &mockOutboxAppender{}, scopeSrc, students, subjects)

	// GET /exams/mine with status & academic_year_id filters
	st, body := callExamApp(t, app, schoolA, "u-t1", string(rbac.RoleTeacher), http.MethodGet, "/api/v1/exams/mine?status=SCHEDULED&academic_year_id=ay1", "")
	if st != http.StatusOK {
		t.Fatalf("GET /exams/mine = %d, want 200", st)
	}
	data, _ := body["data"].([]any)
	if len(data) != 1 {
		t.Fatalf("GET /exams/mine returned %d exams, want 1 (%v)", len(data), body)
	}
	exMap := data[0].(map[string]any)
	if exMap["id"] != "ex-mine" || exMap["can_publish"] != false || exMap["publish_blocked_reason"] != domain.PublishBlockedNotWholeClassOwner {
		t.Errorf("unexpected exam summary: %v", exMap)
	}
	scheds := exMap["schedules"].([]any)
	if len(scheds) != 1 || scheds[0].(map[string]any)["id"] != "sc-math" || scheds[0].(map[string]any)["subject_name"] != "Mathematics" ||
		scheds[0].(map[string]any)["subject_name_km"] != "គណិតវិទ្យា" {
		t.Errorf("unexpected teacher schedules: %v", scheds)
	}

	// GET /exams/:id/marksheet -> teacher sees only sc-math and only s1 pupils (st-1 with 88, st-2 with nil)
	st, body = callExamApp(t, app, schoolA, "u-t1", string(rbac.RoleTeacher), http.MethodGet, "/api/v1/exams/ex-mine/marksheet", "")
	if st != http.StatusOK {
		t.Fatalf("GET /exams/ex-mine/marksheet = %d, want 200", st)
	}
	ms := body["data"].(map[string]any)
	if msScheds, _ := ms["schedules"].([]any); len(msScheds) != 1 || msScheds[0].(map[string]any)["subject_name_km"] != "គណិតវិទ្យា" {
		t.Errorf("marksheet schedules = %v, want the Khmer subject name", ms["schedules"])
	}
	if ms["entered_count"] != float64(1) || ms["total_count"] != float64(2) || ms["can_publish"] != false || ms["publish_blocked_reason"] != domain.PublishBlockedNotWholeClassOwner {
		t.Errorf("unexpected marksheet summary: %v", ms)
	}
	pupils := ms["pupils"].([]any)
	if len(pupils) != 2 {
		t.Fatalf("pupils len = %d, want 2", len(pupils))
	}
	if pupils[0].(map[string]any)["marks_obtained"] != float64(88) || pupils[1].(map[string]any)["marks_obtained"] != nil {
		t.Errorf("unexpected marks_obtained values: %v", pupils)
	}

	// Teacher with no schedule in scope -> 404; foreign schedule_id -> 404; cross-tenant -> 404
	for _, path := range []string{
		"/api/v1/exams/ex-foreign/marksheet",
		"/api/v1/exams/ex-mine/marksheet?schedule_id=sc-eng",
		"/api/v1/exams/ex-school-b/marksheet",
	} {
		st, _ := callExamApp(t, app, schoolA, "u-t1", string(rbac.RoleTeacher), http.MethodGet, path, "")
		if st != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, st)
		}
	}
}

func TestAssignmentsAndGradingScale_AdditionalHandlers(t *testing.T) {
	const schoolA = "school-a"
	repo := newMockAssessmentRepository()
	repo.assignments["asgn-1"] = &domain.Assignment{
		ID: "asgn-1", SchoolID: schoolA, ClassID: "c1", SubjectID: "sub-math", TeacherID: "stf-1",
		Title: "HW1", DueDate: time.Now().Add(24 * time.Hour), MaxMarks: 20, Status: domain.AssignmentStatusPublished,
	}
	repo.scales["gs-1"] = &domain.GradingScale{
		ID: "gs-1", SchoolID: schoolA, Name: "Standard", ScaleType: domain.ScaleTypePercentage, IsDefault: true,
	}
	app := setupExamPublishApp(repo, &mockOutboxAppender{}, &stubExamScopeSource{}, &stubStudentDir{}, nil)

	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   string
		want   int
	}{
		{"list assignments", http.MethodGet, "/api/v1/assignments", "", http.StatusOK},
		{"update assignment", http.MethodPut, "/api/v1/assignments/asgn-1", `{"title":"HW1 Updated"}`, http.StatusOK},
		{"update assignment bad json", http.MethodPut, "/api/v1/assignments/asgn-1", `{`, http.StatusBadRequest},
		{"update assignment missing", http.MethodPut, "/api/v1/assignments/missing", `{"title":"X"}`, http.StatusNotFound},
		{"get grading scale", http.MethodGet, "/api/v1/exams/grading-scales/gs-1", "", http.StatusOK},
		{"get grading scale missing", http.MethodGet, "/api/v1/exams/grading-scales/missing", "", http.StatusNotFound},
		{"delete assignment", http.MethodDelete, "/api/v1/assignments/asgn-1", "", http.StatusOK},
		{"delete assignment missing", http.MethodDelete, "/api/v1/assignments/missing", "", http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, _ := callExamApp(t, app, schoolA, "u-admin", string(rbac.RoleSchoolAdmin), tc.method, tc.path, tc.body)
			if st != tc.want {
				t.Errorf("%s %s = %d, want %d", tc.method, tc.path, st, tc.want)
			}
		})
	}
}

// TestListSubmissionsCarriesStudentName covers student_name on GET
// /assignments/:id/submissions: each known pupil is named from member-service, and when
// member-service cannot answer the list still answers 200 with no names.
func TestListSubmissionsCarriesStudentName(t *testing.T) {
	t.Parallel()
	const school = "tenant-submission-names"
	tests := []struct {
		name      string
		dir       *stubStudentDir
		wantNames map[string]any
	}{
		{
			name: "names from member-service",
			dir: &stubStudentDir{byClass: map[string][]memberclient.Student{"c1": {
				{ID: "std-1", SchoolID: school, ClassID: "c1", SectionID: "s1", FirstName: "Dara", LastName: "Sok"},
			}}},
			wantNames: map[string]any{"std-1": "Dara Sok", "std-2": nil},
		},
		{
			name:      "member-service down keeps the list",
			dir:       &stubStudentDir{err: errors.New("member-service down")},
			wantNames: map[string]any{"std-1": nil, "std-2": nil},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockAssessmentRepository()
			repo.assignments["asg-n"] = &domain.Assignment{ID: "asg-n", SchoolID: school, ClassID: "c1", SubjectID: "m1", Title: "Essay", MaxMarks: 20}
			for _, id := range []string{"std-1", "std-2"} {
				repo.submissions["sub-"+id] = &domain.AssignmentSubmission{
					ID: "sub-" + id, SchoolID: school, AssignmentID: "asg-n", StudentID: id, Status: domain.SubmissionStatusSubmitted,
				}
			}
			app := setupExamPublishApp(repo, &mockOutboxAppender{}, nil, tt.dir, nil)

			status, out := callExamApp(t, app, school, "usr-admin", "SCHOOL_ADMIN", http.MethodGet, "/api/v1/assignments/asg-n/submissions", "")
			if status != http.StatusOK {
				t.Fatalf("list submissions = %d %v, want 200", status, out)
			}
			items, _ := out["data"].([]any)
			if len(items) != len(tt.wantNames) {
				t.Fatalf("list submissions returned %d items, want %d", len(items), len(tt.wantNames))
			}
			for _, it := range items {
				item := it.(map[string]any)
				id, _ := item["student_id"].(string)
				if got := item["student_name"]; got != tt.wantNames[id] {
					t.Errorf("student %s student_name = %v, want %v", id, got, tt.wantNames[id])
				}
			}
		})
	}
}

// Over HTTP an archived subject on a new assignment, exam paper or mark answers 400 "subject is
// archived" (academic-service's text); an unknown subject and another school's subject answer the
// same 400 "subject not found for this school", so the answer never tells whether the ID exists; a
// subject lookup that fails answers 503. An empty or whitespace subject answers 400 "subject_id is
// required". Only an active subject gets a 201.
func TestCreatesWithArchivedOrUnknownSubjectAnswer400AndFailedLookup503(t *testing.T) {
	t.Parallel()
	const schoolID = "tenant-greenwood-uuid-001"
	tests := []struct {
		name       string
		subjectID  string
		lookupErr  error
		wantStatus int
		wantText   string
	}{
		{name: "archived subject", subjectID: "sub-archived", wantStatus: fiber.StatusBadRequest, wantText: "subject is archived"},
		{name: "unknown subject", subjectID: "sub-unknown", wantStatus: fiber.StatusBadRequest, wantText: "subject not found for this school"},
		{name: "another school's subject", subjectID: foreignSubjectID, wantStatus: fiber.StatusBadRequest, wantText: "subject not found for this school"},
		// wantStatus 0: any success (a mark answers 200, the other creates 201).
		{name: "active subject", subjectID: "sub-math"},
		{name: "lookup unavailable", subjectID: "sub-math", lookupErr: academicclient.ErrUnavailable, wantStatus: fiber.StatusServiceUnavailable},
		{name: "empty subject", subjectID: "", wantStatus: fiber.StatusBadRequest, wantText: "subject_id is required"},
		{name: "whitespace subject", subjectID: " \t ", wantStatus: fiber.StatusBadRequest, wantText: "subject_id is required"},
	}
	requests := []struct {
		kind string
		path string
		body func(subjectID string) any
	}{
		{kind: "assignment", path: "/api/v1/assignments", body: func(subjectID string) any {
			return service.CreateAssignmentDTO{ClassID: "cls-10", SubjectID: subjectID, TeacherID: "staff-1", Title: "Homework",
				DueDate: time.Now().AddDate(0, 0, 5), MaxMarks: 10}
		}},
		{kind: "exam paper", path: "/api/v1/exams/exam-1/schedules", body: func(subjectID string) any {
			return service.CreateExamScheduleDTO{ClassID: "cls-11", SubjectID: subjectID, ExamDate: "2026-10-12"}
		}},
		{kind: "mark", path: "/api/v1/exams/exam-1/marksheet", body: func(string) any {
			return service.BatchMarksheetEntryDTO{ExamScheduleID: "sched-1",
				Entries: []service.StudentMarkEntryDTO{{StudentID: "std-1", MarksObtained: 70}}}
		}},
	}
	for _, r := range requests {
		for _, tt := range tests {
			t.Run(r.kind+": "+tt.name, func(t *testing.T) {
				t.Parallel()
				ctx := context.Background()
				repo := newMockAssessmentRepository()
				if err := repo.CreateExam(ctx, &domain.Exam{ID: "exam-1", SchoolID: schoolID, AcademicYearID: "year-1", Name: "Mid-term",
					ExamType: domain.ExamTypeMidTerm, StartDate: "2026-10-10", EndDate: "2026-10-20", Status: domain.ExamStatusScheduled}); err != nil {
					t.Fatal(err)
				}
				if err := repo.CreateExamSchedule(ctx, &domain.ExamSchedule{ID: "sched-1", SchoolID: schoolID, ExamID: "exam-1",
					ClassID: "cls-10", SubjectID: tt.subjectID, ExamDate: "2026-10-11", MaxMarks: 100, PassMarks: 40}); err != nil {
					t.Fatal(err)
				}
				svc := newAssessmentServiceForTest(repo, newMockAttendanceRepository()).UseSubjectLookup(&fakeSubjectLookup{err: tt.lookupErr})
				app := fiber.New()
				app.Use(func(c *fiber.Ctx) error {
					c.Locals(middleware.LocalTenantID, schoolID)
					c.Locals(middleware.LocalUserID, "usr-admin")
					c.Locals(middleware.LocalUserRole, "SCHOOL_ADMIN")
					return c.Next()
				})
				handler.NewAssessmentHTTPHandler(svc).RegisterRoutes(app.Group("/api/v1"))

				payload, _ := json.Marshal(r.body(tt.subjectID))
				req := httptest.NewRequest("POST", r.path, bytes.NewReader(payload))
				req.Header.Set("Content-Type", "application/json")
				resp, err := app.Test(req, -1)
				if err != nil {
					t.Fatal(err)
				}
				body, _ := io.ReadAll(resp.Body)
				if tt.wantStatus == 0 {
					if resp.StatusCode != fiber.StatusOK && resp.StatusCode != fiber.StatusCreated {
						t.Fatalf("status = %d, want a success (body %s)", resp.StatusCode, body)
					}
					return
				}
				if resp.StatusCode != tt.wantStatus {
					t.Fatalf("status = %d, want %d (body %s)", resp.StatusCode, tt.wantStatus, body)
				}
				if tt.wantText == "" {
					return
				}
				// Byte for byte, so an unknown and another school's subject answer the very same body.
				want, _ := json.Marshal(response.APIResponse{Success: false, Error: tt.wantText})
				if !bytes.Equal(body, want) {
					t.Errorf("body = %s, want %s", body, want)
				}
			})
		}
	}
}

// Every read that names subjects logs a failed lookup with the X-Request-ID the request came with,
// so the warning can be matched to the gateway's access log. Not parallel: it swaps the global logger.
func TestAssessmentHTTPHandler_SubjectLookupWarningCarriesTheRequestID(t *testing.T) {
	core, logs := observer.New(zapcore.WarnLevel)
	previous := logger.Log
	logger.Log = zap.New(core)
	t.Cleanup(func() { logger.Log = previous })

	const schoolID = "tenant-greenwood-uuid-001"
	const requestID = "5f0c2d8e-1b7a-4c3e-9d2f-7a6b5c4d3e2f"
	ctx := context.Background()
	repo := newMockAssessmentRepository()
	if err := repo.CreateAssignment(ctx, &domain.Assignment{ID: "asgn-1", SchoolID: schoolID, ClassID: "cls-10", SubjectID: "sub-math",
		TeacherID: "staff-1", Title: "Homework", DueDate: time.Now(), MaxMarks: 10, Status: domain.AssignmentStatusPublished}); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateExam(ctx, &domain.Exam{ID: "exam-1", SchoolID: schoolID, AcademicYearID: "year-1", Name: "Mid-term",
		ExamType: domain.ExamTypeMidTerm, StartDate: "2026-10-10", EndDate: "2026-10-20", Status: domain.ExamStatusScheduled}); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateExamSchedule(ctx, &domain.ExamSchedule{ID: "sched-1", SchoolID: schoolID, ExamID: "exam-1",
		ClassID: "cls-10", SubjectID: "sub-math", ExamDate: "2026-10-11", MaxMarks: 100, PassMarks: 40}); err != nil {
		t.Fatal(err)
	}
	svc := newAssessmentServiceForTest(repo, newMockAttendanceRepository()).
		UseSubjectLookup(&fakeSubjectLookup{err: errors.New("academic-service subjects endpoint returned status 503")}).
		UseTeacherScope(service.NewTeacherScopeResolver(&stubExamScopeSource{}, &stubStudentDir{}))
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals(middleware.LocalTenantID, schoolID)
		c.Locals(middleware.LocalUserID, "usr-admin")
		c.Locals(middleware.LocalUserRole, "SCHOOL_ADMIN")
		return c.Next()
	})
	handler.NewAssessmentHTTPHandler(svc).RegisterRoutes(app.Group("/api/v1"))

	for _, path := range []string{
		"/api/v1/assignments",
		"/api/v1/assignments/asgn-1",
		"/api/v1/exams/mine",
		"/api/v1/exams/exam-1/marksheet?schedule_id=sched-1",
	} {
		t.Run(path, func(t *testing.T) {
			before := logs.Len()
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set(fiber.HeaderXRequestID, requestID)
			resp, err := app.Test(req, -1)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != fiber.StatusOK {
				body, _ := io.ReadAll(resp.Body)
				t.Fatalf("status = %d, want 200 (body %s)", resp.StatusCode, body)
			}
			entries := logs.All()[before:]
			if len(entries) != 1 {
				t.Fatalf("log entries = %d, want 1", len(entries))
			}
			fields := entries[0].ContextMap()
			if fields["request_id"] != requestID || fields["tenant_id"] != schoolID {
				t.Errorf("fields = %v, want request_id %q and tenant_id %q", fields, requestID, schoolID)
			}
		})
	}
}
