package assessment_test

import (
	"net/http"
	"testing"
)

// TestRemovedTeacherLosesMarksAndGradingOnNextRequest: there is no scope cache, so once a
// teacher's mapping and timetable slot are removed, the very next marksheet, grade and assignment
// write is 403 and nothing is written (INC2-01 AC10, ADR-004 security case 12, for the paths other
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
