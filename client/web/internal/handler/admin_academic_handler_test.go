package handler_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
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
	archivedAt := academicDate(2026, 9, 1)
	g.subjects = []domain.Subject{
		{ID: "sub-math", Code: "MTH", Name: "Mathematics", NameKm: "គណិតវិទ្យា"},
		{ID: "sub-art", Code: "ART", Name: "Visual Arts", NameKm: "សិល្បៈ", ArchivedAt: &archivedAt},
	}
	// The academic service lists archived subjects only when asked (?archived=include).
	g.overrides["GET /api/v1/academic/subjects"] = func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		subjects := g.subjects
		g.mu.Unlock()
		if r.URL.Query().Get("archived") != "include" {
			subjects = slices.DeleteFunc(slices.Clone(subjects), func(s domain.Subject) bool { return s.ArchivedAt != nil })
		}
		academicReply(http.StatusOK, subjects)(w, r)
	}
	g.overrides["GET /api/v1/academic/years"] = academicReply(http.StatusOK, []domain.AcademicYear{
		{ID: "yr-25", Name: "2025-2026", StartDate: academicDate(2025, 11, 1), EndDate: academicDate(2026, 8, 31)},
		{ID: "yr-26", Name: "2026-2027", IsCurrent: true, StartDate: academicDate(2026, 11, 1), EndDate: academicDate(2027, 8, 31)},
	})
	for _, path := range []string{"years", "terms", "subjects", "years/yr-25/set-active"} {
		g.overrides["POST /api/v1/academic/"+path] = academicReply(http.StatusCreated, map[string]string{"id": "new"})
	}
	g.overrides["GET /api/v1/academic/terms"] = func(w http.ResponseWriter, r *http.Request) {
		academicReply(http.StatusOK, map[string][]domain.AcademicTerm{
			// Listed out of order: the page shows terms by start date.
			"yr-26": {
				{ID: "tm-2", Name: "Term 2", StartDate: academicDate(2027, 3, 1), EndDate: academicDate(2027, 8, 31)},
				{ID: "tm-1", Name: "Term 1", IsCurrent: true, StartDate: academicDate(2026, 11, 1), EndDate: academicDate(2027, 2, 28)},
			},
			"yr-25": {{ID: "tm-old", Name: "Term 1", StartDate: academicDate(2025, 11, 1), EndDate: academicDate(2026, 8, 31)}},
		}[r.URL.Query().Get("year_id")])(w, r)
	}
	for _, path := range []string{"years/yr-26", "terms/tm-1", "subjects/sub-math"} {
		g.overrides["PUT /api/v1/academic/"+path] = academicReply(http.StatusOK, map[string]string{"id": "saved"})
	}
	for _, path := range []string{"subjects/sub-math/archive", "subjects/sub-art/restore"} {
		g.overrides["POST /api/v1/academic/"+path] = academicReply(http.StatusOK, map[string]string{"id": "saved"})
	}
	return g
}

func academicFormValues(target string) url.Values {
	switch {
	case strings.HasSuffix(target, "/archive"), strings.HasSuffix(target, "/restore"):
		return url.Values{}
	case strings.HasSuffix(target, "/subjects"), strings.Contains(target, "/subjects/"):
		return url.Values{"code": {" KHM "}, "name": {" Khmer "}, "name_km": {" ភាសាខ្មែរ "}}
	case strings.HasSuffix(target, "/years/yr-26"):
		return url.Values{"name": {" New period "}, "start_date": {"2027-11-01"}, "end_date": {"2028-08-31"},
			"term_id": {"tm-1", "tm-2"}, "term_name": {" Term A ", "Term B"},
			"term_start_date": {"2027-11-01", "2028-03-01"}, "term_end_date": {"2028-02-28", "2028-08-31"}}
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
		`{"code":"KHM","name":"Khmer","name_km":"ភាសាខ្មែរ"}`, "/admin/academic?tab=subjects&notice=subject"},
	{"year edit", "/admin/academic", "/admin/academic/years/yr-26", "PUT /api/v1/academic/years/yr-26",
		`{"name":"New period","start_date":"2027-11-01T00:00:00Z","end_date":"2028-08-31T00:00:00Z","terms":[` +
			`{"id":"tm-1","name":"Term A","start_date":"2027-11-01T00:00:00Z","end_date":"2028-02-28T00:00:00Z"},` +
			`{"id":"tm-2","name":"Term B","start_date":"2028-03-01T00:00:00Z","end_date":"2028-08-31T00:00:00Z"}]}`,
		"/admin/academic?notice=year-saved"},
	{"term edit", "/admin/academic", "/admin/academic/terms/tm-1", "PUT /api/v1/academic/terms/tm-1",
		`{"name":"New period","start_date":"2027-11-01T00:00:00Z","end_date":"2028-08-31T00:00:00Z"}`, "/admin/academic?notice=term-saved"},
	{"subject edit", "/admin/academic?tab=subjects", "/admin/academic/subjects/sub-math", "PUT /api/v1/academic/subjects/sub-math",
		`{"code":"KHM","name":"Khmer","name_km":"ភាសាខ្មែរ"}`, "/admin/academic?tab=subjects&notice=subject-saved"},
	{"subject archive", "/admin/academic?tab=subjects", "/admin/academic/subjects/sub-math/archive", "POST /api/v1/academic/subjects/sub-math/archive",
		"", "/admin/academic?tab=subjects&notice=subject-archived"},
	{"subject restore", "/admin/academic?tab=subjects", "/admin/academic/subjects/sub-art/restore", "POST /api/v1/academic/subjects/sub-art/restore",
		"", "/admin/academic?tab=subjects&notice=subject-restored"},
}

// Indexes of academicWrites.
const (
	writeYear, writeTerm, writeCurrent, writeSubject = 0, 1, 2, 3
	writeYearEdit, writeTermEdit, writeSubjectEdit   = 4, 5, 6
	writeSubjectArchive, writeSubjectRestore         = 7, 8
)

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
	const year, term, current, subject = writeYear, writeTerm, writeCurrent, writeSubject
	const yearEdit, termEdit, subjectEdit = writeYearEdit, writeTermEdit, writeSubjectEdit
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
		{"edit: inverted year dates", yearEdit, http.StatusBadRequest, "invalid date range: end date must be after start date",
			"The end date must be after the start date.", "ថ្ងៃបញ្ចប់ត្រូវតែនៅក្រោយថ្ងៃចាប់ផ្តើម។"},
		{"edit: duplicate year name", yearEdit, http.StatusConflict, "academic year with this name already exists for the school",
			"An academic year with this name already exists.", "មានឆ្នាំសិក្សាដែលមានឈ្មោះនេះរួចហើយ។"},
		{"edit: overlapping year", yearEdit, http.StatusConflict, "academic year dates overlap another academic year",
			"These dates overlap another academic year.", "កាលបរិច្ឆេទទាំងនេះជាន់គ្នាជាមួយឆ្នាំសិក្សាមួយផ្សេងទៀត។"},
		{"edit: year shrunk past its terms", yearEdit, http.StatusConflict, "academic year dates must contain its terms",
			"The year&#39;s dates must still contain all of its terms.", "កាលបរិច្ឆេទឆ្នាំត្រូវតែនៅតែគ្របដណ្តប់ឆមាសទាំងអស់របស់វា។"},
		{"edit: listed term outside the year", yearEdit, http.StatusBadRequest, "term dates must lie within the academic year",
			"The term dates must be inside the academic year.", "កាលបរិច្ឆេទឆមាសត្រូវតែនៅក្នុងឆ្នាំសិក្សា។"},
		{"edit: listed terms overlap", yearEdit, http.StatusConflict, "term dates overlap another term of this academic year",
			"These dates overlap another term of this academic year.", "កាលបរិច្ឆេទទាំងនេះជាន់គ្នាជាមួយឆមាសមួយផ្សេងទៀតនៃឆ្នាំសិក្សានេះ។"},
		{"edit: listed term not of the year", yearEdit, http.StatusBadRequest, "academic term not found",
			"This term was not found.", "រកមិនឃើញឆមាសនេះទេ។"},
		{"edit: term listed twice", yearEdit, http.StatusBadRequest, "each term may be listed once",
			"Each term may be listed only once.", "ឆមាសនីមួយៗអាចដាក់បានតែម្តងប៉ុណ្ណោះ។"},
		{"edit: too many terms", yearEdit, http.StatusBadRequest, "too many terms",
			"A year can have at most 20 terms.", "ឆ្នាំសិក្សាមួយអាចមានឆមាសបានច្រើនបំផុត ២០ ប៉ុណ្ណោះ។"},
		{"edit: year gone", yearEdit, http.StatusNotFound, "academic year not found",
			"This academic year was not found", "រកមិនឃើញឆ្នាំសិក្សានេះទេ"},
		{"edit: inverted term dates", termEdit, http.StatusBadRequest, "invalid date range: end date must be after start date",
			"The end date must be after the start date.", "ថ្ងៃបញ្ចប់ត្រូវតែនៅក្រោយថ្ងៃចាប់ផ្តើម។"},
		{"edit: term outside its year", termEdit, http.StatusBadRequest, "term dates must lie within the academic year",
			"The term dates must be inside the academic year.", "កាលបរិច្ឆេទឆមាសត្រូវតែនៅក្នុងឆ្នាំសិក្សា។"},
		{"edit: overlapping term", termEdit, http.StatusConflict, "term dates overlap another term of this academic year",
			"These dates overlap another term of this academic year.", "កាលបរិច្ឆេទទាំងនេះជាន់គ្នាជាមួយឆមាសមួយផ្សេងទៀតនៃឆ្នាំសិក្សានេះ។"},
		{"edit: term gone", termEdit, http.StatusNotFound, "academic term not found",
			"This term was not found.", "រកមិនឃើញឆមាសនេះទេ។"},
		{"edit: duplicate subject code", subjectEdit, http.StatusConflict, "subject code already exists for this school",
			"A subject with this code already exists.", "មានមុខវិជ្ជាដែលប្រើកូដនេះរួចហើយ។"},
		{"edit: subject gone", subjectEdit, http.StatusNotFound, "subject not found",
			"This subject was not found.", "រកមិនឃើញមុខវិជ្ជានេះទេ។"},
		{"edit: subject archived meanwhile", subjectEdit, http.StatusBadRequest, "subject is archived",
			"This subject has been archived. Restore it on the Academic setup page before using it.",
			"មុខវិជ្ជានេះស្ថិតក្នុងបណ្ណសារ។ សូមស្តារវាវិញនៅទំព័រការរៀបចំឆ្នាំសិក្សា មុននឹងប្រើវា។"},
		{"archive: subject gone", writeSubjectArchive, http.StatusNotFound, "subject not found",
			"This subject was not found.", "រកមិនឃើញមុខវិជ្ជានេះទេ។"},
		{"restore: subject gone", writeSubjectRestore, http.StatusNotFound, "subject not found",
			"This subject was not found.", "រកមិនឃើញមុខវិជ្ជានេះទេ។"},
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
				// Only the error slot is swapped: the dialog's form, and what was typed in it, stays.
				assertNotContains(t, body, "<form", `name="name"`)
			})
		}
	}
}

func TestDuplicateSubjectCodeShowsItsOwnMessage(t *testing.T) {
	for _, w := range []int{writeSubject, writeSubjectEdit} {
		w := academicWrites[w]
		t.Run(w.name, func(t *testing.T) {
			gateway := newFakeAcademicGateway()
			gateway.overrides[w.call] = examFail(http.StatusConflict, "A record with these details already exists")
			app := payrollApp(t, gateway)
			form := academicFormValues(w.target)
			form.Set("form_token", examFormToken(t, app, w.page, w.target))
			_, body := examRequest(t, app, "school_admin", http.MethodPost, w.target, form, true)
			assertContains(t, body, "A subject with this code already exists.")
			assertNotContains(t, body, "A record with these details")
		})
	}
}

func TestAcademicFormsRejectUnreadableFieldsBeforeTheBackend(t *testing.T) {
	const year, term, subject = writeYear, writeTerm, writeSubject
	const yearEdit, termEdit, subjectEdit = writeYearEdit, writeTermEdit, writeSubjectEdit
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
		{"year edit without name", yearEdit, "name", " ", "Enter a name"},
		{"year edit bad start", yearEdit, "start_date", "2027-13-01", "Enter a start date"},
		{"year edit term without name", yearEdit, "term_name", " ", "Enter a name"},
		{"year edit term bad end", yearEdit, "term_end_date", "", "Enter a start date"},
		{"year edit term rows that do not line up", yearEdit, "term_id", "tm-1", "The terms of this form could not be read"},
		{"term edit without name", termEdit, "name", "", "Enter a name"},
		{"term edit bad end", termEdit, "end_date", "soon", "Enter a start date"},
		{"subject edit without code", subjectEdit, "code", "", "Enter a code"},
		{"subject edit name too long", subjectEdit, "name", strings.Repeat("x", 101), "Enter a name"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := academicWrites[tt.write]
			gateway := newFakeAcademicGateway()
			app := payrollApp(t, gateway)
			form := academicFormValues(w.target)
			if values := form[tt.field]; len(values) > 1 && tt.field != "term_id" {
				values[0] = tt.value // one term row of several
			} else {
				form.Set(tt.field, tt.value)
			}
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
	for _, w := range []struct{ name, page, target, call, body, redirect string }{
		academicWrites[writeYear], academicWrites[writeTerm], academicWrites[writeYearEdit], academicWrites[writeTermEdit],
	} {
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

// Every year, term and subject has an edit dialog that starts from its saved values; the year's dialog
// holds one row per term of the year (rule 8(a)), and no dialog offers a current checkbox.
func TestAcademicEditDialogsStartFromTheSavedValues(t *testing.T) {
	app := payrollApp(t, newFakeAcademicGateway())
	_, body := examRequest(t, app, "school_admin", http.MethodGet, "/admin/academic", nil, false)
	year := body[strings.Index(body, `hx-post="/admin/academic/years/yr-26"`):]
	year = year[:strings.Index(year, "</form>")]
	assertContains(t, year, `value="2026-2027"`, `value="2026-11-01"`, `value="2027-08-31"`,
		`name="term_id" value="tm-1"`, `name="term_id" value="tm-2"`, `name="term_name"`, `value="Term 1"`, `value="Term 2"`,
		`name="term_start_date"`, `value="2027-03-01"`, `name="term_end_date"`, `value="2027-02-28"`)
	if strings.Index(year, `value="tm-1"`) > strings.Index(year, `value="tm-2"`) {
		t.Error("the year's term rows are not by start date")
	}
	term := body[strings.Index(body, `hx-post="/admin/academic/terms/tm-old"`):]
	term = term[:strings.Index(term, "</form>")]
	assertContains(t, term, `value="Term 1"`, `value="2025-11-01"`, `value="2026-08-31"`)
	assertNotContains(t, term, "term_id")
	for _, action := range []string{"/admin/academic/years/yr-25", "/admin/academic/terms/tm-1", "/admin/academic/terms/tm-2"} {
		assertContains(t, body, `hx-post="`+action+`"`)
	}
	assertContains(t, body, "Edit academic year – 2026-2027", "Edit term – Term 2", `aria-label="Edit – 2025-2026"`)
	if strings.Index(body, ">Term 1<") > strings.Index(body, ">Term 2<") {
		t.Error("the terms are not shown by start date")
	}
	assertNotContains(t, body, `type="checkbox"`, "is_current")

	_, body = examRequest(t, app, "school_admin", http.MethodGet, "/admin/academic?tab=subjects", nil, false)
	subject := body[strings.Index(body, `hx-post="/admin/academic/subjects/sub-math"`):]
	subject = subject[:strings.Index(subject, "</form>")]
	assertContains(t, subject, `value="MTH"`, `value="Mathematics"`, `name="form_token"`)
	assertContains(t, body, "Edit subject – Mathematics")
	assertNotContains(t, body, `type="checkbox"`)
}

func TestAcademicSubjectsPageShowsCodeAndNames(t *testing.T) {
	app := payrollApp(t, newFakeAcademicGateway())
	_, body := examRequest(t, app, "school_admin", http.MethodGet, "/admin/academic?tab=subjects", nil, false)
	assertContains(t, body, "MTH", "Mathematics", "Name (English)", "Name (Khmer)",
		`<td lang="km" class="px-4 py-3 text-white break-words">គណិតវិទ្យា</td>`)
	assertNotContains(t, body, `hx-delete`)

	// At 390 px the four columns are wider than the card: the table scrolls in its own box, the code
	// stays on one line and the Edit button is reached by scrolling instead of being cut off.
	assertContains(t, body, `<div class="relative overflow-x-auto overscroll-x-contain" data-testid="subjects-table"><table`,
		`<td class="px-4 py-3 text-zinc-300 font-mono whitespace-nowrap">MTH</td>`,
		`<td class="pl-2 pr-4 py-2 text-right whitespace-nowrap">`)

	// Both dialogs have the optional Khmer field; the edit dialog holds the saved name.
	for _, form := range []string{`hx-post="/admin/academic/subjects"`, `hx-post="/admin/academic/subjects/sub-math"`} {
		dialog := body[strings.Index(body, form):]
		dialog = dialog[:strings.Index(dialog, "</form>")]
		field := dialog[strings.Index(dialog, `name="name_km"`):]
		field = field[:strings.Index(field, ">")]
		assertContains(t, field, `lang="km"`, `maxlength="100"`)
		assertNotContains(t, field, "required")
		assertContains(t, dialog, "Name (Khmer, optional)")
	}
	assertContains(t, body, `value="គណិតវិទ្យា"`)
}

// Active subjects have Edit and Archive; archived ones are listed below under their own heading with
// Restore only. The page asks for archived subjects, and nothing on it deletes.
func TestAcademicSubjectsPageListsArchivedSubjectsBelowWithRestore(t *testing.T) {
	gateway := newFakeAcademicGateway()
	var query string
	list := gateway.overrides["GET /api/v1/academic/subjects"]
	gateway.overrides["GET /api/v1/academic/subjects"] = func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		list(w, r)
	}
	app := payrollApp(t, gateway)
	_, body := examRequest(t, app, "school_admin", http.MethodGet, "/admin/academic?tab=subjects&notice=subject-archived", nil, false)
	if query != "archived=include" {
		t.Errorf("subjects listed with %q, want archived=include", query)
	}
	assertContains(t, body, "Subject archived", `aria-label="Archive – Mathematics"`, `aria-label="Restore – Visual Arts"`,
		`data-testid="archived-subjects-table"`, "Archived subjects", "Restore subject – Visual Arts", "Archive subject – Mathematics")

	active := body[strings.Index(body, `data-testid="subjects-table"`):]
	active = active[:strings.Index(active, "</table>")]
	assertContains(t, active, "Mathematics", `data-modal="edit-subject-0"`, `data-modal="archive-subject-0"`)
	assertNotContains(t, active, "Visual Arts", "Restore")
	archived := body[strings.Index(body, `data-testid="archived-subjects-table"`):]
	archived = archived[:strings.Index(archived, "</table>")]
	assertContains(t, archived, "ART", "Visual Arts", `<td lang="km" class="px-4 py-3 text-white break-words">សិល្បៈ</td>`, `data-modal="restore-subject-0"`)
	assertNotContains(t, archived, "Mathematics", "Edit", "Archive –")
	// The archived subject has no edit dialog, and an active one no restore dialog.
	assertNotContains(t, body, `hx-post="/admin/academic/subjects/sub-art"`, `/sub-math/restore`, `/sub-art/archive`)
	assertNotContains(t, body, "Delete", "hx-delete", "inUse", "deleteConfirm")

	gateway.mu.Lock()
	gateway.subjects = gateway.subjects[:1]
	gateway.mu.Unlock()
	_, body = examRequest(t, app, "school_admin", http.MethodGet, "/admin/academic?tab=subjects", nil, false)
	assertNotContains(t, body, "Archived subjects", "archived-subjects-table")
}

// Archive and Restore each ask first in a dialog with only the form token and Cancel before the
// action, so focus starts on Cancel (the dialog controller focuses the first field or button).
func TestSubjectArchiveAndRestoreAskFirstWithFocusOnCancel(t *testing.T) {
	app := payrollApp(t, newFakeAcademicGateway())
	_, body := examRequest(t, app, "school_admin", http.MethodGet, "/admin/academic?tab=subjects", nil, false)
	for action, tt := range map[string]struct{ question, submit string }{
		"/admin/academic/subjects/sub-math/archive": {"Archive Mathematics? It is no longer offered when choosing a subject", ">Archive</button>"},
		"/admin/academic/subjects/sub-art/restore":  {"Restore Visual Arts? It is offered again when choosing a subject.", ">Restore</button>"},
	} {
		start := strings.Index(body, `hx-post="`+action+`"`)
		if start < 0 {
			t.Fatalf("no confirm posting to %s", action)
		}
		form := body[start:]
		form = form[:strings.Index(form, "</form>")]
		assertContains(t, form, tt.question, `name="form_token"`, tt.submit)
		if strings.Count(form, "<input") != 1 || strings.Count(form, "<button") != 2 {
			t.Errorf("%s: the confirm has fields besides its token", action)
		}
		if strings.Index(form, ">Cancel</button>") > strings.Index(form, tt.submit) {
			t.Errorf("%s: Cancel is not the first button", action)
		}
	}
}

func TestAcademicSubjectsPageRendersAScriptLikeKhmerNameAsText(t *testing.T) {
	gateway := newFakeAcademicGateway()
	hostile := `<script>alert(1)</script>" onfocus="alert(2)`
	gateway.subjects = []domain.Subject{{ID: "sub-x", Code: "X", Name: "X", NameKm: hostile}}
	app := payrollApp(t, gateway)
	_, body := examRequest(t, app, "school_admin", http.MethodGet, "/admin/academic?tab=subjects", nil, false)
	assertNotContains(t, body, "<script>alert(1)", `" onfocus="alert(2)`)
	assertContains(t, body, "&lt;script&gt;alert(1)&lt;/script&gt;&#34; onfocus=&#34;alert(2)")
}

func TestAcademicSubjectWriteRefusesALongKhmerName(t *testing.T) {
	for _, target := range []string{"/admin/academic/subjects", "/admin/academic/subjects/sub-math"} {
		t.Run(target, func(t *testing.T) {
			gateway := newFakeAcademicGateway()
			app := payrollApp(t, gateway)
			form := academicFormValues(target)
			form.Set("name_km", strings.Repeat("ក", 101))
			form.Set("form_token", examFormToken(t, app, "/admin/academic?tab=subjects", target))
			_, body := examRequest(t, app, "school_admin", http.MethodPost, target, form, true)
			assertContains(t, body, "Enter a Khmer name of at most 100 characters.")
			if got := gateway.count("POST /api/v1/academic/subjects") + gateway.count("PUT /api/v1/academic/subjects/sub-math"); got != 0 {
				t.Errorf("gateway called %d times, want 0", got)
			}
		})
	}
}

func TestAcademicSubjectEditSendsAnEmptiedKhmerNameToClearIt(t *testing.T) {
	gateway := newFakeAcademicGateway()
	app := payrollApp(t, gateway)
	target := "/admin/academic/subjects/sub-math"
	form := academicFormValues(target)
	form.Set("name_km", "  ")
	form.Set("form_token", examFormToken(t, app, "/admin/academic?tab=subjects", target))
	examRequest(t, app, "school_admin", http.MethodPost, target, form, true)
	gateway.mu.Lock()
	defer gateway.mu.Unlock()
	if got, want := strings.TrimSpace(gateway.bodies["PUT /api/v1/academic/subjects/sub-math"]), `{"code":"KHM","name":"Khmer","name_km":""}`; got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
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
	for _, role := range []string{"super_admin", "teacher", "parent", "student"} {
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
	for target, want := range map[string][]string{
		"/admin/academic": {"កំណត់ 2025-2026 ជាឆ្នាំបច្ចុប្បន្នឬ?", "កែប្រែឆ្នាំសិក្សា – 2025-2026", "ឆមាសនៃឆ្នាំនេះ"},
		"/admin/academic?tab=subjects": {"មុខវិជ្ជាថ្មី", "កែប្រែមុខវិជ្ជា – Mathematics", "មុខវិជ្ជាក្នុងបណ្ណសារ",
			"ដាក់ Mathematics ក្នុងបណ្ណសារឬ?", "ស្តារ Visual Arts វិញឬ?", ">ស្តារ</button>", ">ដាក់ក្នុងបណ្ណសារ</button>"},
	} {
		_, body := examRequest(t, app, "school_admin", http.MethodGet, target, nil, false)
		assertContains(t, body, want...)
		assertNotContains(t, body, "admin.academic.", "nav.academic", "{year}", "{name}")
	}
}
