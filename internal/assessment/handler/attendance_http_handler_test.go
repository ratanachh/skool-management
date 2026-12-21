package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/handler"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/response"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
)

func TestAttendanceHTTPHandler_BatchAndQueryEndpoints(t *testing.T) {
	attRepo := newMockAttendanceRepository()
	assessRepo := newMockAssessmentRepository()
	app := setupTestAssessmentApp(attRepo, assessRepo)

	// 1. POST /api/v1/attendance/batch
	payload := service.RecordBatchAttendanceDTO{
		ClassID:        "cls-10",
		SectionID:      "sec-10a",
		Date:           "2026-08-31",
		AttendanceMode: domain.ModeDaily,
		Records: []service.BatchStudentStatusDTO{
			{StudentID: "std-01", Status: domain.StatusPresent},
			{StudentID: "std-02", Status: domain.StatusAbsent, Remarks: "Sick with flu"},
		},
	}
	body, _ := json.Marshal(payload)
	req := httptest.NewRequest("POST", "/api/v1/attendance/batch", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != fiber.StatusOK {
		t.Fatalf("POST /attendance/batch failed with status %d (err: %v)", resp.StatusCode, err)
	}

	var apiResp response.APIResponse
	respBytes, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(respBytes, &apiResp)
	if !apiResp.Success {
		t.Errorf("Expected success response, got %s", string(respBytes))
	}

	// 2. GET /api/v1/attendance
	getReq := httptest.NewRequest("GET", "/api/v1/attendance?class_id=cls-10&section_id=sec-10a&date=2026-08-31", nil)
	getResp, err := app.Test(getReq)
	if err != nil || getResp.StatusCode != fiber.StatusOK {
		t.Fatalf("GET /attendance failed with status %d (err: %v)", getResp.StatusCode, err)
	}
}

// Over HTTP an admin's PERIOD batch needs a real subject: an empty or whitespace subject_id answers
// 400 "subject_id is required for period attendance", an archived one 400 "subject is archived", and
// an unknown or another school's subject the same 400 body; nothing is written. A DAILY batch names
// no subject and is recorded.
func TestBatchAttendanceOverHTTPRefusesAMissingOrInactivePeriodSubject(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		mode       domain.AttendanceMode
		subjectID  string
		wantStatus int
		wantText   string
	}{
		{name: "period with an active subject", mode: domain.ModePeriod, subjectID: "sub-math", wantStatus: fiber.StatusOK},
		{name: "period with an empty subject", mode: domain.ModePeriod, subjectID: "", wantStatus: fiber.StatusBadRequest, wantText: "subject_id is required for period attendance"},
		{name: "period with a whitespace subject", mode: domain.ModePeriod, subjectID: "  \t", wantStatus: fiber.StatusBadRequest, wantText: "subject_id is required for period attendance"},
		{name: "period with an archived subject", mode: domain.ModePeriod, subjectID: "sub-archived", wantStatus: fiber.StatusBadRequest, wantText: "subject is archived"},
		{name: "period with an unknown subject", mode: domain.ModePeriod, subjectID: "sub-unknown", wantStatus: fiber.StatusBadRequest, wantText: "subject not found for this school"},
		{name: "period with another school's subject", mode: domain.ModePeriod, subjectID: foreignSubjectID, wantStatus: fiber.StatusBadRequest, wantText: "subject not found for this school"},
		{name: "daily without a subject", mode: domain.ModeDaily, wantStatus: fiber.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			attRepo := newMockAttendanceRepository()
			app := setupTestAssessmentApp(attRepo, newMockAssessmentRepository())
			periodID := ""
			if tt.mode == domain.ModePeriod {
				periodID = "period-02"
			}
			payload, _ := json.Marshal(service.RecordBatchAttendanceDTO{
				ClassID: "cls-10", SectionID: "sec-10a", Date: "2026-08-31", AttendanceMode: tt.mode,
				PeriodID: periodID, SubjectID: tt.subjectID,
				Records: []service.BatchStudentStatusDTO{{StudentID: "std-01", Status: domain.StatusPresent}},
			})
			req := httptest.NewRequest("POST", "/api/v1/attendance/batch", bytes.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			resp, err := app.Test(req, -1)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", resp.StatusCode, tt.wantStatus, body)
			}
			wantStored := 1
			if tt.wantText != "" {
				wantStored = 0
				want, _ := json.Marshal(response.APIResponse{Success: false, Error: tt.wantText})
				if !bytes.Equal(body, want) {
					t.Errorf("body = %s, want %s", body, want)
				}
			}
			attRepo.mu.RLock()
			stored := len(attRepo.records)
			attRepo.mu.RUnlock()
			if stored != wantStored {
				t.Errorf("stored records = %d, want %d", stored, wantStored)
			}
		})
	}
}

func TestGetSchoolAttendanceSummary(t *testing.T) {
	tests := []struct {
		name string
		date string
		want int
	}{
		{name: "valid date", date: "2026-10-31", want: fiber.StatusOK},
		{name: "missing date", date: "", want: fiber.StatusBadRequest},
		{name: "malformed date", date: "31-10-2026", want: fiber.StatusBadRequest},
		{name: "injection attempt", date: "2026-10-31'--", want: fiber.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestAssessmentApp(newMockAttendanceRepository(), newMockAssessmentRepository())
			resp, err := app.Test(httptest.NewRequest("GET", "/api/v1/attendance/summary?date="+url.QueryEscape(tt.date), nil))
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			if resp.StatusCode != tt.want {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.want)
			}
			if tt.want != fiber.StatusOK {
				return
			}
			var body struct {
				Data domain.SchoolAttendanceSummary `json:"data"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
				t.Fatalf("decode: %v", err)
			}
			total := body.Data.Total
			// (8 present + 5 present + 2 late + 2 half days * 0.5) / 20 students
			if total.TotalStudents != 20 || total.PresentCount != 13 || total.AbsentCount != 2 || total.AttendancePercentage != 80 || len(body.Data.Sections) != 2 {
				t.Errorf("unexpected summary: %+v", body.Data)
			}
		})
	}
}

// -------------------------------------------------------------
// GET /attendance/roster and refusal reasons
// -------------------------------------------------------------

type rosterScopeSource struct {
	scopes   map[string]*academicclient.TeacherScope
	err      error
	slots    *academicclient.PeriodSlots
	slotsErr error
}

func (s *rosterScopeSource) TeacherScope(_ context.Context, _ string, userID string) (*academicclient.TeacherScope, error) {
	if s.err != nil {
		return nil, s.err
	}
	if sc, ok := s.scopes[userID]; ok {
		return sc, nil
	}
	return &academicclient.TeacherScope{}, nil
}

func (s *rosterScopeSource) PeriodSlots(_ context.Context, _ string, _ string, _ string, _ string, _ string) (*academicclient.PeriodSlots, error) {
	if s.slotsErr != nil {
		return nil, s.slotsErr
	}
	if s.slots != nil {
		return s.slots, nil
	}
	return &academicclient.PeriodSlots{PeriodExists: true, Slots: []academicclient.PeriodSlot{}}, nil
}

// tenantStudents lists a class's pupils of the school asked, as member-service does.
type tenantStudents map[string][]memberclient.Student // school + "/" + class

func (d tenantStudents) ListStudents(_ context.Context, schoolID string, classID string, _ string, _ string) ([]memberclient.Student, error) {
	return d[schoolID+"/"+classID], nil
}

type fixedRegional struct{}

func (fixedRegional) GetRegional(context.Context, string) (*tenantclient.Regional, error) {
	return &tenantclient.Regional{Timezone: "Asia/Phnom_Penh"}, nil
}

type fixedYears struct{}

func (fixedYears) CurrentYear(context.Context, string) (*academicclient.CurrentYear, error) {
	return &academicclient.CurrentYear{Exists: true, StartDate: "2026-09-01", EndDate: "2027-08-31"}, nil
}

const (
	rosterSchoolA = "school-a"
	rosterSchoolB = "school-b"
	rosterToday   = "2026-12-15"
)

func setupRosterApp(t *testing.T, src *rosterScopeSource) (*fiber.App, *mockAttendanceRepository) {
	t.Helper()
	repo := newMockAttendanceRepository()
	if src.scopes == nil {
		src.scopes = map[string]*academicclient.TeacherScope{
			"usr-t1": {StaffID: "stf-1", Grants: []academicclient.TeacherGrant{{ClassID: "c1", SectionID: "s1", SubjectID: "m1", Source: "mapping"}}},
		}
	}
	students := tenantStudents{
		rosterSchoolA + "/c1": {
			{ID: "st-1", SchoolID: rosterSchoolA, ClassID: "c1", SectionID: "s1", FirstName: "Sok", LastName: "Dara", RollNumber: 7, Status: "ENROLLED", GuardianPhone: "012 345 678"},
			{ID: "st-2", SchoolID: rosterSchoolA, ClassID: "c1", SectionID: "s2", FirstName: "Other", Status: "ENROLLED"},
		},
		rosterSchoolB + "/c-b": {{ID: "st-b", SchoolID: rosterSchoolB, ClassID: "c-b", SectionID: "s-b", FirstName: "B", Status: "ENROLLED"}},
	}
	now := time.Date(2026, 12, 15, 5, 0, 0, 0, time.UTC) // 12:00 in Phnom Penh
	svc := newAttendanceServiceForTest(repo).
		UseTeacherScope(service.NewTeacherScopeResolver(src, students)).
		UseCalendar(service.NewAttendanceCalendar(fixedRegional{}, fixedYears{}).WithClock(func() time.Time { return now }))
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals(middleware.LocalTenantID, c.Get("X-Tenant-ID"))
		c.Locals(middleware.LocalUserID, c.Get("X-User-ID"))
		c.Locals(middleware.LocalUserRole, c.Get("X-User-Role"))
		return c.Next()
	})
	handler.NewAttendanceHTTPHandler(svc).RegisterRoutes(app.Group("/api/v1"))
	return app, repo
}

func rosterCall(t *testing.T, app *fiber.App, tenant string, user string, role string, method string, path string, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tenant-ID", tenant)
	req.Header.Set("X-User-ID", user)
	req.Header.Set("X-User-Role", role)
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	raw, _ := io.ReadAll(resp.Body)
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("body %s: %v", raw, err)
	}
	return resp.StatusCode, out
}

func reasonOf(out map[string]any) string {
	data, _ := out["data"].(map[string]any)
	reason, _ := data["reason"].(string)
	return reason
}

// The roster answer is an allow-listed DTO: exactly these keys, no guardian or member fields.
func TestRosterAnswersOnlyTheContractFields(t *testing.T) {
	t.Parallel()
	app, _ := setupRosterApp(t, &rosterScopeSource{})
	status, out := rosterCall(t, app, rosterSchoolA, "usr-t1", "TEACHER", "GET", "/api/v1/attendance/roster?class_id=c1&section_id=s1&date="+rosterToday, "")
	if status != 200 {
		t.Fatalf("status %d: %v", status, out)
	}
	data := out["data"].(map[string]any)
	keys := func(m map[string]any) []string {
		var k []string
		for key := range m {
			k = append(k, key)
		}
		slices.Sort(k)
		return k
	}
	if got, want := keys(data), []string{"already_saved", "class_id", "date", "max_date", "min_date", "mode", "period_id", "section_id", "students"}; !slices.Equal(got, want) {
		t.Errorf("roster keys %v, want %v", got, want)
	}
	pupils := data["students"].([]any)
	if len(pupils) != 1 {
		t.Fatalf("pupils %v, want only s1's", pupils)
	}
	pupil := pupils[0].(map[string]any)
	if got, want := keys(pupil), []string{"display_name", "roll_number", "status", "student_id"}; !slices.Equal(got, want) {
		t.Errorf("pupil keys %v, want %v", got, want)
	}
	if pupil["display_name"] != "Sok Dara" || pupil["roll_number"] != "07" || pupil["status"] != "PRESENT" || data["mode"] != "DAILY" ||
		data["min_date"] != "2026-12-08" || data["max_date"] != rosterToday {
		t.Errorf("pupil %v, data %v", pupil, data)
	}
}

func TestRosterStatusesAndReasons(t *testing.T) {
	t.Parallel()
	undecided := func(reason string) *rosterScopeSource {
		return &rosterScopeSource{slotsErr: &academicclient.PeriodUndecidedError{Reason: reason}}
	}
	const base = "/api/v1/attendance/roster?class_id=c1&section_id=s1&date=" + rosterToday
	period := base + "&mode=PERIOD&subject_id=m1&period_id=p1"
	tests := []struct {
		name       string
		src        *rosterScopeSource
		tenant     string
		user, role string
		path       string
		want       int
		wantReason string
	}{
		{name: "own section", path: base, want: 200},
		{name: "missing section_id parameter", path: "/api/v1/attendance/roster?class_id=c1&date=" + rosterToday, want: 400},
		{name: "empty section_id on a class with sections", path: "/api/v1/attendance/roster?class_id=c1&section_id=&date=" + rosterToday, want: 400},
		{name: "missing date is the school's today", path: "/api/v1/attendance/roster?class_id=c1&section_id=s1", want: 200},
		{name: "a malformed date", path: "/api/v1/attendance/roster?class_id=c1&section_id=s1&date=15-12-2026", want: 400},
		{name: "another section is not the teacher's", path: "/api/v1/attendance/roster?class_id=c1&section_id=s2&date=" + rosterToday, want: 403, wantReason: "out_of_scope"},
		{name: "another school's class", path: "/api/v1/attendance/roster?class_id=c-b&section_id=s-b&date=" + rosterToday, want: 404},
		{name: "another school's class for its admin's token of school A", role: "SCHOOL_ADMIN", user: "usr-admin", path: "/api/v1/attendance/roster?class_id=c-b&section_id=s-b&date=" + rosterToday, want: 404},
		{name: "today - 8 for a teacher", path: "/api/v1/attendance/roster?class_id=c1&section_id=s1&date=2026-12-07", want: 400, wantReason: "older_than_window"},
		{name: "tomorrow", path: "/api/v1/attendance/roster?class_id=c1&section_id=s1&date=2026-12-16", want: 400, wantReason: "future_date"},
		{name: "admin before the academic year", role: "SCHOOL_ADMIN", user: "usr-admin", path: "/api/v1/attendance/roster?class_id=c1&section_id=s2&date=2026-08-31", want: 400, wantReason: "outside_academic_year"},
		{name: "admin any section of the year", role: "SCHOOL_ADMIN", user: "usr-admin", path: "/api/v1/attendance/roster?class_id=c1&section_id=s2&date=2026-10-01", want: 200},
		{name: "scope unavailable", src: &rosterScopeSource{err: errors.New("down")}, path: base, want: 503, wantReason: "scope_unavailable"},
		{name: "academic answers 502 for the scope", src: &rosterScopeSource{err: errors.New("academic-service teacher-scope endpoint returned status 502")}, path: base, want: 503, wantReason: "scope_unavailable"},
		{name: "academic not reachable for the scope", src: &rosterScopeSource{err: &url.Error{Op: "Get", URL: "http://academic", Err: errors.New("connection refused")}}, path: base, want: 503, wantReason: "scope_unavailable"},
		{name: "academic answers 502 for the period slots", src: &rosterScopeSource{slotsErr: errors.New("academic-service period-slots endpoint returned status 502")}, path: period, want: 503, wantReason: "scope_unavailable"},
		{name: "another teacher's period", src: &rosterScopeSource{slots: &academicclient.PeriodSlots{PeriodExists: true, Slots: []academicclient.PeriodSlot{{TeacherID: "stf-2"}}}}, path: period, want: 403, wantReason: "out_of_scope"},
		{name: "no current year", src: undecided("no_current_year"), path: period, want: 503, wantReason: "no_current_year"},
		{name: "date outside terms", src: undecided("date_outside_terms"), path: period, want: 503, wantReason: "date_outside_terms"},
		{name: "slot of another term or year", src: undecided("slot_other_term_or_year"), path: period, want: 503, wantReason: "slot_other_term_or_year"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			src := tt.src
			if src == nil {
				src = &rosterScopeSource{}
			}
			tenant, user, role := tt.tenant, tt.user, tt.role
			if tenant == "" {
				tenant = rosterSchoolA
			}
			if user == "" {
				user, role = "usr-t1", "TEACHER"
			}
			app, _ := setupRosterApp(t, src)
			status, out := rosterCall(t, app, tenant, user, role, "GET", tt.path, "")
			if status != tt.want || reasonOf(out) != tt.wantReason {
				t.Errorf("status %d reason %q, want %d %q: %v", status, reasonOf(out), tt.want, tt.wantReason, out)
			}
			if tt.want >= 400 && out["error"] == "" {
				t.Errorf("no error message: %v", out)
			}
		})
	}
}

// A batch the timetable cannot decide carries the reason and the admin action, and writes nothing.
func TestBatchRefusalCarriesTheReason(t *testing.T) {
	t.Parallel()
	app, repo := setupRosterApp(t, &rosterScopeSource{slotsErr: &academicclient.PeriodUndecidedError{Reason: "date_outside_terms"}})
	body := `{"class_id":"c1","section_id":"s1","date":"` + rosterToday + `","attendance_mode":"PERIOD","period_id":"p1","subject_id":"m1","records":[{"student_id":"st-1","status":"ABSENT"}]}`
	status, out := rosterCall(t, app, rosterSchoolA, "usr-t1", "TEACHER", "POST", "/api/v1/attendance/batch", body)
	if status != 503 || reasonOf(out) != "date_outside_terms" || !strings.Contains(out["error"].(string), "school admin") {
		t.Fatalf("status %d: %v", status, out)
	}
	if len(repo.records) != 0 {
		t.Errorf("%d records written", len(repo.records))
	}
	// A teacher's PERIOD save with no period_id cannot be slot-checked: 400, nothing written.
	noPeriod := strings.Replace(body, `"period_id":"p1",`, "", 1)
	status, out = rosterCall(t, app, rosterSchoolA, "usr-t1", "TEACHER", "POST", "/api/v1/attendance/batch", noPeriod)
	if status != 400 || !strings.Contains(out["error"].(string), "period_id is required") || len(repo.records) != 0 {
		t.Fatalf("PERIOD without period_id: status %d: %v (%d records)", status, out, len(repo.records))
	}
	// A teacher's save of today - 8 is refused with the reason, nothing written.
	old := strings.Replace(body, rosterToday, "2026-12-07", 1)
	old = strings.Replace(old, `"attendance_mode":"PERIOD","period_id":"p1",`, `"attendance_mode":"DAILY",`, 1)
	status, out = rosterCall(t, app, rosterSchoolA, "usr-t1", "TEACHER", "POST", "/api/v1/attendance/batch", old)
	if status != 400 || reasonOf(out) != "older_than_window" || len(repo.records) != 0 {
		t.Fatalf("status %d: %v (%d records)", status, out, len(repo.records))
	}
}
