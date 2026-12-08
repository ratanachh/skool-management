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
	summary, err := svc.GetSchoolAttendanceSummary(ctx, schoolA, day)
	if err != nil {
		t.Fatalf("GetSchoolAttendanceSummary failed: %v", err)
	}
	if len(summary.Sections) != 2 {
		t.Fatalf("sections = %d, want 2 (another school's or day's records must not appear)", len(summary.Sections))
	}
	if total := summary.Total; total.TotalStudents != 4 || total.PresentCount != 2 || total.AbsentCount != 1 || total.LateCount != 1 || total.AttendancePercentage != 75 {
		t.Errorf("unexpected total: %+v", total)
	}

	if blank, err := svc.GetSchoolAttendanceSummary(ctx, "", day); err != nil || len(blank.Sections) != 0 {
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
