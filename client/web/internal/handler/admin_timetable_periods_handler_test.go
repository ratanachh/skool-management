package handler_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

const periodsCall = "GET /api/v1/academic/timetable/periods"

// newFakePeriodsGateway is the shared fake gateway with two periods and the period writes.
func newFakePeriodsGateway() *fakeExamGateway {
	g := newFakeExamGateway()
	g.overrides[periodsCall] = academicReply(http.StatusOK, []domain.TimetablePeriod{
		{ID: "p-1", Name: "Period 1", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:50", Type: "LESSON", DayOfWeek: "ALL"},
		{ID: "p-brk", Name: "Morning break", PeriodNumber: 2, StartTime: "08:50", EndTime: "09:05", Type: "BREAK", DayOfWeek: "FRIDAY"},
	})
	g.overrides["POST /api/v1/academic/timetable/periods"] = academicReply(http.StatusCreated, map[string]string{"id": "p-new"})
	g.overrides["PUT /api/v1/academic/timetable/periods/p-1"] = academicReply(http.StatusOK, map[string]string{"id": "p-1"})
	g.overrides["DELETE /api/v1/academic/timetable/periods/p-brk"] = academicReply(http.StatusOK, map[string]string{"message": "deleted"})
	return g
}

func periodFormValues(target string) url.Values {
	if strings.HasSuffix(target, "/delete") {
		return url.Values{}
	}
	return url.Values{"period_number": {" 3 "}, "name": {" Period 3 "}, "start_time": {"09:05"}, "end_time": {"09:55:00"},
		"type": {"lesson"}, "day_of_week": {"monday"}}
}

const periodWriteBody = `{"name":"Period 3","period_number":3,"start_time":"09:05","end_time":"09:55","type":"LESSON","day_of_week":"MONDAY"}`

// periodWrites are the page's write routes with the gateway call each one makes.
var periodWrites = []struct {
	name, target, call, body, redirect string
}{
	{"create", "/admin/timetable/periods", "POST /api/v1/academic/timetable/periods", periodWriteBody, "/admin/timetable/periods?notice=created"},
	{"edit", "/admin/timetable/periods/p-1", "PUT /api/v1/academic/timetable/periods/p-1", periodWriteBody, "/admin/timetable/periods?notice=saved"},
	{"delete", "/admin/timetable/periods/p-brk/delete", "DELETE /api/v1/academic/timetable/periods/p-brk", "", "/admin/timetable/periods?notice=deleted"},
}

const writePeriodCreate, writePeriodEdit, writePeriodDelete = 0, 1, 2

func TestTimetablePeriodsPageListsPeriodsWithTheirDialogs(t *testing.T) {
	gateway := newFakePeriodsGateway()
	resp, body := examRequest(t, payrollApp(t, gateway), "school_admin", http.MethodGet, "/admin/timetable/periods", nil, false)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	assertContains(t, body, "Bell schedule", `data-testid="periods-table"`,
		"Period 1", "08:00 – 08:50", "Lesson", "Every day",
		"Morning break", "08:50 – 09:05", "Break", "Friday",
		`aria-label="Edit – Period 1"`, `aria-label="Delete – Morning break"`,
		// The edit dialog starts from the saved values.
		`hx-post="/admin/timetable/periods/p-brk"`, `value="Morning break"`, `value="08:50"`, `value="09:05"`,
		`<option value="BREAK" selected>`, `<option value="FRIDAY" selected>`,
		// A new period is a lesson on every day.
		`hx-post="/admin/timetable/periods"`, `<option value="LESSON" selected>`, `<option value="ALL" selected>`,
		`hx-post="/admin/timetable/periods/p-1/delete"`)
}

// The edit dialog says that lessons move with the period, and the delete confirm says that a period
// with lessons can't be deleted.
func TestTimetablePeriodDialogsSayWhatTheWriteDoes(t *testing.T) {
	_, body := examRequest(t, payrollApp(t, newFakePeriodsGateway()), "school_admin", http.MethodGet, "/admin/timetable/periods", nil, false)
	assertContains(t, body, "Lessons booked in this period move to its new times",
		"Delete Morning break? A period with lessons booked in it can&#39;t be deleted")
}

func TestTimetablePeriodWritesSendOnlyWhatTheFormHolds(t *testing.T) {
	for _, w := range periodWrites {
		for _, htmx := range []bool{true, false} {
			t.Run(w.name, func(t *testing.T) {
				gateway := newFakePeriodsGateway()
				app := payrollApp(t, gateway)
				form := periodFormValues(w.target)
				// Hand-made fields never reach the backend.
				form.Set("school_id", "other-school")
				form.Set("id", "p-other")
				form.Set("form_token", examFormToken(t, app, "/admin/timetable/periods", w.target))

				resp, _ := examRequest(t, app, "school_admin", http.MethodPost, w.target, form, htmx)
				status, header := http.StatusSeeOther, "Location"
				if htmx {
					status, header = http.StatusOK, "HX-Redirect"
				}
				if resp.StatusCode != status || resp.Header.Get(header) != w.redirect {
					t.Errorf("status %d, %s %q", resp.StatusCode, header, resp.Header.Get(header))
				}
				if got := gateway.count(w.call); got != 1 {
					t.Fatalf("%s called %d times, want 1", w.call, got)
				}
				if got := strings.TrimSpace(gateway.body(w.call)); got != w.body && (w.body != "" || got != "null") {
					t.Errorf("body = %s, want %s", got, w.body)
				}
			})
		}
	}
}

func TestTimetablePeriodsSuccessNoticeShowsOnTheReloadedPage(t *testing.T) {
	app := payrollApp(t, newFakePeriodsGateway())
	for notice, want := range map[string]string{"created": "Period added.", "saved": "Period saved.", "deleted": "Period deleted."} {
		_, body := examRequest(t, app, "school_admin", http.MethodGet, "/admin/timetable/periods?notice="+notice, nil, false)
		assertContains(t, body, `role="status"`, want)
	}
}

func TestTimetablePeriodFormTokenWorksOnce(t *testing.T) {
	for _, w := range periodWrites {
		t.Run(w.name, func(t *testing.T) {
			gateway := newFakePeriodsGateway()
			app := payrollApp(t, gateway)
			form := periodFormValues(w.target)

			_, body := examRequest(t, app, "school_admin", http.MethodPost, w.target, form, true)
			assertContains(t, body, "This form has expired", `name="form_token"`)

			form.Set("form_token", examFormToken(t, app, "/admin/timetable/periods", w.target))
			examRequest(t, app, "school_admin", http.MethodPost, w.target, form, true)
			_, body = examRequest(t, app, "school_admin", http.MethodPost, w.target, form, true)
			assertContains(t, body, "This form has expired")
			if got := gateway.count(w.call); got != 1 {
				t.Errorf("%s called %d times, want 1", w.call, got)
			}
		})
	}
}

// Every backend refusal shows in the dialog's error slot (en and km), never as a 500 page, and the
// fresh form token lets the admin retry. A server error or an unreachable gateway shows the generic
// message without its detail.
func TestTimetablePeriodRefusalsShowInTheDialog(t *testing.T) {
	for _, tt := range []struct {
		name    string
		write   int
		status  int
		message string
		en, km  string
	}{
		{"end before start", writePeriodCreate, http.StatusBadRequest, "period end time must be after start time",
			"The end time must be after the start time.", "ម៉ោងបញ្ចប់ត្រូវតែនៅក្រោយម៉ោងចាប់ផ្តើម។"},
		{"overlapping create", writePeriodCreate, http.StatusConflict, "period times overlap another period: Period 1",
			"These times overlap Period 1. Choose times outside it.", "ម៉ោងទាំងនេះជាន់គ្នាជាមួយ Period 1។"},
		{"overlapping edit", writePeriodEdit, http.StatusConflict, "period times overlap another period: Morning break",
			"These times overlap Morning break.", "ម៉ោងទាំងនេះជាន់គ្នាជាមួយ Morning break។"},
		{"edit clashing with a booked teacher", writePeriodEdit, http.StatusConflict,
			"teacher is already assigned to another class in this period: Grade 7 at 08:00",
			"a teacher booked in this period already teaches another class", "គ្រូដែលបានកក់ក្នុងម៉ោងនេះ"},
		{"edit clashing with a booked room", writePeriodEdit, http.StatusConflict,
			"room is already occupied by another class in this period: R1",
			"a room booked in this period is already used", "បន្ទប់ដែលបានកក់ក្នុងម៉ោងនេះ"},
		{"edit clashing with a booked class", writePeriodEdit, http.StatusConflict,
			"class or section already has a scheduled subject in this period: Grade 7",
			"a class booked in this period already has another lesson", "ថ្នាក់ដែលបានកក់ក្នុងម៉ោងនេះ"},
		{"period gone", writePeriodEdit, http.StatusNotFound, "timetable period not found",
			"This period was not found. Reload the page.", "រកមិនឃើញម៉ោងសិក្សានេះទេ"},
		{"delete of a period with one lesson", writePeriodDelete, http.StatusConflict, "period has lessons in the timetable: 1 lesson",
			"Lessons are booked in this period (1). Remove them from the timetable first", "មានមេរៀនកក់ក្នុងម៉ោងសិក្សានេះ (1)"},
		{"delete of a period with lessons", writePeriodDelete, http.StatusConflict, "period has lessons in the timetable: 12 lessons",
			"Lessons are booked in this period (12).", "មានមេរៀនកក់ក្នុងម៉ោងសិក្សានេះ (12)"},
		{"another refusal", writePeriodCreate, http.StatusBadRequest, "some new rule of the backend",
			"some new rule of the backend", "some new rule of the backend"},
		{"server error", writePeriodDelete, http.StatusInternalServerError, "pq: deadlock detected",
			"Your changes couldn&#39;t be saved", ""},
		{"gateway down", writePeriodEdit, http.StatusBadGateway, "dial tcp 10.0.0.1",
			"Your changes couldn&#39;t be saved", ""},
	} {
		w := periodWrites[tt.write]
		for _, lang := range []string{"en", "km"} {
			want := tt.en
			if lang == "km" {
				want = tt.km
			}
			if want == "" {
				continue
			}
			t.Run(tt.name+" "+lang, func(t *testing.T) {
				gateway := newFakePeriodsGateway()
				saved := gateway.overrides[w.call]
				gateway.overrides[w.call] = examFail(tt.status, tt.message)
				if lang == "km" {
					gateway.overrides["GET /api/v1/tenants/me"] = academicReply(http.StatusOK,
						domain.SchoolTenant{ID: "t-1", Name: "Riverside Academy", Regional: domain.TenantRegional{Currency: "USD", DefaultLanguage: "km"}})
				}
				app := payrollApp(t, gateway)
				form := periodFormValues(w.target)
				form.Set("form_token", examFormToken(t, app, "/admin/timetable/periods", w.target))

				resp, body := examRequest(t, app, "school_admin", http.MethodPost, w.target, form, true)
				if resp.StatusCode != http.StatusOK {
					t.Errorf("status = %d, want the form error with 200", resp.StatusCode)
				}
				assertContains(t, body, `role="alert"`, want)
				assertNotContains(t, body, "admin.timetable.", "{name}", "{count}")
				if tt.status >= http.StatusInternalServerError {
					assertNotContains(t, body, tt.message)
				}

				match := formTokenRe.FindStringSubmatch(body)
				if match == nil {
					t.Fatal("the error has no fresh form token")
				}
				gateway.mu.Lock()
				gateway.overrides[w.call] = saved
				gateway.mu.Unlock()
				form.Set("form_token", match[1])
				resp, _ = examRequest(t, app, "school_admin", http.MethodPost, w.target, form, true)
				if got := resp.Header.Get("HX-Redirect"); got != w.redirect {
					t.Errorf("retry HX-Redirect = %q", got)
				}
			})
		}
	}
}

// A field the backend could not read is refused on the page, before any call; the order of the
// times is the backend's rule.
func TestTimetablePeriodFormRejectsUnreadableFieldsBeforeTheBackend(t *testing.T) {
	for _, tt := range []struct {
		field, value, want string
	}{
		{"period_number", "", "Enter a period number from 1 to 99."},
		{"period_number", "0", "Enter a period number from 1 to 99."},
		{"period_number", "100", "Enter a period number from 1 to 99."},
		{"period_number", "two", "Enter a period number from 1 to 99."},
		{"name", "  ", "Enter a name of at most 100 characters."},
		{"name", strings.Repeat("ក", 101), "Enter a name of at most 100 characters."},
		{"start_time", "", "Enter a start and an end time."},
		{"end_time", "25:00", "Enter a start and an end time."},
		{"end_time", "9am", "Enter a start and an end time."},
		{"type", "LUNCH", "Choose a type from the list."},
		{"day_of_week", "MON", "Choose a day from the list."},
	} {
		for _, w := range periodWrites[:writePeriodDelete] {
			t.Run(w.name+" "+tt.field+"="+tt.value, func(t *testing.T) {
				gateway := newFakePeriodsGateway()
				app := payrollApp(t, gateway)
				form := periodFormValues(w.target)
				form.Set(tt.field, tt.value)
				form.Set("form_token", examFormToken(t, app, "/admin/timetable/periods", w.target))
				_, body := examRequest(t, app, "school_admin", http.MethodPost, w.target, form, true)
				assertContains(t, body, tt.want, `name="form_token"`)
				if got := gateway.count(w.call); got != 0 {
					t.Errorf("%s called %d times, want 0", w.call, got)
				}
			})
		}
	}
	t.Run("an end before the start is left to the backend", func(t *testing.T) {
		gateway := newFakePeriodsGateway()
		app := payrollApp(t, gateway)
		w := periodWrites[writePeriodCreate]
		form := periodFormValues(w.target)
		form.Set("start_time", "10:00")
		form.Set("end_time", "09:00")
		form.Set("form_token", examFormToken(t, app, "/admin/timetable/periods", w.target))
		examRequest(t, app, "school_admin", http.MethodPost, w.target, form, true)
		if got := gateway.count(w.call); got != 1 {
			t.Errorf("%s called %d times, want 1", w.call, got)
		}
	})
}

func TestTimetablePeriodsPageEmptyAndUnavailable(t *testing.T) {
	for _, tt := range []struct {
		name, want string
		reply      http.HandlerFunc
	}{
		{"no periods", "No periods yet", academicReply(http.StatusOK, []any{})},
		{"500", `data-testid="list-error"`, examFail(http.StatusInternalServerError, "pq: boom")},
		{"502", `data-testid="list-error"`, examFail(http.StatusBadGateway, "pq: boom")},
		{"503", `data-testid="list-error"`, examFail(http.StatusServiceUnavailable, "pq: boom")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gateway := newFakePeriodsGateway()
			gateway.overrides[periodsCall] = tt.reply
			resp, body := examRequest(t, payrollApp(t, gateway), "school_admin", http.MethodGet, "/admin/timetable/periods", nil, false)
			if resp.StatusCode != http.StatusOK {
				t.Errorf("status = %d, want 200", resp.StatusCode)
			}
			assertContains(t, body, tt.want)
			assertNotContains(t, body, "pq: boom", `data-testid="periods-table"`)
			if strings.Contains(tt.want, "list-error") {
				assertNotContains(t, body, `data-modal="new"`)
			} else {
				assertContains(t, body, `data-modal="new"`)
			}
		})
	}
}

func TestTimetablePeriodNamesAreEscaped(t *testing.T) {
	gateway := newFakePeriodsGateway()
	gateway.overrides[periodsCall] = academicReply(http.StatusOK, []domain.TimetablePeriod{
		{ID: "p-x", Name: "<script>alert(1)</script>", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:50", Type: "LESSON", DayOfWeek: "ALL"},
	})
	_, body := examRequest(t, payrollApp(t, gateway), "school_admin", http.MethodGet, "/admin/timetable/periods", nil, false)
	assertNotContains(t, body, "<script>alert(1)")
}

// Teachers, students, parents and the super admin get the not-found page on every URL of the page,
// and none of their requests reaches the academic service.
func TestTimetablePeriodsPageAndWritesAreNotFoundForOtherRoles(t *testing.T) {
	for _, role := range []string{"super_admin", "teacher", "parent", "student"} {
		gateway := newFakePeriodsGateway()
		app := payrollApp(t, gateway)
		check := func(method string, target string, form url.Values, htmx bool) {
			resp, body := examRequest(t, app, role, method, target, form, htmx)
			if resp.StatusCode != http.StatusNotFound {
				t.Errorf("%s %s %s = %d, want 404", role, method, target, resp.StatusCode)
			}
			assertNotContains(t, body, "Period 1", "Morning break")
		}
		check(http.MethodGet, "/admin/timetable/periods", nil, false)
		check(http.MethodGet, "/admin/timetable/periods", nil, true)
		for _, w := range periodWrites {
			check(http.MethodPost, w.target, periodFormValues(w.target), false)
			check(http.MethodPost, w.target, periodFormValues(w.target), true)
		}
		gateway.mu.Lock()
		for _, call := range gateway.calls {
			if strings.Contains(call, "/timetable/") {
				t.Errorf("a %s reached %s", role, call)
			}
		}
		gateway.mu.Unlock()
	}
}

func TestTimetablePeriodsPageIsKhmerForAKhmerSchool(t *testing.T) {
	gateway := newFakePeriodsGateway()
	gateway.overrides["GET /api/v1/tenants/me"] = academicReply(http.StatusOK,
		domain.SchoolTenant{ID: "t-1", Name: "Riverside Academy", Regional: domain.TenantRegional{Currency: "USD", DefaultLanguage: "km"}})
	_, body := examRequest(t, payrollApp(t, gateway), "school_admin", http.MethodGet, "/admin/timetable/periods", nil, false)
	assertContains(t, body, "កាលវិភាគម៉ោងសិក្សា", "ម៉ោងសិក្សាថ្មី", "រៀងរាល់ថ្ងៃ", "ថ្ងៃសុក្រ", "សម្រាក", "មេរៀន",
		"កែប្រែម៉ោងសិក្សា – Period 1", "លុប Morning break ឬ?", ">លុប</button>")
	assertNotContains(t, body, "admin.timetable.", "nav.timetablePeriods", "{name}")
}
