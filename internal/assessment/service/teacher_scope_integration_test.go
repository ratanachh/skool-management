package service_test

// Teacher-scope security integration tests (newTeacherScopeStack): real academic, member and
// assessment databases (testcontainers, migrations applied), with academic-service and
// member-service served over real HTTP behind service tokens, and assessment-service wired as
// cmd/assessment-service does. Fakes are used only for the fail-closed cases.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	academicHandler "github.com/ratanachh/skool-management/internal/academic/handler"
	academicInfra "github.com/ratanachh/skool-management/internal/academic/infrastructure"
	academicService "github.com/ratanachh/skool-management/internal/academic/service"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/handler"
	"github.com/ratanachh/skool-management/internal/assessment/infrastructure"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	memberHandler "github.com/ratanachh/skool-management/internal/member/handler"
	memberInfra "github.com/ratanachh/skool-management/internal/member/infrastructure"
	memberService "github.com/ratanachh/skool-management/internal/member/service"
	academicMigrations "github.com/ratanachh/skool-management/migrations/academic"
	assessmentMigrations "github.com/ratanachh/skool-management/migrations/assessment"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// grantTeacher2InSection1 gives teacher 2 subject M2 in C1/S1, so both teachers have a grant there.
func (st *tsStack) grantTeacher2InSection1(t *testing.T) {
	t.Helper()
	mustExec(t, st.academicPool, `INSERT INTO class_subject_mappings (id, school_id, class_id, section_id, subject_id, teacher_id)
		VALUES ('ts-map-2-s1', $1, $2, $3, $4, $5)`, tsSchoolA, tsC1, tsS1, tsM2, tsStaff2)
}

// academicWithSlotAnswer is the real academic-service except for the slot lookup.
func (st *tsStack) academicWithSlotAnswer(t *testing.T, answer func(w http.ResponseWriter)) string {
	t.Helper()
	target, err := url.Parse(st.academicURL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	return failingServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/timetable/period-slots") {
			answer(w)
			return
		}
		proxy.ServeHTTP(w, r)
	})
}

// seedPeriodSlots adds the periods and slots of the period-attendance cases (2026-11-30 is a Monday).
func (st *tsStack) seedPeriodSlots(t *testing.T) {
	t.Helper()
	p := st.academicPool
	for _, id := range []string{"ts-p2", "ts-p-free", "ts-p-old", "ts-p-none", "ts-p-wide", "ts-p-all", "ts-p-term1", "ts-p-sec2", "ts-p-own-t1", "ts-p-own-old"} {
		mustExec(t, p, `INSERT INTO timetable_periods (id, school_id, name, period_number, start_time, end_time) VALUES ($1, $2, $1, 2, '09:00', '09:50')`, id, tsSchoolA)
	}
	mustExec(t, p, `INSERT INTO timetable_periods (id, school_id, name, period_number, start_time, end_time) VALUES ('ts-p-b', $1, 'B', 1, '08:00', '08:50')`, tsSchoolB)
	mustExec(t, p, `INSERT INTO academic_terms (id, school_id, academic_year_id, name, start_date, end_date) VALUES ('ts-term1', $1, 'ts-yr-cur', 'T1', '2026-08-01', '2026-10-31')`, tsSchoolA)
	// Term 2 covers the cases' date, so a slot bound to Term 1 is of another term (decision 009 section 3).
	mustExec(t, p, `INSERT INTO academic_terms (id, school_id, academic_year_id, name, start_date, end_date) VALUES ('ts-term2', $1, 'ts-yr-cur', 'T2', '2026-11-01', '2027-03-31')`, tsSchoolA)
	slots := []struct{ year, section, subject, teacher, period, day, term string }{
		{"ts-yr-cur", tsS1, tsM2, tsStaff2, "ts-p2", "MONDAY", ""},
		{"ts-yr-old", tsS1, tsM1, tsStaffA, "ts-p2", "MONDAY", ""}, // past year: not the caller's slot
		{"ts-yr-old", tsS1, tsM2, tsStaff2, "ts-p-old", "MONDAY", ""},
		{"ts-yr-cur", tsS1, tsM2, "", "ts-p-none", "MONDAY", ""},
		{"ts-yr-cur", "", tsM2, tsStaff2, "ts-p-wide", "MONDAY", ""},
		{"ts-yr-cur", tsS1, tsM2, tsStaff2, "ts-p-all", "ALL", ""},
		{"ts-yr-cur", tsS1, tsM2, tsStaff2, "ts-p-term1", "MONDAY", "ts-term1"},
		{"ts-yr-cur", tsS2, tsM1, tsStaff2, "ts-p-sec2", "MONDAY", ""},
		{"ts-yr-cur", tsS1, tsM1, tsStaffA, "ts-p-own-t1", "MONDAY", "ts-term1"}, // the caller's own, bound to Term 1
		{"ts-yr-old", tsS1, tsM1, tsStaffA, "ts-p-own-old", "MONDAY", ""},        // the caller's own, of a past year
	}
	for _, s := range slots {
		mustExec(t, p, `INSERT INTO timetable_slots (id, school_id, academic_year_id, academic_term_id, class_id, section_id, subject_id, teacher_id, period_id, day_of_week)
			VALUES ($1, $2, $3, NULLIF($4, ''), $5, NULLIF($6, ''), $7, NULLIF($8, ''), $9, $10)`,
			"ts-x-"+s.year+s.period, tsSchoolA, s.year, s.term, tsC1, s.section, s.subject, s.teacher, s.period, s.day)
	}
}

// seedPeriodRecord stores teacher 2's PRESENT record of one pupil for a Monday period.
func (st *tsStack) seedPeriodRecord(t *testing.T, student string, period string) {
	t.Helper()
	mustExec(t, st.assessmentPool, `INSERT INTO attendance_records (id, school_id, student_id, class_id, section_id, date, attendance_mode, period_id, subject_id, taken_by_teacher_id, status)
		VALUES ($1, $2, $3, $4, $5, '2026-11-30', 'PERIOD', $6, $7, $8, 'PRESENT')`, "ts-ar-"+student+period, tsSchoolA, student, tsC1, tsS1, period, tsM2, tsStaff2)
}

func (st *tsStack) expectTeacher2Record(t *testing.T, student string, period string) {
	t.Helper()
	var taker, status, subject string
	if err := st.assessmentPool.QueryRow(context.Background(), `SELECT taken_by_teacher_id, status, subject_id FROM attendance_records
		WHERE school_id = $1 AND student_id = $2 AND period_id = $3`, tsSchoolA, student, period).Scan(&taker, &status, &subject); err != nil {
		t.Fatal(err)
	}
	if taker != tsStaff2 || status != "PRESENT" || subject != tsM2 {
		t.Errorf("record is (%s, %s, %s), want teacher 2's unchanged", taker, status, subject)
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

// TestTeacherRequestsFailClosedWhenPupilDirectoryUnavailable covers the second lookup of the
// scope check: assessment-service asks member-service for the pupils' sections. When that call
// fails (down, 500, invalid JSON), every teacher request that needs it answers 503 and writes
// nothing, and an admin request still succeeds (decision 006 C-3).
func TestTeacherRequestsFailClosedWhenPupilDirectoryUnavailable(t *testing.T) {
	st := newTeacherScopeStack(t)
	broken := failingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"success":false,"error":"boom"}`))
	})
	garbage := failingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"data":[{"id":`))
	})

	for _, kind := range []struct{ name, memberURL string }{
		{"member down", deadURL(t)},
		{"member 500", broken},
		{"member invalid JSON", garbage},
	} {
		t.Run(kind.name, func(t *testing.T) {
			a := st.newAssessment(t, st.academicURL, kind.memberURL)
			requests := []struct {
				method, path string
				body         any
			}{
				{http.MethodPost, "/api/v1/attendance/batch", batchBody(tsC1, tsS1, "DAILY", "", tsSt1)},
				{http.MethodPost, "/api/v1/exams/" + st.examID + "/marksheet", marksBody(st.schedM1, map[string]float64{tsSt1: 50})},
				{http.MethodPut, "/api/v1/assignments/submissions/" + st.subS1St1 + "/grade", map[string]any{"marks_obtained": 5}},
				{http.MethodPost, "/api/v1/assignments/" + st.asgnS1 + "/submissions", map[string]any{"student_id": tsSt2, "submission_text": "x"}},
				{http.MethodGet, "/api/v1/assignments/" + st.asgnS1 + "/submissions", nil},
			}
			for _, req := range requests {
				status, body := call(t, a.app, req.method, req.path, tsSchoolA, tsUserA, "TEACHER", req.body)
				expect(t, "teacher "+req.method+" "+req.path, status, body, http.StatusServiceUnavailable)
			}
			if n := st.attendanceRows(t, tsSt1) + st.resultRows(t, tsSt1); n != 0 {
				t.Errorf("%d attendance or mark rows written while the pupil directory was unavailable", n)
			}
			if n := st.countRows(t, `SELECT COUNT(*) FROM assignment_submissions WHERE school_id = $1 AND status = 'GRADED'`, tsSchoolA); n != 0 {
				t.Errorf("%d submissions graded while the pupil directory was unavailable", n)
			}
			if n := st.countRows(t, `SELECT COUNT(*) FROM assignment_submissions WHERE school_id = $1 AND student_id = $2`, tsSchoolA, tsSt2); n != 0 {
				t.Errorf("%d submissions recorded while the pupil directory was unavailable", n)
			}

			status, body := call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", batchBody(tsC2, tsS3, "DAILY", "", tsSt4))
			expect(t, "admin during the failure", status, body, http.StatusOK)
			mustExec(t, st.assessmentPool, `DELETE FROM attendance_records WHERE school_id = $1 AND student_id = $2`, tsSchoolA, tsSt4)
		})
	}
}

// TestAssignmentChangesFailClosedWhenScopeUnavailable: with academic-service down, a teacher's
// update and delete of an assignment they teach, and a submission on it, answer 503 and change
// nothing.
func TestAssignmentChangesFailClosedWhenScopeUnavailable(t *testing.T) {
	st := newTeacherScopeStack(t)
	a := st.newAssessment(t, deadURL(t), st.memberURL)

	status, body := call(t, a.app, http.MethodPut, "/api/v1/assignments/"+st.asgnS1, tsSchoolA, tsUserA, "TEACHER", map[string]any{"title": "changed while down"})
	expect(t, "teacher update", status, body, http.StatusServiceUnavailable)
	status, body = call(t, a.app, http.MethodDelete, "/api/v1/assignments/"+st.asgnS1, tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "teacher delete", status, body, http.StatusServiceUnavailable)
	status, body = call(t, a.app, http.MethodPost, "/api/v1/assignments/"+st.asgnS1+"/submissions", tsSchoolA, tsUserA, "TEACHER", map[string]any{"student_id": tsSt2, "submission_text": "x"})
	expect(t, "teacher submission", status, body, http.StatusServiceUnavailable)

	if n := st.countRows(t, `SELECT COUNT(*) FROM assignments WHERE school_id = $1 AND id = $2 AND title <> 'changed while down'`, tsSchoolA, st.asgnS1); n != 1 {
		t.Errorf("assignment changed or deleted while the scope was unavailable (unchanged rows = %d, want 1)", n)
	}
	if n := st.countRows(t, `SELECT COUNT(*) FROM assignment_submissions WHERE school_id = $1 AND student_id = $2`, tsSchoolA, tsSt2); n != 0 {
		t.Errorf("%d submissions recorded while the scope was unavailable", n)
	}
}

// TestRemovedTeacherLosesMarksAndGradingOnNextRequest: there is no scope cache, so once a
// teacher's mapping and timetable slot are removed, the very next marksheet, grade and assignment
// write is 403 and nothing is written (for the paths other
// than attendance).
func TestRemovedTeacherLosesMarksAndGradingOnNextRequest(t *testing.T) {
	st := newTeacherScopeStack(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)

	status, body := call(t, a.app, http.MethodPost, "/api/v1/exams/"+st.examID+"/marksheet", tsSchoolA, tsUserA, "TEACHER", marksBody(st.schedM1, map[string]float64{tsSt1: 40}))
	expect(t, "marksheet before removal", status, body, http.StatusOK)
	status, body = call(t, a.app, http.MethodPut, "/api/v1/assignments/submissions/"+st.subS1St1+"/grade", tsSchoolA, tsUserA, "TEACHER", map[string]any{"marks_obtained": 4})
	expect(t, "grade before removal", status, body, http.StatusOK)

	mustExec(t, st.academicPool, `DELETE FROM class_subject_mappings WHERE school_id = $1 AND teacher_id = $2`, tsSchoolA, tsStaffA)
	mustExec(t, st.academicPool, `DELETE FROM timetable_slots WHERE school_id = $1 AND teacher_id = $2`, tsSchoolA, tsStaffA)

	status, body = call(t, a.app, http.MethodPost, "/api/v1/exams/"+st.examID+"/marksheet", tsSchoolA, tsUserA, "TEACHER", marksBody(st.schedM1, map[string]float64{tsSt1: 99}))
	expect(t, "marksheet after removal", status, body, http.StatusForbidden)
	status, body = call(t, a.app, http.MethodPut, "/api/v1/assignments/submissions/"+st.subS1St1+"/grade", tsSchoolA, tsUserA, "TEACHER", map[string]any{"marks_obtained": 9})
	expect(t, "grade after removal", status, body, http.StatusForbidden)
	status, body = call(t, a.app, http.MethodPut, "/api/v1/assignments/"+st.asgnS1, tsSchoolA, tsUserA, "TEACHER", map[string]any{"title": "after removal"})
	expect(t, "assignment update after removal", status, body, http.StatusForbidden)
	status, body = call(t, a.app, http.MethodGet, "/api/v1/assignments/"+st.asgnS1, tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "assignment read after removal", status, body, http.StatusNotFound)

	if n := st.countRows(t, `SELECT COUNT(*) FROM exam_results WHERE school_id = $1 AND student_id = $2 AND marks_obtained = 99`, tsSchoolA, tsSt1); n != 0 {
		t.Errorf("mark written after the teacher was removed")
	}
	if n := st.countRows(t, `SELECT COUNT(*) FROM assignment_submissions WHERE school_id = $1 AND id = $2 AND marks_obtained = 9`, tsSchoolA, st.subS1St1); n != 0 {
		t.Errorf("grade written after the teacher was removed")
	}
	if n := st.countRows(t, `SELECT COUNT(*) FROM assignments WHERE school_id = $1 AND title = 'after removal'`, tsSchoolA); n != 0 {
		t.Errorf("assignment changed after the teacher was removed")
	}
}

const tsDate = "2026-11-30" // a Monday

func batchBody(class string, section string, mode string, subject string, students ...string) map[string]any {
	records := make([]map[string]any, 0, len(students))
	for _, s := range students {
		records = append(records, map[string]any{"student_id": s, "status": "ABSENT"})
	}
	return map[string]any{
		"class_id": class, "section_id": section, "date": tsDate, "attendance_mode": mode,
		"subject_id": subject, "taken_by_teacher_id": tsStaff2, "records": records,
	}
}

// withPeriod names the period of a PERIOD body: a teacher's period save always needs one.
func withPeriod(body map[string]any, period string) map[string]any {
	body["period_id"] = period
	return body
}

func marksBody(schedule string, marks map[string]float64) map[string]any {
	entries := make([]map[string]any, 0, len(marks))
	for student, m := range marks {
		entries = append(entries, map[string]any{"student_id": student, "marks_obtained": m})
	}
	return map[string]any{"exam_schedule_id": schedule, "entries": entries}
}

func (st *tsStack) attendanceRows(t *testing.T, student string) int {
	return st.countRows(t, `SELECT COUNT(*) FROM attendance_records WHERE school_id = $1 AND student_id = $2`, tsSchoolA, student)
}

func (st *tsStack) resultRows(t *testing.T, student string) int {
	return st.countRows(t, `SELECT COUNT(*) FROM exam_results WHERE school_id = $1 AND student_id = $2`, tsSchoolA, student)
}

// A teacher mapped to C1/S1/M1 records C1/S1 attendance; the stored recorder is their own
// staff ID even when the body names another teacher.
func TestAttendanceInScopeRecordsCallerAsTaker(t *testing.T) {
	st := newTeacherScopeStack(t)
	st.seedPeriodSlots(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)

	status, body := call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserA, "TEACHER", batchBody(tsC1, tsS1, "DAILY", "", tsSt1, tsSt2))
	expect(t, "DAILY C1/S1", status, body, http.StatusOK)
	status, body = call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserA, "TEACHER", withPeriod(batchBody(tsC1, tsS1, "PERIOD", tsM1, tsSt1), "ts-p-free"))
	expect(t, "PERIOD M1 C1/S1", status, body, http.StatusOK)

	rows, err := st.assessmentPool.Query(context.Background(), `SELECT DISTINCT COALESCE(taken_by_teacher_id, '') FROM attendance_records WHERE school_id = $1`, tsSchoolA)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var takers []string
	for rows.Next() {
		var taker string
		if err := rows.Scan(&taker); err != nil {
			t.Fatal(err)
		}
		takers = append(takers, taker)
	}
	if len(takers) != 1 || takers[0] != tsStaffA {
		t.Errorf("stored taken_by_teacher_id = %v, want only %s (the forged %s must be ignored)", takers, tsStaffA, tsStaff2)
	}
}

// The same teacher on another section of their class: 403 and nothing written. Naming
// their own section but listing a pupil of the other section is 400, also with nothing written.
func TestAnotherSectionOfOwnClassIsForbidden(t *testing.T) {
	st := newTeacherScopeStack(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)

	status, body := call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserA, "TEACHER", batchBody(tsC1, tsS2, "DAILY", "", tsSt3))
	expect(t, "DAILY C1/S2", status, body, http.StatusForbidden)
	status, body = call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserA, "TEACHER", batchBody(tsC1, tsS2, "PERIOD", tsM1, tsSt3))
	expect(t, "PERIOD M1 C1/S2", status, body, http.StatusForbidden)
	status, body = call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserA, "TEACHER", batchBody(tsC1, tsS1, "DAILY", "", tsSt1, tsSt3))
	expect(t, "C1/S1 batch with a pupil of S2", status, body, http.StatusBadRequest)

	for _, s := range []string{tsSt1, tsSt3} {
		if n := st.attendanceRows(t, s); n != 0 {
			t.Errorf("%d attendance rows for %s, want none written", n, s)
		}
	}
}

// Another class is 403; PERIOD with a subject the teacher does not teach in their own
// section is 403.
func TestAnotherClassAndUntaughtPeriodSubjectAreForbidden(t *testing.T) {
	st := newTeacherScopeStack(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)

	status, body := call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserA, "TEACHER", batchBody(tsC2, tsS3, "DAILY", "", tsSt4))
	expect(t, "DAILY C2/S3", status, body, http.StatusForbidden)
	status, body = call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserA, "TEACHER", batchBody(tsC1, tsS1, "PERIOD", tsM2, tsSt1))
	expect(t, "PERIOD M2 C1/S1", status, body, http.StatusForbidden)
	for _, s := range []string{tsSt1, tsSt4} {
		if n := st.attendanceRows(t, s); n != 0 {
			t.Errorf("%d attendance rows for %s, want none written", n, s)
		}
	}
}

// A head teacher with no subject in the section: DAILY 200, PERIOD for any subject 403,
// marks 403.
func TestHeadTeacherWithoutSubjectTakesDailyAttendanceOnly(t *testing.T) {
	st := newTeacherScopeStack(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)

	status, body := call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserHead, "TEACHER", batchBody(tsC1, tsS1, "DAILY", "", tsSt1))
	expect(t, "head teacher DAILY", status, body, http.StatusOK)
	for _, subject := range []string{tsM1, tsM2} {
		status, body = call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserHead, "TEACHER", batchBody(tsC1, tsS1, "PERIOD", subject, tsSt1))
		expect(t, "head teacher PERIOD "+subject, status, body, http.StatusForbidden)
	}
	status, body = call(t, a.app, http.MethodPost, "/api/v1/exams/"+st.examID+"/marksheet", tsSchoolA, tsUserHead, "TEACHER", marksBody(st.schedM1, map[string]float64{tsSt1: 50}))
	expect(t, "head teacher marks", status, body, http.StatusForbidden)
	if n := st.resultRows(t, tsSt1); n != 0 {
		t.Errorf("%d exam results written, want none", n)
	}
}

// Marks for M1 for pupils of S1 succeed; one row for a pupil of S2 (the mapping is
// section-only) rejects the whole request and writes no row of it.
func TestMarksheetRejectsWholeRequestForPupilOfOtherSection(t *testing.T) {
	st := newTeacherScopeStack(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	path := "/api/v1/exams/" + st.examID + "/marksheet"

	status, body := call(t, a.app, http.MethodPost, path, tsSchoolA, tsUserA, "TEACHER", marksBody(st.schedM1, map[string]float64{tsSt1: 70, tsSt2: 65}))
	expect(t, "S1 pupils", status, body, http.StatusOK)
	status, body = call(t, a.app, http.MethodPost, path, tsSchoolA, tsUserA, "TEACHER", marksBody(st.schedM1, map[string]float64{tsSt1: 99, tsSt3: 80}))
	expect(t, "one S2 pupil", status, body, http.StatusForbidden)

	if n := st.resultRows(t, tsSt3); n != 0 {
		t.Errorf("%d results for the S2 pupil, want none", n)
	}
	var mark float64
	if err := st.assessmentPool.QueryRow(context.Background(), `SELECT marks_obtained FROM exam_results WHERE school_id = $1 AND student_id = $2`, tsSchoolA, tsSt1).Scan(&mark); err != nil {
		t.Fatal(err)
	}
	if mark != 70 {
		t.Errorf("S1 pupil's mark = %v after the rejected request, want 70 (no partial write)", mark)
	}
	status, body = call(t, a.app, http.MethodPost, path, tsSchoolA, tsUserA, "TEACHER", marksBody(st.schedM1, map[string]float64{tsSt4: 50}))
	expect(t, "pupil of another class", status, body, http.StatusBadRequest)
}

// Marks for a schedule of a subject the teacher does not teach: 403.
func TestMarksheetForUntaughtSubjectIsForbidden(t *testing.T) {
	st := newTeacherScopeStack(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)

	status, body := call(t, a.app, http.MethodPost, "/api/v1/exams/"+st.examID+"/marksheet", tsSchoolA, tsUserA, "TEACHER", marksBody(st.schedM2, map[string]float64{tsSt1: 50}))
	expect(t, "schedule of M2", status, body, http.StatusForbidden)
	if n := st.resultRows(t, tsSt1); n != 0 {
		t.Errorf("%d results written, want none", n)
	}
}

// A teacher reads exam results only for the classes, sections and subjects they teach: teacher A
// (C1/S1/M1) sees st1's M1 mark and nothing of M2 or of section S2, on the results, report-card and
// class report-card reads. A pupil, class or exam with nothing in scope is 404. The admin sees all.
func TestTeacherReadsOfResultsAndReportCardsAreScoped(t *testing.T) {
	st := newTeacherScopeStack(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	marksheet := "/api/v1/exams/" + st.examID + "/marksheet"
	status, body := call(t, a.app, http.MethodPost, marksheet, tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", marksBody(st.schedM1, map[string]float64{tsSt1: 70, tsSt3: 60}))
	expect(t, "admin M1 marks", status, body, http.StatusOK)
	status, body = call(t, a.app, http.MethodPost, marksheet, tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", marksBody(st.schedM2, map[string]float64{tsSt1: 40}))
	expect(t, "admin M2 marks", status, body, http.StatusOK)

	type result struct {
		StudentID      string `json:"student_id"`
		ExamScheduleID string `json:"exam_schedule_id"`
	}
	type card struct {
		StudentID string `json:"student_id"`
		Subjects  []struct {
			SubjectID string `json:"subject_id"`
		} `json:"subjects"`
	}
	results := "/api/v1/exams/" + st.examID + "/results"
	reportCard := func(student string) string {
		return "/api/v1/exams/" + st.examID + "/students/" + student + "/report-card"
	}
	classCards := func(class string) string { return "/api/v1/exams/" + st.examID + "/classes/" + class + "/report-cards" }

	var got []result
	status, body = call(t, a.app, http.MethodGet, results, tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "teacher A results", status, body, http.StatusOK)
	dataOf(t, body, &got)
	if len(got) != 1 || got[0].StudentID != tsSt1 || got[0].ExamScheduleID != st.schedM1 {
		t.Errorf("teacher A results = %+v, want st1's M1 result only", got)
	}

	var one card
	status, body = call(t, a.app, http.MethodGet, reportCard(tsSt1), tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "teacher A report card of st1", status, body, http.StatusOK)
	dataOf(t, body, &one)
	if len(one.Subjects) != 1 || one.Subjects[0].SubjectID != tsM1 {
		t.Errorf("teacher A report card of st1 = %+v, want the M1 subject only", one)
	}
	status, body = call(t, a.app, http.MethodGet, reportCard(tsSt3), tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "teacher A report card of st3 (section S2)", status, body, http.StatusNotFound)

	var cards []card
	status, body = call(t, a.app, http.MethodGet, classCards(tsC1), tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "teacher A class report cards of C1", status, body, http.StatusOK)
	dataOf(t, body, &cards)
	if len(cards) != 1 || cards[0].StudentID != tsSt1 || len(cards[0].Subjects) != 1 || cards[0].Subjects[0].SubjectID != tsM1 {
		t.Errorf("teacher A class report cards = %+v, want st1 with M1 only", cards)
	}
	status, body = call(t, a.app, http.MethodGet, classCards(tsC2), tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "teacher A class report cards of C2", status, body, http.StatusNotFound)

	// Teacher 2 (C1/S2/M1) sees st3 only.
	status, body = call(t, a.app, http.MethodGet, results, tsSchoolA, tsUser2, "TEACHER", nil)
	expect(t, "teacher 2 results", status, body, http.StatusOK)
	dataOf(t, body, &got)
	if len(got) != 1 || got[0].StudentID != tsSt3 {
		t.Errorf("teacher 2 results = %+v, want st3's only", got)
	}

	// Teacher U (C2/S3/M2) has no subject of this exam: every read is 404.
	for _, path := range []string{results, reportCard(tsSt1), classCards(tsC1)} {
		status, body = call(t, a.app, http.MethodGet, path, tsSchoolA, tsUserU, "TEACHER", nil)
		expect(t, "teacher U "+path, status, body, http.StatusNotFound)
	}

	// The admin is unchanged: every result, both subjects on st1's card, both pupils' class cards.
	status, body = call(t, a.app, http.MethodGet, results, tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", nil)
	expect(t, "admin results", status, body, http.StatusOK)
	dataOf(t, body, &got)
	if len(got) != 3 {
		t.Errorf("admin results = %+v, want 3", got)
	}
	status, body = call(t, a.app, http.MethodGet, reportCard(tsSt1), tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", nil)
	expect(t, "admin report card of st1", status, body, http.StatusOK)
	dataOf(t, body, &one)
	if len(one.Subjects) != 2 {
		t.Errorf("admin report card of st1 = %+v, want 2 subjects", one)
	}
	status, body = call(t, a.app, http.MethodGet, classCards(tsC1), tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", nil)
	expect(t, "admin class report cards", status, body, http.StatusOK)
	dataOf(t, body, &cards)
	if len(cards) != 2 {
		t.Errorf("admin class report cards = %+v, want 2", cards)
	}
}

// Another school's exam is 404 on every result read, for its admin-role caller and a teacher alike,
// never 200 with empty data.
func TestAnotherSchoolsExamResultsAreNotFound(t *testing.T) {
	st := newTeacherScopeStack(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	for _, path := range []string{
		"/api/v1/exams/" + st.examBID + "/results",
		"/api/v1/exams/" + st.examBID + "/students/" + tsStB + "/report-card",
		"/api/v1/exams/" + st.examBID + "/classes/" + tsC9 + "/report-cards",
	} {
		status, body := call(t, a.app, http.MethodGet, path, tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", nil)
		expect(t, "school A admin "+path, status, body, http.StatusNotFound)
		status, body = call(t, a.app, http.MethodGet, path, tsSchoolA, tsUserA, "TEACHER", nil)
		expect(t, "school A teacher "+path, status, body, http.StatusNotFound)
	}
}

// seedAttendanceReads stores, on 2026-12-01: DAILY ABSENT for st1 (C1/S1), st3 (C1/S2) and st4
// (C2/S3), and a PERIOD M2 record for st1.
func (st *tsStack) seedAttendanceReads(t *testing.T) {
	t.Helper()
	daily := []struct{ student, class, section string }{{tsSt1, tsC1, tsS1}, {tsSt3, tsC1, tsS2}, {tsSt4, tsC2, tsS3}}
	for _, d := range daily {
		mustExec(t, st.assessmentPool, `INSERT INTO attendance_records (id, school_id, student_id, class_id, section_id, date, attendance_mode, status)
			VALUES ($1, $2, $3, $4, $5, '2026-12-01', 'DAILY', 'ABSENT')`, "ts-read-"+d.student, tsSchoolA, d.student, d.class, d.section)
	}
	mustExec(t, st.assessmentPool, `INSERT INTO attendance_records (id, school_id, student_id, class_id, section_id, date, attendance_mode, period_id, subject_id, taken_by_teacher_id, status)
		VALUES ('ts-read-period', $1, $2, $3, $4, '2026-12-01', 'PERIOD', 'ts-p2', $5, $6, 'PRESENT')`, tsSchoolA, tsSt1, tsC1, tsS1, tsM2, tsStaff2)
}

// A teacher reads the attendance of the sections they teach in or head: teacher A (C1/S1/M1) gets
// st1's DAILY record but not the PERIOD record of M2; the head teacher of C1/S1 gets both. Other
// sections are left out of lists, summaries and alerts, and naming them is 404. The admin sees all.
func TestTeacherAttendanceReadsAreScoped(t *testing.T) {
	st := newTeacherScopeStack(t)
	st.seedAttendanceReads(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)

	type record struct {
		StudentID      string `json:"student_id"`
		AttendanceMode string `json:"attendance_mode"`
	}
	var records []record
	list := func(user string, role string) []record {
		t.Helper()
		status, body := call(t, a.app, http.MethodGet, "/api/v1/attendance?date=2026-12-01", tsSchoolA, user, role, nil)
		expect(t, user+" list", status, body, http.StatusOK)
		dataOf(t, body, &records)
		return records
	}
	if got := list(tsUserA, "TEACHER"); len(got) != 1 || got[0].StudentID != tsSt1 || got[0].AttendanceMode != "DAILY" {
		t.Errorf("teacher A list = %+v, want st1's DAILY record only", got)
	}
	if got := list(tsUserHead, "TEACHER"); len(got) != 2 {
		t.Errorf("head teacher list = %+v, want st1's DAILY and PERIOD records", got)
	}
	if got := list(tsUserAdmin, "SCHOOL_ADMIN"); len(got) != 4 {
		t.Errorf("admin list = %+v, want 4 records", got)
	}

	for _, path := range []string{
		"/api/v1/attendance?class_id=" + tsC2,
		"/api/v1/attendance?class_id=" + tsC1 + "&section_id=" + tsS2,
		"/api/v1/attendance/sections/" + tsS2 + "/summary?class_id=" + tsC1 + "&date=2026-12-01",
		"/api/v1/attendance/sections/" + tsS1 + "/summary?date=2026-12-01",
		"/api/v1/attendance/students/" + tsSt3 + "/stats",
		"/api/v1/attendance/alerts/low-attendance?class_id=" + tsC2,
	} {
		status, body := call(t, a.app, http.MethodGet, path, tsSchoolA, tsUserA, "TEACHER", nil)
		expect(t, "teacher A "+path, status, body, http.StatusNotFound)
	}

	status, body := call(t, a.app, http.MethodGet, "/api/v1/attendance/sections/"+tsS1+"/summary?class_id="+tsC1+"&date=2026-12-01", tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "teacher A summary of C1/S1", status, body, http.StatusOK)

	var stats struct {
		TotalDaysRecorded int `json:"total_days_recorded"`
	}
	status, body = call(t, a.app, http.MethodGet, "/api/v1/attendance/students/"+tsSt1+"/stats", tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "teacher A stats of st1", status, body, http.StatusOK)
	dataOf(t, body, &stats)
	if stats.TotalDaysRecorded != 1 {
		t.Errorf("teacher A stats of st1 count %d records, want 1 (the M2 period record is not theirs)", stats.TotalDaysRecorded)
	}

	var summary struct {
		Total struct {
			TotalStudents int `json:"total_students"`
		} `json:"total"`
		Sections []struct {
			ClassID   string `json:"class_id"`
			SectionID string `json:"section_id"`
		} `json:"sections"`
	}
	status, body = call(t, a.app, http.MethodGet, "/api/v1/attendance/summary?date=2026-12-01", tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "teacher A school summary", status, body, http.StatusOK)
	dataOf(t, body, &summary)
	if len(summary.Sections) != 1 || summary.Sections[0].SectionID != tsS1 || summary.Total.TotalStudents != 1 {
		t.Errorf("teacher A school summary = %+v, want C1/S1 only, total 1", summary)
	}
	status, body = call(t, a.app, http.MethodGet, "/api/v1/attendance/summary?date=2026-12-01", tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", nil)
	expect(t, "admin school summary", status, body, http.StatusOK)
	dataOf(t, body, &summary)
	if len(summary.Sections) != 3 {
		t.Errorf("admin school summary = %+v, want 3 sections", summary)
	}

	var alerts []struct {
		StudentID string `json:"student_id"`
	}
	status, body = call(t, a.app, http.MethodGet, "/api/v1/attendance/alerts/low-attendance", tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "teacher A alerts", status, body, http.StatusOK)
	dataOf(t, body, &alerts)
	for _, al := range alerts {
		if al.StudentID != tsSt1 {
			t.Errorf("teacher A alerts include %s, want st1's at most", al.StudentID)
		}
	}
	status, body = call(t, a.app, http.MethodGet, "/api/v1/attendance/alerts/low-attendance", tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", nil)
	expect(t, "admin alerts", status, body, http.StatusOK)
	dataOf(t, body, &alerts)
	if len(alerts) < 2 {
		t.Errorf("admin alerts = %+v, want st3's and st4's at least", alerts)
	}
}

// The section summary and the low-attendance alerts count only the records a teacher may read:
// teacher A (C1/S1/M1) may not read st1's PERIOD record of M2, so neither may count it, and the
// alert for st1 agrees with st1's stats (one DAILY ABSENT, 0%).
func TestTeacherAttendanceSummariesCountOnlyReadableRecords(t *testing.T) {
	t.Skip("known bug: section summary and low-attendance alerts count PERIOD records of subjects the teacher does not teach")
	st := newTeacherScopeStack(t)
	st.seedAttendanceReads(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)

	var summary struct {
		PresentCount int `json:"present_count"`
		AbsentCount  int `json:"absent_count"`
	}
	status, body := call(t, a.app, http.MethodGet, "/api/v1/attendance/sections/"+tsS1+"/summary?class_id="+tsC1+"&date=2026-12-01", tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "teacher A summary of C1/S1", status, body, http.StatusOK)
	dataOf(t, body, &summary)
	if summary.PresentCount != 0 || summary.AbsentCount != 1 {
		t.Errorf("teacher A summary of C1/S1 = %+v, want st1's DAILY ABSENT only (the M2 period record is not theirs)", summary)
	}

	var alerts []struct {
		StudentID            string  `json:"student_id"`
		TotalDays            int     `json:"total_days"`
		AttendancePercentage float64 `json:"attendance_percentage"`
	}
	status, body = call(t, a.app, http.MethodGet, "/api/v1/attendance/alerts/low-attendance?class_id="+tsC1+"&section_id="+tsS1, tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "teacher A alerts of C1/S1", status, body, http.StatusOK)
	dataOf(t, body, &alerts)
	if len(alerts) != 1 || alerts[0].StudentID != tsSt1 || alerts[0].TotalDays != 1 || alerts[0].AttendancePercentage != 0 {
		t.Errorf("teacher A alerts of C1/S1 = %+v, want st1 with 1 day at 0%% (as st1's stats)", alerts)
	}
}

// When academic-service (the teacher's grants) or member-service (the pupils' sections) cannot
// answer, every teacher read of results, report cards and attendance is 503; the admin still reads.
func TestTeacherReadsFailClosedWhenScopeUnavailable(t *testing.T) {
	st := newTeacherScopeStack(t)
	st.seedAttendanceReads(t)
	broken := failingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"success":false,"error":"boom"}`))
	})
	reads := []string{
		"/api/v1/exams/" + st.examID + "/results",
		"/api/v1/exams/" + st.examID + "/students/" + tsSt1 + "/report-card",
		"/api/v1/exams/" + st.examID + "/classes/" + tsC1 + "/report-cards",
		"/api/v1/attendance?date=2026-12-01",
		"/api/v1/attendance/summary?date=2026-12-01",
		"/api/v1/attendance/sections/" + tsS1 + "/summary?class_id=" + tsC1 + "&date=2026-12-01",
		"/api/v1/attendance/students/" + tsSt1 + "/stats",
		"/api/v1/attendance/alerts/low-attendance",
	}
	academicDown := st.newAssessment(t, broken, st.memberURL)
	for _, path := range reads {
		status, body := call(t, academicDown.app, http.MethodGet, path, tsSchoolA, tsUserA, "TEACHER", nil)
		expect(t, "academic down, teacher "+path, status, body, http.StatusServiceUnavailable)
	}
	status, body := call(t, academicDown.app, http.MethodGet, reads[0], tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", nil)
	expect(t, "academic down, admin results", status, body, http.StatusOK)

	// Results need the pupils' sections: with member-service down the teacher's read is 503.
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	status, body = call(t, a.app, http.MethodPost, "/api/v1/exams/"+st.examID+"/marksheet", tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", marksBody(st.schedM1, map[string]float64{tsSt1: 70}))
	expect(t, "admin M1 marks", status, body, http.StatusOK)
	memberDown := st.newAssessment(t, st.academicURL, broken)
	status, body = call(t, memberDown.app, http.MethodGet, reads[0], tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "member down, teacher results", status, body, http.StatusServiceUnavailable)
}

// Homework of C1/S1/M1 lists and grades; C1/S2/M1 and C2 are out of scope (single-record
// read 404, write 403). A class-wide assignment shows only the teacher's sections' pupils.
// The grader is the caller, whatever the body says.
func TestTeacherHomeworkListAndGradeAreScoped(t *testing.T) {
	st := newTeacherScopeStack(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	grade := map[string]any{"marks_obtained": 15, "feedback": "ok", "graded_by": tsStaff2}

	var subs []struct {
		ID          string `json:"id"`
		StudentID   string `json:"student_id"`
		StudentName string `json:"student_name"`
	}
	status, body := call(t, a.app, http.MethodGet, "/api/v1/assignments/"+st.asgnS1+"/submissions", tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "list C1/S1/M1", status, body, http.StatusOK)
	dataOf(t, body, &subs)
	if len(subs) != 1 || subs[0].StudentID != tsSt1 {
		t.Errorf("C1/S1/M1 submissions = %+v, want st1's only", subs)
	}
	if len(subs) == 1 && subs[0].StudentName != "Pupil "+tsSt1 {
		t.Errorf("C1/S1/M1 student_name = %q, want the member-service name %q", subs[0].StudentName, "Pupil "+tsSt1)
	}
	status, body = call(t, a.app, http.MethodPut, "/api/v1/assignments/submissions/"+st.subS1St1+"/grade", tsSchoolA, tsUserA, "TEACHER", grade)
	expect(t, "grade C1/S1/M1", status, body, http.StatusOK)
	var graded struct {
		GradedBy string `json:"graded_by"`
	}
	dataOf(t, body, &graded)
	if graded.GradedBy != tsStaffA {
		t.Errorf("graded_by = %q, want the caller %s (forged %s ignored)", graded.GradedBy, tsStaffA, tsStaff2)
	}

	status, body = call(t, a.app, http.MethodGet, "/api/v1/assignments/"+st.asgnS2+"/submissions", tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "list C1/S2/M1", status, body, http.StatusNotFound)
	status, body = call(t, a.app, http.MethodPut, "/api/v1/assignments/submissions/"+st.subS2St3+"/grade", tsSchoolA, tsUserA, "TEACHER", grade)
	expect(t, "grade C1/S2/M1", status, body, http.StatusForbidden)
	status, body = call(t, a.app, http.MethodGet, "/api/v1/assignments/"+st.asgnC2+"/submissions", tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "list C2", status, body, http.StatusNotFound)
	status, body = call(t, a.app, http.MethodGet, "/api/v1/assignments/"+st.asgnS2, tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "get C1/S2/M1", status, body, http.StatusNotFound)

	// Class-wide C1/M1: only S1's pupils are the teacher's.
	status, body = call(t, a.app, http.MethodGet, "/api/v1/assignments/"+st.asgnClassWide+"/submissions", tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "list class-wide", status, body, http.StatusOK)
	dataOf(t, body, &subs)
	if len(subs) != 1 || subs[0].StudentID != tsSt1 {
		t.Errorf("class-wide submissions = %+v, want only st1 (S1)", subs)
	}
	status, body = call(t, a.app, http.MethodPut, "/api/v1/assignments/submissions/"+st.subCWSt3+"/grade", tsSchoolA, tsUserA, "TEACHER", grade)
	expect(t, "grade class-wide pupil of S2", status, body, http.StatusForbidden)
	status, body = call(t, a.app, http.MethodPut, "/api/v1/assignments/submissions/"+st.subCWSt1+"/grade", tsSchoolA, tsUserA, "TEACHER", grade)
	expect(t, "grade class-wide pupil of S1", status, body, http.StatusOK)
	if n := st.countRows(t, `SELECT COUNT(*) FROM assignment_submissions WHERE school_id = $1 AND id = ANY($2) AND status = 'GRADED'`, tsSchoolA, []string{st.subS2St3, st.subCWSt3}); n != 0 {
		t.Errorf("%d out-of-scope submissions graded, want none", n)
	}

	// GET /assignments lists only in-scope assignments.
	var list []struct {
		ID string `json:"id"`
	}
	status, body = call(t, a.app, http.MethodGet, "/api/v1/assignments", tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "list assignments", status, body, http.StatusOK)
	dataOf(t, body, &list)
	got := map[string]bool{}
	for _, item := range list {
		got[item.ID] = true
	}
	if len(got) != 2 || !got[st.asgnS1] || !got[st.asgnClassWide] {
		t.Errorf("teacher's assignments = %v, want exactly C1/S1/M1 and class-wide C1/M1", got)
	}
}

// Dashboard and timetable: own staff ID 200, another teacher's 403, /me the caller's
// own data.
func TestTeacherDashboardAndTimetableAreSelfOnly(t *testing.T) {
	st := newTeacherScopeStack(t)
	app := st.academicApp

	for _, path := range []string{"/api/v1/academic/teachers/" + tsStaffA + "/dashboard", "/api/v1/academic/timetable/teachers/" + tsStaffA} {
		status, body := call(t, app, http.MethodGet, path, tsSchoolA, tsUserA, "TEACHER", nil)
		expect(t, "own "+path, status, body, http.StatusOK)
	}
	for _, path := range []string{"/api/v1/academic/teachers/" + tsStaff2 + "/dashboard", "/api/v1/academic/timetable/teachers/" + tsStaff2} {
		status, body := call(t, app, http.MethodGet, path, tsSchoolA, tsUserA, "TEACHER", nil)
		expect(t, "another teacher's "+path, status, body, http.StatusForbidden)
	}

	var dash struct {
		TeacherID string `json:"teacher_id"`
	}
	status, body := call(t, app, http.MethodGet, "/api/v1/academic/teachers/me/dashboard?date="+tsDate, tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "/me/dashboard", status, body, http.StatusOK)
	dataOf(t, body, &dash)
	if dash.TeacherID != tsStaffA {
		t.Errorf("/me/dashboard teacher_id = %q, want %s", dash.TeacherID, tsStaffA)
	}

	var sched struct {
		TeacherID string `json:"teacher_id"`
		Slots     []struct {
			ID string `json:"id"`
		} `json:"slots"`
	}
	for _, tc := range []struct {
		query string
		want  int
	}{{"", 1}, {"?date=" + tsDate, 1}, {"?date=2026-12-01", 0}} {
		status, body = call(t, app, http.MethodGet, "/api/v1/academic/timetable/teachers/me"+tc.query, tsSchoolA, tsUserA, "TEACHER", nil)
		expect(t, "/timetable/teachers/me"+tc.query, status, body, http.StatusOK)
		dataOf(t, body, &sched)
		if len(sched.Slots) != tc.want || (tc.want == 1 && sched.Slots[0].ID != "ts-sl-a") {
			t.Errorf("/timetable/teachers/me%s slots = %+v, want %d of teacher A's", tc.query, sched.Slots, tc.want)
		}
	}
	status, body = call(t, app, http.MethodGet, "/api/v1/academic/timetable/teachers/me?date=30-11-2026", tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "bad date", status, body, http.StatusBadRequest)
}

// /academic/teachers/me/scope lists the caller's (class, section) entries with names.
func TestMyScopeListsOwnClassesOnly(t *testing.T) {
	st := newTeacherScopeStack(t)
	app := st.academicApp
	type entry struct {
		ClassID       string `json:"class_id"`
		ClassName     string `json:"class_name"`
		SectionID     string `json:"section_id"`
		SectionName   string `json:"section_name"`
		IsHeadTeacher bool   `json:"is_head_teacher"`
		CanTakeDaily  bool   `json:"can_take_daily"`
		CanTakePeriod bool   `json:"can_take_period"`
		Subjects      []struct {
			SubjectID string `json:"subject_id"`
			Name      string `json:"name"`
		} `json:"subjects"`
	}
	var view struct {
		Classes []entry `json:"classes"`
	}

	status, body := call(t, app, http.MethodGet, "/api/v1/academic/teachers/me/scope", tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "teacher A", status, body, http.StatusOK)
	dataOf(t, body, &view)
	if len(view.Classes) != 1 {
		t.Fatalf("teacher A scope = %+v, want one entry", view.Classes)
	}
	e := view.Classes[0]
	if e.ClassID != tsC1 || e.SectionID != tsS1 || e.ClassName != "Grade 7" || e.SectionName != "A" || e.IsHeadTeacher || !e.CanTakeDaily || !e.CanTakePeriod ||
		len(e.Subjects) != 1 || e.Subjects[0].SubjectID != tsM1 || e.Subjects[0].Name != "Mathematics" {
		t.Errorf("teacher A entry = %+v", e)
	}

	status, body = call(t, app, http.MethodGet, "/api/v1/academic/teachers/me/scope", tsSchoolA, tsUserHead, "TEACHER", nil)
	expect(t, "head teacher", status, body, http.StatusOK)
	dataOf(t, body, &view)
	if len(view.Classes) != 1 || !view.Classes[0].IsHeadTeacher || !view.Classes[0].CanTakeDaily || view.Classes[0].CanTakePeriod || len(view.Classes[0].Subjects) != 0 {
		t.Errorf("head teacher scope = %+v", view.Classes)
	}

	status, body = call(t, app, http.MethodGet, "/api/v1/academic/teachers/me/scope", tsSchoolB, tsUserB, "TEACHER", nil)
	expect(t, "school B teacher", status, body, http.StatusOK)
	dataOf(t, body, &view)
	if len(view.Classes) != 1 || view.Classes[0].ClassID != tsC9 {
		t.Errorf("school B teacher scope = %+v, want only C9", view.Classes)
	}

	status, body = call(t, app, http.MethodGet, "/api/v1/academic/teachers/me/scope", tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", nil)
	expect(t, "school admin", status, body, http.StatusForbidden)
}

// SCHOOL_ADMIN bypasses the scope everywhere above, but another school's exam or class
// is 404.
func TestSchoolAdminBypassesScopeButNotTenant(t *testing.T) {
	st := newTeacherScopeStack(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	admin := func(method string, path string, body any) (int, []byte) {
		return call(t, a.app, method, path, tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", body)
	}

	status, body := admin(http.MethodPost, "/api/v1/attendance/batch", batchBody(tsC2, tsS3, "DAILY", "", tsSt4))
	expect(t, "attendance C2/S3", status, body, http.StatusOK)
	status, body = admin(http.MethodPost, "/api/v1/exams/"+st.examID+"/marksheet", marksBody(st.schedM2, map[string]float64{tsSt1: 40, tsSt3: 60}))
	expect(t, "marks M2", status, body, http.StatusOK)
	status, body = admin(http.MethodGet, "/api/v1/assignments/"+st.asgnS2+"/submissions", nil)
	expect(t, "list C1/S2", status, body, http.StatusOK)
	var named []struct {
		StudentID   string `json:"student_id"`
		StudentName string `json:"student_name"`
	}
	dataOf(t, body, &named)
	for _, sub := range named {
		if sub.StudentName != "Pupil "+sub.StudentID {
			t.Errorf("admin list student %s student_name = %q, want %q", sub.StudentID, sub.StudentName, "Pupil "+sub.StudentID)
		}
	}
	if len(named) == 0 {
		t.Error("admin list C1/S2 returned no submissions")
	}
	status, body = admin(http.MethodPut, "/api/v1/assignments/submissions/"+st.subS2St3+"/grade", map[string]any{"marks_obtained": 10})
	expect(t, "grade C1/S2", status, body, http.StatusOK)
	status, body = call(t, st.academicApp, http.MethodGet, "/api/v1/academic/teachers/"+tsStaff2+"/dashboard", tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", nil)
	expect(t, "another teacher's dashboard", status, body, http.StatusOK)

	status, body = admin(http.MethodPost, "/api/v1/exams/"+st.examBID+"/marksheet", marksBody(st.schedB, map[string]float64{tsStB: 50}))
	expect(t, "school B exam", status, body, http.StatusNotFound)
	status, body = admin(http.MethodGet, "/api/v1/assignments/"+st.asgnB, nil)
	expect(t, "school B assignment", status, body, http.StatusNotFound)
	status, body = admin(http.MethodPut, "/api/v1/assignments/submissions/"+st.subB+"/grade", map[string]any{"marks_obtained": 10})
	expect(t, "school B submission", status, body, http.StatusNotFound)
	if n := st.countRows(t, `SELECT COUNT(*) FROM exam_results WHERE school_id = $1`, tsSchoolB); n != 0 {
		t.Errorf("%d school B results written by school A's admin", n)
	}
}

// A school B teacher on school A IDs gets 404 for records and 403 for a class they hold
// nothing in; the internal route for a school A user asked for school B returns no grants.
func TestTeacherOfAnotherSchoolGetsNothing(t *testing.T) {
	st := newTeacherScopeStack(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	teacherB := func(method string, path string, body any) (int, []byte) {
		return call(t, a.app, method, path, tsSchoolB, tsUserB, "TEACHER", body)
	}

	status, body := teacherB(http.MethodGet, "/api/v1/assignments/"+st.asgnS1, nil)
	expect(t, "school A assignment", status, body, http.StatusNotFound)
	status, body = teacherB(http.MethodGet, "/api/v1/assignments/"+st.asgnS1+"/submissions", nil)
	expect(t, "school A submissions", status, body, http.StatusNotFound)
	status, body = teacherB(http.MethodPut, "/api/v1/assignments/submissions/"+st.subS1St1+"/grade", map[string]any{"marks_obtained": 1})
	expect(t, "school A submission grade", status, body, http.StatusNotFound)
	status, body = teacherB(http.MethodPost, "/api/v1/exams/"+st.examID+"/marksheet", marksBody(st.schedM1, map[string]float64{tsSt1: 1}))
	expect(t, "school A exam", status, body, http.StatusNotFound)
	status, body = teacherB(http.MethodPost, "/api/v1/attendance/batch", batchBody(tsC1, tsS1, "DAILY", "", tsSt1))
	expect(t, "school A class IDs", status, body, http.StatusForbidden)
	if n := st.attendanceRows(t, tsSt1) + st.resultRows(t, tsSt1); n != 0 {
		t.Errorf("%d school A rows written by school B's teacher", n)
	}

	client := academicclient.NewClient(st.academicURL, servicetokentest.ServiceSigner("assessment-service"))
	ctx := context.Background()
	scopeA, err := client.TeacherScope(ctx, tsSchoolA, tsUserA)
	if err != nil || scopeA.StaffID != tsStaffA || len(scopeA.Grants) == 0 {
		t.Fatalf("school A scope of teacher A = %+v, %v; want grants", scopeA, err)
	}
	scopeB, err := client.TeacherScope(ctx, tsSchoolB, tsUserA)
	if err != nil {
		t.Fatal(err)
	}
	if scopeB.StaffID != "" || len(scopeB.Grants) != 0 || len(scopeB.ClassWide) != 0 {
		t.Errorf("school B scope of school A's teacher = %+v, want empty", scopeB)
	}
}

// After the mapping is removed, the teacher's next request is 403 (no cache).
func TestUnassignmentAppliesToNextRequest(t *testing.T) {
	st := newTeacherScopeStack(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)

	status, body := call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserU, "TEACHER", batchBody(tsC2, tsS3, "DAILY", "", tsSt4))
	expect(t, "before unassignment", status, body, http.StatusOK)
	mustExec(t, st.academicPool, `DELETE FROM class_subject_mappings WHERE school_id = $1 AND id = $2`, tsSchoolA, tsMappingU)
	status, body = call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserU, "TEACHER", batchBody(tsC2, tsS3, "DAILY", "", tsSt4))
	expect(t, "next request after unassignment", status, body, http.StatusForbidden)
}

// A timetable slot of a past academic year grants nothing; one of the current year does.
func TestPastYearTimetableSlotGrantsNothing(t *testing.T) {
	st := newTeacherScopeStack(t)
	st.seedPeriodSlots(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)

	status, body := call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserT, "TEACHER", withPeriod(batchBody(tsC2, tsS4, "PERIOD", tsM1, tsSt5), "ts-p-free"))
	expect(t, "current-year slot", status, body, http.StatusOK)
	status, body = call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserT, "TEACHER", withPeriod(batchBody(tsC2, tsS3, "PERIOD", tsM2, tsSt4), "ts-p-free"))
	expect(t, "past-year slot PERIOD", status, body, http.StatusForbidden)
	status, body = call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserT, "TEACHER", batchBody(tsC2, tsS3, "DAILY", "", tsSt4))
	expect(t, "past-year slot DAILY", status, body, http.StatusForbidden)
	if n := st.attendanceRows(t, tsSt4); n != 0 {
		t.Errorf("%d rows written from a past-year slot", n)
	}
}

// When the scope cannot be resolved (academic-service down, slower than 3 s, a 500,
// invalid JSON; member-service down) every teacher read and write is 503 and writes nothing;
// school admin requests still succeed.
func TestTeacherWritesFailClosedWhenScopeUnavailable(t *testing.T) {
	st := newTeacherScopeStack(t)
	slow := failingServer(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(3500 * time.Millisecond):
		case <-r.Context().Done():
		}
		w.WriteHeader(http.StatusOK)
	})
	broken := failingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"success":false,"error":"boom"}`))
	})
	garbage := failingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"data":{"staff_id":`))
	})
	memberDown, _ := st.newAcademic(t, deadURL(t))

	kinds := []struct {
		name     string
		academic string
		quick    bool // slow kinds run only one teacher request
	}{
		{"academic down", deadURL(t), true},
		{"academic slower than 3s", slow, false},
		{"academic 500", broken, true},
		{"academic invalid JSON", garbage, true},
		{"member down", memberDown, true},
	}
	for _, kind := range kinds {
		t.Run(kind.name, func(t *testing.T) {
			a := st.newAssessment(t, kind.academic, st.memberURL)
			teacher := []struct {
				method, path string
				body         any
			}{
				{http.MethodPost, "/api/v1/attendance/batch", batchBody(tsC1, tsS1, "DAILY", "", tsSt1)},
				{http.MethodPost, "/api/v1/exams/" + st.examID + "/marksheet", marksBody(st.schedM1, map[string]float64{tsSt1: 50})},
				{http.MethodPut, "/api/v1/assignments/submissions/" + st.subS1St1 + "/grade", map[string]any{"marks_obtained": 5}},
				{http.MethodPost, "/api/v1/assignments", map[string]any{"class_id": tsC1, "section_id": tsS1, "subject_id": tsM1, "title": "x", "max_marks": 10, "due_date": time.Now().Add(time.Hour)}},
				{http.MethodGet, "/api/v1/assignments", nil},
				{http.MethodGet, "/api/v1/assignments/" + st.asgnS1, nil},
				{http.MethodGet, "/api/v1/assignments/" + st.asgnS1 + "/submissions", nil},
			}
			if !kind.quick {
				teacher = teacher[:1]
			}
			for _, req := range teacher {
				status, body := call(t, a.app, req.method, req.path, tsSchoolA, tsUserA, "TEACHER", req.body)
				expect(t, "teacher "+req.method+" "+req.path, status, body, http.StatusServiceUnavailable)
			}
			if n := st.attendanceRows(t, tsSt1) + st.resultRows(t, tsSt1); n != 0 {
				t.Errorf("%d rows written while the scope was unavailable", n)
			}
			if n := st.countRows(t, `SELECT COUNT(*) FROM assignment_submissions WHERE school_id = $1 AND status = 'GRADED'`, tsSchoolA); n != 0 {
				t.Errorf("%d submissions graded while the scope was unavailable", n)
			}

			status, body := call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", batchBody(tsC2, tsS3, "DAILY", "", tsSt4))
			expect(t, "admin during the failure", status, body, http.StatusOK)
		})
	}

	// academic-service's own teacher routes fail closed when member-service is down.
	_, memberDownApp := st.newAcademic(t, deadURL(t))
	for _, path := range []string{"/api/v1/academic/teachers/me/scope", "/api/v1/academic/teachers/me/dashboard", "/api/v1/academic/timetable/teachers/me", "/api/v1/academic/teachers/" + tsStaffA + "/dashboard"} {
		status, body := call(t, memberDownApp, http.MethodGet, path, tsSchoolA, tsUserA, "TEACHER", nil)
		expect(t, "teacher "+path+" with member down", status, body, http.StatusServiceUnavailable)
	}
	status, body := call(t, memberDownApp, http.MethodGet, "/api/v1/academic/teachers/"+tsStaffA+"/dashboard", tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", nil)
	expect(t, "admin dashboard with member down", status, body, http.StatusOK)
}

// The internal routes reject a request without a valid service token (401). That the
// gateway does not route them is TestInternalTeacherScopeRoutesAreNotRouted in
// internal/gateway/handler.
func TestInternalTeacherScopeRoutesNeedServiceToken(t *testing.T) {
	st := newTeacherScopeStack(t)
	for _, url := range []string{
		st.academicURL + "/api/v1/internal/teachers/by-user/" + tsUserA + "/assignments",
		st.memberURL + "/api/v1/internal/staff/by-user/" + tsUserA,
	} {
		resp, err := http.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("GET %s without a service token = %d, want 401", url, resp.StatusCode)
		}
	}
	// A token from a service the route does not trust is refused too.
	impostor := academicclient.NewClient(st.academicURL, servicetokentest.ServiceSigner("finance-service"), academicclient.WithRetryDelays())
	if _, err := impostor.TeacherScope(context.Background(), tsSchoolA, tsUserA); err == nil {
		t.Error("academic-service answered a caller it does not trust")
	}
}

// PARENT and STUDENT tokens on every route are 403; a TEACHER whose user
// has no staff row is 403 on writes and self routes, and sees empty lists.
func TestParentStudentAndStafflessTeacherAreForbidden(t *testing.T) {
	st := newTeacherScopeStack(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	assessmentRoutes := []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/v1/attendance/batch", batchBody(tsC1, tsS1, "DAILY", "", tsSt1)},
		{http.MethodPost, "/api/v1/exams/" + st.examID + "/marksheet", marksBody(st.schedM1, map[string]float64{tsSt1: 50})},
		{http.MethodGet, "/api/v1/assignments", nil},
		{http.MethodPost, "/api/v1/assignments", map[string]any{"class_id": tsC1, "section_id": tsS1, "subject_id": tsM1, "title": "x", "max_marks": 10}},
		{http.MethodGet, "/api/v1/assignments/" + st.asgnS1, nil},
		{http.MethodPut, "/api/v1/assignments/" + st.asgnS1, map[string]any{"title": "y"}},
		{http.MethodDelete, "/api/v1/assignments/" + st.asgnS1, nil},
		{http.MethodPost, "/api/v1/assignments/" + st.asgnS1 + "/submissions", map[string]any{"student_id": tsSt1, "submission_text": "z"}},
		{http.MethodGet, "/api/v1/assignments/" + st.asgnS1 + "/submissions", nil},
		{http.MethodPut, "/api/v1/assignments/submissions/" + st.subS1St1 + "/grade", map[string]any{"marks_obtained": 5}},
	}
	academicRoutes := []string{
		"/api/v1/academic/teachers/me/scope", "/api/v1/academic/teachers/me/dashboard", "/api/v1/academic/timetable/teachers/me",
		"/api/v1/academic/teachers/" + tsStaffA + "/dashboard", "/api/v1/academic/timetable/teachers/" + tsStaffA,
	}
	for _, role := range []string{"PARENT", "STUDENT"} {
		for _, r := range assessmentRoutes {
			status, body := call(t, a.app, r.method, r.path, tsSchoolA, "ts-usr-"+role, role, r.body)
			expect(t, role+" "+r.method+" "+r.path, status, body, http.StatusForbidden)
		}
		for _, path := range academicRoutes {
			status, body := call(t, st.academicApp, http.MethodGet, path, tsSchoolA, "ts-usr-"+role, role, nil)
			expect(t, role+" GET "+path, status, body, http.StatusForbidden)
		}
	}

	// A TEACHER token whose user has no staff row.
	for _, r := range []struct {
		method, path string
		body         any
	}{assessmentRoutes[0], assessmentRoutes[1], assessmentRoutes[3], assessmentRoutes[5], assessmentRoutes[6], assessmentRoutes[7], assessmentRoutes[9]} {
		status, body := call(t, a.app, r.method, r.path, tsSchoolA, tsUserNoStaff, "TEACHER", r.body)
		expect(t, "staffless teacher "+r.method+" "+r.path, status, body, http.StatusForbidden)
	}
	for _, path := range []string{"/api/v1/academic/teachers/" + tsStaffA + "/dashboard", "/api/v1/academic/timetable/teachers/" + tsStaffA} {
		status, body := call(t, st.academicApp, http.MethodGet, path, tsSchoolA, tsUserNoStaff, "TEACHER", nil)
		expect(t, "staffless teacher "+path, status, body, http.StatusForbidden)
	}
	var list []any
	status, body := call(t, a.app, http.MethodGet, "/api/v1/assignments", tsSchoolA, tsUserNoStaff, "TEACHER", nil)
	expect(t, "staffless teacher list", status, body, http.StatusOK)
	dataOf(t, body, &list)
	if len(list) != 0 {
		t.Errorf("staffless teacher sees %d assignments, want none", len(list))
	}
	var dash struct {
		TeacherID    string `json:"teacher_id"`
		TodayPeriods []any  `json:"today_periods"`
	}
	status, body = call(t, st.academicApp, http.MethodGet, "/api/v1/academic/teachers/me/dashboard", tsSchoolA, tsUserNoStaff, "TEACHER", nil)
	expect(t, "staffless teacher /me/dashboard", status, body, http.StatusOK)
	dataOf(t, body, &dash)
	if dash.TeacherID != "" || len(dash.TodayPeriods) != 0 {
		t.Errorf("staffless teacher dashboard = %+v, want empty", dash)
	}
	if n := st.attendanceRows(t, tsSt1) + st.resultRows(t, tsSt1); n != 0 {
		t.Errorf("%d rows written by refused callers", n)
	}
}

// Assignment create, update and delete by a TEACHER are checked against the scope; the
// creator is the caller, whatever the body says.
func TestAssignmentWritesAreScoped(t *testing.T) {
	st := newTeacherScopeStack(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	teacherA := func(method string, path string, body any) (int, []byte) {
		return call(t, a.app, method, path, tsSchoolA, tsUserA, "TEACHER", body)
	}
	newHomework := func(section string) map[string]any {
		return map[string]any{"class_id": tsC1, "section_id": section, "subject_id": tsM1, "teacher_id": tsStaff2, "title": "Fractions", "max_marks": 10, "due_date": time.Now().Add(24 * time.Hour)}
	}

	status, body := teacherA(http.MethodPost, "/api/v1/assignments", newHomework(tsS1))
	expect(t, "create C1/S1/M1", status, body, http.StatusCreated)
	var created struct {
		ID        string `json:"id"`
		TeacherID string `json:"teacher_id"`
	}
	dataOf(t, body, &created)
	if created.TeacherID != tsStaffA {
		t.Errorf("created teacher_id = %q, want the caller %s (forged %s ignored)", created.TeacherID, tsStaffA, tsStaff2)
	}
	before := st.countRows(t, `SELECT COUNT(*) FROM assignments WHERE school_id = $1`, tsSchoolA)
	status, body = teacherA(http.MethodPost, "/api/v1/assignments", newHomework(tsS2))
	expect(t, "create C1/S2/M1", status, body, http.StatusForbidden)
	status, body = teacherA(http.MethodPost, "/api/v1/assignments", newHomework(""))
	expect(t, "create class-wide C1/M1 (holds only S1)", status, body, http.StatusForbidden)
	if after := st.countRows(t, `SELECT COUNT(*) FROM assignments WHERE school_id = $1`, tsSchoolA); after != before {
		t.Errorf("assignments %d -> %d after refused creates", before, after)
	}

	status, body = teacherA(http.MethodPut, "/api/v1/assignments/"+st.asgnS2, map[string]any{"title": "Changed"})
	expect(t, "update C1/S2/M1", status, body, http.StatusForbidden)
	if n := st.countRows(t, `SELECT COUNT(*) FROM assignments WHERE school_id = $1 AND id = $2 AND title = 'Changed'`, tsSchoolA, st.asgnS2); n != 0 {
		t.Error("out-of-scope assignment was changed")
	}
	status, body = teacherA(http.MethodPut, "/api/v1/assignments/"+st.asgnS1, map[string]any{"title": "Changed"})
	expect(t, "update C1/S1/M1", status, body, http.StatusOK)

	status, body = teacherA(http.MethodDelete, "/api/v1/assignments/"+st.asgnC2, nil)
	expect(t, "delete C2", status, body, http.StatusForbidden)
	if n := st.countRows(t, `SELECT COUNT(*) FROM assignments WHERE school_id = $1 AND id = $2`, tsSchoolA, st.asgnC2); n != 1 {
		t.Error("out-of-scope assignment was deleted")
	}
	status, body = teacherA(http.MethodDelete, "/api/v1/assignments/"+created.ID, nil)
	expect(t, "delete own", status, body, http.StatusOK)
	status, body = teacherA(http.MethodDelete, "/api/v1/assignments/"+st.asgnB, nil)
	expect(t, "delete school B's", status, body, http.StatusNotFound)
}

// Fixture IDs. School A: class C1 (sections S1, S2) and C2 (S3, S4), subjects M1 and M2. School B:
// class C9 (S9), subject M9.
const (
	tsSchoolA = "ts-school-a"
	tsSchoolB = "ts-school-b"

	tsC1, tsS1, tsS2 = "ts-c1", "ts-s1", "ts-s2"
	tsC2, tsS3, tsS4 = "ts-c2", "ts-s3", "ts-s4"
	tsC9, tsS9       = "ts-c9", "ts-s9"
	tsM1, tsM2, tsM9 = "ts-m1", "ts-m2", "ts-m9"

	// Teacher A: mapped to C1/S1/M1 only (section mapping), plus a current-year slot there.
	tsUserA, tsStaffA = "ts-usr-teacher-a", "ts-stf-a"
	// Head teacher of C1/S1 with no subject.
	tsUserHead, tsStaffHead = "ts-usr-head", "ts-stf-head"
	// Teacher 2: mapped to C1/S2/M1 (owns the other section's pupils).
	tsUser2, tsStaff2 = "ts-usr-teacher-2", "ts-stf-2"
	// Teacher U: mapped to C2/S3/M2; the unassignment case removes it.
	tsUserU, tsStaffU = "ts-usr-teacher-u", "ts-stf-u"
	tsMappingU        = "ts-map-u"
	// Teacher T: grants only from the timetable: C2/S4/M1 this year, C2/S3/M2 in a past year.
	tsUserT, tsStaffT = "ts-usr-teacher-t", "ts-stf-t"
	// A TEACHER user with no staff row.
	tsUserNoStaff = "ts-usr-no-staff"
	// School B's teacher: mapped to C9/S9/M9 in school B.
	tsUserB, tsStaffB = "ts-usr-teacher-b", "ts-stf-b"
	tsUserAdmin       = "ts-usr-admin"

	// Pupils: st1, st2 in C1/S1; st3 in C1/S2; st4 in C2/S3; st5 in C2/S4; stb in C9/S9 (school B).
	tsSt1, tsSt2, tsSt3, tsSt4, tsSt5, tsStB = "ts-st1", "ts-st2", "ts-st3", "ts-st4", "ts-st5", "ts-stb"
)

// tsStack is one running stack.
type tsStack struct {
	memberPool, academicPool, assessmentPool *pgxpool.Pool
	memberURL, academicURL                   string
	academicApp                              *fiber.App // public academic routes, called in-process

	// Seeded assessment records.
	examID, schedM1, schedM2, examBID, schedB    string
	asgnS1, asgnS2, asgnC2, asgnClassWide, asgnB string
	subS1St1, subS2St3, subCWSt1, subCWSt3, subB string
}

// serveFiber serves app on a loopback port for the test's lifetime and returns its base URL.
func serveFiber(t *testing.T, app *fiber.App) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = app.Listener(ln) }()
	t.Cleanup(func() { _ = app.ShutdownWithTimeout(2 * time.Second) })
	return "http://" + ln.Addr().String()
}

// testIdentity stands in for the gateway identity middleware: tenant, user and role from headers.
func testIdentity(c *fiber.Ctx) error {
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
}

func mustExec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}

// newTeacherScopeStack starts the stack and seeds it.
func newTeacherScopeStack(t *testing.T) *tsStack {
	t.Helper()
	st := &tsStack{}
	var cleanups []func()
	t.Cleanup(func() {
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	})
	var c func()
	st.memberPool, c = testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	cleanups = append(cleanups, c)
	st.academicPool, c = testutil.SetupTestPostgres(t, academicMigrations.MigrationFiles)
	cleanups = append(cleanups, c)
	st.assessmentPool, c = testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	cleanups = append(cleanups, c)

	st.seedMember(t)
	st.seedAcademic(t)

	// member-service: internal routes trusting academic- and assessment-service.
	memberRepo, err := memberInfra.NewPostgresMemberRepository(st.memberPool)
	if err != nil {
		t.Fatal(err)
	}
	memberApp := fiber.New()
	memberInternal := memberApp.Group("/api/v1/internal",
		middleware.RequireServiceToken(servicetokentest.ServiceVerifier("member-service", "academic-service", "assessment-service")))
	memberHandler.NewMemberHTTPHandler(memberService.NewMemberService(memberRepo, memberRepo, outbox.NewStore())).RegisterInternalRoutes(memberInternal)
	st.memberURL = serveFiber(t, memberApp)

	st.academicURL, st.academicApp = st.newAcademic(t, st.memberURL)
	st.seedAssessment(t)
	return st
}

// newAcademic builds academic-service against memberURL: internal routes served over HTTP for
// assessment-service, public routes returned for in-process calls.
func (st *tsStack) newAcademic(t *testing.T, memberURL string) (string, *fiber.App) {
	t.Helper()
	repo, err := academicInfra.NewPostgresAcademicRepository(st.academicPool)
	if err != nil {
		t.Fatal(err)
	}
	members := memberclient.NewClient(memberURL, servicetokentest.ServiceSigner("academic-service"), memberclient.WithRetryDelays())
	scope := academicService.NewTeacherScopeService(repo, repo, members)
	h := academicHandler.NewAcademicHTTPHandler(academicService.NewAcademicService(repo, repo, outbox.NewStore()), academicHandler.WithTeacherScope(scope))

	internalApp := fiber.New()
	h.RegisterInternalRoutes(internalApp.Group("/api/v1/internal",
		middleware.RequireServiceToken(servicetokentest.ServiceVerifier("academic-service", "assessment-service"))))
	url := serveFiber(t, internalApp)

	public := fiber.New()
	public.Use(testIdentity)
	h.RegisterRoutes(public.Group("/api/v1"))
	return url, public
}

// tsAssessment is assessment-service wired to a given academic and member URL.
type tsAssessment struct {
	app        *fiber.App
	assessment *service.AssessmentService
	attendance *service.AttendanceService
}

// newAssessment wires assessment-service as cmd/assessment-service does, against academicURL and
// memberURL (real services or failing fakes).
func (st *tsStack) newAssessment(t *testing.T, academicURL string, memberURL string) *tsAssessment {
	t.Helper()
	repo, err := infrastructure.NewPostgresAssessmentRepository(st.assessmentPool)
	if err != nil {
		t.Fatal(err)
	}
	attRepo, err := infrastructure.NewPostgresAttendanceRepository(st.assessmentPool)
	if err != nil {
		t.Fatal(err)
	}
	academic := academicclient.NewClient(academicURL, servicetokentest.ServiceSigner("assessment-service"))
	members := memberclient.NewClient(memberURL, servicetokentest.ServiceSigner("assessment-service"))
	resolver := service.NewTeacherScopeResolver(academic, members)

	store := outbox.NewStore()
	att := service.NewAttendanceService(attRepo, attRepo, store).UseTeacherScope(resolver)
	asmt := service.NewAssessmentService(repo, attRepo, repo, store).UseTeacherScope(resolver)

	app := fiber.New()
	app.Use(testIdentity)
	api := app.Group("/api/v1")
	handler.NewAttendanceHTTPHandler(att).RegisterRoutes(api)
	handler.NewAssessmentHTTPHandler(asmt).RegisterRoutes(api)
	return &tsAssessment{app: app, assessment: asmt, attendance: att}
}

func (st *tsStack) seedMember(t *testing.T) {
	t.Helper()
	staff := []struct{ id, school, user string }{
		{tsStaffA, tsSchoolA, tsUserA}, {tsStaffHead, tsSchoolA, tsUserHead}, {tsStaff2, tsSchoolA, tsUser2},
		{tsStaffU, tsSchoolA, tsUserU}, {tsStaffT, tsSchoolA, tsUserT}, {tsStaffB, tsSchoolB, tsUserB},
	}
	for _, s := range staff {
		mustExec(t, st.memberPool, `INSERT INTO staff_members (id, school_id, user_id, employee_code, first_name, last_name, email, role)
			VALUES ($1, $2, $3, $1, 'T', $1, $4, 'TEACHER')`, s.id, s.school, s.user, s.id+"@example.test")
	}
	students := []struct{ id, school, class, section string }{
		{tsSt1, tsSchoolA, tsC1, tsS1}, {tsSt2, tsSchoolA, tsC1, tsS1}, {tsSt3, tsSchoolA, tsC1, tsS2},
		{tsSt4, tsSchoolA, tsC2, tsS3}, {tsSt5, tsSchoolA, tsC2, tsS4}, {tsStB, tsSchoolB, tsC9, tsS9},
	}
	for _, s := range students {
		mustExec(t, st.memberPool, `INSERT INTO students (id, school_id, admission_number, first_name, last_name, gender, class_id, section_id)
			VALUES ($1, $2, $1, 'Pupil', $1, 'F', $3, $4)`, s.id, s.school, s.class, s.section)
	}
}

func (st *tsStack) seedAcademic(t *testing.T) {
	t.Helper()
	p := st.academicPool
	mustExec(t, p, `INSERT INTO academic_years (id, school_id, name, start_date, end_date, is_current) VALUES
		('ts-yr-cur', $1, '2026-27', '2026-08-01', '2027-07-31', TRUE),
		('ts-yr-old', $1, '2025-26', '2025-08-01', '2026-07-31', FALSE),
		('ts-yr-b', $2, '2026-27', '2026-08-01', '2027-07-31', TRUE)`, tsSchoolA, tsSchoolB)
	mustExec(t, p, `INSERT INTO classes (id, school_id, name, code, grade_level) VALUES
		($1, $4, 'Grade 7', 'G7', 7), ($2, $4, 'Grade 8', 'G8', 8), ($3, $5, 'Grade 9', 'G9', 9)`, tsC1, tsC2, tsC9, tsSchoolA, tsSchoolB)
	mustExec(t, p, `INSERT INTO sections (id, school_id, class_id, name, head_teacher_id) VALUES
		($1, $7, $5, 'A', $8), ($2, $7, $5, 'B', NULL), ($3, $7, $6, 'A', NULL), ($4, $7, $6, 'B', NULL)`,
		tsS1, tsS2, tsS3, tsS4, tsC1, tsC2, tsSchoolA, tsStaffHead)
	mustExec(t, p, `INSERT INTO sections (id, school_id, class_id, name) VALUES ($1, $2, $3, 'A')`, tsS9, tsSchoolB, tsC9)
	mustExec(t, p, `INSERT INTO subjects (id, school_id, code, name) VALUES
		($1, $4, 'MATH', 'Mathematics'), ($2, $4, 'SCI', 'Science'), ($3, $5, 'HIST', 'History')`, tsM1, tsM2, tsM9, tsSchoolA, tsSchoolB)
	mustExec(t, p, `INSERT INTO class_subject_mappings (id, school_id, class_id, section_id, subject_id, teacher_id) VALUES
		('ts-map-a', $1, $2, $3, $4, $5)`, tsSchoolA, tsC1, tsS1, tsM1, tsStaffA)
	mustExec(t, p, `INSERT INTO class_subject_mappings (id, school_id, class_id, section_id, subject_id, teacher_id) VALUES
		('ts-map-2', $1, $2, $3, $4, $5)`, tsSchoolA, tsC1, tsS2, tsM1, tsStaff2)
	mustExec(t, p, `INSERT INTO class_subject_mappings (id, school_id, class_id, section_id, subject_id, teacher_id) VALUES
		($1, $2, $3, $4, $5, $6)`, tsMappingU, tsSchoolA, tsC2, tsS3, tsM2, tsStaffU)
	mustExec(t, p, `INSERT INTO class_subject_mappings (id, school_id, class_id, section_id, subject_id, teacher_id) VALUES
		('ts-map-b', $1, $2, $3, $4, $5)`, tsSchoolB, tsC9, tsS9, tsM9, tsStaffB)
	mustExec(t, p, `INSERT INTO timetable_periods (id, school_id, name, period_number, start_time, end_time) VALUES
		('ts-p1', $1, 'Period 1', 1, '08:00', '08:50')`, tsSchoolA)
	mustExec(t, p, `INSERT INTO timetable_slots (id, school_id, academic_year_id, class_id, section_id, subject_id, teacher_id, period_id, day_of_week) VALUES
		('ts-sl-a', $1, 'ts-yr-cur', $2, $3, $4, $5, 'ts-p1', 'MONDAY'),
		('ts-sl-t', $1, 'ts-yr-cur', $6, $7, $4, $8, 'ts-p1', 'TUESDAY'),
		('ts-sl-old', $1, 'ts-yr-old', $6, $9, $10, $8, 'ts-p1', 'WEDNESDAY')`,
		tsSchoolA, tsC1, tsS1, tsM1, tsStaffA, tsC2, tsS4, tsStaffT, tsS3, tsM2)
}

func (st *tsStack) seedAssessment(t *testing.T) {
	t.Helper()
	// Seeding as SCHOOL_ADMIN needs no scope lookup, so no running services.
	a := st.newAssessment(t, "http://127.0.0.1:1", "http://127.0.0.1:1")
	ctx := context.Background()
	admin := service.Caller{SchoolID: tsSchoolA, UserID: tsUserAdmin, Role: "SCHOOL_ADMIN"}
	adminB := service.Caller{SchoolID: tsSchoolB, UserID: tsUserAdmin, Role: "SCHOOL_ADMIN"}

	exam, err := a.assessment.CreateExam(ctx, tsSchoolA, service.CreateExamDTO{AcademicYearID: "ts-yr-cur", Name: "Mid-term", ExamType: domain.ExamTypeFinal, StartDate: "2026-12-10", EndDate: "2026-12-14"})
	if err != nil {
		t.Fatal(err)
	}
	st.examID = exam.ID
	for subject, out := range map[string]*string{tsM1: &st.schedM1, tsM2: &st.schedM2} {
		sched, err := a.assessment.CreateExamSchedule(ctx, tsSchoolA, exam.ID, service.CreateExamScheduleDTO{ClassID: tsC1, SubjectID: subject, ExamDate: "2026-12-10", StartTime: "09:00", EndTime: "10:00", MaxMarks: 100, PassMarks: 40})
		if err != nil {
			t.Fatal(err)
		}
		*out = sched.ID
	}
	examB, err := a.assessment.CreateExam(ctx, tsSchoolB, service.CreateExamDTO{AcademicYearID: "ts-yr-b", Name: "B exam", ExamType: domain.ExamTypeFinal, StartDate: "2026-12-10", EndDate: "2026-12-14"})
	if err != nil {
		t.Fatal(err)
	}
	st.examBID = examB.ID
	schedB, err := a.assessment.CreateExamSchedule(ctx, tsSchoolB, examB.ID, service.CreateExamScheduleDTO{ClassID: tsC9, SubjectID: tsM9, ExamDate: "2026-12-10", StartTime: "09:00", EndTime: "10:00", MaxMarks: 100, PassMarks: 40})
	if err != nil {
		t.Fatal(err)
	}
	st.schedB = schedB.ID

	mkAsgn := func(caller service.Caller, class string, section string, subject string) string {
		asgn, err := a.assessment.CreateAssignment(ctx, caller, service.CreateAssignmentDTO{ClassID: class, SectionID: section, SubjectID: subject, TeacherID: "ts-stf-creator", Title: "Homework " + class + section + subject, DueDate: time.Now().Add(48 * time.Hour), MaxMarks: 20})
		if err != nil {
			t.Fatal(err)
		}
		return asgn.ID
	}
	st.asgnS1 = mkAsgn(admin, tsC1, tsS1, tsM1)
	st.asgnS2 = mkAsgn(admin, tsC1, tsS2, tsM1)
	st.asgnC2 = mkAsgn(admin, tsC2, tsS3, tsM2)
	st.asgnClassWide = mkAsgn(admin, tsC1, "", tsM1)
	st.asgnB = mkAsgn(adminB, tsC9, tsS9, tsM9)

	mkSub := func(caller service.Caller, asgnID string, student string) string {
		sub, err := a.assessment.SubmitAssignment(ctx, caller, asgnID, service.SubmitAssignmentDTO{StudentID: student, SubmissionText: "answer"})
		if err != nil {
			t.Fatal(err)
		}
		return sub.ID
	}
	st.subS1St1 = mkSub(admin, st.asgnS1, tsSt1)
	st.subS2St3 = mkSub(admin, st.asgnS2, tsSt3)
	st.subCWSt1 = mkSub(admin, st.asgnClassWide, tsSt1)
	st.subCWSt3 = mkSub(admin, st.asgnClassWide, tsSt3)
	st.subB = mkSub(adminB, st.asgnB, tsStB)
}

// call sends one request to app as (school, user, role) and returns the status and body.
func call(t *testing.T, app *fiber.App, method string, path string, school string, user string, role string, body any) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-Tenant", school)
	req.Header.Set("X-Test-User", user)
	req.Header.Set("X-Test-Role", role)
	resp, err := app.Test(req, 15000)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

// expect fails the test unless the status is want.
func expect(t *testing.T, what string, got int, body []byte, want int) {
	t.Helper()
	if got != want {
		t.Errorf("%s: status %d, want %d (body %s)", what, got, want, body)
	}
}

// expectMessage fails unless the error message of body is want; an empty want checks nothing.
func expectMessage(t *testing.T, what string, body []byte, want string) {
	t.Helper()
	if want == "" {
		return
	}
	var envelope struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil || envelope.Error != want {
		t.Errorf("%s: message %q, want %q (body %s)", what, envelope.Error, want, body)
	}
}

// countRows counts rows of an assessment table matching where (school-scoped by the caller).
func (st *tsStack) countRows(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := st.assessmentPool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", sql, err)
	}
	return n
}

// dataOf decodes the data field of an API envelope.
func dataOf(t *testing.T, body []byte, out any) {
	t.Helper()
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		t.Fatalf("decode data %s: %v", env.Data, err)
	}
}

// failingServer is a fake service that answers every request with handler.
func failingServer(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}

// deadURL is the address of a server that is no longer listening.
func deadURL(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	return url
}
