package service_test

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

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/infrastructure"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	assessmentMigrations "github.com/ratanachh/skool-management/migrations/assessment"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestPostgresSchoolAttendanceSummary_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	repo, err := infrastructure.NewPostgresAttendanceRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresAttendanceRepository() failed: %v", err)
	}

	const schoolA, schoolB, day = "att-school-a", "att-school-b", "2026-10-31"
	record := func(id string, school string, student string, section string, date string, status domain.AttendanceStatus, mode domain.AttendanceMode, period string) *domain.AttendanceRecord {
		return &domain.AttendanceRecord{
			ID: id, SchoolID: school, StudentID: student, ClassID: "c1", SectionID: section, Date: date,
			Status: status, AttendanceMode: mode, PeriodID: period,
		}
	}
	if err := repo.UpsertBatchAttendance(ctx, []*domain.AttendanceRecord{
		record("r1", schoolA, "s1", "sa", day, domain.StatusPresent, domain.ModeDaily, ""),
		record("r2", schoolA, "s2", "sa", day, domain.StatusAbsent, domain.ModeDaily, ""),
		record("r3", schoolA, "s3", "sb", day, domain.StatusLate, domain.ModeDaily, ""),
		// Three periods for one student count once.
		record("r4", schoolA, "s4", "sb", day, domain.StatusPresent, domain.ModePeriod, "p1"),
		record("r5", schoolA, "s4", "sb", day, domain.StatusPresent, domain.ModePeriod, "p2"),
		record("r6", schoolA, "s4", "sb", day, domain.StatusAbsent, domain.ModePeriod, "p3"),
		record("r7", schoolA, "s1", "sa", "2026-10-30", domain.StatusAbsent, domain.ModeDaily, ""),
		record("r8", schoolB, "s9", "s9", day, domain.StatusAbsent, domain.ModeDaily, ""),
	}); err != nil {
		t.Fatalf("UpsertBatchAttendance failed: %v", err)
	}

	svc := newAttendanceServiceForTest(repo)
	summary, err := svc.GetSchoolAttendanceSummary(ctx, adminCaller(schoolA), day)
	if err != nil {
		t.Fatalf("GetSchoolAttendanceSummary failed: %v", err)
	}
	if len(summary.Sections) != 2 {
		t.Fatalf("sections = %d, want 2 (another school's or day's records must not appear)", len(summary.Sections))
	}
	if total := summary.Total; total.TotalStudents != 4 || total.PresentCount != 2 || total.AbsentCount != 1 || total.LateCount != 1 || total.AttendancePercentage != 75 {
		t.Errorf("unexpected total: %+v", total)
	}

	if blank, err := svc.GetSchoolAttendanceSummary(ctx, adminCaller(""), day); err != nil || len(blank.Sections) != 0 {
		t.Errorf("blank tenant saw %+v (err %v)", blank, err)
	}
}

const slotMonday = "2026-11-30"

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
		{"mixed-case mode", map[string]any{"attendance_mode": "Daily"}, http.StatusBadRequest},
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

const periodBatchPath = "/api/v1/attendance/batch"

func periodBody(date string, period string, students ...string) map[string]any {
	body := batchBody(tsC1, tsS1, "PERIOD", tsM1, students...)
	body["date"], body["period_id"] = date, period
	return body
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

// A period the timetable cannot decide is refused to a teacher with 503 and a message that says what
// to ask the admin, and nothing is written; it is never read as free (FU-I2-17, FU-I2-24). The school
// admin is unchanged.
func TestPeriodAttendanceRefusesAPeriodTheTimetableCannotDecide(t *testing.T) {
	st := newTeacherScopeStack(t)
	st.seedPeriodSlots(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	// The new year has no slots and no terms: its own dates bound it. Both dates are Mondays.
	const inNewYear, afterNewYear = "2027-08-02", "2028-08-07"
	type step struct {
		name, user, role, date, period string
		want                           int
		message                        string
	}
	run := func(t *testing.T, steps []step) {
		t.Helper()
		for _, s := range steps {
			mustExec(t, st.assessmentPool, `DELETE FROM attendance_records`)
			status, body := call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, s.user, s.role, periodBody(s.date, s.period, tsSt1))
			expect(t, s.name, status, body, s.want)
			expectMessage(t, s.name, body, s.message)
			want := 0
			if s.want == http.StatusOK {
				want = 1
			}
			if n := st.countRows(t, `SELECT COUNT(*) FROM attendance_records WHERE school_id = $1`, tsSchoolA); n != want {
				t.Errorf("%s: %d rows written, want %d", s.name, n, want)
			}
		}
	}

	t.Run("replacement current year without slots", func(t *testing.T) {
		mustExec(t, st.academicPool, `UPDATE academic_years SET is_current = FALSE WHERE school_id = $1`, tsSchoolA)
		mustExec(t, st.academicPool, `INSERT INTO academic_years (id, school_id, name, start_date, end_date, is_current)
			VALUES ('ts-yr-new', $1, '2027-28', '2027-08-01', '2028-07-31', TRUE)`, tsSchoolA)
		otherTermOrYear := domain.ErrPeriodSlotOtherTermOrYear.Error()
		run(t, []step{
			{"another teacher's slot of the replaced year", tsUserA, "TEACHER", inNewYear, "ts-p2", http.StatusServiceUnavailable, otherTermOrYear},
			{"own slot of the replaced year", tsUserA, "TEACHER", inNewYear, "ts-p1", http.StatusServiceUnavailable, otherTermOrYear},
			{"a period with no slot in any year stays free", tsUserA, "TEACHER", inNewYear, "ts-p-free", http.StatusOK, ""},
			{"a date outside the year that has no terms", tsUserA, "TEACHER", afterNewYear, "ts-p2", http.StatusServiceUnavailable, domain.ErrPeriodDateOutsideTerms.Error()},
			{"school admin unchanged", tsUserAdmin, "SCHOOL_ADMIN", inNewYear, "ts-p2", http.StatusOK, ""},
		})
	})

	t.Run("no current year", func(t *testing.T) {
		// School B keeps its current year; it does not count for school A.
		mustExec(t, st.academicPool, `UPDATE academic_years SET is_current = FALSE WHERE school_id = $1`, tsSchoolA)
		noYear := domain.ErrPeriodNoCurrentYear.Error()
		run(t, []step{
			{"another teacher's slot", tsUserA, "TEACHER", "2026-11-30", "ts-p2", http.StatusServiceUnavailable, noYear},
			{"own slot", tsUserA, "TEACHER", "2026-11-30", "ts-p1", http.StatusServiceUnavailable, noYear},
			{"a period with no slot anywhere", tsUserA, "TEACHER", "2026-11-30", "ts-p-free", http.StatusServiceUnavailable, noYear},
			{"school admin unchanged", tsUserAdmin, "SCHOOL_ADMIN", "2026-11-30", "ts-p2", http.StatusOK, ""},
		})
	})
}

func TestPeriodAttendanceFollowsTheSectionsTimetable(t *testing.T) {
	st := newTeacherScopeStack(t)
	st.seedPeriodSlots(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	// 2027-05-03 is a Monday of the current year after Term 2 and in no term.
	const monday, tuesday, outsideTerms = "2026-11-30", "2026-12-01", "2027-05-03"
	otherTermOrYear := domain.ErrPeriodSlotOtherTermOrYear.Error()
	tests := []struct {
		name, date, period string
		want               int
		message            string
	}{
		{"own slot", monday, "ts-p1", http.StatusOK, ""},
		{"free period", monday, "ts-p-free", http.StatusOK, ""},
		{"other teacher's slot is on another weekday", tuesday, "ts-p2", http.StatusOK, ""},
		// Changed by FU-I2-24: a past year's slot is a slot the timetable cannot place, not "free".
		{"only a past year's slot cannot be decided", monday, "ts-p-old", http.StatusServiceUnavailable, otherTermOrYear},
		{"own slot of a past year only cannot be decided", monday, "ts-p-own-old", http.StatusServiceUnavailable, otherTermOrYear},
		{"own past-year slot beside another's current one", monday, "ts-p2", http.StatusForbidden, ""},
		{"slot with no teacher", monday, "ts-p-none", http.StatusForbidden, ""},
		{"other teacher's class-wide slot", monday, "ts-p-wide", http.StatusForbidden, ""},
		{"other teacher's every-day slot", tuesday, "ts-p-all", http.StatusForbidden, ""},
		{"other teacher's slot inside its term", "2026-10-05", "ts-p-term1", http.StatusForbidden, ""},
		{"own slot inside its term", "2026-10-05", "ts-p-own-t1", http.StatusOK, ""},
		// Changed by FU-I2-24 (AC4, decision 009 section 3): a Term 2 date whose only slot is bound
		// to Term 1 is refused to every teacher, the slot's own included.
		{"other teacher's slot bound to another term cannot be decided", monday, "ts-p-term1", http.StatusServiceUnavailable, otherTermOrYear},
		{"own slot bound to another term cannot be decided", monday, "ts-p-own-t1", http.StatusServiceUnavailable, otherTermOrYear},
		{"date outside every term cannot be decided", outsideTerms, "ts-p2", http.StatusServiceUnavailable, domain.ErrPeriodDateOutsideTerms.Error()},
		{"own slot on a date outside every term cannot be decided", outsideTerms, "ts-p1", http.StatusServiceUnavailable, domain.ErrPeriodDateOutsideTerms.Error()},
		{"free period on a date outside every term", outsideTerms, "ts-p-free", http.StatusOK, ""},
		{"slot of another section of the class", monday, "ts-p-sec2", http.StatusOK, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mustExec(t, st.assessmentPool, `DELETE FROM attendance_records`)
			status, body := call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", periodBody(tt.date, tt.period, tsSt1))
			expect(t, tt.name, status, body, tt.want)
			expectMessage(t, tt.name, body, tt.message)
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

// TestAttendanceModeKeySeparation verifies that DAILY and PERIOD records (including period-less
// PERIOD rows) keep separate keys and never overwrite each other, and that DAILY with a period_id
// is refused for both TEACHER and SCHOOL_ADMIN.
func TestAttendanceModeKeySeparation(t *testing.T) {
	st := newTeacherScopeStack(t)
	st.seedPeriodSlots(t)
	st.grantTeacher2InSection1(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	ctx := context.Background()

	// 1. Teacher 2's stored PERIOD/M2 row without a period keeps taker, status, subject, and mode
	// after Teacher A's DAILY save.
	mustExec(t, st.assessmentPool, `INSERT INTO attendance_records
		(id, school_id, student_id, class_id, section_id, date, attendance_mode, period_id, subject_id, taken_by_teacher_id, status)
		VALUES ('pre-p-no-period', $1, $2, $3, $4, $5, 'PERIOD', NULL, $6, $7, 'LATE')`,
		tsSchoolA, tsSt1, tsC1, tsS1, slotMonday, tsM2, tsStaff2)

	dailyBody := func(students ...string) map[string]any {
		b := batchBody(tsC1, tsS1, "DAILY", "", students...)
		b["date"] = slotMonday
		return b
	}
	status, out := call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", dailyBody(tsSt1))
	expect(t, "teacher A DAILY save", status, out, http.StatusOK)

	var taker, recStatus, subject, mode string
	if err := st.assessmentPool.QueryRow(ctx, `SELECT taken_by_teacher_id, status, subject_id, attendance_mode FROM attendance_records WHERE id = 'pre-p-no-period'`).
		Scan(&taker, &recStatus, &subject, &mode); err != nil {
		t.Fatal(err)
	}
	if taker != tsStaff2 || recStatus != "LATE" || subject != tsM2 || mode != "PERIOD" {
		t.Errorf("period-less PERIOD row changed to (%s, %s, %s, %s), want (%s, LATE, %s, PERIOD)", taker, recStatus, subject, mode, tsStaff2, tsM2)
	}
	if n := st.countRows(t, `SELECT COUNT(*) FROM attendance_records WHERE student_id = $1`, tsSt1); n != 2 {
		t.Errorf("rows for %s = %d, want 2 (1 PERIOD + 1 DAILY)", tsSt1, n)
	}

	// 2. Saving DAILY twice leaves one DAILY row per pupil and never touches the PERIOD row.
	dailyPresent := withStatus(dailyBody(tsSt1), "PRESENT")
	status, out = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", dailyPresent)
	expect(t, "teacher A second DAILY save", status, out, http.StatusOK)
	if n := st.countRows(t, `SELECT COUNT(*) FROM attendance_records WHERE student_id = $1 AND attendance_mode = 'DAILY'`, tsSt1); n != 1 {
		t.Errorf("DAILY rows = %d, want 1", n)
	}

	// 3. ListAttendanceRecords with periodID="DAILY" returns only DAILY rows, not period-less PERIOD rows.
	listed, err := a.attendance.ListAttendanceRecords(ctx, adminCaller(tsSchoolA), tsC1, tsS1, slotMonday, "DAILY")
	if err != nil {
		t.Fatalf("ListAttendanceRecords(DAILY) failed: %v", err)
	}
	if len(listed) != 1 || listed[0].AttendanceMode != domain.ModeDaily || listed[0].Status != domain.StatusPresent {
		t.Errorf("ListAttendanceRecords(DAILY) = %+v, want 1 DAILY PRESENT row", listed)
	}

	// 4. PERIOD save without a period never changes the DAILY row: a TEACHER's is refused (400, the
	// slot check needs the period), a SCHOOL_ADMIN's is kept apart from the DAILY row.
	t2PeriodNoP := periodBody(slotMonday, "", tsSt2)
	t2PeriodNoP["subject_id"] = tsM2
	status, out = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUser2, "TEACHER", t2PeriodNoP)
	expect(t, "teacher 2 PERIOD without period", status, out, http.StatusBadRequest)
	// First record DAILY for tsSt2, then admin PERIOD without period for tsSt2.
	status, out = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", dailyBody(tsSt2))
	expect(t, "admin DAILY for tsSt2", status, out, http.StatusOK)
	status, out = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", periodBody(slotMonday, "", tsSt2))
	expect(t, "admin PERIOD without period for tsSt2", status, out, http.StatusOK)
	if n := st.countRows(t, `SELECT COUNT(*) FROM attendance_records WHERE student_id = $1 AND attendance_mode = 'DAILY'`, tsSt2); n != 1 {
		t.Errorf("tsSt2 DAILY rows = %d, want 1", n)
	}

	// 5. Admin DAILY save does not change a PERIOD row (with or without period), and admin DAILY
	// with a period_id is refused (400).
	st.seedPeriodRecord(t, tsSt1, "ts-p2")
	status, out = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", dailyBody(tsSt1))
	expect(t, "admin DAILY save", status, out, http.StatusOK)
	st.expectTeacher2Record(t, tsSt1, "ts-p2")

	adminDailyWithP := dailyBody(tsSt1)
	adminDailyWithP["period_id"] = "ts-p2"
	status, out = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", adminDailyWithP)
	expect(t, "admin DAILY with period_id refused", status, out, http.StatusBadRequest)
}

// TestPeriodAttendancePreservesTakerAcrossAdminCorrection verifies taker preservation on admin
// correction and protection of admin-recorded or teacher-recorded rows against other teachers.
func TestPeriodAttendancePreservesTakerAcrossAdminCorrection(t *testing.T) {
	st := newTeacherScopeStack(t)
	st.seedPeriodSlots(t)
	st.grantTeacher2InSection1(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	ctx := context.Background()

	// (1) Free period: teacher 2 saves, admin corrects, teacher A saves -> 403, admin's status and
	// teacher 2 as taker unchanged.
	p2Body := func(students ...string) map[string]any {
		b := periodBody(slotMonday, "ts-p-free", students...)
		b["subject_id"] = tsM2
		return b
	}
	status, out := call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUser2, "TEACHER", p2Body(tsSt1))
	expect(t, "teacher 2 saves free period", status, out, http.StatusOK)

	adminFix := withStatus(p2Body(tsSt1), "EXCUSED")
	status, out = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", adminFix)
	expect(t, "admin corrects free period", status, out, http.StatusOK)

	status, out = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", withStatus(periodBody(slotMonday, "ts-p-free", tsSt1), "ABSENT"))
	expect(t, "teacher A refused after admin correction", status, out, http.StatusForbidden)

	var gotTaker, gotStatus string
	if err := st.assessmentPool.QueryRow(ctx, `SELECT taken_by_teacher_id, status FROM attendance_records WHERE student_id = $1 AND period_id = 'ts-p-free'`, tsSt1).
		Scan(&gotTaker, &gotStatus); err != nil {
		t.Fatal(err)
	}
	if gotTaker != tsStaff2 || gotStatus != "EXCUSED" {
		t.Errorf("after teacher A refusal: got (%s, %s), want (%s, EXCUSED)", gotTaker, gotStatus, tsStaff2)
	}

	// (3) After (1), teacher 2 can still save -> 200.
	status, out = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUser2, "TEACHER", withStatus(p2Body(tsSt1), "LATE"))
	expect(t, "teacher 2 can still save after admin correction", status, out, http.StatusOK)

	// (2) Same with a slot that is removed after the admin's correction.
	mustExec(t, st.academicPool, `INSERT INTO timetable_periods (id, school_id, name, period_number, start_time, end_time) VALUES ('ts-p-temp', $1, 'temp', 3, '10:00', '10:50')`, tsSchoolA)
	mustExec(t, st.academicPool, `INSERT INTO timetable_slots (id, school_id, academic_year_id, class_id, section_id, subject_id, teacher_id, period_id, day_of_week)
		VALUES ('ts-slot-temp', $1, 'ts-yr-cur', $2, $3, $4, $5, 'ts-p-temp', 'MONDAY')`, tsSchoolA, tsC1, tsS1, tsM2, tsStaff2)
	tempBody := periodBody(slotMonday, "ts-p-temp", tsSt1)
	tempBody["subject_id"] = tsM2
	status, out = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUser2, "TEACHER", tempBody)
	expect(t, "teacher 2 saves slotted period", status, out, http.StatusOK)

	status, out = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", withStatus(tempBody, "EXCUSED"))
	expect(t, "admin corrects slotted period", status, out, http.StatusOK)

	mustExec(t, st.academicPool, `DELETE FROM timetable_slots WHERE id = 'ts-slot-temp'`)

	status, out = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", withStatus(periodBody(slotMonday, "ts-p-temp", tsSt1), "ABSENT"))
	expect(t, "teacher A refused after slot removed", status, out, http.StatusForbidden)
	if err := st.assessmentPool.QueryRow(ctx, `SELECT taken_by_teacher_id, status FROM attendance_records WHERE student_id = $1 AND period_id = 'ts-p-temp'`, tsSt1).
		Scan(&gotTaker, &gotStatus); err != nil {
		t.Fatal(err)
	}
	if gotTaker != tsStaff2 || gotStatus != "EXCUSED" {
		t.Errorf("slotted period after removal: got (%s, %s), want (%s, EXCUSED)", gotTaker, gotStatus, tsStaff2)
	}

	// (4) A row first recorded by the admin (no taker): a teacher's later save does not change it -> 403.
	adminFirst := periodBody(slotMonday, "ts-p-free", tsSt2)
	adminFirst["subject_id"] = tsM2
	status, out = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", adminFirst)
	expect(t, "admin records first", status, out, http.StatusOK)

	status, out = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", withStatus(periodBody(slotMonday, "ts-p-free", tsSt2), "PRESENT"))
	expect(t, "teacher refused on admin-recorded row", status, out, http.StatusForbidden)
	if n := st.countRows(t, `SELECT COUNT(*) FROM attendance_records WHERE student_id = $1 AND period_id = 'ts-p-free' AND taken_by_teacher_id IS NULL AND status = 'ABSENT'`, tsSt2); n != 1 {
		t.Errorf("admin-recorded row was modified")
	}

	// (5) The admin can correct again -> 200.
	status, out = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", withStatus(adminFirst, "HALF_DAY"))
	expect(t, "admin corrects again", status, out, http.StatusOK)
}

// TestAttendanceModeCaseNormalization verifies that lowercase/mixed-case modes are normalized
// before rules and storage, leaving one canonical uppercase row.
func TestAttendanceModeCaseNormalization(t *testing.T) {
	st := newTeacherScopeStack(t)
	st.seedPeriodSlots(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	ctx := context.Background()

	// Admin sends "daily" then "DAILY": one row stored, uppercase "DAILY".
	status, out := call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", batchBody(tsC1, tsS1, "daily", "", tsSt1))
	expect(t, "admin lowercase daily", status, out, http.StatusOK)

	second := batchBody(tsC1, tsS1, "DAILY", "", tsSt1)
	withStatus(second, "ABSENT")
	status, out = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", second)
	expect(t, "admin uppercase DAILY", status, out, http.StatusOK)

	if n := st.countRows(t, `SELECT COUNT(*) FROM attendance_records WHERE student_id = $1`, tsSt1); n != 1 {
		t.Errorf("rows after daily then DAILY = %d, want 1", n)
	}
	var storedMode, storedStatus string
	if err := st.assessmentPool.QueryRow(ctx, `SELECT attendance_mode, status FROM attendance_records WHERE student_id = $1`, tsSt1).
		Scan(&storedMode, &storedStatus); err != nil {
		t.Fatal(err)
	}
	if storedMode != "DAILY" || storedStatus != "ABSENT" {
		t.Errorf("stored (mode, status) = (%q, %q), want (DAILY, ABSENT)", storedMode, storedStatus)
	}
}

// A PERIOD save without a period (refused for a teacher, kept apart for an admin) leaves the pupil's DAILY row as it was,
// and a DAILY row stored in lower case before the fix is updated in place, not duplicated.
func TestPeriodSaveWithoutPeriodLeavesDailyRowUnchanged(t *testing.T) {
	st := newTeacherScopeStack(t)
	st.seedPeriodSlots(t)
	a := st.newAssessment(t, st.academicURL, st.memberURL)
	ctx := context.Background()

	status, out := call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", batchBody(tsC1, tsS1, "DAILY", "", tsSt1))
	expect(t, "teacher A DAILY save", status, out, http.StatusOK)

	expectDaily := func(step string) {
		t.Helper()
		var taker, recStatus, mode string
		if err := st.assessmentPool.QueryRow(ctx, `SELECT COALESCE(taken_by_teacher_id, ''), status, attendance_mode FROM attendance_records
			WHERE school_id = $1 AND student_id = $2 AND attendance_mode = 'DAILY'`, tsSchoolA, tsSt1).Scan(&taker, &recStatus, &mode); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		if taker != tsStaffA || recStatus != "ABSENT" {
			t.Errorf("%s: DAILY row is (%s, %s), want (%s, ABSENT)", step, taker, recStatus, tsStaffA)
		}
	}

	teacherPeriod := withStatus(periodBody(slotMonday, "", tsSt1), "PRESENT")
	status, out = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserA, "TEACHER", teacherPeriod)
	expect(t, "teacher A PERIOD without period is refused", status, out, http.StatusBadRequest)
	expectDaily("after teacher PERIOD without period")

	adminPeriod := withStatus(periodBody(slotMonday, "", tsSt1), "LATE")
	status, out = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", adminPeriod)
	expect(t, "admin PERIOD without period", status, out, http.StatusOK)
	expectDaily("after admin PERIOD without period")

	if n := st.countRows(t, `SELECT COUNT(*) FROM attendance_records WHERE student_id = $1`, tsSt1); n != 2 {
		t.Errorf("rows for %s = %d, want 1 DAILY + 1 PERIOD", tsSt1, n)
	}

	mustExec(t, st.assessmentPool, `INSERT INTO attendance_records (id, school_id, student_id, class_id, section_id, date, attendance_mode, status)
		VALUES ('legacy-lower-daily', $1, $2, $3, $4, $5, 'daily', 'LATE')`, tsSchoolA, tsSt2, tsC1, tsS1, slotMonday)
	status, out = call(t, a.app, http.MethodPost, periodBatchPath, tsSchoolA, tsUserAdmin, "SCHOOL_ADMIN", batchBody(tsC1, tsS1, "DAILY", "", tsSt2))
	expect(t, "admin DAILY over a stored lower-case row", status, out, http.StatusOK)
	if n := st.countRows(t, `SELECT COUNT(*) FROM attendance_records WHERE student_id = $1 AND attendance_mode = 'DAILY' AND status = 'ABSENT'`, tsSt2); n != 1 {
		t.Errorf("upper-case ABSENT DAILY rows for %s = %d, want 1", tsSt2, n)
	}
	if n := st.countRows(t, `SELECT COUNT(*) FROM attendance_records WHERE student_id = $1`, tsSt2); n != 1 {
		t.Errorf("rows for %s = %d, want 1", tsSt2, n)
	}
}

// The roster reads the saved register on the upsert's key against PostgreSQL: one register per
// (date, mode, period), other schools' and other days' rows never shown, a lower-case mode row read
// as its register, and saving the same register twice leaves one row per pupil.
func TestRosterReadsTheSavedRegisterFromPostgres(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	defer cleanup()
	ctx := context.Background()
	repo, err := infrastructure.NewPostgresAttendanceRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	const day = "2026-12-15"
	pupils := []memberclient.Student{
		{ID: "r-st1", SchoolID: "school-1", ClassID: "c1", SectionID: "s1", FirstName: "Arun", RollNumber: 1, Status: "ENROLLED"},
		{ID: "r-st2", SchoolID: "school-1", ClassID: "c1", SectionID: "s1", FirstName: "Bopha", RollNumber: 2, Status: "ENROLLED"},
	}
	teacher := &academicclient.TeacherScope{StaffID: "stf-1", Grants: []academicclient.TeacherGrant{{ClassID: "c1", SectionID: "s1", SubjectID: "m1", Source: "mapping"}}}
	resolver := service.NewTeacherScopeResolver(&fakeScopeSource{scope: teacher, slots: &academicclient.PeriodSlots{PeriodExists: true, Slots: []academicclient.PeriodSlot{{TeacherID: "stf-1"}}}}, fakeStudents{students: pupils})
	calendar := service.NewAttendanceCalendar(&fakeRegional{zone: "Asia/Phnom_Penh"}, currentYear).WithClock(func() time.Time { return phnomPenhMorning })
	svc := service.NewAttendanceService(repo, repo, &mockOutboxAppender{}).UseSubjectLookup(&fakeSubjectLookup{}).UseTeacherScope(resolver).UseCalendar(calendar)
	caller := service.Caller{SchoolID: "school-1", UserID: "usr-1", Role: rbac.RoleTeacher}

	// Rows the roster must not read as this school's DAILY register of the day.
	mustExec(t, pool, `INSERT INTO attendance_records (id, school_id, student_id, class_id, section_id, date, attendance_mode, period_id, status)
		VALUES ('x-other-school', 'school-2', 'r-st1', 'c1', 's1', $1, 'DAILY', NULL, 'ABSENT'),
		       ('x-other-day', 'school-1', 'r-st1', 'c1', 's1', '2026-12-14', 'DAILY', NULL, 'ABSENT'),
		       ('x-period', 'school-1', 'r-st1', 'c1', 's1', $1, 'PERIOD', 'p1', 'LATE')`, day)

	daily := service.RosterQuery{ClassID: "c1", SectionID: "s1", Date: day, Mode: domain.ModeDaily}
	roster, err := svc.GetRoster(ctx, caller, daily)
	if err != nil {
		t.Fatal(err)
	}
	if roster.AlreadySaved || roster.Students[0].Status != domain.StatusPresent {
		t.Fatalf("unsaved DAILY register read other rows: %+v", roster)
	}
	period, err := svc.GetRoster(ctx, caller, service.RosterQuery{ClassID: "c1", SectionID: "s1", Date: day, Mode: domain.ModePeriod, PeriodID: "p1", SubjectID: "m1"})
	if err != nil || !period.AlreadySaved || period.Students[0].Status != domain.StatusLate || period.Students[1].Status != domain.StatusPresent {
		t.Fatalf("PERIOD p1 register = %+v, %v; want r-st1 LATE, r-st2 PRESENT", period, err)
	}

	// Save the DAILY register twice (a double tap or a retry): one row per pupil, the last status.
	save := func(status1 domain.AttendanceStatus) {
		t.Helper()
		if _, err := svc.RecordBatchAttendance(ctx, caller, service.RecordBatchAttendanceDTO{
			ClassID: "c1", SectionID: "s1", Date: day, AttendanceMode: domain.ModeDaily,
			Records: []service.BatchStudentStatusDTO{{StudentID: "r-st1", Status: status1}, {StudentID: "r-st2", Status: domain.StatusPresent}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	save(domain.StatusAbsent)
	save(domain.StatusLate)
	var rows int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM attendance_records WHERE school_id = 'school-1' AND date = $1 AND attendance_mode = 'DAILY'`, day).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 2 {
		t.Errorf("DAILY rows after two saves = %d, want 2", rows)
	}
	roster, err = svc.GetRoster(ctx, caller, daily)
	if err != nil || !roster.AlreadySaved || roster.Students[0].Status != domain.StatusLate {
		t.Fatalf("DAILY register after saving = %+v, %v; want r-st1 LATE", roster, err)
	}

	// A row stored with a lower-case mode belongs to its register.
	mustExec(t, pool, `UPDATE attendance_records SET attendance_mode = 'daily' WHERE school_id = 'school-1' AND student_id = 'r-st2' AND date = $1 AND attendance_mode = 'DAILY'`, day)
	statuses, err := repo.ListRegisterStatuses(ctx, "school-1", day, domain.ModeDaily, "", []string{"r-st1", "r-st2", "unknown"})
	if err != nil || len(statuses) != 2 || statuses["r-st2"] != domain.StatusPresent {
		t.Errorf("statuses = %v, %v; want both pupils", statuses, err)
	}
	if none, err := repo.ListRegisterStatuses(ctx, "school-1", day, domain.ModeDaily, "", nil); err != nil || len(none) != 0 {
		t.Errorf("no pupils: %v, %v", none, err)
	}
}
