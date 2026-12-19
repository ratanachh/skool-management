package handler_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// fakeAttendanceGateway serves the teacher scope, the day's timetable, the roster and the batch.
type fakeAttendanceGateway struct {
	mu          sync.Mutex
	scope       domain.TeacherScopeView
	scopeStatus int
	slots       []domain.TimetableSlot
	datedSlots  *[]domain.TimetableSlot            // when set, the answer to a schedule request with a date
	rosters     map[string]domain.AttendanceRoster // class|section|mode|period
	saved       map[string]map[string]string       // register -> student -> status
	rosterFail  func(q url.Values) (int, string, string)
	batchFail   func() (int, string, string)
	// scheduleStatus, when set, refuses the timetable lookup; hangUpScope drops the scope call's
	// connection with no answer (the gateway cannot be reached).
	scheduleStatus int
	hangUpScope    bool
	batches        []map[string]any
	rosterCalls    []url.Values
}

func newFakeAttendanceGateway() *fakeAttendanceGateway {
	pupils := []domain.AttendanceRosterStudent{
		{StudentID: "st-1", DisplayName: "Sok Dara", RollNumber: "01", Status: "PRESENT"},
		{StudentID: "st-2", DisplayName: "Chan Bopha", RollNumber: "02", Status: "PRESENT"},
	}
	return &fakeAttendanceGateway{
		scope: domain.TeacherScopeView{Classes: []domain.TeacherScopeClass{
			{ClassID: "c7", ClassName: "Grade 7", SectionID: "s7a", SectionName: "Section A", CanTakeDaily: true, CanTakePeriod: true,
				Subjects: []domain.TeacherScopeSubject{{SubjectID: "math", Name: "Mathematics", NameKm: "គណិតវិទ្យា"}}},
			{ClassID: "c8", ClassName: "Grade 8", SectionID: "s8b", SectionName: "Section B", CanTakePeriod: true,
				Subjects: []domain.TeacherScopeSubject{{SubjectID: "sci", Name: "Science"}}},
		}},
		slots: []domain.TimetableSlot{
			{ID: "sl-2", ClassID: "c7", SectionID: "s7a", SubjectID: "math", PeriodID: "p2", StartTime: "09:00", EndTime: "09:50"},
			{ID: "sl-1", ClassID: "c7", SubjectID: "math", PeriodID: "p1", StartTime: "08:00", EndTime: "08:50"},
			{ID: "sl-other", ClassID: "c7", SectionID: "s7b", SubjectID: "math", PeriodID: "p3", StartTime: "10:00", EndTime: "10:50"},
			{ID: "sl-nosubj", ClassID: "c7", SectionID: "s7a", SubjectID: "art", PeriodID: "p4", StartTime: "11:00", EndTime: "11:50"},
		},
		rosters: map[string]domain.AttendanceRoster{
			"c7|s7a": {ClassID: "c7", SectionID: "s7a", Students: pupils},
			"c8|s8b": {ClassID: "c8", SectionID: "s8b", Students: pupils[:1]},
		},
		saved: map[string]map[string]string{},
	}
}

func (g *fakeAttendanceGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	writeJSON := func(status int, data any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": status < 300, "data": data})
	}
	refuse := func(status int, message string, reason string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		body := map[string]any{"success": false, "error": message}
		if reason != "" {
			body["data"] = map[string]string{"reason": reason}
		}
		_ = json.NewEncoder(w).Encode(body)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case r.URL.Path == "/api/v1/academic/teachers/me/scope":
		if g.hangUpScope {
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				_ = conn.Close()
			}
			return
		}
		if g.scopeStatus != 0 {
			refuse(g.scopeStatus, "teacher permissions are temporarily unavailable", "")
			return
		}
		writeJSON(http.StatusOK, g.scope)
	case r.URL.Path == "/api/v1/academic/timetable/teachers/me":
		if g.scheduleStatus != 0 {
			refuse(g.scheduleStatus, "bad gateway", "")
			return
		}
		if g.datedSlots != nil && r.URL.Query().Get("date") != "" {
			writeJSON(http.StatusOK, domain.TeacherSchedule{Slots: *g.datedSlots})
			return
		}
		writeJSON(http.StatusOK, domain.TeacherSchedule{Slots: g.slots})
	case r.URL.Path == "/api/v1/attendance/roster":
		q := r.URL.Query()
		g.rosterCalls = append(g.rosterCalls, q)
		if g.rosterFail != nil {
			if status, message, reason := g.rosterFail(q); status != 0 {
				refuse(status, message, reason)
				return
			}
		}
		roster, ok := g.rosters[q.Get("class_id")+"|"+q.Get("section_id")]
		if !ok {
			refuse(http.StatusNotFound, "class or section not found", "")
			return
		}
		roster.Date = q.Get("date")
		if roster.Date == "" {
			roster.Date = "2026-12-15"
		}
		roster.MinDate, roster.MaxDate = "2026-12-08", "2026-12-15"
		roster.Mode = strings.ToUpper(q.Get("mode"))
		roster.PeriodID = q.Get("period_id")
		key := strings.Join([]string{q.Get("class_id"), q.Get("section_id"), roster.Date, roster.Mode, roster.PeriodID}, "|")
		pupils := make([]domain.AttendanceRosterStudent, len(roster.Students))
		copy(pupils, roster.Students)
		if saved, ok := g.saved[key]; ok {
			roster.AlreadySaved = true
			for i := range pupils {
				if status, ok := saved[pupils[i].StudentID]; ok {
					pupils[i].Status = status
				}
			}
		}
		roster.Students = pupils
		writeJSON(http.StatusOK, roster)
	case r.URL.Path == "/api/v1/attendance/batch" && r.Method == http.MethodPost:
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		g.batches = append(g.batches, body)
		if g.batchFail != nil {
			if status, message, reason := g.batchFail(); status != 0 {
				refuse(status, message, reason)
				return
			}
		}
		period, _ := body["period_id"].(string)
		key := strings.Join([]string{body["class_id"].(string), body["section_id"].(string), body["date"].(string), body["attendance_mode"].(string), period}, "|")
		saved := map[string]string{}
		for _, rec := range body["records"].([]any) {
			m := rec.(map[string]any)
			saved[m["student_id"].(string)] = m["status"].(string)
		}
		g.saved[key] = saved
		writeJSON(http.StatusOK, domain.AttendanceBatchResult{TotalProcessed: len(saved)})
	default:
		writeJSON(http.StatusNotFound, nil)
	}
}

// attendanceSaveForm loads the grid and returns its hidden fields with every pupil's status.
func attendanceSaveForm(t *testing.T, app *fiber.App, page string) url.Values {
	t.Helper()
	resp, body := examRequest(t, app, "teacher", http.MethodGet, page, nil, false)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d", page, resp.StatusCode)
	}
	start := strings.Index(body, `data-testid="attendance-form"`)
	if start < 0 {
		t.Fatalf("no grid on %s: %s", page, body)
	}
	form := url.Values{}
	for _, m := range regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)"`).FindAllStringSubmatch(body[start:], -1) {
		form.Set(m[1], htmlUnescape(m[2]))
	}
	if form.Get("form_token") == "" {
		t.Fatalf("no form token on %s", page)
	}
	return form
}

// teacherAttendanceKhmer loads a page as a teacher in Khmer.
func teacherAttendanceKhmer(t *testing.T, app *fiber.App, target string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.AddCookie(&http.Cookie{Name: "skool_lang", Value: "km"})
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("teacher", "teacher.user", "Teacher User", "Riverside Academy")})
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func htmlUnescape(s string) string {
	return strings.NewReplacer("&#34;", `"`, "&amp;", "&", "&lt;", "<", "&gt;", ">", "&#39;", "'").Replace(s)
}

func TestTeacherAttendanceListsOnlyOwnSectionsAndTheRegister(t *testing.T) {
	t.Parallel()
	gateway := newFakeAttendanceGateway()
	app := payrollApp(t, gateway)

	resp, body := examRequest(t, app, "teacher", http.MethodGet, "/teacher/attendance", nil, false)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	// One option per section, the first one picked; its register is shown with today's window.
	assertContains(t, body,
		`<option value="c7|s7a" selected>Grade 7 · Section A</option>`,
		`<option value="c8|s8b">Grade 8 · Section B</option>`,
		`min="2026-12-08"`, `max="2026-12-15"`, `value="2026-12-15"`,
		"Sok Dara", "Chan Bopha", "Present 2 · Absent 0 · Late 0", "Save attendance", "Mark all present",
		`name="status_st-1" value="PRESENT"`,
	)
	// The "not available yet" panel is gone (AC8).
	assertNotContains(t, body, "will be available here in a later update", "data-testid=\"not-available\"")
	if len(gateway.rosterCalls) != 1 || gateway.rosterCalls[0].Get("mode") != "DAILY" || gateway.rosterCalls[0].Get("section_id") != "s7a" {
		t.Errorf("roster calls %v", gateway.rosterCalls)
	}

	// HTMX asks for the content only.
	_, partial := examRequest(t, app, "teacher", http.MethodGet, "/teacher/attendance?target=c7%7Cs7a", nil, true)
	if strings.Contains(partial, "<html") || !strings.Contains(partial, `id="attendance-root"`) {
		t.Errorf("HTMX answer is not the partial")
	}
}

func TestTeacherAttendanceSectionNotTheTeachersIsNotFound(t *testing.T) {
	t.Parallel()
	app := payrollApp(t, newFakeAttendanceGateway())
	for _, path := range []string{"/teacher/attendance?class_id=c9&section_id=s9", "/teacher/attendance?target=c7%7Cs7b"} {
		resp, body := examRequest(t, app, "teacher", http.MethodGet, path, nil, false)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", path, resp.StatusCode)
		}
		assertContains(t, body, "Page Not Found")
	}
	// The classes page link (class_id, section_id) opens that section.
	_, body := examRequest(t, app, "teacher", http.MethodGet, "/teacher/attendance?class_id=c8&section_id=s8b", nil, false)
	assertContains(t, body, `<option value="c8|s8b" selected>`)
}

func TestTeacherAttendanceOffersOnlyTheModesAndPeriodsOfTheSection(t *testing.T) {
	t.Parallel()
	gateway := newFakeAttendanceGateway()
	app := payrollApp(t, gateway)

	// Both modes: the switch is shown.
	_, body := examRequest(t, app, "teacher", http.MethodGet, "/teacher/attendance?target=c7%7Cs7a", nil, false)
	assertContains(t, body, `data-testid="attendance-mode"`, "Whole day", "By period")

	// PERIOD: the day's lessons of this section and the teacher's subjects, in time order.
	_, body = examRequest(t, app, "teacher", http.MethodGet, "/teacher/attendance?target=c7%7Cs7a&mode=PERIOD&date=2026-12-14", nil, false)
	assertContains(t, body, `<option value="p1|math" selected>08:00-08:50 · Mathematics</option>`, `<option value="p2|math">09:00-09:50 · Mathematics</option>`)
	assertNotContains(t, body, "p3|math", "p4|art")
	last := gateway.rosterCalls[len(gateway.rosterCalls)-1]
	if last.Get("mode") != "PERIOD" || last.Get("period_id") != "p1" || last.Get("subject_id") != "math" || last.Get("date") != "2026-12-14" {
		t.Errorf("PERIOD roster call %v", last)
	}

	// Only PERIOD allowed: no switch, the mode is fixed, and a day with no lesson shows the note and no grid.
	_, body = examRequest(t, app, "teacher", http.MethodGet, "/teacher/attendance?target=c8%7Cs8b&date=2026-12-14", nil, false)
	assertNotContains(t, body, `data-testid="attendance-mode"`, `data-testid="attendance-form"`)
	assertContains(t, body, `name="mode" value="PERIOD"`, "You have no lessons with this class on this day.")
}

func TestTeacherAttendanceSaveSendsOneBatchAndShowsTheSavedRegister(t *testing.T) {
	t.Parallel()
	gateway := newFakeAttendanceGateway()
	app := payrollApp(t, gateway)

	form := attendanceSaveForm(t, app, "/teacher/attendance?target=c7%7Cs7a&date=2026-12-14")
	form.Set("status_st-1", "ABSENT")
	form.Set("status_st-2", "LATE")
	form.Set("status_st-intruder", "ABSENT") // not on the roster: never sent
	resp, body := examRequest(t, app, "teacher", http.MethodPost, "/teacher/attendance", form, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if len(gateway.batches) != 1 {
		t.Fatalf("%d batches, want 1", len(gateway.batches))
	}
	batch := gateway.batches[0]
	if _, ok := batch["taken_by_teacher_id"]; ok {
		t.Errorf("the page sent taken_by_teacher_id: %v", batch)
	}
	records := batch["records"].([]any)
	if batch["attendance_mode"] != "DAILY" || batch["date"] != "2026-12-14" || batch["section_id"] != "s7a" || len(records) != 2 {
		t.Errorf("batch %v", batch)
	}
	assertContains(t, body, "Attendance saved", "Attendance was already saved for this day.", "Present 0 · Absent 1 · Late 1",
		`name="status_st-1" value="ABSENT"`, `name="status_st-2" value="LATE"`)

	// The same form token cannot be used twice.
	resp, body = examRequest(t, app, "teacher", http.MethodPost, "/teacher/attendance", form, true)
	if resp.StatusCode != http.StatusOK || len(gateway.batches) != 1 {
		t.Fatalf("a replayed form was saved (status %d, %d batches)", resp.StatusCode, len(gateway.batches))
	}
	assertContains(t, body, "This form has expired.")
}

// A posted status outside present, absent, late, excused and half day is ignored: the pupil keeps the
// register's status.
func TestTeacherAttendanceSaveIgnoresAnUnknownStatus(t *testing.T) {
	t.Parallel()
	gateway := newFakeAttendanceGateway()
	app := payrollApp(t, gateway)
	form := attendanceSaveForm(t, app, "/teacher/attendance?target=c7%7Cs7a&date=2026-12-14")
	form.Set("status_st-1", "HACKED")
	form.Set("status_st-2", "absent")
	examRequest(t, app, "teacher", http.MethodPost, "/teacher/attendance", form, true)
	if len(gateway.batches) != 1 {
		t.Fatalf("%d batches", len(gateway.batches))
	}
	got := map[string]string{}
	for _, rec := range gateway.batches[0]["records"].([]any) {
		m := rec.(map[string]any)
		got[m["student_id"].(string)] = m["status"].(string)
	}
	if got["st-1"] != "PRESENT" || got["st-2"] != "ABSENT" {
		t.Errorf("records %v, want st-1 PRESENT (unknown ignored), st-2 ABSENT", got)
	}
}

// A posted register the page cannot show as posted (another teacher's period, a mode the section does
// not allow, a changed date) is refused with nothing saved, never saved to a register the page
// fell back to.
func TestTeacherAttendanceSaveRefusesARegisterThatIsNotTheTeachers(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]map[string]string{
		"another teacher's period": {"period": "p9|math"},
		"another subject":          {"period": "p1|art"},
		"a mode not allowed":       {"mode": "WEEKLY"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			gateway := newFakeAttendanceGateway()
			app := payrollApp(t, gateway)
			form := attendanceSaveForm(t, app, "/teacher/attendance?target=c7%7Cs7a&mode=PERIOD&date=2026-12-14")
			for key, value := range change {
				form.Set(key, value)
			}
			form.Set("status_st-1", "ABSENT")
			_, body := examRequest(t, app, "teacher", http.MethodPost, "/teacher/attendance", form, true)
			if len(gateway.batches) != 0 {
				t.Fatalf("saved %v", gateway.batches)
			}
			assertContains(t, body, "This class or period is not yours")
			assertNotContains(t, body, "Attendance saved")
		})
	}
}

func TestTeacherAttendanceRefusalsAreClearInEnglishAndKhmer(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name           string
		status         int
		reason         string
		apiMessage     string
		wantEn, wantKm string
		wantNot        string
	}{
		{name: "another teacher's period or class", status: 403, reason: "out_of_scope", apiMessage: "you can only work with the classes...",
			wantEn: "This class or period is not yours, or another teacher already recorded it. Your school admin can correct it.",
			wantKm: "អ្នកគ្រប់គ្រងសាលាអាចកែតម្រូវវាបាន"},
		{name: "a 403 with no reason", status: 403,
			wantEn: "This class or period is not yours, or another teacher already recorded it.", wantKm: "គ្រូម្នាក់ទៀតបានកត់ត្រារួចហើយ"},
		{name: "no current year", status: 503, reason: "no_current_year",
			wantEn: "Ask your school admin to set the current academic year.", wantKm: "សូមស្នើអ្នកគ្រប់គ្រងសាលាឱ្យកំណត់ឆ្នាំសិក្សាបច្ចុប្បន្ន"},
		{name: "date outside terms", status: 503, reason: "date_outside_terms",
			wantEn: "This date is outside every term of the current academic year. Ask your school admin to check the term dates.", wantKm: "កាលបរិច្ឆេទនេះនៅក្រៅគ្រប់ឆមាស"},
		{name: "slot of another term or year", status: 503, reason: "slot_other_term_or_year",
			wantEn: "Ask your school admin to update the timetable for this term.", wantKm: "កាលវិភាគនៃម៉ោងសិក្សានេះជារបស់ឆមាស ឬឆ្នាំសិក្សាផ្សេង"},
		{name: "scope unavailable", status: 503, reason: "scope_unavailable",
			wantEn: "We can&#39;t check your class permissions right now", wantKm: "យើងមិនអាចពិនិត្យសិទ្ធិលើថ្នាក់របស់អ្នកបានទេ"},
		{name: "a server error is the generic message", status: 500, apiMessage: "pq: secret detail",
			wantEn: "Something went wrong. Please try again.", wantKm: "", wantNot: "secret detail"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gateway := newFakeAttendanceGateway()
			app := payrollApp(t, gateway)
			form := attendanceSaveForm(t, app, "/teacher/attendance?target=c7%7Cs7a&date=2026-12-14")
			form.Set("status_st-1", "ABSENT")
			gateway.mu.Lock()
			gateway.batchFail = func() (int, string, string) { return tt.status, tt.apiMessage, tt.reason }
			gateway.mu.Unlock()
			_, body := examRequest(t, app, "teacher", http.MethodPost, "/teacher/attendance", form, true)
			assertContains(t, body, tt.wantEn, `name="status_st-1" value="ABSENT"`) // the taps are kept
			if tt.wantNot != "" {
				assertNotContains(t, body, tt.wantNot)
			}
			assertNotContains(t, body, "Attendance saved")

			if tt.wantKm == "" {
				return
			}
			// The same refusal when loading the grid, in Khmer.
			gateway.mu.Lock()
			gateway.rosterFail = func(q url.Values) (int, string, string) {
				if q.Get("date") == "2026-12-14" {
					return tt.status, tt.apiMessage, tt.reason
				}
				return 0, "", ""
			}
			gateway.mu.Unlock()
			body = teacherAttendanceKhmer(t, app, "/teacher/attendance?target=c7%7Cs7a&date=2026-12-14")
			if !strings.Contains(body, tt.wantKm) {
				t.Errorf("km page lacks %q", tt.wantKm)
			}
		})
	}
}

// A lesson the timetable cannot place on the date (here: the date is outside every term) shows the
// backend's reason, in English and Khmer, never "no lessons"; a day with no lesson of the section
// still says "no lessons".
func TestTeacherAttendancePeriodOutsideTermsNamesTheReason(t *testing.T) {
	t.Parallel()
	gateway := newFakeAttendanceGateway()
	none := []domain.TimetableSlot{}
	gateway.datedSlots = &none
	for i := range gateway.slots {
		gateway.slots[i].DayOfWeek = "MONDAY"
	}
	gateway.rosterFail = func(q url.Values) (int, string, string) {
		if q.Get("period_id") != "" && q.Get("date") == "2026-12-14" {
			return http.StatusServiceUnavailable, "This date is outside every term.", "date_outside_terms"
		}
		return 0, "", ""
	}
	app := payrollApp(t, gateway)
	// 2026-12-14 is a Monday.
	_, body := examRequest(t, app, "teacher", http.MethodGet, "/teacher/attendance?target=c7%7Cs7a&mode=PERIOD&date=2026-12-14", nil, false)
	assertContains(t, body, "This date is outside every term of the current academic year. Ask your school admin to check the term dates.")
	assertNotContains(t, body, "You have no lessons with this class on this day.", `data-testid="attendance-form"`)
	if km := teacherAttendanceKhmer(t, app, "/teacher/attendance?target=c7%7Cs7a&mode=PERIOD&date=2026-12-14"); !strings.Contains(km, "កាលបរិច្ឆេទនេះនៅក្រៅគ្រប់ឆមាស") {
		t.Error("Khmer reason missing")
	}

	// Tuesday: the section has no lesson that weekday, so "no lessons".
	_, body = examRequest(t, app, "teacher", http.MethodGet, "/teacher/attendance?target=c7%7Cs7a&mode=PERIOD&date=2026-12-15", nil, false)
	assertContains(t, body, "You have no lessons with this class on this day.")
}

// A date outside the window shows the backend's reason and keeps the picker on the allowed range.
func TestTeacherAttendanceDateOutsideTheWindow(t *testing.T) {
	t.Parallel()
	gateway := newFakeAttendanceGateway()
	gateway.rosterFail = func(q url.Values) (int, string, string) {
		if q.Get("date") == "2026-12-01" {
			return http.StatusBadRequest, "Attendance older than 7 days can only be changed by your school admin.", "older_than_window"
		}
		return 0, "", ""
	}
	app := payrollApp(t, gateway)
	_, body := examRequest(t, app, "teacher", http.MethodGet, "/teacher/attendance?target=c7%7Cs7a&date=2026-12-01", nil, false)
	assertContains(t, body, "Attendance older than 7 days can only be changed by your school admin.", `min="2026-12-08"`, `max="2026-12-15"`, `value="2026-12-01"`)
	assertNotContains(t, body, `data-testid="attendance-form"`)
}

// The pickers keep working while the date input holds a refused date outside min and max: the form is
// not validated by the browser before htmx sends it (the server checks the date and says why).
func TestTeacherAttendancePickersStillSendAfterARefusedDate(t *testing.T) {
	t.Parallel()
	gateway := newFakeAttendanceGateway()
	gateway.rosterFail = func(q url.Values) (int, string, string) {
		if q.Get("date") == "2026-12-01" {
			return http.StatusBadRequest, "Attendance older than 7 days can only be changed by your school admin.", "older_than_window"
		}
		return 0, "", ""
	}
	app := payrollApp(t, gateway)
	_, body := examRequest(t, app, "teacher", http.MethodGet, "/teacher/attendance?target=c7%7Cs7a&date=2026-12-01", nil, true)
	pickers := regexp.MustCompile(`<form[^>]*data-testid="attendance-pickers"[^>]*>`).FindString(body)
	if pickers == "" {
		t.Fatalf("no pickers form: %s", body)
	}
	if !regexp.MustCompile(`\snovalidate[\s>]`).MatchString(pickers) {
		t.Errorf("pickers form is validated before htmx sends it, so a refused date blocks every picker: %s", pickers)
	}
	assertContains(t, body, `value="2026-12-01"`, `min="2026-12-08"`)
}

// A save the server refuses for its date (the register of that date cannot be shown) keeps the
// teacher's taps on the page, tied to the register, nothing is sent; the grid of the fixed date
// names the same register, so the page puts the taps back there.
func TestTeacherAttendanceRefusedDateKeepsTheTapsForTheFixedDate(t *testing.T) {
	t.Parallel()
	gateway := newFakeAttendanceGateway()
	app := payrollApp(t, gateway)
	form := attendanceSaveForm(t, app, "/teacher/attendance?target=c7%7Cs7a&date=2026-12-14")
	form.Set("status_st-1", "ABSENT")
	form.Set("status_st-2", "LATE")
	form.Set("status_st-3", "BOGUS")
	gateway.mu.Lock()
	gateway.rosterFail = func(q url.Values) (int, string, string) {
		if q.Get("date") == "2026-12-14" {
			return http.StatusBadRequest, "Attendance older than 7 days can only be changed by your school admin.", "older_than_window"
		}
		return 0, "", ""
	}
	gateway.mu.Unlock()

	_, body := examRequest(t, app, "teacher", http.MethodPost, "/teacher/attendance", form, true)
	assertContains(t, body,
		"Attendance older than 7 days can only be changed by your school admin.",
		`data-attendance-pending="{&#34;st-1&#34;:&#34;ABSENT&#34;,&#34;st-2&#34;:&#34;LATE&#34;}"`,
		`data-attendance-register="c7|s7a|DAILY||"`,
		`data-testid="attendance-pickers"`)
	assertNotContains(t, body, "BOGUS", "data-attendance-saved", "Attendance saved")
	gateway.mu.Lock()
	batches := len(gateway.batches)
	gateway.mu.Unlock()
	if batches != 0 {
		t.Errorf("%d batches sent for a refused date", batches)
	}

	// The fixed date's grid is the same register: the page script puts the taps back on it.
	_, body = examRequest(t, app, "teacher", http.MethodGet, "/teacher/attendance?target=c7%7Cs7a&date=2026-12-15", nil, true)
	assertContains(t, body, `data-attendance-grid data-attendance-register="c7|s7a|DAILY||"`)
	assertNotContains(t, body, "data-attendance-pending")
}

// Taps of a lesson whose date was refused belong to that lesson only: the kept taps name the posted
// period and subject even when the refused date's page falls back to another lesson, and the grids of
// other lessons name a different register, so the page never puts them back there.
func TestTeacherAttendanceRefusedPeriodTapsBelongToTheirLessonOnly(t *testing.T) {
	t.Parallel()
	gateway := newFakeAttendanceGateway()
	app := payrollApp(t, gateway)
	form := attendanceSaveForm(t, app, "/teacher/attendance?target=c7%7Cs7a&mode=PERIOD&period=p2%7Cmath&date=2026-12-14")
	if form.Get("period") != "p2|math" {
		t.Fatalf("posted period %q", form.Get("period"))
	}
	form.Set("status_st-1", "ABSENT")
	form.Set("date", "2026-12-01")
	gateway.mu.Lock()
	// The refused date has only the first lesson, so the page falls back to it.
	firstOnly := []domain.TimetableSlot{gateway.slots[1]}
	gateway.datedSlots = &firstOnly
	gateway.rosterFail = func(q url.Values) (int, string, string) {
		if q.Get("date") == "2026-12-01" {
			return http.StatusBadRequest, "Attendance older than 7 days can only be changed by your school admin.", "older_than_window"
		}
		return 0, "", ""
	}
	gateway.mu.Unlock()

	_, body := examRequest(t, app, "teacher", http.MethodPost, "/teacher/attendance", form, true)
	assertContains(t, body, `data-attendance-pending="{&#34;st-1&#34;:&#34;ABSENT&#34;,&#34;st-2&#34;:&#34;PRESENT&#34;}"`,
		`data-attendance-register="c7|s7a|PERIOD|p2|math"`)

	// The fixed date's grid of the other lesson is another register: the taps are dropped there.
	_, body = examRequest(t, app, "teacher", http.MethodGet, "/teacher/attendance?target=c7%7Cs7a&mode=PERIOD&period=p1%7Cmath&date=2026-12-15", nil, true)
	assertContains(t, body, `data-attendance-grid data-attendance-register="c7|s7a|PERIOD|p1|math"`)
	assertNotContains(t, body, `data-attendance-register="c7|s7a|PERIOD|p2|math"`)

	// The same lesson on the fixed date is the same register: they go back there.
	gateway.mu.Lock()
	gateway.datedSlots = nil
	gateway.mu.Unlock()
	_, body = examRequest(t, app, "teacher", http.MethodGet, "/teacher/attendance?target=c7%7Cs7a&mode=PERIOD&period=p2%7Cmath&date=2026-12-15", nil, true)
	assertContains(t, body, `data-attendance-grid data-attendance-register="c7|s7a|PERIOD|p2|math"`)
}

func TestTeacherAttendanceScopeStates(t *testing.T) {
	t.Parallel()
	unavailable := newFakeAttendanceGateway()
	unavailable.scopeStatus = http.StatusServiceUnavailable
	_, body := examRequest(t, payrollApp(t, unavailable), "teacher", http.MethodGet, "/teacher/attendance", nil, false)
	assertContains(t, body, "We can&#39;t check your class permissions right now", `data-testid="attendance-retry"`)
	assertNotContains(t, body, `data-testid="attendance-pickers"`)

	failed := newFakeAttendanceGateway()
	failed.scopeStatus = http.StatusInternalServerError
	_, body = examRequest(t, payrollApp(t, failed), "teacher", http.MethodGet, "/teacher/attendance", nil, false)
	assertContains(t, body, `data-testid="list-error"`)

	none := newFakeAttendanceGateway()
	none.scope = domain.TeacherScopeView{}
	_, body = examRequest(t, payrollApp(t, none), "teacher", http.MethodGet, "/teacher/attendance", nil, false)
	assertContains(t, body, "You have no classes assigned yet. Ask your school admin.")
	assertNotContains(t, body, `data-testid="attendance-pickers"`)
}

// academic-service down: the gateway answers 502 (or 504), or gives no answer at all. Each is the
// same "try again" text as the fail-closed 503, in English and Khmer, never the generic error.
func TestTeacherAttendanceUnreachableServiceSaysTryAgainInEnglishAndKhmer(t *testing.T) {
	t.Parallel()
	const wantEn = "We can&#39;t check your class permissions right now"
	const wantKm = "យើងមិនអាចពិនិត្យសិទ្ធិលើថ្នាក់របស់អ្នកបានទេ"
	tests := []struct {
		name  string
		setup func(g *fakeAttendanceGateway)
		path  string
	}{
		{name: "scope lookup answers 502", setup: func(g *fakeAttendanceGateway) { g.scopeStatus = http.StatusBadGateway }, path: "/teacher/attendance"},
		{name: "scope lookup answers 504", setup: func(g *fakeAttendanceGateway) { g.scopeStatus = http.StatusGatewayTimeout }, path: "/teacher/attendance"},
		{name: "scope lookup gets no answer", setup: func(g *fakeAttendanceGateway) { g.hangUpScope = true }, path: "/teacher/attendance"},
		{name: "timetable lookup answers 502", setup: func(g *fakeAttendanceGateway) { g.scheduleStatus = http.StatusBadGateway }, path: "/teacher/attendance?target=c7%7Cs7a&mode=PERIOD&date=2026-12-14"},
		{name: "roster answers 502", setup: func(g *fakeAttendanceGateway) {
			g.rosterFail = func(url.Values) (int, string, string) { return http.StatusBadGateway, "bad gateway", "" }
		}, path: "/teacher/attendance?target=c7%7Cs7a&date=2026-12-14"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gateway := newFakeAttendanceGateway()
			tt.setup(gateway)
			app := payrollApp(t, gateway)
			_, body := examRequest(t, app, "teacher", http.MethodGet, tt.path, nil, false)
			assertContains(t, body, wantEn)
			assertNotContains(t, body, "Something went wrong", `data-testid="list-error"`)
			if km := teacherAttendanceKhmer(t, app, tt.path); !strings.Contains(km, wantKm) {
				t.Errorf("km page lacks %q", wantKm)
			}
		})
	}
}

func TestTeacherAttendanceIsTeachersOnly(t *testing.T) {
	t.Parallel()
	app := payrollApp(t, newFakeAttendanceGateway())
	for _, role := range []string{"student", "parent", "school_admin"} {
		resp, _ := examRequest(t, app, role, http.MethodGet, "/teacher/attendance", nil, false)
		if resp.StatusCode == http.StatusOK {
			t.Errorf("%s got the teacher attendance page", role)
		}
	}
}
