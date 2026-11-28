package assessment_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

func TestScopeRules(t *testing.T) {
	t.Parallel()
	teacher := domain.NewTeacherScope("stf-1", []domain.ScopeGrant{
		{ClassID: "c1", SectionID: "s1", SubjectID: "m1", Source: domain.GrantSourceMapping},
		{ClassID: "c1", SectionID: "", SubjectID: "m2", Source: domain.GrantSourceMapping},
		{ClassID: "c2", SectionID: "s3", SubjectID: "", Source: domain.GrantSourceHeadTeacher},
		{ClassID: "c3", SectionID: "s5", SubjectID: "m1", Source: domain.GrantSourceTimetable},
		{ClassID: "c4", SectionID: "", SubjectID: "", Source: domain.GrantSourceHeadTeacher}, // malformed: dropped
		{ClassID: "c4", SectionID: "s7", SubjectID: "", Source: domain.GrantSourceMapping},   // malformed: dropped
	}, []domain.ScopeClassSubject{{ClassID: "c1", SubjectID: "m2"}})
	noStaff := domain.NewTeacherScope("", []domain.ScopeGrant{{ClassID: "c1", SectionID: "s1", SubjectID: "m1", Source: domain.GrantSourceMapping}}, nil)

	tests := []struct {
		name  string
		scope domain.Scope
		check func(domain.Scope) bool
		want  bool
	}{
		{"section mapping covers its section", teacher, func(s domain.Scope) bool { return s.CanTeach("c1", "s1", "m1") }, true},
		{"section mapping does not cover another section", teacher, func(s domain.Scope) bool { return s.CanTeach("c1", "s2", "m1") }, false},
		{"empty section grant covers every section", teacher, func(s domain.Scope) bool { return s.CanTeach("c1", "s9", "m2") }, true},
		{"another subject is not covered", teacher, func(s domain.Scope) bool { return s.CanTeach("c1", "s1", "m3") }, false},
		{"another class is not covered", teacher, func(s domain.Scope) bool { return s.CanTeach("c9", "s1", "m1") }, false},
		{"timetable grant teaches", teacher, func(s domain.Scope) bool { return s.CanTeach("c3", "s5", "m1") }, true},
		{"head teacher does not teach", teacher, func(s domain.Scope) bool { return s.CanTeach("c2", "s3", "") }, false},
		{"malformed grants are dropped", teacher, func(s domain.Scope) bool { return s.CanTakeAttendance("c4", "s7", domain.ModeDaily, "") }, false},
		{"any section: held in one section", teacher, func(s domain.Scope) bool { return s.CanTeachInAnySection("c1", "m1") }, true},
		{"any section: not held", teacher, func(s domain.Scope) bool { return s.CanTeachInAnySection("c2", "m1") }, false},
		{"whole class: listed", teacher, func(s domain.Scope) bool { return s.CanTeachWholeClass("c1", "m2") }, true},
		{"whole class: one section only", teacher, func(s domain.Scope) bool { return s.CanTeachWholeClass("c1", "m1") }, false},
		{"DAILY: head teacher", teacher, func(s domain.Scope) bool { return s.CanTakeAttendance("c2", "s3", domain.ModeDaily, "") }, true},
		{"DAILY: head teacher of another section", teacher, func(s domain.Scope) bool { return s.CanTakeAttendance("c2", "s4", domain.ModeDaily, "") }, false},
		{"DAILY: subject teacher of the section", teacher, func(s domain.Scope) bool { return s.CanTakeAttendance("c1", "s1", domain.ModeDaily, "") }, true},
		{"DAILY: whole-class subject teacher", teacher, func(s domain.Scope) bool { return s.CanTakeAttendance("c1", "s2", domain.ModeDaily, "") }, true},
		{"DAILY: another class", teacher, func(s domain.Scope) bool { return s.CanTakeAttendance("c9", "s1", domain.ModeDaily, "") }, false},
		{"PERIOD: taught subject", teacher, func(s domain.Scope) bool { return s.CanTakeAttendance("c1", "s1", domain.ModePeriod, "m1") }, true},
		{"PERIOD: untaught subject", teacher, func(s domain.Scope) bool { return s.CanTakeAttendance("c1", "s1", domain.ModePeriod, "m3") }, false},
		{"PERIOD: no subject", teacher, func(s domain.Scope) bool { return s.CanTakeAttendance("c1", "s1", domain.ModePeriod, "") }, false},
		{"PERIOD: head teacher only", teacher, func(s domain.Scope) bool { return s.CanTakeAttendance("c2", "s3", domain.ModePeriod, "m1") }, false},
		{"unknown mode", teacher, func(s domain.Scope) bool { return s.CanTakeAttendance("c1", "s1", "WEEKLY", "m1") }, false},
		{"no staff ID holds nothing", noStaff, func(s domain.Scope) bool { return s.CanTeach("c1", "s1", "m1") }, false},
		{"deny scope holds nothing", domain.DenyScope(), func(s domain.Scope) bool { return s.CanTakeAttendance("c1", "s1", domain.ModeDaily, "") }, false},
		{"deny scope is not admin", domain.DenyScope(), func(s domain.Scope) bool { return s.IsAdmin() }, false},
		{"admin teaches anything", domain.AdminScope(), func(s domain.Scope) bool { return s.CanTeach("c9", "s9", "m9") }, true},
		{"admin takes any attendance", domain.AdminScope(), func(s domain.Scope) bool { return s.CanTakeAttendance("c9", "s9", domain.ModePeriod, "m9") }, true},
		{"admin whole class", domain.AdminScope(), func(s domain.Scope) bool { return s.CanTeachWholeClass("c9", "m9") }, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.check(tt.scope); got != tt.want {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
	if teacher.StaffID() != "stf-1" || domain.AdminScope().StaffID() != "" || noStaff.StaffID() != "" {
		t.Error("StaffID: want the teacher's own, and empty for admin and staffless scopes")
	}
}

// fakeScopeSource counts lookups and answers with scope or err, after delay.
type fakeScopeSource struct {
	scope *academicclient.TeacherScope
	err   error
	delay time.Duration
	calls int

	slots      *academicclient.PeriodSlots
	slotsErr   error
	slotsCalls int
}

func (f *fakeScopeSource) PeriodSlots(ctx context.Context, schoolID string, periodID string, classID string, sectionID string, date string) (*academicclient.PeriodSlots, error) {
	f.slotsCalls++
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.slots, f.slotsErr
}

func (f *fakeScopeSource) TeacherScope(ctx context.Context, schoolID string, userID string) (*academicclient.TeacherScope, error) {
	f.calls++
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.scope, f.err
}

type fakeStudents struct {
	students []memberclient.Student
	err      error
}

func (f fakeStudents) ListStudents(ctx context.Context, schoolID string, classID string, sectionID string, status string) ([]memberclient.Student, error) {
	return f.students, f.err
}

func TestTeacherScopeResolver_Resolve(t *testing.T) {
	t.Parallel()
	granted := &academicclient.TeacherScope{StaffID: "stf-1", Grants: []academicclient.TeacherGrant{{ClassID: "c1", SectionID: "s1", SubjectID: "m1", Source: "mapping"}}}
	tests := []struct {
		name        string
		role        rbac.Role
		source      *fakeScopeSource
		nilResolver bool
		timeout     time.Duration
		wantErr     error
		wantAdmin   bool
		wantTeach   bool
		wantCalls   int
	}{
		{name: "school admin bypasses with no lookup", role: rbac.RoleSchoolAdmin, source: &fakeScopeSource{err: errors.New("down")}, wantAdmin: true, wantCalls: 0},
		{name: "school admin with no resolver", role: rbac.RoleSchoolAdmin, nilResolver: true, wantAdmin: true},
		{name: "teacher in scope", role: rbac.RoleTeacher, source: &fakeScopeSource{scope: granted}, wantTeach: true, wantCalls: 1},
		{name: "teacher with no staff row", role: rbac.RoleTeacher, source: &fakeScopeSource{scope: &academicclient.TeacherScope{}}, wantCalls: 1},
		{name: "unavailable academic-service", role: rbac.RoleTeacher, source: &fakeScopeSource{err: fmt.Errorf("%w: down", academicclient.ErrUnavailable)}, wantErr: domain.ErrScopeUnavailable, wantCalls: 1},
		{name: "status or decode error", role: rbac.RoleTeacher, source: &fakeScopeSource{err: errors.New("status 500")}, wantErr: domain.ErrScopeUnavailable, wantCalls: 1},
		{name: "nil answer", role: rbac.RoleTeacher, source: &fakeScopeSource{}, wantErr: domain.ErrScopeUnavailable, wantCalls: 1},
		{name: "slower than the lookup timeout", role: rbac.RoleTeacher, source: &fakeScopeSource{scope: granted, delay: time.Second}, timeout: 50 * time.Millisecond, wantErr: domain.ErrScopeUnavailable, wantCalls: 1},
		{name: "teacher with no resolver fails closed", role: rbac.RoleTeacher, nilResolver: true, wantErr: domain.ErrScopeUnavailable},
		{name: "super admin is denied with no lookup", role: rbac.RoleSuperAdmin, source: &fakeScopeSource{scope: granted}},
		{name: "parent is denied", role: rbac.RoleParent, source: &fakeScopeSource{scope: granted}},
		{name: "student is denied", role: rbac.RoleStudent, source: &fakeScopeSource{scope: granted}},
		{name: "empty role is denied", role: "", source: &fakeScopeSource{scope: granted}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var r *service.TeacherScopeResolver
			if !tt.nilResolver {
				r = service.NewTeacherScopeResolver(tt.source, fakeStudents{})
				if tt.timeout > 0 {
					r = r.WithLookupTimeout(tt.timeout)
				}
			}
			scope, err := r.Resolve(context.Background(), "school-1", "usr-1", tt.role)
			if !errors.Is(err, tt.wantErr) || (tt.wantErr == nil && err != nil) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if scope.IsAdmin() != tt.wantAdmin {
				t.Errorf("IsAdmin = %v, want %v", scope.IsAdmin(), tt.wantAdmin)
			}
			if got := scope.CanTeach("c1", "s1", "m1") && !scope.IsAdmin(); got != tt.wantTeach {
				t.Errorf("CanTeach = %v, want %v", got, tt.wantTeach)
			}
			if tt.source != nil && tt.source.calls != tt.wantCalls {
				t.Errorf("lookups = %d, want %d", tt.source.calls, tt.wantCalls)
			}
		})
	}
}

func TestTeacherScopeResolver_StudentSections(t *testing.T) {
	t.Parallel()
	students := []memberclient.Student{
		{ID: "st1", SchoolID: "school-1", ClassID: "c1", SectionID: "s1"},
		{ID: "st2", SchoolID: "school-1", ClassID: "c2", SectionID: "s3"}, // another class: dropped
		{ID: "st3", SchoolID: "school-2", ClassID: "c1", SectionID: "s1"}, // another school: dropped
	}
	tests := []struct {
		name     string
		dir      service.StudentDirectory
		nilDir   bool
		wantErr  error
		wantKeys []string
	}{
		{name: "pupils of the class only", dir: fakeStudents{students: students}, wantKeys: []string{"st1"}},
		{name: "member-service fails", dir: fakeStudents{err: memberclient.ErrUnavailable}, wantErr: domain.ErrScopeUnavailable},
		{name: "no directory fails closed", nilDir: true, wantErr: domain.ErrScopeUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := tt.dir
			if tt.nilDir {
				dir = nil
			}
			r := service.NewTeacherScopeResolver(&fakeScopeSource{}, dir)
			sections, err := r.StudentSections(context.Background(), "school-1", "c1")
			if !errors.Is(err, tt.wantErr) || (tt.wantErr == nil && err != nil) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if len(sections) != len(tt.wantKeys) {
				t.Fatalf("sections = %v, want keys %v", sections, tt.wantKeys)
			}
			for _, k := range tt.wantKeys {
				if _, ok := sections[k]; !ok {
					t.Errorf("missing %s in %v", k, sections)
				}
			}
		})
	}
}
