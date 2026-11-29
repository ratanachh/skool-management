package assessment_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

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

func TestPeriodRuleNeedsStaffID(t *testing.T) {
	t.Parallel()
	if domain.DenyScope().CanTakePeriod(nil) || domain.DenyScope().CanTakePeriod([]string{""}) {
		t.Error("a scope with no staff ID must hold no period, free or unassigned")
	}
	if !domain.AdminScope().CanTakePeriod([]string{"stf-2"}) {
		t.Error("the admin scope bypasses the slot rule")
	}
}
