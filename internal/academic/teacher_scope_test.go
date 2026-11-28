package academic_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/handler"
	"github.com/ratanachh/skool-management/internal/academic/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

func TestBuildTeacherScope(t *testing.T) {
	t.Parallel()
	mapping := func(class string, section string, subject string) domain.TeacherGrant {
		return domain.TeacherGrant{ClassID: class, SectionID: section, SubjectID: subject, Source: domain.GrantSourceMapping}
	}
	sections := map[string][]string{"c1": {"s1", "s2"}, "c2": {"s3"}, "c3": {}}
	tests := []struct {
		name          string
		staffID       string
		grants        []domain.TeacherGrant
		wantGrants    int
		wantClassWide []domain.ClassSubject
	}{
		{name: "no staff row: empty", staffID: "", grants: []domain.TeacherGrant{mapping("c1", "", "m1")}, wantClassWide: []domain.ClassSubject{}},
		{name: "mapping with no section is class-wide", staffID: "stf", grants: []domain.TeacherGrant{mapping("c1", "", "m1")}, wantGrants: 1,
			wantClassWide: []domain.ClassSubject{{ClassID: "c1", SubjectID: "m1"}}},
		{name: "one section of two is not class-wide", staffID: "stf", grants: []domain.TeacherGrant{mapping("c1", "s1", "m1")}, wantGrants: 1, wantClassWide: []domain.ClassSubject{}},
		{name: "every section is class-wide", staffID: "stf", grants: []domain.TeacherGrant{
			mapping("c1", "s1", "m1"), {ClassID: "c1", SectionID: "s2", SubjectID: "m1", Source: domain.GrantSourceTimetable}}, wantGrants: 2,
			wantClassWide: []domain.ClassSubject{{ClassID: "c1", SubjectID: "m1"}}},
		{name: "duplicates are merged", staffID: "stf", grants: []domain.TeacherGrant{mapping("c2", "s3", "m1"), mapping("c2", "s3", "m1")}, wantGrants: 1,
			wantClassWide: []domain.ClassSubject{{ClassID: "c2", SubjectID: "m1"}}},
		{name: "head teacher never makes a subject class-wide", staffID: "stf", grants: []domain.TeacherGrant{
			{ClassID: "c2", SectionID: "s3", SubjectID: "ignored", Source: domain.GrantSourceHeadTeacher}}, wantGrants: 1, wantClassWide: []domain.ClassSubject{}},
		{name: "a class with no sections needs a whole-class grant", staffID: "stf", grants: []domain.TeacherGrant{mapping("c3", "s9", "m1")}, wantGrants: 1, wantClassWide: []domain.ClassSubject{}},
		{name: "malformed grants are dropped", staffID: "stf", grants: []domain.TeacherGrant{
			mapping("", "s1", "m1"), mapping("c1", "s1", ""), {ClassID: "c1", Source: domain.GrantSourceHeadTeacher}}, wantGrants: 0, wantClassWide: []domain.ClassSubject{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			scope := domain.BuildTeacherScope(tt.staffID, tt.grants, sections)
			if scope.StaffID != tt.staffID || len(scope.Grants) != tt.wantGrants {
				t.Errorf("scope = %+v, want staff %q and %d grants", scope, tt.staffID, tt.wantGrants)
			}
			if !reflect.DeepEqual(scope.ClassWide, tt.wantClassWide) {
				t.Errorf("class_wide = %+v, want %+v", scope.ClassWide, tt.wantClassWide)
			}
			for _, g := range scope.Grants {
				if g.Source == domain.GrantSourceHeadTeacher && g.SubjectID != "" {
					t.Errorf("head-teacher grant kept a subject: %+v", g)
				}
			}
		})
	}
}

type fakeStaff struct {
	staffID string
	err     error
	calls   int
}

func (f *fakeStaff) StaffByUser(ctx context.Context, schoolID string, userID string) (string, error) {
	f.calls++
	return f.staffID, f.err
}

type fakeGrantRepo struct {
	grants   []domain.TeacherGrant
	sections map[string][]string
	err      error
	asked    []string
}

func (f *fakeGrantRepo) ListTeacherGrants(ctx context.Context, schoolID string, staffID string) ([]domain.TeacherGrant, error) {
	f.asked = append(f.asked, schoolID+"/"+staffID)
	return f.grants, f.err
}

func (f *fakeGrantRepo) ListSectionIDsByClass(ctx context.Context, schoolID string, classIDs []string) (map[string][]string, error) {
	return f.sections, nil
}

func (f *fakeGrantRepo) LookupPeriodSlots(ctx context.Context, schoolID string, periodID string, classID string, sectionID string, date time.Time) (*domain.PeriodSlots, error) {
	f.asked = append(f.asked, schoolID+"/"+periodID+"/"+classID+"/"+sectionID+"/"+date.Format("2006-01-02"))
	return &domain.PeriodSlots{PeriodExists: true, Slots: []domain.PeriodSlot{{TeacherID: "stf-1"}}}, f.err
}

func TestTeacherScopeService_PeriodSlotsValidatesQueryAndWrapsErrors(t *testing.T) {
	t.Parallel()
	errDB := errors.New("db down")
	tests := []struct {
		name, period, class, date string
		repoErr, wantErr          error
		wantAsked                 string
	}{
		{name: "valid", period: "p1", class: "c1", date: "2026-11-30", wantAsked: "school-a/p1/c1/s1/2026-11-30"},
		{name: "no period", class: "c1", date: "2026-11-30", wantErr: domain.ErrPeriodSlotQuery},
		{name: "no class", period: "p1", date: "2026-11-30", wantErr: domain.ErrPeriodSlotQuery},
		{name: "bad date", period: "p1", class: "c1", date: "30-11-2026", wantErr: domain.ErrPeriodSlotQuery},
		{name: "repository failure", period: "p1", class: "c1", date: "2026-11-30", repoErr: errDB, wantErr: errDB, wantAsked: "school-a/p1/c1/s1/2026-11-30"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := &fakeGrantRepo{err: tt.repoErr}
			_, err := service.NewTeacherScopeService(repo, nil, nil).PeriodSlots(context.Background(), "school-a", tt.period, tt.class, "s1", tt.date)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if got := strings.Join(repo.asked, ","); got != tt.wantAsked {
				t.Errorf("repository asked %q, want %q", got, tt.wantAsked)
			}
		})
	}
	var unset *service.TeacherScopeService
	if _, err := unset.PeriodSlots(context.Background(), "school-a", "p1", "c1", "s1", "2026-11-30"); !errors.Is(err, domain.ErrTeacherScopeUnavailable) {
		t.Errorf("no resolver: err = %v, want ErrTeacherScopeUnavailable", err)
	}
}

func TestTeacherScopeService_ResolveTeacherScope(t *testing.T) {
	t.Parallel()
	grants := []domain.TeacherGrant{{ClassID: "c1", SectionID: "s1", SubjectID: "m1", Source: domain.GrantSourceMapping}}
	tests := []struct {
		name       string
		staff      *fakeStaff
		repoErr    error
		wantErr    error
		anyErr     bool
		wantStaff  string
		wantGrants int
	}{
		{name: "teacher with grants", staff: &fakeStaff{staffID: "stf-1"}, wantStaff: "stf-1", wantGrants: 1},
		{name: "no staff row: empty, no grant query", staff: &fakeStaff{}, wantStaff: ""},
		{name: "member-service fails: unavailable", staff: &fakeStaff{err: errors.New("down")}, wantErr: domain.ErrTeacherScopeUnavailable},
		{name: "grant query fails", staff: &fakeStaff{staffID: "stf-1"}, repoErr: errors.New("db"), anyErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := &fakeGrantRepo{grants: grants, err: tt.repoErr}
			svc := service.NewTeacherScopeService(repo, newMockAcademicRepository(), tt.staff)
			scope, err := svc.ResolveTeacherScope(context.Background(), "school-a", "usr-1")
			switch {
			case tt.wantErr != nil || tt.anyErr:
				if err == nil || (tt.wantErr != nil && !errors.Is(err, tt.wantErr)) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				return
			case err != nil:
				t.Fatal(err)
			}
			if scope.StaffID != tt.wantStaff || len(scope.Grants) != tt.wantGrants {
				t.Errorf("scope = %+v", scope)
			}
			if tt.wantStaff == "" && len(repo.asked) != 0 {
				t.Errorf("queried grants for a user with no staff row: %v", repo.asked)
			}
			if tt.wantStaff != "" && (len(repo.asked) != 1 || repo.asked[0] != "school-a/"+tt.wantStaff) {
				t.Errorf("grant queries = %v, want one for school-a/%s", repo.asked, tt.wantStaff)
			}
		})
	}

	var nilSvc *service.TeacherScopeService
	if _, err := nilSvc.ResolveTeacherScope(context.Background(), "school-a", "usr-1"); !errors.Is(err, domain.ErrTeacherScopeUnavailable) {
		t.Errorf("unconfigured resolver: err = %v, want unavailable (fail closed)", err)
	}
}

func TestTeacherScopeService_AuthorizeTeacherRecord(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		role      rbac.Role
		staff     *fakeStaff
		teacherID string
		wantErr   error
		wantCalls int
	}{
		{name: "admin reads any teacher, no lookup", role: rbac.RoleSchoolAdmin, staff: &fakeStaff{err: errors.New("down")}, teacherID: "stf-9"},
		{name: "teacher reads own", role: rbac.RoleTeacher, staff: &fakeStaff{staffID: "stf-1"}, teacherID: "stf-1", wantCalls: 1},
		{name: "teacher reads another", role: rbac.RoleTeacher, staff: &fakeStaff{staffID: "stf-1"}, teacherID: "stf-2", wantErr: domain.ErrNotOwnTeacherRecord, wantCalls: 1},
		{name: "teacher with no staff row", role: rbac.RoleTeacher, staff: &fakeStaff{}, teacherID: "", wantErr: domain.ErrNotOwnTeacherRecord, wantCalls: 1},
		{name: "member-service down", role: rbac.RoleTeacher, staff: &fakeStaff{err: errors.New("down")}, teacherID: "stf-1", wantErr: domain.ErrTeacherScopeUnavailable, wantCalls: 1},
		{name: "super admin refused", role: rbac.RoleSuperAdmin, staff: &fakeStaff{staffID: "stf-1"}, teacherID: "stf-1", wantErr: domain.ErrNotOwnTeacherRecord},
		{name: "parent refused", role: rbac.RoleParent, staff: &fakeStaff{staffID: "stf-1"}, teacherID: "stf-1", wantErr: domain.ErrNotOwnTeacherRecord},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			svc := service.NewTeacherScopeService(&fakeGrantRepo{}, newMockAcademicRepository(), tt.staff)
			err := svc.AuthorizeTeacherRecord(context.Background(), "school-a", "usr-1", tt.role, tt.teacherID)
			if !errors.Is(err, tt.wantErr) || (tt.wantErr == nil && err != nil) {
				t.Errorf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.staff.calls != tt.wantCalls {
				t.Errorf("staff lookups = %d, want %d", tt.staff.calls, tt.wantCalls)
			}
		})
	}
}

func TestTeacherScopeService_MyScopeExpandsWholeClassGrants(t *testing.T) {
	t.Parallel()
	repo := newMockAcademicRepository()
	repo.classes["c1"] = &domain.GradeClass{ID: "c1", SchoolID: "school-a", Name: "Grade 7"}
	repo.sections["s1"] = &domain.Section{ID: "s1", SchoolID: "school-a", ClassID: "c1", Name: "A"}
	repo.sections["s2"] = &domain.Section{ID: "s2", SchoolID: "school-a", ClassID: "c1", Name: "B"}
	repo.subjects["m1"] = &domain.Subject{ID: "m1", SchoolID: "school-a", Name: "Mathematics"}
	repo.subjects["m2"] = &domain.Subject{ID: "m2", SchoolID: "school-a", Name: "Art"}
	grants := &fakeGrantRepo{grants: []domain.TeacherGrant{
		{ClassID: "c1", SectionID: "", SubjectID: "m1", Source: domain.GrantSourceMapping},
		{ClassID: "c1", SectionID: "s1", SubjectID: "m2", Source: domain.GrantSourceTimetable},
		{ClassID: "c1", SectionID: "s2", Source: domain.GrantSourceHeadTeacher},
	}, sections: map[string][]string{"c1": {"s1", "s2"}}}
	svc := service.NewTeacherScopeService(grants, repo, &fakeStaff{staffID: "stf-1"})

	view, err := svc.MyScope(context.Background(), "school-a", "usr-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Classes) != 2 {
		t.Fatalf("classes = %+v, want one entry per section", view.Classes)
	}
	a, b := view.Classes[0], view.Classes[1]
	if a.SectionName != "A" || a.IsHeadTeacher || !a.CanTakeDaily || !a.CanTakePeriod || len(a.Subjects) != 2 || a.Subjects[0].Name != "Art" || a.Subjects[1].Name != "Mathematics" {
		t.Errorf("section A = %+v, want Art and Mathematics sorted by name", a)
	}
	if b.SectionName != "B" || !b.IsHeadTeacher || !b.CanTakeDaily || !b.CanTakePeriod || len(b.Subjects) != 1 || b.Subjects[0].SubjectID != "m1" {
		t.Errorf("section B = %+v, want head teacher with the whole-class Mathematics", b)
	}

	empty, err := service.NewTeacherScopeService(&fakeGrantRepo{}, repo, &fakeStaff{}).MyScope(context.Background(), "school-a", "usr-2")
	if err != nil || empty.Classes == nil || len(empty.Classes) != 0 {
		t.Errorf("empty scope = %+v, %v; want classes: []", empty, err)
	}
}

// Without the teacher-scope resolver the handler fails closed for teachers and still serves admins.
func TestAcademicHandler_TeacherRoutesFailClosedWithoutResolver(t *testing.T) {
	t.Parallel()
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals(middleware.LocalTenantID, "school-a")
		c.Locals(middleware.LocalUserID, "usr-1")
		c.Locals(middleware.LocalUserRole, c.Get("X-Test-Role"))
		return c.Next()
	})
	handler.NewAcademicHTTPHandler(newAcademicServiceForTest(newMockAcademicRepository())).RegisterRoutes(app.Group("/api/v1"))

	tests := []struct {
		role string
		path string
		want int
	}{
		{"TEACHER", "/api/v1/academic/teachers/me/scope", fiber.StatusServiceUnavailable},
		{"TEACHER", "/api/v1/academic/teachers/me/dashboard", fiber.StatusServiceUnavailable},
		{"TEACHER", "/api/v1/academic/timetable/teachers/me", fiber.StatusServiceUnavailable},
		{"TEACHER", "/api/v1/academic/teachers/stf-1/dashboard", fiber.StatusServiceUnavailable},
		{"TEACHER", "/api/v1/academic/timetable/teachers/stf-1", fiber.StatusServiceUnavailable},
		{"SCHOOL_ADMIN", "/api/v1/academic/teachers/stf-1/dashboard", fiber.StatusOK},
		{"SCHOOL_ADMIN", "/api/v1/academic/timetable/teachers/stf-1", fiber.StatusOK},
		{"SCHOOL_ADMIN", "/api/v1/academic/teachers/me/scope", fiber.StatusForbidden},
	}
	for _, tt := range tests {
		req := httptest.NewRequest("GET", tt.path, nil)
		req.Header.Set("X-Test-Role", tt.role)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != tt.want {
			t.Errorf("%s %s = %d, want %d", tt.role, tt.path, resp.StatusCode, tt.want)
		}
	}
}
