package service_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/service"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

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
	// undecided is the reason LookupPeriodSlots answers, if any.
	undecided domain.PeriodUndecidedReason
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
	if f.undecided != "" {
		return &domain.PeriodSlots{PeriodExists: true, Slots: []domain.PeriodSlot{}, Undecided: f.undecided}, f.err
	}
	return &domain.PeriodSlots{PeriodExists: true, Slots: []domain.PeriodSlot{{TeacherID: "stf-1"}}}, f.err
}

// A lookup that cannot decide is an error naming the reason, never an empty slot list.
func TestTeacherScopeService_PeriodSlotsThatCannotBeDecidedAreAnError(t *testing.T) {
	t.Parallel()
	for _, reason := range []domain.PeriodUndecidedReason{domain.PeriodNoCurrentYear, domain.PeriodDateOutsideTerms, domain.PeriodSlotOtherTermOrYear} {
		t.Run(string(reason), func(t *testing.T) {
			t.Parallel()
			repo := &fakeGrantRepo{undecided: reason}
			slots, err := service.NewTeacherScopeService(repo, nil, nil).PeriodSlots(context.Background(), "school-a", "p1", "c1", "s1", "2026-11-30")
			var undecided *domain.PeriodUndecidedError
			if slots != nil || !errors.As(err, &undecided) || undecided.Reason != reason || !errors.Is(err, domain.ErrPeriodUndecided) {
				t.Fatalf("got %+v, %v; want a PeriodUndecidedError with reason %q", slots, err, reason)
			}
		})
	}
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
	repo.subjects["m1"] = &domain.Subject{ID: "m1", SchoolID: "school-a", Name: "Mathematics", NameKm: "គណិតវិទ្យា"}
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
	// Each subject carries its Khmer name, "" when it has none.
	if a.Subjects[0].NameKm != "" || a.Subjects[1].NameKm != "គណិតវិទ្យា" || b.Subjects[0].NameKm != "គណិតវិទ្យា" {
		t.Errorf("Khmer names = %q, %q, %q; want \"\", គណិតវិទ្យា, គណិតវិទ្យា", a.Subjects[0].NameKm, a.Subjects[1].NameKm, b.Subjects[0].NameKm)
	}

	empty, err := service.NewTeacherScopeService(&fakeGrantRepo{}, repo, &fakeStaff{}).MyScope(context.Background(), "school-a", "usr-2")
	if err != nil || empty.Classes == nil || len(empty.Classes) != 0 {
		t.Errorf("empty scope = %+v, %v; want classes: []", empty, err)
	}
}

func TestFilterScheduleByDate_KeepsTheDaysSlots(t *testing.T) {
	t.Parallel()
	schedule := &domain.TeacherSchedule{TeacherID: "stf-1", Slots: []*domain.TimetableSlot{
		{ID: "mon", DayOfWeek: domain.DayMonday}, {ID: "tue", DayOfWeek: domain.DayTuesday},
		{ID: "all", DayOfWeek: domain.DayAll}, {ID: "sun", DayOfWeek: domain.DaySunday},
	}}
	for date, want := range map[string]string{
		"2026-11-30": "mon,all", "2026-12-01": "tue,all", "2026-12-02": "all", "2026-12-03": "all",
		"2026-12-04": "all", "2026-12-05": "all", "2026-12-06": "all,sun",
	} {
		d, err := time.Parse("2006-01-02", date)
		if err != nil {
			t.Fatal(err)
		}
		got := service.FilterScheduleByDate(schedule, d)
		var ids []string
		for _, s := range got.Slots {
			ids = append(ids, s.ID)
		}
		if strings.Join(ids, ",") != want || got.TotalPeriods != len(ids) || got.TeacherID != "stf-1" {
			t.Errorf("%s: %v (total %d), want %s", date, ids, got.TotalPeriods, want)
		}
	}
	t.Run("a slot stored with a lower-case day is kept", func(t *testing.T) {
		lower := &domain.TeacherSchedule{Slots: []*domain.TimetableSlot{{ID: "mon", DayOfWeek: "monday"}}}
		if got := service.FilterScheduleByDate(lower, time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)); len(got.Slots) != 1 {
			t.Errorf("slots = %d, want the Monday slot", len(got.Slots))
		}
	})
}

func TestEmptyTeacherScheduleAndDashboard(t *testing.T) {
	t.Parallel()
	if s := service.EmptyTeacherSchedule(); s.Slots == nil || len(s.Slots) != 0 || s.TotalPeriods != 0 {
		t.Errorf("empty schedule = %+v, want an empty, non-nil slot list", s)
	}
	d := service.EmptyTeacherDashboard(time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC))
	if d.Date != "2026-12-06" || d.DayOfWeek != domain.DaySunday || d.TodayPeriods == nil || d.SyllabusProgress == nil || d.TotalLessonPlans != 0 {
		t.Errorf("empty dashboard = %+v", d)
	}
	if d := service.EmptyTeacherDashboard(time.Time{}); d.Date != time.Now().Format("2006-01-02") {
		t.Errorf("a zero date gives %s, want today", d.Date)
	}
}
