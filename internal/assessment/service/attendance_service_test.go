package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// A refusal because the timetable cannot decide is logged once, with IDs and the reason code only
// (no names, no pupil data). Not parallel: it swaps the package logger.
func TestPeriodAttendanceLogsAnUndecidedRefusalWithIDsOnly(t *testing.T) {
	core, logs := observer.New(zapcore.WarnLevel)
	previous := logger.Log
	logger.Log = zap.New(core)
	t.Cleanup(func() { logger.Log = previous })

	source := &fakeScopeSource{
		scope:    &academicclient.TeacherScope{StaffID: "stf-1", Grants: []academicclient.TeacherGrant{{ClassID: "c1", SectionID: "s1", SubjectID: "m1", Source: "mapping"}}},
		slotsErr: &academicclient.PeriodUndecidedError{Reason: academicclient.PeriodDateOutsideTerms},
	}
	resolver := service.NewTeacherScopeResolver(source, fakeStudents{students: []memberclient.Student{{ID: "st1", SchoolID: "school-1", ClassID: "c1", SectionID: "s1", FirstName: "Dara"}}})
	svc := newAttendanceServiceForTest(newMockAttendanceRepository()).UseTeacherScope(resolver)
	_, err := svc.RecordBatchAttendance(context.Background(), service.Caller{SchoolID: "school-1", UserID: "usr-1", Role: rbac.RoleTeacher}, service.RecordBatchAttendanceDTO{
		ClassID: "c1", SectionID: "s1", Date: "2026-11-30", AttendanceMode: domain.ModePeriod, PeriodID: "p1", SubjectID: "m1",
		Records: []service.BatchStudentStatusDTO{{StudentID: "st1", Status: domain.StatusAbsent, Remarks: "sick"}},
	})
	if !errors.Is(err, domain.ErrPeriodDateOutsideTerms) {
		t.Fatalf("err = %v, want ErrPeriodDateOutsideTerms", err)
	}
	entries := logs.FilterMessage("Refused period attendance: the timetable cannot decide the period").All()
	if len(entries) != 1 {
		t.Fatalf("%d refusal log entries, want 1", len(entries))
	}
	want := map[string]any{
		"school_id": "school-1", "staff_id": "stf-1", "period_id": "p1", "class_id": "c1",
		"section_id": "s1", "date": "2026-11-30", "reason": academicclient.PeriodDateOutsideTerms,
	}
	got := entries[0].ContextMap()
	if len(got) != len(want) {
		t.Errorf("logged fields %v, want exactly %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("logged %s = %v, want %v", k, got[k], v)
		}
	}
}

func TestPeriodAttendanceChecksSlotTeacherBeforeWriting(t *testing.T) {
	t.Parallel()
	granted := &academicclient.TeacherScope{StaffID: "stf-1", Grants: []academicclient.TeacherGrant{{ClassID: "c1", SectionID: "s1", SubjectID: "m1", Source: "mapping"}}}
	slots := func(teachers ...string) *academicclient.PeriodSlots {
		out := &academicclient.PeriodSlots{PeriodExists: true, Slots: []academicclient.PeriodSlot{}}
		for _, id := range teachers {
			out.Slots = append(out.Slots, academicclient.PeriodSlot{TeacherID: id})
		}
		return out
	}
	undecided := func(reason string) error {
		return fmt.Errorf("lookup: %w", &academicclient.PeriodUndecidedError{Reason: reason})
	}
	tests := []struct {
		name        string
		role        rbac.Role
		mode        domain.AttendanceMode
		period      string
		date        string
		subject     string
		source      *fakeScopeSource
		timeout     time.Duration
		wantErr     error
		wantLookups int
	}{
		{name: "own slot", period: "p1", source: &fakeScopeSource{slots: slots("stf-1")}, wantLookups: 1},
		{name: "one of several slots is own", period: "p1", source: &fakeScopeSource{slots: slots("stf-2", "stf-1")}, wantLookups: 1},
		{name: "free period", period: "p1", source: &fakeScopeSource{slots: slots()}, wantLookups: 1},
		{name: "another teacher's slot", period: "p1", source: &fakeScopeSource{slots: slots("stf-2")}, wantErr: domain.ErrOutOfScope, wantLookups: 1},
		{name: "slot with nobody assigned", period: "p1", source: &fakeScopeSource{slots: slots("")}, wantErr: domain.ErrOutOfScope, wantLookups: 1},
		{name: "unknown period", period: "p1", source: &fakeScopeSource{slots: &academicclient.PeriodSlots{}}, wantErr: domain.ErrPeriodNotFound, wantLookups: 1},
		{name: "lookup failure", period: "p1", source: &fakeScopeSource{slotsErr: errors.New("down")}, wantErr: domain.ErrScopeUnavailable, wantLookups: 1},
		{name: "nil answer", period: "p1", source: &fakeScopeSource{}, wantErr: domain.ErrScopeUnavailable, wantLookups: 1},
		{name: "lookup slower than the timeout", period: "p1", source: &fakeScopeSource{slots: slots("stf-1"), delay: time.Second}, timeout: 50 * time.Millisecond, wantErr: domain.ErrScopeUnavailable},
		{name: "untaught subject is refused before the lookup", period: "p1", subject: "m2", source: &fakeScopeSource{slots: slots("stf-1")}, wantErr: domain.ErrOutOfScope},
		{name: "date in another spelling", period: "p1", date: "30 Nov 2026", source: &fakeScopeSource{slots: slots("stf-1")}, wantErr: domain.ErrInvalidAttendanceDate},
		{name: "no period needs no slot lookup", source: &fakeScopeSource{}},
		{name: "daily needs no slot lookup", mode: domain.ModeDaily, source: &fakeScopeSource{}},
		{name: "daily cannot reach a period record", mode: domain.ModeDaily, period: "p1", source: &fakeScopeSource{slots: slots("stf-1")}, wantErr: domain.ErrDailyWithPeriod},
		{name: "school admin bypasses with no lookup", role: rbac.RoleSchoolAdmin, period: "p1", source: &fakeScopeSource{slotsErr: errors.New("down")}},
		// A lookup that cannot decide is refused with the reason's message, never read as free.
		{name: "no current year", period: "p1", source: &fakeScopeSource{slotsErr: undecided(academicclient.PeriodNoCurrentYear)}, wantErr: domain.ErrPeriodNoCurrentYear, wantLookups: 1},
		{name: "date outside every term", period: "p1", source: &fakeScopeSource{slotsErr: undecided(academicclient.PeriodDateOutsideTerms)}, wantErr: domain.ErrPeriodDateOutsideTerms, wantLookups: 1},
		{name: "slot of another term or year", period: "p1", source: &fakeScopeSource{slotsErr: undecided(academicclient.PeriodSlotOtherTermOrYear)}, wantErr: domain.ErrPeriodSlotOtherTermOrYear, wantLookups: 1},
		{name: "an unknown reason is still refused", period: "p1", source: &fakeScopeSource{slotsErr: undecided("newer")}, wantErr: domain.ErrPeriodUndecided, wantLookups: 1},
		{name: "school admin is not asked when the timetable cannot decide", role: rbac.RoleSchoolAdmin, period: "p1", source: &fakeScopeSource{slotsErr: undecided(academicclient.PeriodNoCurrentYear)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if tt.source.scope == nil {
				tt.source.scope = granted
			}
			if tt.role == "" {
				tt.role = rbac.RoleTeacher
			}
			if tt.mode == "" {
				tt.mode = domain.ModePeriod
			}
			if tt.date == "" {
				tt.date = "2026-11-30"
			}
			if tt.subject == "" {
				tt.subject = "m1"
			}
			resolver := service.NewTeacherScopeResolver(tt.source, fakeStudents{students: []memberclient.Student{{ID: "st1", SchoolID: "school-1", ClassID: "c1", SectionID: "s1"}}})
			if tt.timeout > 0 {
				resolver = resolver.WithLookupTimeout(tt.timeout)
			}
			repo := newMockAttendanceRepository()
			svc := newAttendanceServiceForTest(repo).UseTeacherScope(resolver)
			_, err := svc.RecordBatchAttendance(context.Background(), service.Caller{SchoolID: "school-1", UserID: "usr-1", Role: tt.role}, service.RecordBatchAttendanceDTO{
				ClassID: "c1", SectionID: "s1", Date: tt.date, AttendanceMode: tt.mode, PeriodID: tt.period, SubjectID: tt.subject,
				Records: []service.BatchStudentStatusDTO{{StudentID: "st1", Status: domain.StatusAbsent}},
			})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			wantRows := 1
			if tt.wantErr != nil {
				wantRows = 0
			}
			if len(repo.records) != wantRows {
				t.Errorf("%d records stored, want %d", len(repo.records), wantRows)
			}
			if tt.timeout == 0 && tt.source.slotsCalls != tt.wantLookups {
				t.Errorf("slot lookups = %d, want %d", tt.source.slotsCalls, tt.wantLookups)
			}
		})
	}
}

// -------------------------------------------------------------
// Test Cases
// -------------------------------------------------------------

func TestAttendanceService_BatchAttendanceFlow(t *testing.T) {
	repo := newMockAttendanceRepository()
	svc := newAttendanceServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	dto := service.RecordBatchAttendanceDTO{
		ClassID:        "cls-10",
		SectionID:      "sec-10a",
		Date:           "2026-08-31",
		AttendanceMode: domain.ModeDaily,
		Records: []service.BatchStudentStatusDTO{
			{StudentID: "std-01", Status: domain.StatusPresent},
			{StudentID: "std-02", Status: domain.StatusLate, ArrivalTime: "08:15", Remarks: "Bus delay"},
			{StudentID: "std-03", Status: domain.StatusAbsent, Remarks: "Unexcused absence"},
			{StudentID: "std-04", Status: domain.StatusExcused, ExcuseReason: "Dental surgery"},
		},
	}

	result, err := svc.RecordBatchAttendance(ctx, adminCaller(schoolID), dto)
	if err != nil {
		t.Fatalf("RecordBatchAttendance() failed: %v", err)
	}

	if result.TotalProcessed != 4 {
		t.Errorf("Expected 4 processed records, got %d", result.TotalProcessed)
	}
	if result.PresentCount != 1 || result.LateCount != 1 || result.AbsentCount != 1 || result.ExcusedCount != 1 {
		t.Errorf("Unexpected count distribution: %+v", result)
	}
	if result.ParentAlertsQueued != 1 {
		t.Errorf("Expected 1 parent absence alert queued, got %d", result.ParentAlertsQueued)
	}

	summary, err := svc.GetSectionAttendanceSummary(ctx, schoolID, "cls-10", "sec-10a", "2026-08-31")
	if err != nil {
		t.Fatalf("GetSectionAttendanceSummary() failed: %v", err)
	}
	if summary.TotalStudents != 4 {
		t.Errorf("Expected 4 total students in summary, got %d", summary.TotalStudents)
	}
	if summary.AttendancePercentage != 50.0 {
		t.Errorf("Expected 50.0%% attendance rate, got %f", summary.AttendancePercentage)
	}
}

func TestAttendanceService_PeriodWiseAttendance(t *testing.T) {
	repo := newMockAttendanceRepository()
	svc := newAttendanceServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	dto := service.RecordBatchAttendanceDTO{
		ClassID:          "cls-10",
		SectionID:        "sec-10a",
		Date:             "2026-08-31",
		AttendanceMode:   domain.ModePeriod,
		PeriodID:         "period-02",
		SubjectID:        "subj-physics",
		TakenByTeacherID: "staff-einstein",
		Records: []service.BatchStudentStatusDTO{
			{StudentID: "std-01", Status: domain.StatusPresent},
			{StudentID: "std-02", Status: domain.StatusPresent},
		},
	}

	result, err := svc.RecordBatchAttendance(ctx, adminCaller(schoolID), dto)
	if err != nil {
		t.Fatalf("Period RecordBatchAttendance() failed: %v", err)
	}
	if result.AttendanceRate != 100.0 {
		t.Errorf("Expected 100%% attendance rate for period 2, got %f", result.AttendanceRate)
	}

	records, err := svc.ListAttendanceRecords(ctx, schoolID, "cls-10", "sec-10a", "2026-08-31", "period-02")
	if err != nil || len(records) != 2 {
		t.Fatalf("Expected 2 records for period 2, got %d (err: %v)", len(records), err)
	}
}

func TestAttendanceService_StudentStatsAndLowAttendanceAlerts(t *testing.T) {
	repo := newMockAttendanceRepository()
	svc := newAttendanceServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	dates := []string{"2026-08-25", "2026-08-26", "2026-08-27", "2026-08-28", "2026-08-29"}
	statuses := []domain.AttendanceStatus{domain.StatusPresent, domain.StatusAbsent, domain.StatusAbsent, domain.StatusPresent, domain.StatusAbsent}

	for i, d := range dates {
		_, _ = svc.RecordBatchAttendance(ctx, adminCaller(schoolID), service.RecordBatchAttendanceDTO{
			ClassID:        "cls-11",
			SectionID:      "sec-11b",
			Date:           d,
			AttendanceMode: domain.ModeDaily,
			Records: []service.BatchStudentStatusDTO{
				{StudentID: "std-chronic-absent", Status: statuses[i]},
			},
		})
	}

	stats, err := svc.GetStudentAttendanceStats(ctx, schoolID, "std-chronic-absent", "2026-08-01", "2026-08-31")
	if err != nil {
		t.Fatalf("GetStudentAttendanceStats() failed: %v", err)
	}
	if stats.TotalDaysRecorded != 5 || stats.AbsentDays != 3 {
		t.Errorf("Expected 5 total days and 3 absent days, got %+v", stats)
	}
	if stats.AttendancePercentage != 40.0 {
		t.Errorf("Expected 40.0%% attendance rate, got %f", stats.AttendancePercentage)
	}
	if !stats.IsHighRisk {
		t.Errorf("Expected student to be flagged as High Risk (< 75%%)")
	}
}

func TestAttendanceService_SummaryAndAlerts(t *testing.T) {
	ctx := context.Background()
	attRepo := newMockAttendanceRepository()
	svc := service.NewAttendanceService(attRepo, &mockAttendanceTxRunner{repo: attRepo}, &mockOutboxAppender{})
	const school = "school-att-1"

	if sum, err := svc.GetSchoolAttendanceSummary(ctx, school, "2026-06-01"); err != nil || sum == nil {
		t.Errorf("GetSchoolAttendanceSummary = (%+v, %v)", sum, err)
	}
	if alerts, err := svc.GetLowAttendanceAlerts(ctx, school, "c1", "sec1", 75.0); err != nil || len(alerts) != 0 {
		t.Errorf("GetLowAttendanceAlerts = (%+v, %v)", alerts, err)
	}
}

func TestRecordBatchAttendance_EventPayloadIncludesPupilIDsAndMode(t *testing.T) {
	t.Parallel()

	type legacyAttendanceRecordedPayload struct {
		SchoolID       string `json:"school_id"`
		ClassID        string `json:"class_id"`
		SectionID      string `json:"section_id"`
		Date           string `json:"date"`
		TotalProcessed int    `json:"total_processed"`
		AbsentCount    int    `json:"absent_count"`
	}

	tests := []struct {
		name       string
		mode       domain.AttendanceMode
		periodID   string
		records    []service.BatchStudentStatusDTO
		wantAbsent []string
		wantLate   []string
	}{
		{
			name: "daily mode separates absent and late student IDs",
			mode: domain.ModeDaily,
			records: []service.BatchStudentStatusDTO{
				{StudentID: "std-1", Status: domain.StatusPresent},
				{StudentID: "std-2", Status: domain.StatusAbsent},
				{StudentID: "std-3", Status: domain.StatusLate},
				{StudentID: "std-4", Status: domain.StatusAbsent},
				{StudentID: "std-5", Status: domain.StatusExcused},
			},
			wantAbsent: []string{"std-2", "std-4"},
			wantLate:   []string{"std-3"},
		},
		{
			name:     "period mode preserves attendance_mode and period_id",
			mode:     domain.ModePeriod,
			periodID: "period-02",
			records: []service.BatchStudentStatusDTO{
				{StudentID: "std-1", Status: domain.StatusLate},
				{StudentID: "std-2", Status: domain.StatusPresent},
			},
			wantAbsent: nil,
			wantLate:   []string{"std-1"},
		},
		{
			name: "empty attendance mode defaults to DAILY in event",
			mode: "",
			records: []service.BatchStudentStatusDTO{
				{StudentID: "std-1", Status: domain.StatusAbsent},
			},
			wantAbsent: []string{"std-1"},
			wantLate:   nil,
		},
		{
			name: "lowercase daily attendance mode normalizes to DAILY in event",
			mode: domain.AttendanceMode("daily"),
			records: []service.BatchStudentStatusDTO{
				{StudentID: "std-1", Status: domain.StatusAbsent},
			},
			wantAbsent: []string{"std-1"},
			wantLate:   nil,
		},
		{
			name:     "lowercase period attendance mode normalizes to PERIOD in event",
			mode:     domain.AttendanceMode("period"),
			periodID: "period-02",
			records: []service.BatchStudentStatusDTO{
				{StudentID: "std-1", Status: domain.StatusLate},
			},
			wantAbsent: nil,
			wantLate:   []string{"std-1"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			attRepo := newMockAttendanceRepository()
			outbox := &mockOutboxAppender{}
			svc := service.NewAttendanceService(attRepo, &mockAttendanceTxRunner{repo: attRepo}, outbox)

			_, err := svc.RecordBatchAttendance(context.Background(), adminCaller("school-att-evt"), service.RecordBatchAttendanceDTO{
				ClassID:        "cls-1",
				SectionID:      "sec-1",
				Date:           "2026-09-01",
				AttendanceMode: tt.mode,
				PeriodID:       tt.periodID,
				Records:        tt.records,
			})
			if err != nil {
				t.Fatalf("RecordBatchAttendance() error = %v", err)
			}
			if len(outbox.appended) != 1 {
				t.Fatalf("emitted %d events, want 1", len(outbox.appended))
			}
			evt := outbox.appended[0]
			if evt.Type != domain.EventAttendanceRecorded {
				t.Fatalf("event type = %q, want %q", evt.Type, domain.EventAttendanceRecorded)
			}

			var got domain.AttendanceRecordedPayload
			if err := json.Unmarshal(evt.Payload, &got); err != nil {
				t.Fatalf("unmarshal AttendanceRecordedPayload: %v", err)
			}
			wantMode := tt.mode
			switch wantMode {
			case "", "daily":
				wantMode = domain.ModeDaily
			case "period":
				wantMode = domain.ModePeriod
			}
			if got.AttendanceMode != wantMode || got.PeriodID != tt.periodID {
				t.Errorf("mode/period = (%q, %q), want (%q, %q)", got.AttendanceMode, got.PeriodID, wantMode, tt.periodID)
			}
			if !slices.Equal(got.AbsentStudentIDs, tt.wantAbsent) {
				t.Errorf("absent_student_ids = %v, want %v", got.AbsentStudentIDs, tt.wantAbsent)
			}
			if !slices.Equal(got.LateStudentIDs, tt.wantLate) {
				t.Errorf("late_student_ids = %v, want %v", got.LateStudentIDs, tt.wantLate)
			}
			if got.RecordedAt.IsZero() {
				t.Errorf("recorded_at is zero, want non-zero timestamp")
			}

			var raw map[string]any
			if err := json.Unmarshal(evt.Payload, &raw); err != nil {
				t.Fatalf("unmarshal raw payload: %v", err)
			}
			for _, forbidden := range []string{"student_name", "student_names", "name", "names"} {
				if _, ok := raw[forbidden]; ok {
					t.Errorf("payload unexpectedly contains %q", forbidden)
				}
			}

			var legacy legacyAttendanceRecordedPayload
			if err := json.Unmarshal(evt.Payload, &legacy); err != nil {
				t.Fatalf("legacy unmarshal failed: %v", err)
			}
			if legacy.SchoolID != "school-att-evt" || legacy.TotalProcessed != len(tt.records) || legacy.AbsentCount != len(tt.wantAbsent) {
				t.Errorf("legacy decoded = %+v, want school=school-att-evt processed=%d absent=%d", legacy, len(tt.records), len(tt.wantAbsent))
			}
		})
	}
}

func TestRecordBatchAttendance_SplitsLargeBatches(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		absent     int
		late       int
		wantEvents int
	}{
		{name: "exact 2000 boundary emits single event", absent: 1500, late: 500, wantEvents: 1},
		{name: "2010 IDs splits across two events", absent: 2005, late: 5, wantEvents: 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			attRepo := newMockAttendanceRepository()
			outbox := &mockOutboxAppender{}
			svc := service.NewAttendanceService(attRepo, &mockAttendanceTxRunner{repo: attRepo}, outbox)

			records := make([]service.BatchStudentStatusDTO, 0, tt.absent+tt.late)
			for i := range tt.absent {
				records = append(records, service.BatchStudentStatusDTO{
					StudentID: fmt.Sprintf("absent-%04d", i),
					Status:    domain.StatusAbsent,
				})
			}
			for i := range tt.late {
				records = append(records, service.BatchStudentStatusDTO{
					StudentID: fmt.Sprintf("late-%04d", i),
					Status:    domain.StatusLate,
				})
			}

			_, err := svc.RecordBatchAttendance(context.Background(), adminCaller("school-large"), service.RecordBatchAttendanceDTO{
				ClassID:        "cls-1",
				SectionID:      "sec-1",
				Date:           "2026-09-01",
				AttendanceMode: domain.ModeDaily,
				Records:        records,
			})
			if err != nil {
				t.Fatalf("RecordBatchAttendance() error = %v", err)
			}
			if len(outbox.appended) != tt.wantEvents {
				t.Fatalf("emitted %d events, want %d", len(outbox.appended), tt.wantEvents)
			}

			var totalAbsent, totalLate int
			for i, evt := range outbox.appended {
				var p domain.AttendanceRecordedPayload
				if err := json.Unmarshal(evt.Payload, &p); err != nil {
					t.Fatalf("event %d unmarshal: %v", i, err)
				}
				if len(p.AbsentStudentIDs)+len(p.LateStudentIDs) > 2000 {
					t.Errorf("event %d carries %d IDs, want <= 2000", i, len(p.AbsentStudentIDs)+len(p.LateStudentIDs))
				}
				totalAbsent += len(p.AbsentStudentIDs)
				totalLate += len(p.LateStudentIDs)
			}
			if totalAbsent != tt.absent || totalLate != tt.late {
				t.Errorf("chunked totals = (%d absent, %d late), want (%d, %d)", totalAbsent, totalLate, tt.absent, tt.late)
			}
		})
	}
}

func TestRecordBatchAttendance_DuplicateStudentIsNotReportedAbsentWhenLastStatusIsPresent(t *testing.T) {
	t.Parallel()
	attRepo := newMockAttendanceRepository()
	outbox := &mockOutboxAppender{}
	svc := service.NewAttendanceService(attRepo, &mockAttendanceTxRunner{repo: attRepo}, outbox)

	// The repository upserts row by row, so the last entry for a student is what is stored.
	_, err := svc.RecordBatchAttendance(context.Background(), adminCaller("school-att-dup"), service.RecordBatchAttendanceDTO{
		ClassID: "cls-1", SectionID: "sec-1", Date: "2026-09-01", AttendanceMode: domain.ModeDaily,
		Records: []service.BatchStudentStatusDTO{
			{StudentID: "st1", Status: domain.StatusAbsent},
			{StudentID: "st1", Status: domain.StatusPresent},
		},
	})
	if err != nil {
		return // rejecting duplicate students is an acceptable outcome
	}
	if len(outbox.appended) != 1 {
		t.Fatalf("emitted %d events, want 1", len(outbox.appended))
	}
	var got domain.AttendanceRecordedPayload
	if err := json.Unmarshal(outbox.appended[0].Payload, &got); err != nil {
		t.Fatalf("unmarshal AttendanceRecordedPayload: %v", err)
	}
	if slices.Contains(got.AbsentStudentIDs, "st1") {
		t.Errorf("absent_student_ids = %v, want st1 absent from the list: its stored status is PRESENT", got.AbsentStudentIDs)
	}
}

func TestRecordBatchAttendance_AdminDailyWithPeriodRefused(t *testing.T) {
	t.Parallel()
	attRepo := newMockAttendanceRepository()
	svc := newAttendanceServiceForTest(attRepo)

	for _, mode := range []domain.AttendanceMode{domain.ModeDaily, "daily", "Daily"} {
		_, err := svc.RecordBatchAttendance(context.Background(), adminCaller("school-1"), service.RecordBatchAttendanceDTO{
			ClassID: "cls-1", SectionID: "sec-1", Date: "2026-11-30",
			AttendanceMode: mode, PeriodID: "p1",
			Records: []service.BatchStudentStatusDTO{{StudentID: "st1", Status: domain.StatusPresent}},
		})
		if !errors.Is(err, domain.ErrDailyWithPeriod) {
			t.Errorf("admin DAILY(%q) with period_id: err = %v, want ErrDailyWithPeriod", mode, err)
		}
	}
	if len(attRepo.records) != 0 {
		t.Errorf("%d records stored, want 0", len(attRepo.records))
	}
}

func TestRecordBatchAttendance_NormalizesModeBeforeRulesAndStorage(t *testing.T) {
	t.Parallel()
	attRepo := newMockAttendanceRepository()
	svc := newAttendanceServiceForTest(attRepo)

	_, err := svc.RecordBatchAttendance(context.Background(), adminCaller("school-1"), service.RecordBatchAttendanceDTO{
		ClassID: "cls-1", SectionID: "sec-1", Date: "2026-11-30",
		AttendanceMode: "daily",
		Records:        []service.BatchStudentStatusDTO{{StudentID: "st1", Status: domain.StatusPresent}},
	})
	if err != nil {
		t.Fatalf("admin lowercase daily failed: %v", err)
	}
	if len(attRepo.records) != 1 {
		t.Fatalf("%d records stored, want 1", len(attRepo.records))
	}
	for _, rec := range attRepo.records {
		if rec.AttendanceMode != domain.ModeDaily {
			t.Errorf("stored mode = %q, want %q", rec.AttendanceMode, domain.ModeDaily)
		}
	}
}
