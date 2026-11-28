package assessment_test

import (
	"net/http"
	"testing"
)

// TestTeacherRequestsFailClosedWhenPupilDirectoryUnavailable covers the second lookup of the
// scope check: assessment-service asks member-service for the pupils' sections. When that call
// fails (down, 500, invalid JSON), every teacher request that needs it answers 503 and writes
// nothing, and an admin request still succeeds (INC2-01 AC10, decision 006 C-3).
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
// nothing (INC2-01 AC10, AC13).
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
