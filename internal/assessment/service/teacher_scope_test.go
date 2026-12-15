package service_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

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

// An academic-service that answers 502 or cannot be reached at all is the same fail-closed 503 as a
// 503 answer: the scope and the period slot lookups both end in ErrScopeUnavailable, never an allow.
func TestTeacherScopeFailsClosedWhenAcademicIsUnreachable(t *testing.T) {
	t.Parallel()
	badGateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(badGateway.Close)
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()

	tests := []struct {
		name string
		url  string
	}{
		{name: "academic answers 502", url: badGateway.URL},
		{name: "academic is not reachable", url: closedURL},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			source := academicclient.NewClient(tt.url, servicetokentest.ServiceSigner("assessment-service"), academicclient.WithRetryDelays())
			resolver := service.NewTeacherScopeResolver(source, nil)

			scope, err := resolver.Resolve(context.Background(), "school-1", "usr-1", rbac.RoleTeacher)
			if !errors.Is(err, domain.ErrScopeUnavailable) {
				t.Errorf("scope err = %v, want ErrScopeUnavailable", err)
			}
			if scope.IsAdmin() || scope.CanTakeAttendance("c1", "s1", domain.ModeDaily, "") {
				t.Error("an unreachable academic-service must deny, not allow")
			}
			if _, err := resolver.PeriodTeachers(context.Background(), "school-1", "p1", "c1", "s1", "2026-11-30"); !errors.Is(err, domain.ErrScopeUnavailable) {
				t.Errorf("period slots err = %v, want ErrScopeUnavailable", err)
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
