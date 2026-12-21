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
	"github.com/ratanachh/skool-management/pkg/tenantclient"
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
		{name: "period mode without a period_id is refused before any lookup", source: &fakeScopeSource{slots: slots("stf-2")}, wantErr: domain.ErrPeriodIDRequired},
		{name: "period mode without a period_id is refused even when the slot is free", source: &fakeScopeSource{slots: slots()}, wantErr: domain.ErrPeriodIDRequired},
		{name: "school admin may save period mode without a period_id", role: rbac.RoleSchoolAdmin, source: &fakeScopeSource{}},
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

	summary, err := svc.GetSectionAttendanceSummary(ctx, adminCaller(schoolID), "cls-10", "sec-10a", "2026-08-31")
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

	records, err := svc.ListAttendanceRecords(ctx, adminCaller(schoolID), "cls-10", "sec-10a", "2026-08-31", "period-02")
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

	stats, err := svc.GetStudentAttendanceStats(ctx, adminCaller(schoolID), "std-chronic-absent", "2026-08-01", "2026-08-31")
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
	svc := service.NewAttendanceService(attRepo, &mockAttendanceTxRunner{repo: attRepo}, &mockOutboxAppender{}).UseSubjectLookup(&fakeSubjectLookup{})
	const school = "school-att-1"

	if sum, err := svc.GetSchoolAttendanceSummary(ctx, adminCaller(school), "2026-06-01"); err != nil || sum == nil {
		t.Errorf("GetSchoolAttendanceSummary = (%+v, %v)", sum, err)
	}
	if alerts, err := svc.GetLowAttendanceAlerts(ctx, adminCaller(school), "c1", "sec1", 75.0); err != nil || len(alerts) != 0 {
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
		subjectID  string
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
			name:      "period mode preserves attendance_mode and period_id",
			mode:      domain.ModePeriod,
			periodID:  "period-02",
			subjectID: "sub-math",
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
			name:      "lowercase period attendance mode normalizes to PERIOD in event",
			mode:      domain.AttendanceMode("period"),
			periodID:  "period-02",
			subjectID: "sub-math",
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
			svc := service.NewAttendanceService(attRepo, &mockAttendanceTxRunner{repo: attRepo}, outbox).UseSubjectLookup(&fakeSubjectLookup{})

			_, err := svc.RecordBatchAttendance(context.Background(), adminCaller("school-att-evt"), service.RecordBatchAttendanceDTO{
				ClassID:        "cls-1",
				SectionID:      "sec-1",
				Date:           "2026-09-01",
				AttendanceMode: tt.mode,
				PeriodID:       tt.periodID,
				SubjectID:      tt.subjectID,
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
			svc := service.NewAttendanceService(attRepo, &mockAttendanceTxRunner{repo: attRepo}, outbox).UseSubjectLookup(&fakeSubjectLookup{})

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
	svc := service.NewAttendanceService(attRepo, &mockAttendanceTxRunner{repo: attRepo}, outbox).UseSubjectLookup(&fakeSubjectLookup{})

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

// -------------------------------------------------------------
// Date window and school time zone
// -------------------------------------------------------------

type fakeRegional struct {
	zone  string
	err   error
	calls int
}

func (f *fakeRegional) GetRegional(ctx context.Context, tenantID string) (*tenantclient.Regional, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return &tenantclient.Regional{Timezone: f.zone}, nil
}

type fakeYears struct {
	year *academicclient.CurrentYear
	err  error
}

func (f fakeYears) CurrentYear(ctx context.Context, schoolID string) (*academicclient.CurrentYear, error) {
	return f.year, f.err
}

var (
	// 06:30 on 15 Dec in Asia/Phnom_Penh is 23:30 UTC on 14 Dec.
	phnomPenhMorning = time.Date(2026, 12, 14, 23, 30, 0, 0, time.UTC)
	currentYear      = fakeYears{year: &academicclient.CurrentYear{Exists: true, StartDate: "2026-09-01", EndDate: "2027-08-31"}}
)

// windowService is an attendance service for one teacher of c1/s1 (subject m1) and pupil st1, with a
// calendar at clock now.
func windowService(repo *mockAttendanceRepository, regional service.RegionalSource, years service.AcademicYearSource, now time.Time) *service.AttendanceService {
	source := &fakeScopeSource{scope: &academicclient.TeacherScope{StaffID: "stf-1", Grants: []academicclient.TeacherGrant{{ClassID: "c1", SectionID: "s1", SubjectID: "m1", Source: "mapping"}}}}
	resolver := service.NewTeacherScopeResolver(source, fakeStudents{students: []memberclient.Student{{ID: "st1", SchoolID: "school-1", ClassID: "c1", SectionID: "s1", FirstName: "Dara"}}})
	calendar := service.NewAttendanceCalendar(regional, years).WithClock(func() time.Time { return now })
	return newAttendanceServiceForTest(repo).UseTeacherScope(resolver).UseCalendar(calendar)
}

func TestAttendanceDateWindowByRole(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		role    rbac.Role
		date    string
		years   service.AcademicYearSource
		wantErr error
	}{
		{name: "teacher today", role: rbac.RoleTeacher, date: "2026-12-15"},
		{name: "teacher today - 7", role: rbac.RoleTeacher, date: "2026-12-08"},
		{name: "teacher today - 8 is the admin's", role: rbac.RoleTeacher, date: "2026-12-07", wantErr: domain.ErrAttendanceTooOld},
		{name: "teacher tomorrow", role: rbac.RoleTeacher, date: "2026-12-16", wantErr: domain.ErrAttendanceFutureDate},
		{name: "teacher is not limited by the academic year lookup", role: rbac.RoleTeacher, date: "2026-12-10", years: fakeYears{err: errors.New("down")}},
		{name: "admin today - 8", role: rbac.RoleSchoolAdmin, date: "2026-12-07"},
		{name: "admin first day of the year", role: rbac.RoleSchoolAdmin, date: "2026-09-01"},
		{name: "admin before the year", role: rbac.RoleSchoolAdmin, date: "2026-08-31", wantErr: domain.ErrAttendanceOutsideYear},
		{name: "admin tomorrow", role: rbac.RoleSchoolAdmin, date: "2026-12-16", wantErr: domain.ErrAttendanceFutureDate},
		{name: "admin with no current year", role: rbac.RoleSchoolAdmin, date: "2026-12-10", years: fakeYears{err: academicclient.ErrNoCurrentYear}, wantErr: domain.ErrNoCurrentAcademicYear},
		{name: "admin when academic cannot answer", role: rbac.RoleSchoolAdmin, date: "2026-12-10", years: fakeYears{err: errors.New("down")}, wantErr: domain.ErrAcademicYearUnavailable},
		{name: "admin with no year source", role: rbac.RoleSchoolAdmin, date: "2026-12-10", years: nilYears{}, wantErr: domain.ErrAcademicYearUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			years := tt.years
			if years == nil {
				years = currentYear
			}
			if _, ok := years.(nilYears); ok {
				years = nil
			}
			repo := newMockAttendanceRepository()
			svc := windowService(repo, &fakeRegional{zone: "Asia/Phnom_Penh"}, years, phnomPenhMorning)
			_, err := svc.RecordBatchAttendance(context.Background(), service.Caller{SchoolID: "school-1", UserID: "usr-1", Role: tt.role}, service.RecordBatchAttendanceDTO{
				ClassID: "c1", SectionID: "s1", Date: tt.date, AttendanceMode: domain.ModeDaily,
				Records: []service.BatchStudentStatusDTO{{StudentID: "st1", Status: domain.StatusAbsent}},
			})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil && len(repo.records) != 0 {
				t.Errorf("%d records written on a refusal", len(repo.records))
			}
			if _, err := svc.GetRoster(context.Background(), service.Caller{SchoolID: "school-1", UserID: "usr-1", Role: tt.role}, service.RosterQuery{
				ClassID: "c1", SectionID: "s1", Date: tt.date, Mode: domain.ModeDaily,
			}); !errors.Is(err, tt.wantErr) {
				t.Errorf("roster err = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

// nilYears marks "no year source at all" in the table above.
type nilYears struct{}

func (nilYears) CurrentYear(ctx context.Context, schoolID string) (*academicclient.CurrentYear, error) {
	return nil, errors.New("unused")
}

// "Today" is the school's date in the zone it saved, else Asia/Phnom_Penh, never UTC.
func TestAttendanceTodayUsesTheSchoolsZone(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		regional *fakeRegional
		date     string
		wantErr  error
	}{
		{name: "06:30 in Phnom Penh is today there, not a future date", regional: &fakeRegional{zone: "Asia/Phnom_Penh"}, date: "2026-12-15"},
		{name: "a failed tenant lookup uses the Phnom Penh window", regional: &fakeRegional{err: errors.New("down")}, date: "2026-12-15"},
		{name: "no saved zone uses Phnom Penh", regional: &fakeRegional{zone: ""}, date: "2026-12-15"},
		{name: "a zone that does not load uses Phnom Penh", regional: &fakeRegional{zone: "Mars/Olympus"}, date: "2026-12-15"},
		{name: "a school in another zone uses it: still 14 Dec in New York", regional: &fakeRegional{zone: "America/New_York"}, date: "2026-12-15", wantErr: domain.ErrAttendanceFutureDate},
		{name: "and 14 Dec is today there", regional: &fakeRegional{zone: "America/New_York"}, date: "2026-12-14"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			svc := windowService(newMockAttendanceRepository(), tt.regional, currentYear, phnomPenhMorning)
			_, err := svc.RecordBatchAttendance(context.Background(), service.Caller{SchoolID: "school-1", UserID: "usr-1", Role: rbac.RoleTeacher}, service.RecordBatchAttendanceDTO{
				ClassID: "c1", SectionID: "s1", Date: tt.date, AttendanceMode: domain.ModeDaily,
				Records: []service.BatchStudentStatusDTO{{StudentID: "st1"}},
			})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

// A batch with no date records the school's today, not the server's.
func TestBatchWithoutDateRecordsTheSchoolsToday(t *testing.T) {
	t.Parallel()
	repo := newMockAttendanceRepository()
	svc := windowService(repo, &fakeRegional{zone: "Asia/Phnom_Penh"}, currentYear, phnomPenhMorning)
	result, err := svc.RecordBatchAttendance(context.Background(), service.Caller{SchoolID: "school-1", UserID: "usr-1", Role: rbac.RoleTeacher}, service.RecordBatchAttendanceDTO{
		ClassID: "c1", SectionID: "s1", AttendanceMode: domain.ModeDaily, Records: []service.BatchStudentStatusDTO{{StudentID: "st1"}},
	})
	if err != nil || result.Date != "2026-12-15" {
		t.Fatalf("result = %+v, err = %v, want the school's date 2026-12-15", result, err)
	}
}

// The school's zone is cached for at most 5 minutes.
func TestSchoolZoneIsCachedFiveMinutes(t *testing.T) {
	t.Parallel()
	regional := &fakeRegional{zone: "Asia/Phnom_Penh"}
	now := phnomPenhMorning
	calendar := service.NewAttendanceCalendar(regional, currentYear).WithClock(func() time.Time { return now })
	ctx := context.Background()
	calendar.Today(ctx, "school-1")
	now = now.Add(4 * time.Minute)
	calendar.Today(ctx, "school-1")
	if regional.calls != 1 {
		t.Fatalf("lookups within 5 minutes = %d, want 1", regional.calls)
	}
	calendar.Today(ctx, "school-2")
	if regional.calls != 2 {
		t.Fatalf("another school is looked up on its own: %d lookups, want 2", regional.calls)
	}
	now = now.Add(2 * time.Minute)
	calendar.Today(ctx, "school-1")
	if regional.calls != 3 {
		t.Fatalf("lookups after 6 minutes = %d, want 3", regional.calls)
	}
}

// -------------------------------------------------------------
// Roster
// -------------------------------------------------------------

func rosterPupils() []memberclient.Student {
	return []memberclient.Student{
		{ID: "st-b", SchoolID: "school-1", ClassID: "c1", SectionID: "s1", FirstName: "Bopha", RollNumber: 2, Status: "ENROLLED"},
		{ID: "st-a", SchoolID: "school-1", ClassID: "c1", SectionID: "s1", FirstName: "Arun", RollNumber: 10, Status: "ENROLLED"},
		{ID: "st-c", SchoolID: "school-1", ClassID: "c1", SectionID: "s1", FirstName: "Chan", Status: "PROMOTED"},
		{ID: "st-n", SchoolID: "school-1", ClassID: "c1", SectionID: "s1", FirstName: "Aaron", Status: "RETAINED"},
		{ID: "st-left", SchoolID: "school-1", ClassID: "c1", SectionID: "s1", FirstName: "Left", Status: "WITHDRAWN"},
		{ID: "st-grad", SchoolID: "school-1", ClassID: "c1", SectionID: "s1", FirstName: "Grad", Status: "GRADUATED"},
		{ID: "st-susp", SchoolID: "school-1", ClassID: "c1", SectionID: "s1", FirstName: "Susp", Status: "SUSPENDED"},
		{ID: "st-s2", SchoolID: "school-1", ClassID: "c1", SectionID: "s2", FirstName: "Other", Status: "ENROLLED"},
		{ID: "st-x", SchoolID: "school-2", ClassID: "c1", SectionID: "s1", FirstName: "Elsewhere", Status: "ENROLLED"},
	}
}

func rosterService(repo *mockAttendanceRepository, scope *academicclient.TeacherScope, pupils []memberclient.Student, source *fakeScopeSource) *service.AttendanceService {
	if source == nil {
		source = &fakeScopeSource{}
	}
	source.scope = scope
	resolver := service.NewTeacherScopeResolver(source, fakeStudents{students: pupils})
	calendar := service.NewAttendanceCalendar(&fakeRegional{zone: "Asia/Phnom_Penh"}, currentYear).WithClock(func() time.Time { return phnomPenhMorning })
	return newAttendanceServiceForTest(repo).UseTeacherScope(resolver).UseCalendar(calendar)
}

func TestRosterListsActivePupilsByRollThenNameWithSavedStatus(t *testing.T) {
	t.Parallel()
	repo := newMockAttendanceRepository()
	teacher := &academicclient.TeacherScope{StaffID: "stf-1", Grants: []academicclient.TeacherGrant{{ClassID: "c1", SectionID: "s1", SubjectID: "m1", Source: "mapping"}}}
	svc := rosterService(repo, teacher, rosterPupils(), nil)
	caller := service.Caller{SchoolID: "school-1", UserID: "usr-1", Role: rbac.RoleTeacher}
	q := service.RosterQuery{ClassID: "c1", SectionID: "s1", Date: "2026-12-15", Mode: "daily"}

	roster, err := svc.GetRoster(context.Background(), caller, q)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, p := range roster.Students {
		order = append(order, p.StudentID+"/"+p.RollNumber+"/"+string(p.Status))
	}
	want := []string{"st-b/02/PRESENT", "st-a/10/PRESENT", "st-n//PRESENT", "st-c//PRESENT"}
	if !slices.Equal(order, want) || roster.AlreadySaved || roster.Mode != domain.ModeDaily {
		t.Fatalf("roster = %v saved %v mode %s, want %v unsaved DAILY", order, roster.AlreadySaved, roster.Mode, want)
	}

	// Save one register, then read it back; a PERIOD register of the same day is another register.
	if _, err := svc.RecordBatchAttendance(context.Background(), caller, service.RecordBatchAttendanceDTO{
		ClassID: "c1", SectionID: "s1", Date: "2026-12-15", AttendanceMode: domain.ModeDaily,
		Records: []service.BatchStudentStatusDTO{{StudentID: "st-a", Status: domain.StatusAbsent}, {StudentID: "st-b", Status: domain.StatusLate}},
	}); err != nil {
		t.Fatal(err)
	}
	roster, err = svc.GetRoster(context.Background(), caller, q)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]domain.AttendanceStatus{}
	for _, p := range roster.Students {
		got[p.StudentID] = p.Status
	}
	if !roster.AlreadySaved || got["st-a"] != domain.StatusAbsent || got["st-b"] != domain.StatusLate || got["st-c"] != domain.StatusPresent {
		t.Errorf("after save: saved %v statuses %v", roster.AlreadySaved, got)
	}
	period, err := svc.GetRoster(context.Background(), caller, service.RosterQuery{ClassID: "c1", SectionID: "s1", Date: "2026-12-15", Mode: domain.ModePeriod, SubjectID: "m1"})
	if err != nil || period.AlreadySaved {
		t.Errorf("the PERIOD register must not show the DAILY save: %+v, %v", period, err)
	}
}

func TestRosterRefusals(t *testing.T) {
	t.Parallel()
	teacher := &academicclient.TeacherScope{StaffID: "stf-1", Grants: []academicclient.TeacherGrant{{ClassID: "c1", SectionID: "s1", SubjectID: "m1", Source: "mapping"}}}
	noSections := []memberclient.Student{{ID: "st-1", SchoolID: "school-1", ClassID: "c9", FirstName: "Solo", Status: "ENROLLED"}}
	wholeClassNoSections := &academicclient.TeacherScope{StaffID: "stf-1", Grants: []academicclient.TeacherGrant{{ClassID: "c9", SubjectID: "m1", Source: "mapping"}}}
	slots := func(teachers ...string) *academicclient.PeriodSlots {
		out := &academicclient.PeriodSlots{PeriodExists: true, Slots: []academicclient.PeriodSlot{}}
		for _, id := range teachers {
			out.Slots = append(out.Slots, academicclient.PeriodSlot{TeacherID: id})
		}
		return out
	}
	tests := []struct {
		name    string
		role    rbac.Role
		scope   *academicclient.TeacherScope
		pupils  []memberclient.Student
		source  *fakeScopeSource
		query   service.RosterQuery
		wantErr error
		wantN   int
	}{
		{name: "another section of the class", query: service.RosterQuery{ClassID: "c1", SectionID: "s2"}, wantErr: domain.ErrOutOfScope},
		{name: "a class of another school, or unknown", query: service.RosterQuery{ClassID: "c-other", SectionID: "s1"}, wantErr: domain.ErrClassNotFound},
		{name: "an unknown section", query: service.RosterQuery{ClassID: "c1", SectionID: "s-none"}, wantErr: domain.ErrClassNotFound},
		{name: "admin of another school's class", role: rbac.RoleSchoolAdmin, query: service.RosterQuery{ClassID: "c-other", SectionID: "s1"}, wantErr: domain.ErrClassNotFound},
		{name: "no section on a class with sections", query: service.RosterQuery{ClassID: "c1", SectionID: ""}, wantErr: domain.ErrSectionRequired},
		{name: "a class with no sections, no section", scope: wholeClassNoSections, pupils: noSections, query: service.RosterQuery{ClassID: "c9", SectionID: ""}, wantN: 1},
		{name: "no class", query: service.RosterQuery{SectionID: "s1"}, wantErr: domain.ErrInvalidClassOrSection},
		{name: "a date in another spelling", query: service.RosterQuery{ClassID: "c1", SectionID: "s1", Date: "15/12/2026"}, wantErr: domain.ErrInvalidAttendanceDate},
		{name: "bad mode", query: service.RosterQuery{ClassID: "c1", SectionID: "s1", Mode: "WEEKLY"}, wantErr: domain.ErrInvalidAttendanceMode},
		{name: "daily with a period", query: service.RosterQuery{ClassID: "c1", SectionID: "s1", Mode: domain.ModeDaily, PeriodID: "p1"}, wantErr: domain.ErrDailyWithPeriod},
		{name: "period without a subject", query: service.RosterQuery{ClassID: "c1", SectionID: "s1", Mode: domain.ModePeriod}, wantErr: domain.ErrPeriodSubjectRequired},
		{name: "period of a subject not taught", query: service.RosterQuery{ClassID: "c1", SectionID: "s1", Mode: domain.ModePeriod, SubjectID: "m2"}, wantErr: domain.ErrOutOfScope},
		{name: "own period", source: &fakeScopeSource{slots: slots("stf-1")}, query: service.RosterQuery{ClassID: "c1", SectionID: "s1", Mode: domain.ModePeriod, SubjectID: "m1", PeriodID: "p1"}, wantN: 4},
		{name: "another teacher's period", source: &fakeScopeSource{slots: slots("stf-2")}, query: service.RosterQuery{ClassID: "c1", SectionID: "s1", Mode: domain.ModePeriod, SubjectID: "m1", PeriodID: "p1"}, wantErr: domain.ErrOutOfScope},
		{name: "a period the timetable cannot decide", source: &fakeScopeSource{slotsErr: &academicclient.PeriodUndecidedError{Reason: academicclient.PeriodDateOutsideTerms}}, query: service.RosterQuery{ClassID: "c1", SectionID: "s1", Mode: domain.ModePeriod, SubjectID: "m1", PeriodID: "p1"}, wantErr: domain.ErrPeriodDateOutsideTerms},
		{name: "a class with no pupils at all", pupils: []memberclient.Student{}, query: service.RosterQuery{ClassID: "c1", SectionID: "s1"}, wantErr: domain.ErrClassNotFound},
		{name: "scope cannot be resolved", source: &fakeScopeSource{err: errors.New("down")}, query: service.RosterQuery{ClassID: "c1", SectionID: "s1"}, wantErr: domain.ErrScopeUnavailable},
		{name: "admin reads any section", role: rbac.RoleSchoolAdmin, query: service.RosterQuery{ClassID: "c1", SectionID: "s2"}, wantN: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			role := tt.role
			if role == "" {
				role = rbac.RoleTeacher
			}
			scope := tt.scope
			if scope == nil {
				scope = teacher
			}
			pupils := tt.pupils
			if pupils == nil {
				pupils = rosterPupils()
			}
			q := tt.query
			if q.Date == "" {
				q.Date = "2026-12-15"
			}
			source := tt.source
			if source != nil && source.err != nil {
				// The scope lookup fails: the resolver reads err, not scope.
				svc := rosterService(newMockAttendanceRepository(), nil, pupils, source)
				source.scope = nil
				_, err := svc.GetRoster(context.Background(), service.Caller{SchoolID: "school-1", UserID: "usr-1", Role: role}, q)
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				return
			}
			svc := rosterService(newMockAttendanceRepository(), scope, pupils, source)
			roster, err := svc.GetRoster(context.Background(), service.Caller{SchoolID: "school-1", UserID: "usr-1", Role: role}, q)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if err == nil && len(roster.Students) != tt.wantN {
				t.Errorf("%d pupils, want %d", len(roster.Students), tt.wantN)
			}
		})
	}
}

// A member-service failure is a 503, never an empty roster.
func TestRosterFailsClosedWhenPupilsCannotBeListed(t *testing.T) {
	t.Parallel()
	teacher := &academicclient.TeacherScope{StaffID: "stf-1", Grants: []academicclient.TeacherGrant{{ClassID: "c1", SectionID: "s1", SubjectID: "m1", Source: "mapping"}}}
	resolver := service.NewTeacherScopeResolver(&fakeScopeSource{scope: teacher}, fakeStudents{err: errors.New("down")})
	svc := newAttendanceServiceForTest(newMockAttendanceRepository()).UseTeacherScope(resolver)
	_, err := svc.GetRoster(context.Background(), service.Caller{SchoolID: "school-1", UserID: "usr-1", Role: rbac.RoleTeacher}, service.RosterQuery{ClassID: "c1", SectionID: "s1", Date: "2026-12-15"})
	if !errors.Is(err, domain.ErrScopeUnavailable) {
		t.Fatalf("err = %v, want ErrScopeUnavailable", err)
	}
}

func TestAttendanceRefusalReasonNamesEachCause(t *testing.T) {
	t.Parallel()
	for err, want := range map[error]string{
		domain.ErrPeriodNoCurrentYear:                   "no_current_year",
		domain.ErrPeriodDateOutsideTerms:                "date_outside_terms",
		domain.ErrPeriodSlotOtherTermOrYear:             "slot_other_term_or_year",
		domain.ErrPeriodUndecided:                       "period_undecided",
		domain.ErrAttendanceFutureDate:                  "future_date",
		domain.ErrAttendanceTooOld:                      "older_than_window",
		domain.ErrAttendanceOutsideYear:                 "outside_academic_year",
		domain.ErrNoCurrentAcademicYear:                 "no_current_academic_year",
		domain.ErrAcademicYearUnavailable:               "academic_year_unavailable",
		fmt.Errorf("x: %w", domain.ErrScopeUnavailable): "scope_unavailable",
		domain.ErrOutOfScope:                            "out_of_scope",
		domain.ErrStudentNotInClass:                     "",
	} {
		if got := service.AttendanceRefusalReason(err); got != want {
			t.Errorf("%v: reason %q, want %q", err, got, want)
		}
	}
}

// With no date the roster is the school's today, and it names the caller's date window for the page.
func TestRosterDefaultsToTheSchoolsTodayAndNamesTheWindow(t *testing.T) {
	t.Parallel()
	teacher := &academicclient.TeacherScope{StaffID: "stf-1", Grants: []academicclient.TeacherGrant{{ClassID: "c1", SectionID: "s1", SubjectID: "m1", Source: "mapping"}}}
	tests := []struct {
		role             rbac.Role
		wantMin, wantMax string
	}{
		{role: rbac.RoleTeacher, wantMin: "2026-12-08", wantMax: "2026-12-15"},
		{role: rbac.RoleSchoolAdmin, wantMin: "2026-09-01", wantMax: "2026-12-15"},
	}
	for _, tt := range tests {
		svc := rosterService(newMockAttendanceRepository(), teacher, rosterPupils(), nil)
		roster, err := svc.GetRoster(context.Background(), service.Caller{SchoolID: "school-1", UserID: "usr-1", Role: tt.role}, service.RosterQuery{ClassID: "c1", SectionID: "s1"})
		if err != nil {
			t.Fatal(err)
		}
		if roster.Date != "2026-12-15" || roster.MinDate != tt.wantMin || roster.MaxDate != tt.wantMax {
			t.Errorf("%s: date %s window %s..%s, want 2026-12-15 %s..%s", tt.role, roster.Date, roster.MinDate, roster.MaxDate, tt.wantMin, tt.wantMax)
		}
	}
	// An admin's window ends with the academic year when the year ended before today.
	calendar := service.NewAttendanceCalendar(&fakeRegional{zone: "Asia/Phnom_Penh"}, fakeYears{year: &academicclient.CurrentYear{Exists: true, StartDate: "2026-01-05", EndDate: "2026-12-10"}}).
		WithClock(func() time.Time { return phnomPenhMorning })
	window, err := calendar.Window(context.Background(), "school-1", rbac.RoleSchoolAdmin)
	if err != nil || window.Max != "2026-12-10" {
		t.Errorf("window %+v, %v; want it to end 2026-12-10", window, err)
	}
	if _, err := calendar.CheckDate(context.Background(), "school-1", rbac.RoleSchoolAdmin, "2026-12-12"); !errors.Is(err, domain.ErrAttendanceOutsideYear) {
		t.Errorf("a date after the year's end: %v, want ErrAttendanceOutsideYear", err)
	}
}

// A teacher's section summary, school summary and low-attendance alerts count only the records
// the teacher may read: DAILY records of the section and PERIOD records of the subjects they teach
// there. A head teacher of the section counts every record of it.
func TestTeacherAttendanceAggregatesCountOnlyReadableRecords(t *testing.T) {
	t.Parallel()
	const school, day = "school-agg", "2026-12-01"
	base := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	rec := func(id string, student string, class string, mode domain.AttendanceMode, period string, subject string, status domain.AttendanceStatus, minute int) *domain.AttendanceRecord {
		return &domain.AttendanceRecord{
			ID: id, SchoolID: school, StudentID: student, ClassID: class, SectionID: "s1", Date: day,
			AttendanceMode: mode, PeriodID: period, SubjectID: subject, Status: status,
			CreatedAt: base.Add(time.Duration(minute) * time.Minute),
		}
	}
	seed := []*domain.AttendanceRecord{
		rec("r1", "st1", "c1", domain.ModePeriod, "p2", "m2", domain.StatusPresent, 0),
		rec("r2", "st1", "c1", domain.ModeDaily, "", "", domain.StatusAbsent, 5),
		rec("r3", "st2", "c1", domain.ModePeriod, "p2", "m2", domain.StatusPresent, 0),
		rec("r4", "st3", "c1", domain.ModePeriod, "p1", "m1", domain.StatusLate, 1),
		rec("r5", "st4", "c2", domain.ModeDaily, "", "", domain.StatusAbsent, 0),
	}
	subjectTeacher := []academicclient.TeacherGrant{{ClassID: "c1", SectionID: "s1", SubjectID: "m1", Source: "mapping"}}
	headTeacher := []academicclient.TeacherGrant{{ClassID: "c1", SectionID: "s1", Source: "head_teacher"}}
	tests := []struct {
		name        string
		grants      []academicclient.TeacherGrant
		wantSection domain.AttendanceSummary
		wantSchool  domain.AttendanceSummary
		wantAlerts  map[string]int
	}{
		{
			name:        "subject teacher counts DAILY and their own subject's PERIOD records",
			grants:      subjectTeacher,
			wantSection: domain.AttendanceSummary{TotalStudents: 2, AbsentCount: 1, LateCount: 1},
			wantSchool:  domain.AttendanceSummary{TotalStudents: 2, AbsentCount: 1, LateCount: 1},
			wantAlerts:  map[string]int{"st1": 1},
		},
		{
			name:        "head teacher counts every record of the section",
			grants:      headTeacher,
			wantSection: domain.AttendanceSummary{TotalStudents: 4, PresentCount: 2, AbsentCount: 1, LateCount: 1},
			wantSchool:  domain.AttendanceSummary{TotalStudents: 3, PresentCount: 1, AbsentCount: 1, LateCount: 1},
			wantAlerts:  map[string]int{"st1": 2},
		},
	}
	counts := func(s domain.AttendanceSummary) [6]int {
		return [6]int{s.TotalStudents, s.PresentCount, s.AbsentCount, s.LateCount, s.ExcusedCount, s.HalfDayCount}
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockAttendanceRepository()
			for _, r := range seed {
				copyR := *r
				repo.records[r.ID] = &copyR
			}
			source := &fakeScopeSource{scope: &academicclient.TeacherScope{StaffID: "stf-1", Grants: tt.grants}}
			resolver := service.NewTeacherScopeResolver(source, fakeStudents{})
			svc := newAttendanceServiceForTest(repo).UseTeacherScope(resolver)
			caller := service.Caller{SchoolID: school, UserID: "usr-1", Role: rbac.RoleTeacher}
			ctx := context.Background()

			section, err := svc.GetSectionAttendanceSummary(ctx, caller, "c1", "s1", day)
			if err != nil {
				t.Fatalf("section summary: %v", err)
			}
			if counts(*section) != counts(tt.wantSection) {
				t.Errorf("section summary = %+v, want counts %+v", *section, tt.wantSection)
			}

			school, err := svc.GetSchoolAttendanceSummary(ctx, caller, day)
			if err != nil {
				t.Fatalf("school summary: %v", err)
			}
			if len(school.Sections) != 1 || school.Sections[0].ClassID != "c1" || school.Sections[0].SectionID != "s1" {
				t.Fatalf("school summary sections = %+v, want c1/s1 only", school.Sections)
			}
			if counts(*school.Sections[0]) != counts(tt.wantSchool) || counts(school.Total) != counts(tt.wantSchool) {
				t.Errorf("school summary = %+v (total %+v), want counts %+v", *school.Sections[0], school.Total, tt.wantSchool)
			}

			alerts, err := svc.GetLowAttendanceAlerts(ctx, caller, "", "", 75)
			if err != nil {
				t.Fatalf("alerts: %v", err)
			}
			got := map[string]int{}
			for _, a := range alerts {
				got[a.StudentID] = a.TotalDays
			}
			if fmt.Sprint(got) != fmt.Sprint(tt.wantAlerts) {
				t.Errorf("alerts total days per pupil = %v, want %v", got, tt.wantAlerts)
			}
		})
	}
}

// A teacher's school summary counts each pupil once a day: their DAILY record, otherwise the
// earliest created PERIOD record, and between PERIOD records created at the same time the lower ID.
func TestTeacherSchoolSummaryPicksOneRecordPerPupilDay(t *testing.T) {
	t.Parallel()
	const school, day = "school-tie", "2026-12-02"
	at := time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)
	rec := func(id string, mode domain.AttendanceMode, period string, status domain.AttendanceStatus, created time.Time) *domain.AttendanceRecord {
		return &domain.AttendanceRecord{
			ID: id, SchoolID: school, StudentID: "st1", ClassID: "c1", SectionID: "s1", Date: day,
			AttendanceMode: mode, PeriodID: period, SubjectID: "m-" + period, Status: status, CreatedAt: created,
		}
	}
	tests := []struct {
		name    string
		records []*domain.AttendanceRecord
		want    domain.AttendanceStatus
	}{
		{
			name: "same creation time: the lower ID counts",
			records: []*domain.AttendanceRecord{
				rec("r-b", domain.ModePeriod, "p1", domain.StatusPresent, at),
				rec("r-a", domain.ModePeriod, "p2", domain.StatusAbsent, at),
			},
			want: domain.StatusAbsent,
		},
		{
			name: "earlier creation counts before a lower ID",
			records: []*domain.AttendanceRecord{
				rec("r-a", domain.ModePeriod, "p1", domain.StatusAbsent, at.Add(time.Minute)),
				rec("r-b", domain.ModePeriod, "p2", domain.StatusLate, at),
			},
			want: domain.StatusLate,
		},
		{
			name: "DAILY counts before an earlier PERIOD record",
			records: []*domain.AttendanceRecord{
				rec("r-a", domain.ModePeriod, "p1", domain.StatusAbsent, at),
				rec("r-b", domain.ModeDaily, "", domain.StatusExcused, at.Add(time.Hour)),
			},
			want: domain.StatusExcused,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockAttendanceRepository()
			for _, r := range tt.records {
				repo.records[r.ID] = r
			}
			head := []academicclient.TeacherGrant{{ClassID: "c1", SectionID: "s1", Source: "head_teacher"}}
			source := &fakeScopeSource{scope: &academicclient.TeacherScope{StaffID: "stf-1", Grants: head}}
			svc := newAttendanceServiceForTest(repo).UseTeacherScope(service.NewTeacherScopeResolver(source, fakeStudents{}))
			caller := service.Caller{SchoolID: school, UserID: "usr-1", Role: rbac.RoleTeacher}

			summary, err := svc.GetSchoolAttendanceSummary(context.Background(), caller, day)
			if err != nil {
				t.Fatalf("school summary: %v", err)
			}
			want := domain.AttendanceSummary{TotalStudents: 1}
			countStatusForTest(&want, tt.want)
			got := summary.Total
			if got.TotalStudents != want.TotalStudents || got.PresentCount != want.PresentCount || got.AbsentCount != want.AbsentCount ||
				got.LateCount != want.LateCount || got.ExcusedCount != want.ExcusedCount {
				t.Errorf("total = %+v, want the %s record counted once", got, tt.want)
			}
		})
	}
}

func countStatusForTest(s *domain.AttendanceSummary, status domain.AttendanceStatus) {
	switch status {
	case domain.StatusPresent:
		s.PresentCount++
	case domain.StatusAbsent:
		s.AbsentCount++
	case domain.StatusLate:
		s.LateCount++
	case domain.StatusExcused:
		s.ExcusedCount++
	}
}

// A period record naming a subject academic-service has archived is refused with "subject is
// archived", and one it does not return for the school (unknown, or another school's) with
// domain.ErrSubjectUnknown; nothing is written. A failed lookup, or none, refuses it too. A period
// record from an admin with an empty or whitespace subject is domain.ErrPeriodSubjectRequired. A daily
// record names no subject and needs no lookup.
func TestRecordBatchAttendanceRefusesAnArchivedOrUnknownSubjectAndFailsClosed(t *testing.T) {
	t.Parallel()
	const schoolID = "tenant-archived-subject"
	tests := []struct {
		name      string
		mode      domain.AttendanceMode
		subjectID string
		lookup    service.SubjectLookup // nil: none configured
		wantErr   error
	}{
		{name: "an active subject is recorded", mode: domain.ModePeriod, subjectID: "sub-math", lookup: &fakeSubjectLookup{}},
		{name: "an archived subject is refused", mode: domain.ModePeriod, subjectID: "sub-archived", lookup: &fakeSubjectLookup{}, wantErr: domain.ErrSubjectArchived},
		{name: "an unknown subject is refused", mode: domain.ModePeriod, subjectID: "sub-unknown", lookup: &fakeSubjectLookup{}, wantErr: domain.ErrSubjectUnknown},
		{name: "another school's subject is refused like an unknown one", mode: domain.ModePeriod, subjectID: foreignSubjectID, lookup: &fakeSubjectLookup{}, wantErr: domain.ErrSubjectUnknown},
		{name: "a failed lookup refuses", mode: domain.ModePeriod, subjectID: "sub-math", lookup: &fakeSubjectLookup{err: academicclient.ErrUnavailable}, wantErr: domain.ErrSubjectUnavailable},
		{name: "no lookup refuses", mode: domain.ModePeriod, subjectID: "sub-math", wantErr: domain.ErrSubjectUnavailable},
		{name: "a daily record needs no lookup", mode: domain.ModeDaily},
		{name: "a period record with an empty subject is refused", mode: domain.ModePeriod, subjectID: "", lookup: &fakeSubjectLookup{}, wantErr: domain.ErrPeriodSubjectRequired},
		{name: "a period record with a whitespace subject is refused", mode: domain.ModePeriod, subjectID: " \t ", lookup: &fakeSubjectLookup{}, wantErr: domain.ErrPeriodSubjectRequired},
		{name: "a daily record with a whitespace subject is recorded without one", mode: domain.ModeDaily, subjectID: "  ", lookup: &fakeSubjectLookup{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			repo := newMockAttendanceRepository()
			svc := service.NewAttendanceService(repo, &mockAttendanceTxRunner{repo: repo}, &mockOutboxAppender{})
			if tt.lookup != nil {
				svc.UseSubjectLookup(tt.lookup)
			}
			periodID := ""
			if tt.mode == domain.ModePeriod {
				periodID = "period-02"
			}
			_, err := svc.RecordBatchAttendance(ctx, adminCaller(schoolID), service.RecordBatchAttendanceDTO{
				ClassID: "cls-10", SectionID: "sec-10a", Date: "2026-08-31", AttendanceMode: tt.mode,
				PeriodID: periodID, SubjectID: tt.subjectID,
				Records: []service.BatchStudentStatusDTO{{StudentID: "std-01", Status: domain.StatusPresent}},
			})
			if !errors.Is(err, tt.wantErr) || (tt.wantErr == nil && err != nil) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			records, listErr := svc.ListAttendanceRecords(ctx, adminCaller(schoolID), "cls-10", "sec-10a", "2026-08-31", periodID)
			if listErr != nil {
				t.Fatal(listErr)
			}
			if want := map[bool]int{true: 1, false: 0}[tt.wantErr == nil]; len(records) != want {
				t.Errorf("stored records = %d, want %d", len(records), want)
			}
		})
	}
}
