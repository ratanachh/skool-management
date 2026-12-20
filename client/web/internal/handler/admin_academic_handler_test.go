package handler_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

func academicDate(year int, month time.Month, day int) time.Time {
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

// academicReply answers a gateway call with data.
func academicReply(status int, data any) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
	}
}

// newFakeAcademicGateway is the shared fake gateway with dated years and the academic writes.
func newFakeAcademicGateway() *fakeExamGateway {
	g := newFakeExamGateway()
	g.subjects = []domain.Subject{{ID: "sub-math", Code: "MTH", Name: "Mathematics"}}
	g.overrides["GET /api/v1/academic/years"] = academicReply(http.StatusOK, []domain.AcademicYear{
		{ID: "yr-25", Name: "2025-2026", StartDate: academicDate(2025, 11, 1), EndDate: academicDate(2026, 8, 31)},
		{ID: "yr-26", Name: "2026-2027", IsCurrent: true, StartDate: academicDate(2026, 11, 1), EndDate: academicDate(2027, 8, 31)},
	})
	for _, path := range []string{"years", "terms", "subjects", "years/yr-25/set-active"} {
		g.overrides["POST /api/v1/academic/"+path] = academicReply(http.StatusCreated, map[string]string{"id": "new"})
	}
	return g
}

func academicFormValues(target string) url.Values {
	switch {
	case strings.HasSuffix(target, "/subjects"):
		return url.Values{"code": {" KHM "}, "name": {" Khmer "}}
	case strings.HasSuffix(target, "/current"):
		return url.Values{}
	default:
		return url.Values{"name": {" New period "}, "start_date": {"2027-11-01"}, "end_date": {"2028-08-31"}}
	}
}

// academicWrites are the page's write routes with the gateway call each one makes.
var academicWrites = []struct {
	name, page, target, call, body, redirect string
}{
	{"year", "/admin/academic", "/admin/academic/years", "POST /api/v1/academic/years",
		`{"name":"New period","start_date":"2027-11-01T00:00:00Z","end_date":"2028-08-31T00:00:00Z","is_current":false}`, "/admin/academic?notice=year"},
	{"term", "/admin/academic", "/admin/academic/years/yr-25/terms", "POST /api/v1/academic/terms",
		`{"academic_year_id":"yr-25","name":"New period","start_date":"2027-11-01T00:00:00Z","end_date":"2028-08-31T00:00:00Z","is_current":false}`, "/admin/academic?notice=term"},
	{"current year", "/admin/academic", "/admin/academic/years/yr-25/current", "POST /api/v1/academic/years/yr-25/set-active",
		"", "/admin/academic?notice=current"},
	{"subject", "/admin/academic?tab=subjects", "/admin/academic/subjects", "POST /api/v1/academic/subjects",
		`{"code":"KHM","name":"Khmer"}`, "/admin/academic?tab=subjects&notice=subject"},
}

func TestAcademicWritesSendOnlyWhatTheFormHolds(t *testing.T) {
	for _, w := range academicWrites {
		for _, htmx := range []bool{true, false} {
			t.Run(w.name, func(t *testing.T) {
				gateway := newFakeAcademicGateway()
				app := payrollApp(t, gateway)
				form := academicFormValues(w.target)
				// A hand-made is_current must never reach the backend.
				form.Set("is_current", "true")
				form.Set("form_token", examFormToken(t, app, w.page, w.target))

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
				gateway.mu.Lock()
				defer gateway.mu.Unlock()
				if got := strings.TrimSpace(gateway.bodies[w.call]); got != w.body && (w.body != "" || got != "null") {
					t.Errorf("body = %s, want %s", got, w.body)
				}
			})
		}
	}
}

func TestAcademicFormTokenWorksOnce(t *testing.T) {
	for _, w := range academicWrites {
		t.Run(w.name, func(t *testing.T) {
			gateway := newFakeAcademicGateway()
			app := payrollApp(t, gateway)
			form := academicFormValues(w.target)

			_, body := examRequest(t, app, "school_admin", http.MethodPost, w.target, form, true)
			assertContains(t, body, "This form has expired", `name="form_token"`)

			form.Set("form_token", examFormToken(t, app, w.page, w.target))
			examRequest(t, app, "school_admin", http.MethodPost, w.target, form, true)
			_, body = examRequest(t, app, "school_admin", http.MethodPost, w.target, form, true)
			assertContains(t, body, "This form has expired")
			if got := gateway.count(w.call); got != 1 {
				t.Errorf("%s called %d times, want 1", w.call, got)
			}
		})
	}
}

func TestAcademicWriteShowsBackendMessageAndAllowsRetry(t *testing.T) {
	for _, w := range academicWrites {
		for _, tt := range []struct {
			name, message, want string
			status              int
		}{
			{"rejected", "some new rule of the backend", "some new rule of the backend", http.StatusBadRequest},
			{"server error", "pq: deadlock detected", "Your changes couldn&#39;t be saved", http.StatusInternalServerError},
			{"gateway down", "dial tcp 10.0.0.1", "Your changes couldn&#39;t be saved", http.StatusBadGateway},
		} {
			t.Run(w.name+" "+tt.name, func(t *testing.T) {
				gateway := newFakeAcademicGateway()
				saved := gateway.overrides[w.call]
				gateway.overrides[w.call] = examFail(tt.status, tt.message)
				app := payrollApp(t, gateway)
				form := academicFormValues(w.target)
				form.Set("form_token", examFormToken(t, app, w.page, w.target))

				_, body := examRequest(t, app, "school_admin", http.MethodPost, w.target, form, true)
				assertContains(t, body, tt.want)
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
				resp, _ := examRequest(t, app, "school_admin", http.MethodPost, w.target, form, true)
				if got := resp.Header.Get("HX-Redirect"); got != w.redirect {
					t.Errorf("retry HX-Redirect = %q", got)
				}
			})
		}
	}
}

// Each fixed refusal text of the academic service shows its own en/km message in the dialog's error
// slot, which sits at the top of the form; an unknown refusal shows the backend's text as it is.
func TestAcademicRefusalsShowTheirMappedMessageAtTheTopOfTheDialog(t *testing.T) {
	const year, term, current, subject = 0, 1, 2, 3
	for _, tt := range []struct {
		name    string
		write   int
		status  int
		message string
		en, km  string
	}{
		{"inverted year dates", year, http.StatusBadRequest, "invalid date range: end date must be after start date",
			"The end date must be after the start date.", "ថ្ងៃបញ្ចប់ត្រូវតែនៅក្រោយថ្ងៃចាប់ផ្តើម។"},
		{"duplicate year name", year, http.StatusConflict, "academic year with this name already exists for the school",
			"An academic year with this name already exists.", "មានឆ្នាំសិក្សាដែលមានឈ្មោះនេះរួចហើយ។"},
		{"overlapping year", year, http.StatusConflict, "academic year dates overlap another academic year",
			"These dates overlap another academic year.", "កាលបរិច្ឆេទទាំងនេះជាន់គ្នាជាមួយឆ្នាំសិក្សាមួយផ្សេងទៀត។"},
		{"term outside its year", term, http.StatusBadRequest, "term dates must lie within the academic year",
			"The term dates must be inside the academic year.", "កាលបរិច្ឆេទឆមាសត្រូវតែនៅក្នុងឆ្នាំសិក្សា។"},
		{"overlapping term", term, http.StatusConflict, "term dates overlap another term of this academic year",
			"These dates overlap another term of this academic year.", "កាលបរិច្ឆេទទាំងនេះជាន់គ្នាជាមួយឆមាសមួយផ្សេងទៀតនៃឆ្នាំសិក្សានេះ។"},
		{"year gone on the backend", term, http.StatusBadRequest, "academic year not found",
			"This academic year was not found", "រកមិនឃើញឆ្នាំសិក្សានេះទេ"},
		{"set-current race", current, http.StatusConflict, "another current academic year or term was set at the same time; try again",
			"Another current year or term was set at the same time.", "ឆ្នាំ ឬឆមាសបច្ចុប្បន្នមួយផ្សេងទៀតត្រូវបានកំណត់ក្នុងពេលតែមួយ។"},
		{"duplicate subject code", subject, http.StatusConflict, "subject code already exists for this school",
			"A subject with this code already exists.", "មានមុខវិជ្ជាដែលប្រើកូដនេះរួចហើយ។"},
		{"unknown refusal", year, http.StatusBadRequest, "some new rule of the backend",
			"some new rule of the backend", "some new rule of the backend"},
	} {
		for _, lang := range []string{"en", "km"} {
			t.Run(tt.name+" "+lang, func(t *testing.T) {
				w := academicWrites[tt.write]
				gateway := newFakeAcademicGateway()
				gateway.overrides[w.call] = examFail(tt.status, tt.message)
				gateway.overrides["GET /api/v1/tenants/me"] = academicReply(http.StatusOK,
					domain.SchoolTenant{ID: "t-1", Name: "Riverside Academy", Regional: domain.TenantRegional{Currency: "USD", DefaultLanguage: lang}})
				app := payrollApp(t, gateway)
				form := academicFormValues(w.target)
				form.Set("form_token", examFormToken(t, app, w.page, w.target))

				_, body := examRequest(t, app, "school_admin", http.MethodPost, w.target, form, true)
				want := tt.en
				if lang == "km" {
					want = tt.km
				}
				assertContains(t, body, want, `name="form_token"`)
				if want != tt.message {
					assertNotContains(t, body, tt.message)
				}
			})
		}
	}
}

func TestDuplicateSubjectCodeShowsItsOwnMessage(t *testing.T) {
	gateway := newFakeAcademicGateway()
	gateway.overrides["POST /api/v1/academic/subjects"] = examFail(http.StatusConflict, "A record with these details already exists")
	app := payrollApp(t, gateway)
	form := academicFormValues("/admin/academic/subjects")
	form.Set("form_token", examFormToken(t, app, "/admin/academic?tab=subjects", "/admin/academic/subjects"))
	_, body := examRequest(t, app, "school_admin", http.MethodPost, "/admin/academic/subjects", form, true)
	assertContains(t, body, "A subject with this code already exists.")
	assertNotContains(t, body, "A record with these details")
}

func TestAcademicFormsRejectUnreadableFieldsBeforeTheBackend(t *testing.T) {
	const year, term, subject = 0, 1, 3
	for _, tt := range []struct {
		name         string
		write        int
		field, value string
		want         string
	}{
		{"year without name", year, "name", "  ", "Enter a name"},
		{"year name too long", year, "name", strings.Repeat("ក", 101), "Enter a name"},
		{"year without start", year, "start_date", "", "Enter a start date"},
		{"year bad end", year, "end_date", "31/08/2028", "Enter a start date"},
		{"term without name", term, "name", "", "Enter a name"},
		{"term bad start", term, "start_date", "soon", "Enter a start date"},
		{"subject without code", subject, "code", " ", "Enter a code"},
		{"subject code too long", subject, "code", strings.Repeat("x", 51), "Enter a code"},
		{"subject without name", subject, "name", "", "Enter a name"},
		{"subject name too long", subject, "name", strings.Repeat("x", 101), "Enter a name"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := academicWrites[tt.write]
			gateway := newFakeAcademicGateway()
			app := payrollApp(t, gateway)
			form := academicFormValues(w.target)
			form.Set(tt.field, tt.value)
			form.Set("form_token", examFormToken(t, app, w.page, w.target))
			_, body := examRequest(t, app, "school_admin", http.MethodPost, w.target, form, true)
			assertContains(t, body, tt.want)
			if gateway.count(w.call) != 0 {
				t.Error("the backend was called")
			}
		})
	}
}

// The order of the dates is the backend's rule: the page must pass inverted dates on to show its message.
func TestInvertedDatesAreLeftToTheBackend(t *testing.T) {
	for _, w := range academicWrites[:2] {
		gateway := newFakeAcademicGateway()
		app := payrollApp(t, gateway)
		form := academicFormValues(w.target)
		form.Set("end_date", "2027-01-01")
		form.Set("form_token", examFormToken(t, app, w.page, w.target))
		examRequest(t, app, "school_admin", http.MethodPost, w.target, form, true)
		if gateway.count(w.call) != 1 {
			t.Errorf("%s was not called", w.call)
		}
	}
}

func TestYearRemovedAfterPageLoadIsReportedAsNotFound(t *testing.T) {
	for _, w := range academicWrites[1:3] {
		for _, tt := range []struct {
			name, want string
			years      http.HandlerFunc
		}{
			{"gone", "This academic year was not found", academicReply(http.StatusOK, []domain.AcademicYear{})},
			{"list fails", "Your changes couldn&#39;t be saved", examFail(http.StatusServiceUnavailable, "pq: down")},
		} {
			t.Run(w.name+" "+tt.name, func(t *testing.T) {
				gateway := newFakeAcademicGateway()
				app := payrollApp(t, gateway)
				form := academicFormValues(w.target)
				form.Set("form_token", examFormToken(t, app, w.page, w.target))
				gateway.mu.Lock()
				gateway.overrides["GET /api/v1/academic/years"] = tt.years
				gateway.mu.Unlock()
				_, body := examRequest(t, app, "school_admin", http.MethodPost, w.target, form, true)
				assertContains(t, body, tt.want)
				assertNotContains(t, body, "pq: down")
				if gateway.count(w.call) != 0 {
					t.Error("the write reached the backend")
				}
			})
		}
	}
}

func TestAcademicYearsPageShowsYearsNewestFirstWithTerms(t *testing.T) {
	app := payrollApp(t, newFakeAcademicGateway())
	_, body := examRequest(t, app, "school_admin", http.MethodGet, "/admin/academic?notice=term", nil, false)
	assertContains(t, body, "2026-2027", "1 Nov 2026 – 31 Aug 2027", "Term 1", "Term 2", "Current", "Term added",
		"Make 2025-2026 the current year?", "access from the timetable changes to 2025-2026 immediately", `href="/admin/academic"`)
	if strings.Index(body, ">2026-2027<") > strings.Index(body, ">2025-2026<") {
		t.Error("the newest year is not first")
	}
	// The current year cannot be set as current, and the forms never carry is_current.
	assertNotContains(t, body, "/years/yr-26/current", "is_current")
	// No control for what the backend cannot do.
	assertNotContains(t, body, `hx-delete`, `hx-put`, `name="name_km"`)
}

func TestAcademicSubjectsPageShowsCodeAndName(t *testing.T) {
	app := payrollApp(t, newFakeAcademicGateway())
	_, body := examRequest(t, app, "school_admin", http.MethodGet, "/admin/academic?tab=subjects", nil, false)
	assertContains(t, body, "MTH", "Mathematics", "Name (English)")
	assertNotContains(t, body, "Name (Khmer)", `hx-delete`)
}

func TestAcademicPagesEmptyAndUnavailable(t *testing.T) {
	const years, terms, subjects = "GET /api/v1/academic/years", "GET /api/v1/academic/terms", "GET /api/v1/academic/subjects"
	empty := academicReply(http.StatusOK, []any{})
	for _, tt := range []struct {
		name, target, call, want string
		reply                    http.HandlerFunc
	}{
		{"no years", "/admin/academic", years, "No academic years yet", empty},
		{"no terms", "/admin/academic", terms, "No terms yet", empty},
		{"no subjects", "/admin/academic?tab=subjects", subjects, "No subjects yet", empty},
		{"years 500", "/admin/academic", years, `data-testid="list-error"`, examFail(500, "pq: boom")},
		{"years 502", "/admin/academic", years, `data-testid="list-error"`, examFail(502, "pq: boom")},
		{"terms 503", "/admin/academic", terms, `data-testid="list-error"`, examFail(503, "pq: boom")},
		{"subjects 500", "/admin/academic?tab=subjects", subjects, `data-testid="list-error"`, examFail(500, "pq: boom")},
		{"subjects 503", "/admin/academic?tab=subjects", subjects, `data-testid="list-error"`, examFail(503, "pq: boom")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gateway := newFakeAcademicGateway()
			gateway.overrides[tt.call] = tt.reply
			_, body := examRequest(t, payrollApp(t, gateway), "school_admin", http.MethodGet, tt.target, nil, false)
			assertContains(t, body, tt.want)
			assertNotContains(t, body, "pq: boom")
			if strings.Contains(tt.want, "list-error") {
				assertNotContains(t, body, `data-modal="new"`, "2025-2026")
			}
		})
	}
}

func TestAcademicNamesAreEscaped(t *testing.T) {
	gateway := newFakeAcademicGateway()
	gateway.overrides["GET /api/v1/academic/years"] = academicReply(http.StatusOK, []domain.AcademicYear{{ID: "yr-x", Name: "<script>alert(1)</script>"}})
	_, body := examRequest(t, payrollApp(t, gateway), "school_admin", http.MethodGet, "/admin/academic", nil, false)
	assertNotContains(t, body, "<script>alert(1)")
}

func TestAcademicPagesAndWritesAreNotFoundForOtherRoles(t *testing.T) {
	for _, role := range []string{"teacher", "parent", "student"} {
		gateway := newFakeAcademicGateway()
		app := payrollApp(t, gateway)
		check := func(method string, target string, form url.Values, htmx bool) {
			resp, body := examRequest(t, app, role, method, target, form, htmx)
			if resp.StatusCode != http.StatusNotFound {
				t.Errorf("%s %s %s = %d, want 404", role, method, target, resp.StatusCode)
			}
			assertNotContains(t, body, "2026-2027", "Mathematics")
		}
		check(http.MethodGet, "/admin/academic", nil, false)
		check(http.MethodGet, "/admin/academic?tab=subjects", nil, false)
		for _, w := range academicWrites {
			check(http.MethodPost, w.target, academicFormValues(w.target), false)
			check(http.MethodPost, w.target, academicFormValues(w.target), true)
		}
		gateway.mu.Lock()
		for _, call := range gateway.calls {
			if strings.Contains(call, "/academic/") {
				t.Errorf("a %s reached %s", role, call)
			}
		}
		gateway.mu.Unlock()
	}
}

func TestAcademicPagesAreKhmerForAKhmerSchool(t *testing.T) {
	gateway := newFakeAcademicGateway()
	gateway.overrides["GET /api/v1/tenants/me"] = academicReply(http.StatusOK,
		domain.SchoolTenant{ID: "t-1", Name: "Riverside Academy", Regional: domain.TenantRegional{Currency: "USD", DefaultLanguage: "km"}})
	app := payrollApp(t, gateway)
	for target, want := range map[string]string{
		"/admin/academic":              "កំណត់ 2025-2026 ជាឆ្នាំបច្ចុប្បន្នឬ?",
		"/admin/academic?tab=subjects": "មុខវិជ្ជាថ្មី",
	} {
		_, body := examRequest(t, app, "school_admin", http.MethodGet, target, nil, false)
		assertContains(t, body, want)
		assertNotContains(t, body, "admin.academic.", "nav.academic", "{year}")
	}
}
