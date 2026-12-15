package handler_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/handler"
	"github.com/ratanachh/skool-management/internal/academic/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

// The period-slot lookup needs assessment-service's own token. This app has no scope repository, so
// an accepted request answers 503 and a refused one 401.
func TestPeriodSlotsRouteAcceptsOnlyTheTrustedServiceToken(t *testing.T) {
	app := setupInternalAcademicApp(t, newMockAcademicRepository())
	tests := []struct {
		name, header, token string
		want                int
	}{
		{"no token", servicetoken.Header, "", 401},
		{"garbage", servicetoken.Header, "not.a.token", 401},
		{"untrusted caller", servicetoken.Header, signAs(t, "finance-service", "academic-service", internalSchoolA), 401},
		{"the gateway", servicetoken.Header, signAs(t, "api-gateway", "academic-service", internalSchoolA), 401},
		{"token for another service", servicetoken.Header, signAs(t, "assessment-service", "member-service", internalSchoolA), 401},
		{"service token as a bearer token", "Authorization", "Bearer " + signAs(t, "assessment-service", "academic-service", internalSchoolA), 401},
		{"trusted caller", servicetoken.Header, signAs(t, "assessment-service", "academic-service", internalSchoolA), 503},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, path := range []string{"/api/v1/internal/timetable/period-slots", "/API/V1/Internal/Timetable/Period-Slots"} {
				req := httptest.NewRequest("GET", path+"?period_id=p1&class_id=c1&date=2026-11-30", nil)
				if tt.token != "" {
					req.Header.Set(tt.header, tt.token)
				}
				req.Header.Set("X-Tenant-ID", internalSchoolA)
				resp, err := app.Test(req)
				if err != nil {
					t.Fatal(err)
				}
				_ = resp.Body.Close()
				if resp.StatusCode != tt.want {
					t.Errorf("%s: status %d, want %d", path, resp.StatusCode, tt.want)
				}
			}
		})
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

// fakeGrantRepo answers the teacher-scope reads from fixed rows, keyed by school then staff ID.
type fakeGrantRepo struct {
	grants   map[string]map[string][]domain.TeacherGrant
	sections map[string]map[string][]string
	periods  map[string]map[string]*domain.PeriodSlots // school, period ID
}

func (f *fakeGrantRepo) ListTeacherGrants(_ context.Context, schoolID string, staffID string) ([]domain.TeacherGrant, error) {
	return f.grants[schoolID][staffID], nil
}

func (f *fakeGrantRepo) ListSectionIDsByClass(_ context.Context, schoolID string, classIDs []string) (map[string][]string, error) {
	out := map[string][]string{}
	for _, id := range classIDs {
		if s, ok := f.sections[schoolID][id]; ok {
			out[id] = s
		}
	}
	return out, nil
}

func (f *fakeGrantRepo) LookupPeriodSlots(_ context.Context, schoolID string, periodID string, _ string, _ string, _ time.Time) (*domain.PeriodSlots, error) {
	if p, ok := f.periods[schoolID][periodID]; ok {
		return p, nil
	}
	return &domain.PeriodSlots{Slots: []domain.PeriodSlot{}}, nil
}

// fixtureGrants gives each fixture teacher the class and subject of their own plan.
func fixtureGrants() *fakeGrantRepo {
	return &fakeGrantRepo{
		grants: map[string]map[string][]domain.TeacherGrant{
			fixSchoolA: {
				"stf-a1": {{ClassID: "c-a", SubjectID: "math-a", Source: domain.GrantSourceMapping}},
				"stf-a2": {{ClassID: "c-a", SubjectID: "sci-a", Source: domain.GrantSourceMapping}},
			},
			fixSchoolB: {"stf-b1": {{ClassID: "c-b", SubjectID: "math-b", Source: domain.GrantSourceMapping}}},
		},
		periods: map[string]map[string]*domain.PeriodSlots{
			fixSchoolA: {
				"p-a":       {PeriodExists: true, Slots: []domain.PeriodSlot{{TeacherID: "stf-a1"}}},
				"p-noyear":  {PeriodExists: true, Slots: []domain.PeriodSlot{}, Undecided: domain.PeriodNoCurrentYear},
				"p-outside": {PeriodExists: true, Slots: []domain.PeriodSlot{}, Undecided: domain.PeriodDateOutsideTerms},
				"p-other":   {PeriodExists: true, Slots: []domain.PeriodSlot{}, Undecided: domain.PeriodSlotOtherTermOrYear},
			},
		},
	}
}

// setupScopedInternalApp mounts the internal routes with the teacher-scope resolver.
func setupScopedInternalApp(t *testing.T) *fiber.App {
	t.Helper()
	repo := newMockAcademicRepository()
	seedTeacherFixture(repo)
	staff := fixtureStaff()
	svc := service.NewAcademicService(repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{}, service.WithStaffDirectory(staff))
	app := fiber.New()
	internal := app.Group("/api/v1/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("academic-service", "assessment-service")))
	scope := service.NewTeacherScopeService(fixtureGrants(), repo, staff)
	handler.NewAcademicHTTPHandler(svc, handler.WithTeacherScope(scope)).RegisterInternalRoutes(internal)
	return app
}

func TestLookupTeacherScope_AnswersOnlyForTheTokensSchool(t *testing.T) {
	t.Parallel()
	app := setupScopedInternalApp(t)
	tests := []struct {
		name, school, user string
		wantGrants         []string // class/subject of each grant
	}{
		{name: "a teacher gets their own grants", school: fixSchoolA, user: "u-a1", wantGrants: []string{"c-a/math-a"}},
		{name: "another teacher of the school gets theirs", school: fixSchoolA, user: "u-a2", wantGrants: []string{"c-a/sci-a"}},
		{name: "a teacher of another school gets nothing", school: fixSchoolA, user: "u-b1"},
		{name: "a token for school B never shows school A's grants", school: fixSchoolB, user: "u-a1"},
		{name: "an unknown user gets nothing", school: fixSchoolA, user: "u-nobody"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest("GET", "/api/v1/internal/teachers/by-user/"+tt.user+"/assignments", nil)
			req.Header.Set(servicetoken.Header, signAs(t, "assessment-service", "academic-service", tt.school))
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			var out struct {
				Data domain.TeacherScope `json:"data"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != fiber.StatusOK {
				t.Fatalf("status = %d", resp.StatusCode)
			}
			var got []string
			for _, g := range out.Data.Grants {
				got = append(got, g.ClassID+"/"+g.SubjectID)
			}
			if !slices.Equal(got, tt.wantGrants) {
				t.Errorf("grants = %v, want %v", got, tt.wantGrants)
			}
		})
	}
}

func TestLookupPeriodSlots_WithResolver(t *testing.T) {
	t.Parallel()
	app := setupScopedInternalApp(t)
	tests := []struct {
		name, school, query string
		wantStatus          int
		wantExists          bool
		wantReason          string
	}{
		{name: "a known period names its teacher", school: fixSchoolA, query: "period_id=p-a&class_id=c-a&date=2026-11-30", wantStatus: 200, wantExists: true},
		{name: "another school's period looks unknown", school: fixSchoolB, query: "period_id=p-a&class_id=c-a&date=2026-11-30", wantStatus: 200},
		{name: "a missing period is a bad request", school: fixSchoolA, query: "class_id=c-a&date=2026-11-30", wantStatus: 400},
		{name: "a malformed date is a bad request", school: fixSchoolA, query: "period_id=p-a&class_id=c-a&date=30/11/2026", wantStatus: 400},
		{name: "no current year cannot be decided", school: fixSchoolA, query: "period_id=p-noyear&class_id=c-a&date=2026-11-30", wantStatus: 409, wantReason: "no_current_year"},
		{name: "a date outside every term cannot be decided", school: fixSchoolA, query: "period_id=p-outside&class_id=c-a&date=2026-11-30", wantStatus: 409, wantReason: "date_outside_terms"},
		{name: "a slot of another term or year cannot be decided", school: fixSchoolA, query: "period_id=p-other&class_id=c-a&date=2026-11-30", wantStatus: 409, wantReason: "slot_other_term_or_year"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest("GET", "/api/v1/internal/timetable/period-slots?"+tt.query, nil)
			req.Header.Set(servicetoken.Header, signAs(t, "assessment-service", "academic-service", tt.school))
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
			if tt.wantStatus == fiber.StatusConflict {
				// The cannot-decide answer: a failure envelope with the reason, never a slot list.
				var out struct {
					Success bool            `json:"success"`
					Error   string          `json:"error"`
					Data    json.RawMessage `json:"data"`
				}
				if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
					t.Fatal(err)
				}
				if want := `{"reason":"` + tt.wantReason + `"}`; out.Success || out.Error != domain.ErrPeriodUndecided.Error() || string(out.Data) != want {
					t.Errorf("answer = %+v (data %s), want a failure with data %s", out, out.Data, want)
				}
				return
			}
			if tt.wantStatus != 200 {
				return
			}
			var out struct {
				Data domain.PeriodSlots `json:"data"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
				t.Fatal(err)
			}
			if out.Data.PeriodExists != tt.wantExists {
				t.Errorf("period_exists = %v, want %v", out.Data.PeriodExists, tt.wantExists)
			}
		})
	}
}

// A teacher reads only their own schedule and dashboard; an admin reads any in their school.
func TestTeacherRecords_OnlyTheTeacherOrAnAdmin(t *testing.T) {
	t.Parallel()
	repo := newMockAcademicRepository()
	seedTeacherFixture(repo)
	app := setupScopedAcademicApp(repo, fixtureGrants())
	tests := []struct {
		name string
		who  caller
		path string
		want int
	}{
		{"a teacher reads their own timetable", teachA1, "/timetable/teachers/stf-a1", 200},
		{"a teacher reads their own dashboard", teachA1, "/teachers/stf-a1/dashboard", 200},
		{"a teacher reads their timetable through me", teachA1, "/timetable/teachers/me", 200},
		{"a teacher can't read a colleague's timetable", teachA2, "/timetable/teachers/stf-a1", 403},
		{"a teacher can't read a colleague's dashboard", teachA2, "/teachers/stf-a1/dashboard", 403},
		{"a teacher of another school can't read the timetable", teachB1, "/timetable/teachers/stf-a1", 403},
		{"a teacher of another school can't read the dashboard", teachB1, "/teachers/stf-a1/dashboard", 403},
		{"an admin reads any teacher's timetable", adminA, "/timetable/teachers/stf-a2", 200},
		{"a student can't read a teacher's timetable", studentA, "/timetable/teachers/stf-a1", 403},
		{"an admin has no me scope", adminA, "/teachers/me/scope", 403},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if status, body := send(t, app, tt.who, "GET", tt.path, ""); status != tt.want {
				t.Errorf("status = %d, want %d: %s", status, tt.want, body)
			}
		})
	}
}

// With a date, a teacher's own timetable lists only slots held that day: a past-year slot and
// a slot of a term that does not cover the date, on the same weekday, are not listed.
func TestMyTeacherSchedule_DateListsOnlyCurrentYearSlotsOfACoveringTerm(t *testing.T) {
	t.Parallel()
	repo := newMockAcademicRepository()
	seedTeacherFixture(repo)
	repo.years["y-a"].IsCurrent = true
	repo.years["y-a-old"] = &domain.AcademicYear{ID: "y-a-old", SchoolID: fixSchoolA, Name: "2025",
		StartDate: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC)}
	repo.terms["t-a1"] = &domain.AcademicTerm{ID: "t-a1", SchoolID: fixSchoolA, AcademicYearID: "y-a",
		StartDate: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)}
	repo.terms["t-a2"] = &domain.AcademicTerm{ID: "t-a2", SchoolID: fixSchoolA, AcademicYearID: "y-a",
		StartDate: time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2027, 6, 30, 0, 0, 0, 0, time.UTC)}
	for id, s := range map[string][2]string{"slot-now": {"y-a", "t-a1"}, "slot-past-year": {"y-a-old", ""}, "slot-other-term": {"y-a", "t-a2"}} {
		repo.slots[id] = &domain.TimetableSlot{ID: id, SchoolID: fixSchoolA, AcademicYearID: s[0], AcademicTermID: s[1],
			ClassID: "c-a", SubjectID: "math-a", TeacherID: "stf-a1", PeriodID: "p1", DayOfWeek: domain.DayTuesday}
	}
	app := setupScopedAcademicApp(repo, fixtureGrants())

	status, body := send(t, app, teachA1, "GET", "/timetable/teachers/me?date=2026-12-15", "")
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	var out struct {
		Data domain.TeacherSchedule `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Data.Slots) != 1 || out.Data.Slots[0].ID != "slot-now" {
		t.Errorf("slots = %+v, want only slot-now", out.Data.Slots)
	}
}

func TestMyTeacherScope_ListsOnlyOwnClasses(t *testing.T) {
	t.Parallel()
	repo := newMockAcademicRepository()
	seedTeacherFixture(repo)
	app := setupScopedAcademicApp(repo, fixtureGrants())
	for who, want := range map[caller][]string{teachA1: {"math-a"}, teachA2: {"sci-a"}, teachB1: {"math-b"}} {
		status, body := send(t, app, who, "GET", "/teachers/me/scope", "")
		if status != 200 {
			t.Fatalf("%s: status = %d: %s", who.user, status, body)
		}
		var out struct {
			Data domain.TeacherScopeView `json:"data"`
		}
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, c := range out.Data.Classes {
			for _, s := range c.Subjects {
				got = append(got, s.SubjectID)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: subjects = %v, want %v", who.user, got, want)
		}
	}
}
