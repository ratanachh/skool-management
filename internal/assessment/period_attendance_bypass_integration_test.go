package assessment_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

const slotMonday = "2026-11-30"

// grantTeacher2InSection1 gives teacher 2 subject M2 in C1/S1, so both teachers have a grant there.
func (st *tsStack) grantTeacher2InSection1(t *testing.T) {
	t.Helper()
	mustExec(t, st.academicPool, `INSERT INTO class_subject_mappings (id, school_id, class_id, section_id, subject_id, teacher_id)
		VALUES ('ts-map-2-s1', $1, $2, $3, $4, $5)`, tsSchoolA, tsC1, tsS1, tsM2, tsStaff2)
}

// No spelling of the request lets a teacher write into another teacher's slot.
func TestPeriodAttendanceRefusesRequestsThatAvoidTheSlotCheck(t *testing.T) {
	st := newTeacherScopeStack(t)
	st.seedPeriodSlots(t)
	st.grantTeacher2InSection1(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	st.seedPeriodRecord(t, tsSt1, "ts-p2")

	tests := []struct {
		name   string
		change map[string]any
		want   int
	}{
		{"lower-case mode", map[string]any{"attendance_mode": "period"}, http.StatusForbidden},
		{"mixed-case mode", map[string]any{"attendance_mode": "Daily"}, http.StatusForbidden},
		{"mode with a space", map[string]any{"attendance_mode": "PERIOD "}, http.StatusBadRequest},
		{"no mode defaults to DAILY", map[string]any{"attendance_mode": ""}, http.StatusBadRequest},
		{"DAILY with the period", map[string]any{"attendance_mode": "DAILY"}, http.StatusBadRequest},
		{"no subject", map[string]any{"subject_id": ""}, http.StatusBadRequest},
		{"the slot's subject, which the caller does not teach", map[string]any{"subject_id": tsM2}, http.StatusForbidden},
		{"upper-case period", map[string]any{"period_id": "TS-P2"}, http.StatusNotFound},
		{"period with a trailing space", map[string]any{"period_id": "ts-p2 "}, http.StatusNotFound},
		{"blank period", map[string]any{"period_id": " "}, http.StatusNotFound},
		{"period carrying a query", map[string]any{"period_id": "ts-p1&date=2026-12-01"}, http.StatusNotFound},
		{"SQL in the period", map[string]any{"period_id": "ts-p2' OR '1'='1"}, http.StatusNotFound},
		{"very long period", map[string]any{"period_id": strings.Repeat("p", 5000)}, http.StatusServiceUnavailable},
		{"NUL in the period", map[string]any{"period_id": "ts-p2\x00"}, http.StatusServiceUnavailable},
		{"section of another class", map[string]any{"section_id": tsS3}, http.StatusForbidden},
		{"another section of the class", map[string]any{"section_id": tsS2}, http.StatusForbidden},
		{"no section", map[string]any{"section_id": ""}, http.StatusBadRequest},
		{"section with a space", map[string]any{"section_id": tsS1 + " "}, http.StatusForbidden},
		{"another class", map[string]any{"class_id": tsC2}, http.StatusForbidden},
		{"class in upper case", map[string]any{"class_id": strings.ToUpper(tsC1)}, http.StatusForbidden},
		{"date PostgreSQL would accept", map[string]any{"date": "20261130"}, http.StatusBadRequest},
		{"date with a time", map[string]any{"date": "2026-11-30T00:00:00Z"}, http.StatusBadRequest},
		{"date without padding", map[string]any{"date": "2026-11-030"}, http.StatusBadRequest},
		{"special date", map[string]any{"date": "today"}, http.StatusBadRequest},
		{"forged taker", map[string]any{"taken_by_teacher_id": tsStaff2, "teacher_id": tsStaff2}, http.StatusForbidden},
		{"forged school", map[string]any{"school_id": tsSchoolB}, http.StatusForbidden},
		{"forged role", map[string]any{"role": "SCHOOL_ADMIN", "user_id": tsUserAdmin}, http.StatusForbidden},
		{"duplicated key in another case", map[string]any{"PERIOD_ID": "ts-p2", "Period_Id": "ts-p2"}, http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := periodBody(slotMonday, "ts-p2", tsSt1, tsSt2)
			for k, v := range tt.change {
				body[k] = v
			}
			status, out := call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", body)
			expect(t, tt.name, status, out, tt.want)
			st.expectTeacher2Record(t, tsSt1, "ts-p2")
			if n := st.countRows(t, `SELECT COUNT(*) FROM attendance_records`); n != 1 {
				t.Errorf("%d rows, want only teacher 2's", n)
			}
			if n := st.countRows(t, `SELECT COUNT(*) FROM outbox_events WHERE event_type LIKE '%attendance%'`); n != 0 {
				t.Errorf("%d attendance events, want none", n)
			}
		})
	}
}

// A forged taker, teacher or school in an allowed request is ignored.
func TestPeriodAttendanceIgnoresIdentityInTheBody(t *testing.T) {
	st := newTeacherScopeStack(t)
	st.seedPeriodSlots(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	body := periodBody(slotMonday, "ts-p1", tsSt1)
	body["taken_by_teacher_id"], body["teacher_id"], body["school_id"] = tsStaff2, tsStaff2, tsSchoolB
	status, out := call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", body)
	expect(t, "own slot", status, out, http.StatusOK)
	if n := st.countRows(t, `SELECT COUNT(*) FROM attendance_records WHERE school_id = $1 AND taken_by_teacher_id = $2`, tsSchoolA, tsStaffA); n != 1 {
		t.Errorf("%d rows of the caller in the caller's school, want 1", n)
	}
}

// The same period may not be taken with a pupil of another section in the batch.
func TestPeriodAttendanceOfOwnSlotRefusesPupilsOfOtherSections(t *testing.T) {
	st := newTeacherScopeStack(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	status, out := call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", periodBody(slotMonday, "ts-p1", tsSt1, tsSt3))
	expect(t, "pupil of another section", status, out, http.StatusBadRequest)
	if n := st.countRows(t, `SELECT COUNT(*) FROM attendance_records`); n != 0 {
		t.Errorf("%d rows, want none", n)
	}
}

// A batch is refused whole wherever another teacher's record stands in it, and the caller's own
// records in that batch keep their values.
func TestRefusedPeriodBatchChangesNoRecord(t *testing.T) {
	st := newTeacherScopeStack(t)
	st.seedPeriodSlots(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	for _, order := range [][]string{{tsSt1, tsSt2}, {tsSt2, tsSt1}} {
		mustExec(t, st.assessmentPool, `DELETE FROM attendance_records`)
		mustExec(t, st.assessmentPool, `DELETE FROM outbox_events`)
		status, out := call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", withStatus(periodBody(slotMonday, "ts-p-free", tsSt1), "LATE"))
		expect(t, "own record", status, out, http.StatusOK)
		st.seedPeriodRecord(t, tsSt2, "ts-p-free")
		status, out = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", withStatus(periodBody(slotMonday, "ts-p-free", order...), "ABSENT"))
		expect(t, fmt.Sprint("mixed batch ", order), status, out, http.StatusForbidden)
		st.expectTeacher2Record(t, tsSt2, "ts-p-free")
		if n := st.countRows(t, `SELECT COUNT(*) FROM attendance_records WHERE student_id = $1 AND status = 'LATE' AND taken_by_teacher_id = $2`, tsSt1, tsStaffA); n != 1 {
			t.Errorf("order %v: the caller's own record was changed by a refused batch", order)
		}
		if n := st.countRows(t, `SELECT COUNT(*) FROM outbox_events WHERE event_type LIKE '%attendance%'`); n != 1 {
			t.Errorf("order %v: %d attendance events, want only the first save's", order, n)
		}
	}
}

// withStatus sets every record of the body to status.
func withStatus(body map[string]any, status string) map[string]any {
	records, _ := body["records"].([]map[string]any)
	for _, r := range records {
		r["status"] = status
	}
	return body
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

// Two teachers saving one free period at the same moment: exactly one wins every pupil, and the
// other changes nothing (real PostgreSQL row locks). Opposite pupil orders may deadlock, which
// PostgreSQL resolves by failing one of them; that is a refusal too.
func TestConcurrentPeriodSavesNeverMixTakers(t *testing.T) {
	st := newTeacherScopeStack(t)
	st.seedPeriodSlots(t)
	st.grantTeacher2InSection1(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	dto := func(subject string, students ...string) service.RecordBatchAttendanceDTO {
		d := service.RecordBatchAttendanceDTO{ClassID: tsC1, SectionID: tsS1, Date: slotMonday, AttendanceMode: "PERIOD", PeriodID: "ts-p-free", SubjectID: subject}
		for _, id := range students {
			d.Records = append(d.Records, service.BatchStudentStatusDTO{StudentID: id, Status: "ABSENT"})
		}
		return d
	}
	callers := []service.Caller{{SchoolID: tsSchoolA, UserID: tsUserA, Role: rbac.RoleTeacher}, {SchoolID: tsSchoolA, UserID: tsUser2, Role: rbac.RoleTeacher}}
	orders := [][2][]string{{{tsSt1, tsSt2}, {tsSt1, tsSt2}}, {{tsSt1, tsSt2}, {tsSt2, tsSt1}}}
	for round := range 30 {
		mustExec(t, st.assessmentPool, `DELETE FROM attendance_records`)
		order := orders[round%2]
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		dtos := []service.RecordBatchAttendanceDTO{dto(tsM1, order[0]...), dto(tsM2, order[1]...)}
		errs := make([]error, 2)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, errs[i] = a.attendance.RecordBatchAttendance(ctx, callers[i], dtos[i])
			}()
		}
		close(start)
		wg.Wait()
		cancel()
		if (errs[0] == nil) == (errs[1] == nil) {
			t.Fatalf("round %d: errors (%v, %v), want exactly one save to succeed", round, errs[0], errs[1])
		}
		taker := tsStaffA
		if errs[0] != nil {
			taker = tsStaff2
		}
		if n := st.countRows(t, `SELECT COUNT(*) FROM attendance_records WHERE taken_by_teacher_id = $1`, taker); n != 2 {
			t.Fatalf("round %d: the winner holds %d records, want both", round, n)
		}
	}
}

// The slot's teacher and another teacher save at once: only the slot's teacher ever writes.
func TestConcurrentSavesOfAnotherTeachersSlotLeaveOnlyTheSlotTeachersRecord(t *testing.T) {
	st := newTeacherScopeStack(t)
	st.seedPeriodSlots(t)
	st.grantTeacher2InSection1(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	for round := range 10 {
		mustExec(t, st.assessmentPool, `DELETE FROM attendance_records`)
		var wg sync.WaitGroup
		save := func(user string, subject string) {
			defer wg.Done()
			d := service.RecordBatchAttendanceDTO{ClassID: tsC1, SectionID: tsS1, Date: slotMonday, AttendanceMode: "PERIOD", PeriodID: "ts-p2", SubjectID: subject,
				Records: []service.BatchStudentStatusDTO{{StudentID: tsSt1, Status: "ABSENT"}}}
			_, err := a.attendance.RecordBatchAttendance(context.Background(), service.Caller{SchoolID: tsSchoolA, UserID: user, Role: rbac.RoleTeacher}, d)
			if (err == nil) != (user == tsUser2) {
				t.Errorf("round %d: %s got %v", round, user, err)
			}
		}
		wg.Add(2)
		go save(tsUserA, tsM1)
		go save(tsUser2, tsM2)
		wg.Wait()
		if n := st.countRows(t, `SELECT COUNT(*) FROM attendance_records WHERE taken_by_teacher_id = $1`, tsStaff2); n != 1 {
			t.Errorf("round %d: %d rows of the slot's teacher, want 1", round, n)
		}
	}
}

// Only academic-service's answer about this school's slot counts: 503 for anything unusable.
func TestPeriodAttendanceFailsClosedOnUnusableSlotAnswers(t *testing.T) {
	st := newTeacherScopeStack(t)
	for name, answer := range map[string]struct {
		status int
		body   string
		want   int
	}{
		"empty body":               {200, ``, 503},
		"HTML":                     {200, `<html></html>`, 503},
		"no data":                  {200, `{"success":true}`, 503},
		"null data":                {200, `{"success":true,"data":null}`, 503},
		"null slots":               {200, `{"success":true,"data":{"period_exists":true,"slots":null}}`, 503},
		"slots of the wrong type":  {200, `{"success":true,"data":{"period_exists":true,"slots":{}}}`, 503},
		"exists of the wrong type": {200, `{"success":true,"data":{"period_exists":"true","slots":[]}}`, 503},
		"null slot":                {200, `{"success":true,"data":{"period_exists":true,"slots":[null]}}`, 403},
		"numeric teacher":          {200, `{"success":true,"data":{"period_exists":true,"slots":[{"teacher_id":1}]}}`, 503},
		"201":                      {201, `{"success":true,"data":{"period_exists":true,"slots":[]}}`, 503},
		"204":                      {204, ``, 503},
		"302":                      {302, ``, 503},
		"400":                      {400, `{"success":false}`, 503},
		"401":                      {401, `{"success":false}`, 503},
		"429":                      {429, ``, 503},
		"502":                      {502, ``, 503},
		"503":                      {503, ``, 503},
	} {
		t.Run(name, func(t *testing.T) {
			academic := st.academicWithSlotAnswer(t, func(w http.ResponseWriter) {
				w.WriteHeader(answer.status)
				_, _ = w.Write([]byte(answer.body))
			})
			a := st.newAssessment(t, academic, st.memberURL)
			status, out := call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", periodBody(slotMonday, "ts-p1", tsSt1))
			expect(t, name, status, out, answer.want)
			if n := st.countRows(t, `SELECT COUNT(*) FROM attendance_records`); n != 0 {
				t.Errorf("%d rows written, want none", n)
			}
		})
	}
	t.Run("hanging", func(t *testing.T) {
		academic := st.academicWithSlotAnswer(t, func(http.ResponseWriter) { time.Sleep(5 * time.Second) })
		a := st.newAssessment(t, academic, st.memberURL)
		status, out := call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", periodBody(slotMonday, "ts-p1", tsSt1))
		expect(t, "hanging", status, out, http.StatusServiceUnavailable)
		if n := st.countRows(t, `SELECT COUNT(*) FROM attendance_records`); n != 0 {
			t.Errorf("%d rows written, want none", n)
		}
	})
}

// The slot lookup answers only for the school in the service token, through the real client.
func TestPeriodSlotLookupIsTenantScoped(t *testing.T) {
	st := newTeacherScopeStack(t)
	st.seedPeriodSlots(t)
	client := academicclient.NewClient(st.academicURL, servicetokentest.ServiceSigner("assessment-service"))
	// A row of school B that names school A's year, class, section and period must not count for A.
	mustExec(t, st.academicPool, `INSERT INTO timetable_slots (id, school_id, academic_year_id, class_id, section_id, subject_id, teacher_id, period_id, day_of_week)
		VALUES ('ts-x-foreign', $1, 'ts-yr-cur', $2, $3, $4, $5, 'ts-p-free', 'MONDAY')`, tsSchoolB, tsC1, tsS1, tsM1, tsStaffB)
	for _, tt := range []struct {
		school, period string
		exists         bool
		slots          int
	}{
		{tsSchoolA, "ts-p2", true, 1}, {tsSchoolB, "ts-p2", false, 0}, {tsSchoolA, "ts-p-b", false, 0},
		{tsSchoolB, "ts-p-b", true, 0}, {tsSchoolA, "ts-p-free", true, 0},
	} {
		got, err := client.PeriodSlots(context.Background(), tt.school, tt.period, tsC1, tsS1, slotMonday)
		if err != nil || got.PeriodExists != tt.exists || len(got.Slots) != tt.slots {
			t.Errorf("%s asking for %s: %+v, %v", tt.school, tt.period, got, err)
		}
	}

	// Neither a header nor a query parameter replaces the school of the token.
	token, err := servicetokentest.ServiceSigner("assessment-service").Sign("academic-service", tsSchoolB)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodGet, st.academicURL+"/api/v1/internal/timetable/period-slots?period_id=ts-p2&class_id="+tsC1+"&section_id="+tsS1+"&date="+slotMonday+"&school_id="+tsSchoolA, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Service-Token", token)
	req.Header.Set("X-Tenant-ID", tsSchoolA)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d (%s), want 200", resp.StatusCode, raw)
	}
	var answer academicclient.PeriodSlots
	dataOf(t, raw, &answer)
	if answer.PeriodExists || len(answer.Slots) != 0 {
		t.Errorf("school B's token read school A's period: %+v", answer)
	}
}
