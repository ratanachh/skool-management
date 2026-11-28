package assessment_test

import (
	"context"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
)

const periodBatchPath = "/api/v1/attendance/batch"

// seedPeriodSlots adds the periods and slots of the period-attendance cases (2026-11-30 is a Monday).
func (st *tsStack) seedPeriodSlots(t *testing.T) {
	t.Helper()
	p := st.academicPool
	for _, id := range []string{"ts-p2", "ts-p-free", "ts-p-old", "ts-p-none", "ts-p-wide", "ts-p-all", "ts-p-term1", "ts-p-sec2"} {
		mustExec(t, p, `INSERT INTO timetable_periods (id, school_id, name, period_number, start_time, end_time) VALUES ($1, $2, $1, 2, '09:00', '09:50')`, id, tsSchoolA)
	}
	mustExec(t, p, `INSERT INTO timetable_periods (id, school_id, name, period_number, start_time, end_time) VALUES ('ts-p-b', $1, 'B', 1, '08:00', '08:50')`, tsSchoolB)
	mustExec(t, p, `INSERT INTO academic_terms (id, school_id, academic_year_id, name, start_date, end_date) VALUES ('ts-term1', $1, 'ts-yr-cur', 'T1', '2026-08-01', '2026-10-31')`, tsSchoolA)
	slots := []struct{ year, section, subject, teacher, period, day, term string }{
		{"ts-yr-cur", tsS1, tsM2, tsStaff2, "ts-p2", "MONDAY", ""},
		{"ts-yr-old", tsS1, tsM1, tsStaffA, "ts-p2", "MONDAY", ""}, // past year: not the caller's slot
		{"ts-yr-old", tsS1, tsM2, tsStaff2, "ts-p-old", "MONDAY", ""},
		{"ts-yr-cur", tsS1, tsM2, "", "ts-p-none", "MONDAY", ""},
		{"ts-yr-cur", "", tsM2, tsStaff2, "ts-p-wide", "MONDAY", ""},
		{"ts-yr-cur", tsS1, tsM2, tsStaff2, "ts-p-all", "ALL", ""},
		{"ts-yr-cur", tsS1, tsM2, tsStaff2, "ts-p-term1", "MONDAY", "ts-term1"},
		{"ts-yr-cur", tsS2, tsM1, tsStaff2, "ts-p-sec2", "MONDAY", ""},
	}
	for _, s := range slots {
		mustExec(t, p, `INSERT INTO timetable_slots (id, school_id, academic_year_id, academic_term_id, class_id, section_id, subject_id, teacher_id, period_id, day_of_week)
			VALUES ($1, $2, $3, NULLIF($4, ''), $5, NULLIF($6, ''), $7, NULLIF($8, ''), $9, $10)`,
			"ts-x-"+s.year+s.period, tsSchoolA, s.year, s.term, tsC1, s.section, s.subject, s.teacher, s.period, s.day)
	}
}

func periodBody(date string, period string, students ...string) map[string]any {
	body := batchBody(tsC1, tsS1, "PERIOD", tsM1, students...)
	body["date"], body["period_id"] = date, period
	return body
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

// A teacher of M1 in C1/S1 cannot overwrite teacher 2's period record there (ADR-004 §2).
func TestPeriodAttendanceRejectsOtherTeachersSlot(t *testing.T) {
	st := newTeacherScopeStack(t)
	st.seedPeriodSlots(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	st.seedPeriodRecord(t, tsSt1, "ts-p2")

	status, body := call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", periodBody("2026-11-30", "ts-p2", tsSt1, tsSt2))
	expect(t, "another teacher's slot", status, body, http.StatusForbidden)
	st.expectTeacher2Record(t, tsSt1, "ts-p2")
	if n := st.attendanceRows(t, tsSt2); n != 0 {
		t.Errorf("%d rows for the other pupil, want none", n)
	}

	// The period is part of the key in DAILY mode too.
	daily := periodBody("2026-11-30", "ts-p2", tsSt1)
	daily["attendance_mode"] = "DAILY"
	status, body = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", daily)
	expect(t, "DAILY naming a period", status, body, http.StatusBadRequest)
	st.expectTeacher2Record(t, tsSt1, "ts-p2")

	status, body = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", periodBody("2026-11-30", "ts-p2", tsSt1))
	expect(t, "school admin correction", status, body, http.StatusOK)
}

func TestPeriodAttendanceFollowsTheSectionsTimetable(t *testing.T) {
	st := newTeacherScopeStack(t)
	st.seedPeriodSlots(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	const monday, tuesday = "2026-11-30", "2026-12-01"
	tests := []struct {
		name, date, period string
		want               int
	}{
		{"own slot", monday, "ts-p1", http.StatusOK},
		{"free period", monday, "ts-p-free", http.StatusOK},
		{"other teacher's slot is on another weekday", tuesday, "ts-p2", http.StatusOK},
		{"slot of a past year does not count", monday, "ts-p-old", http.StatusOK},
		{"own past-year slot beside another's current one", monday, "ts-p2", http.StatusForbidden},
		{"slot with no teacher", monday, "ts-p-none", http.StatusForbidden},
		{"other teacher's class-wide slot", monday, "ts-p-wide", http.StatusForbidden},
		{"other teacher's every-day slot", tuesday, "ts-p-all", http.StatusForbidden},
		{"other teacher's slot inside its term", "2026-10-05", "ts-p-term1", http.StatusForbidden},
		{"other teacher's slot after its term", monday, "ts-p-term1", http.StatusOK},
		{"slot of another section of the class", monday, "ts-p-sec2", http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mustExec(t, st.assessmentPool, `DELETE FROM attendance_records`)
			status, body := call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", periodBody(tt.date, tt.period, tsSt1))
			expect(t, tt.name, status, body, tt.want)
			want := 0
			if tt.want == http.StatusOK {
				want = 1
			}
			if n := st.countRows(t, `SELECT COUNT(*) FROM attendance_records WHERE school_id = $1 AND taken_by_teacher_id = $2`, tsSchoolA, tsStaffA); n != want {
				t.Errorf("%d rows taken by the caller, want %d", n, want)
			}
		})
	}
}

// An unknown period and another school's period answer the same, so neither reveals which exists.
func TestPeriodAttendanceHidesOtherSchoolsPeriods(t *testing.T) {
	st := newTeacherScopeStack(t)
	st.seedPeriodSlots(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)

	unknownStatus, unknown := call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", periodBody("2026-11-30", "ts-p-unknown", tsSt1))
	expect(t, "unknown period", unknownStatus, unknown, http.StatusNotFound)
	otherStatus, other := call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", periodBody("2026-11-30", "ts-p-b", tsSt1))
	expect(t, "other school's period", otherStatus, other, http.StatusNotFound)
	if string(unknown) != string(other) {
		t.Errorf("bodies differ: %s and %s", unknown, other)
	}
	if n := st.attendanceRows(t, tsSt1); n != 0 {
		t.Errorf("%d rows written, want none", n)
	}
}

// Where the slot check allows the period (free, or handed over), a record another teacher took is
// still theirs; the whole batch is refused. A teacher may rewrite their own.
func TestPeriodAttendanceKeepsTheTakerOfAnotherTeachersRecord(t *testing.T) {
	st := newTeacherScopeStack(t)
	st.seedPeriodSlots(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	st.seedPeriodRecord(t, tsSt2, "ts-p-free")

	status, body := call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", periodBody("2026-11-30", "ts-p-free", tsSt1, tsSt2))
	expect(t, "batch with another teacher's record", status, body, http.StatusForbidden)
	st.expectTeacher2Record(t, tsSt2, "ts-p-free")
	if n := st.attendanceRows(t, tsSt1); n != 0 {
		t.Errorf("%d rows for the first pupil, want the whole batch rolled back", n)
	}
	if n := st.countRows(t, `SELECT COUNT(*) FROM outbox_events WHERE event_type LIKE '%attendance%'`); n != 0 {
		t.Errorf("%d attendance events queued for a refused batch, want none", n)
	}

	for range 2 {
		status, body = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", periodBody("2026-11-30", "ts-p1", tsSt1))
		expect(t, "own record, saved twice", status, body, http.StatusOK)
	}
	if n := st.attendanceRows(t, tsSt1); n != 1 {
		t.Errorf("%d rows after saving twice, want 1", n)
	}
}

// The scope lookup works and only the slot lookup fails: 503 and nothing written for a teacher.
func TestPeriodAttendanceFailsClosedWhenSlotLookupFails(t *testing.T) {
	st := newTeacherScopeStack(t)
	target, err := url.Parse(st.academicURL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	answers := map[string]struct {
		status int
		body   string
	}{
		"500":            {http.StatusInternalServerError, `{"success":false,"error":"boom"}`},
		"route missing":  {http.StatusNotFound, `Cannot GET`},
		"invalid JSON":   {http.StatusOK, `{"success":true,"data":{"period_exists":`},
		"no slot list":   {http.StatusOK, `{"success":true,"data":{"period_exists":true}}`},
		"failure answer": {http.StatusOK, `{"success":false,"error":"x"}`},
	}
	for name, answer := range answers {
		t.Run(name, func(t *testing.T) {
			academic := failingServer(t, func(w http.ResponseWriter, r *http.Request) {
				if !strings.Contains(r.URL.Path, "/timetable/period-slots") {
					proxy.ServeHTTP(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(answer.status)
				_, _ = w.Write([]byte(answer.body))
			})
			a := st.newAssessment(t, academic, st.memberURL)
			status, body := call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", periodBody("2026-11-30", "ts-p1", tsSt1))
			expect(t, name, status, body, http.StatusServiceUnavailable)
			if n := st.attendanceRows(t, tsSt1); n != 0 {
				t.Errorf("%d rows written, want none", n)
			}
		})
	}

	a := st.newAssessment(t, deadURL(t), st.memberURL)
	status, body := call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", periodBody("2026-11-30", "ts-p1", tsSt1))
	expect(t, "school admin needs no lookup", status, body, http.StatusOK)
}

func TestInternalPeriodSlotsRouteNeedsServiceToken(t *testing.T) {
	st := newTeacherScopeStack(t)
	resp, err := http.Get(st.academicURL + "/api/v1/internal/timetable/period-slots?period_id=ts-p1&class_id=" + tsC1 + "&date=2026-11-30")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status %d without a service token, want 401", resp.StatusCode)
	}
}
