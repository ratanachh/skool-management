package assessment_test

// Every case of the ADR-004 security test list (docs/arch/adr/004-teacher-scope.md, "Security test
// list") is an integration test below, named by its behaviour; the comment above each test gives
// its case number ("ADR-004 security case N"). Case 7 (publish) belongs to INC2-03. The stack is in teacher_scope_stack_test.go.

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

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

// ADR-004 security case 1: a teacher mapped to C1/S1/M1 records C1/S1 attendance; the stored recorder is their own
// staff ID even when the body names another teacher (AC4, AC5).
func TestAttendanceInScopeRecordsCallerAsTaker(t *testing.T) {
	st := newTeacherScopeStack(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)

	status, body := call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserA, "TEACHER", batchBody(tsC1, tsS1, "DAILY", "", tsSt1, tsSt2))
	expect(t, "DAILY C1/S1", status, body, http.StatusOK)
	status, body = call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserA, "TEACHER", batchBody(tsC1, tsS1, "PERIOD", tsM1, tsSt1))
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

// ADR-004 security case 2: the same teacher on another section of their class: 403 and nothing written. Naming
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

// ADR-004 security case 3: another class is 403; PERIOD with a subject the teacher does not teach in their own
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

// ADR-004 security case 4: a head teacher with no subject in the section: DAILY 200, PERIOD for any subject 403,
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

// ADR-004 security case 5: marks for M1 for pupils of S1 succeed; one row for a pupil of S2 (the mapping is
// section-only) rejects the whole request and writes no row of it (AC6).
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

// ADR-004 security case 6: marks for a schedule of a subject the teacher does not teach: 403.
func TestMarksheetForUntaughtSubjectIsForbidden(t *testing.T) {
	st := newTeacherScopeStack(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)

	status, body := call(t, a.app, http.MethodPost, "/api/v1/exams/"+st.examID+"/marksheet", tsSchoolA, tsUserA, "TEACHER", marksBody(st.schedM2, map[string]float64{tsSt1: 50}))
	expect(t, "schedule of M2", status, body, http.StatusForbidden)
	if n := st.resultRows(t, tsSt1); n != 0 {
		t.Errorf("%d results written, want none", n)
	}
}

// ADR-004 security case 8: homework of C1/S1/M1 lists and grades; C1/S2/M1 and C2 are out of scope (single-record
// read 404, write 403, AC7). A class-wide assignment shows only the teacher's sections' pupils.
// The grader is the caller, whatever the body says (AC13).
func TestTeacherHomeworkListAndGradeAreScoped(t *testing.T) {
	st := newTeacherScopeStack(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	grade := map[string]any{"marks_obtained": 15, "feedback": "ok", "graded_by": tsStaff2}

	var subs []struct {
		ID        string `json:"id"`
		StudentID string `json:"student_id"`
	}
	status, body := call(t, a.app, http.MethodGet, "/api/v1/assignments/"+st.asgnS1+"/submissions", tsSchoolA, tsUserA, "TEACHER", nil)
	expect(t, "list C1/S1/M1", status, body, http.StatusOK)
	dataOf(t, body, &subs)
	if len(subs) != 1 || subs[0].StudentID != tsSt1 {
		t.Errorf("C1/S1/M1 submissions = %+v, want st1's only", subs)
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

// ADR-004 security case 9: dashboard and timetable: own staff ID 200, another teacher's 403, /me the caller's
// own data (AC8, AC12).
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

// AC12: /academic/teachers/me/scope lists the caller's (class, section) entries with names.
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

// ADR-004 security case 10: SCHOOL_ADMIN bypasses the scope everywhere above, but another school's exam or class
// is 404 (AC9).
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

// ADR-004 security case 11: a school B teacher on school A IDs gets 404 for records and 403 for a class they hold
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

// ADR-004 security case 12: after the mapping is removed, the teacher's next request is 403 (no cache, AC10).
func TestUnassignmentAppliesToNextRequest(t *testing.T) {
	st := newTeacherScopeStack(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)

	status, body := call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserU, "TEACHER", batchBody(tsC2, tsS3, "DAILY", "", tsSt4))
	expect(t, "before unassignment", status, body, http.StatusOK)
	mustExec(t, st.academicPool, `DELETE FROM class_subject_mappings WHERE school_id = $1 AND id = $2`, tsSchoolA, tsMappingU)
	status, body = call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserU, "TEACHER", batchBody(tsC2, tsS3, "DAILY", "", tsSt4))
	expect(t, "next request after unassignment", status, body, http.StatusForbidden)
}

// ADR-004 security case 13: a timetable slot of a past academic year grants nothing; one of the current year does.
func TestPastYearTimetableSlotGrantsNothing(t *testing.T) {
	st := newTeacherScopeStack(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)

	status, body := call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserT, "TEACHER", batchBody(tsC2, tsS4, "PERIOD", tsM1, tsSt5))
	expect(t, "current-year slot", status, body, http.StatusOK)
	status, body = call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserT, "TEACHER", batchBody(tsC2, tsS3, "PERIOD", tsM2, tsSt4))
	expect(t, "past-year slot PERIOD", status, body, http.StatusForbidden)
	status, body = call(t, a.app, http.MethodPost, "/api/v1/attendance/batch", tsSchoolA, tsUserT, "TEACHER", batchBody(tsC2, tsS3, "DAILY", "", tsSt4))
	expect(t, "past-year slot DAILY", status, body, http.StatusForbidden)
	if n := st.attendanceRows(t, tsSt4); n != 0 {
		t.Errorf("%d rows written from a past-year slot", n)
	}
}

// ADR-004 security case 14: when the scope cannot be resolved (academic-service down, slower than 3 s, a 500,
// invalid JSON; member-service down) every teacher read and write is 503 and writes nothing;
// school admin requests still succeed (AC10).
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

// ADR-004 security case 15: the internal routes reject a request without a valid service token (401). That the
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

// ADR-004 security case 16: PARENT and STUDENT tokens on every route of this story are 403; a TEACHER whose user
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

// AC13: assignment create, update and delete by a TEACHER are checked against the scope; the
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
