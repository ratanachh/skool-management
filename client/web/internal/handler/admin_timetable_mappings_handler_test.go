package handler_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

const (
	mappingsCall   = "GET /api/v1/academic/curriculum/mappings"
	mappingsCreate = "POST /api/v1/academic/curriculum/mappings"
	mappingsDelete = "DELETE /api/v1/academic/curriculum/mappings/m-2"
	mappingsPage   = "/admin/timetable/mappings"
)

func mappingID(v string) *string { return &v }

// newFakeMappingsGateway is the shared fake gateway (classes Grade 7 and 8, subjects Mathematics and
// Khmer) with sections, two active teachers, the current year and three mappings: a whole-class one,
// a section's one, and one whose teacher left the school.
func newFakeMappingsGateway() *fakeExamGateway {
	g := newFakeExamGateway()
	g.subjects[0].NameKm = "គណិតវិទ្យា"
	g.overrides["GET /api/v1/academic/sections"] = academicReply(http.StatusOK, []domain.Section{
		{ID: "sec-7a", ClassID: "cls-7", Name: "Section 7A"}, {ID: "sec-8a", ClassID: "cls-8", Name: "Section 8A"},
	})
	g.overrides["GET /api/v1/staff"] = academicReply(http.StatusOK, []domain.StaffMember{
		{ID: "stf-1", FirstName: "Sarah", LastName: "Jenkins", Role: "TEACHER"},
		{ID: "stf-2", FirstName: "Michael", LastName: "Chen", Role: "TEACHER"},
	})
	g.overrides["GET /api/v1/academic/years/active"] = academicReply(http.StatusOK, domain.AcademicYear{ID: "yr-26", Name: "2026-2027", IsCurrent: true})
	g.overrides[mappingsCall] = academicReply(http.StatusOK, []domain.ClassSubjectMapping{
		{ID: "m-1", ClassID: "cls-7", ClassName: "Grade 7", SubjectID: "sub-math", SubjectName: "Mathematics", SubjectNameKm: "គណិតវិទ្យា", TeacherID: mappingID("stf-1")},
		{ID: "m-2", ClassID: "cls-7", ClassName: "Grade 7", SectionID: mappingID("sec-7a"), SectionName: "Section 7A",
			SubjectID: "sub-kh", SubjectName: "Khmer", TeacherID: mappingID("stf-2")},
		{ID: "m-3", ClassID: "cls-8", ClassName: "Grade 8", SubjectID: "sub-kh", SubjectName: "Khmer", TeacherID: mappingID("stf-gone")},
	})
	g.overrides[mappingsCreate] = academicReply(http.StatusCreated, map[string]string{"id": "m-new"})
	g.overrides[mappingsDelete] = academicReply(http.StatusOK, map[string]string{"message": "deleted"})
	return g
}

func khmerSchool(g *fakeExamGateway) {
	g.overrides["GET /api/v1/tenants/me"] = academicReply(http.StatusOK,
		domain.SchoolTenant{ID: "t-1", Name: "Riverside Academy", Regional: domain.TenantRegional{Currency: "USD", DefaultLanguage: "km"}})
}

// mappingWrites are the page's write routes with the gateway call each one makes.
var mappingWrites = []struct {
	name, target, call, redirect string
	form                         url.Values
}{
	{"create", mappingsPage, mappingsCreate, mappingsPage + "?notice=created",
		url.Values{"class_id": {" cls-7 "}, "section_id": {"sec-7a"}, "subject_id": {"sub-math"}, "teacher_id": {"stf-2"}}},
	{"delete", mappingsPage + "/m-2/delete", mappingsDelete, mappingsPage + "?notice=deleted", url.Values{}},
}

const writeMappingCreate, writeMappingDelete = 0, 1

func mappingForm(i int) url.Values {
	form := url.Values{}
	for k, v := range mappingWrites[i].form {
		form[k] = append([]string(nil), v...)
	}
	return form
}

// AC1: the admin sees the school's mappings (class, section, subject, teacher) with Remove, the
// current year as a label, and a dialog to map a teacher with every picker filled from the school.
func TestTimetableMappingsPageListsMappingsWithTheirDialogs(t *testing.T) {
	gateway := newFakeMappingsGateway()
	resp, body := examRequest(t, payrollApp(t, gateway), "school_admin", http.MethodGet, mappingsPage, nil, false)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	assertContains(t, body, "Teacher mapping", `data-testid="mappings-table"`,
		"Mappings hold across academic years. Current year: 2026-2027.",
		"Grade 7", "Whole class", "Mathematics", "Sarah Jenkins",
		"Section 7A", "Khmer", "Michael Chen",
		`aria-label="Remove – Mathematics, Grade 7, Sarah Jenkins"`,
		`hx-post="/admin/timetable/mappings/m-2/delete"`,
		"Remove Khmer, Grade 7 Section 7A, Michael Chen?",
		// The new mapping dialog offers the school's classes, sections by class, subjects and teachers.
		`hx-post="/admin/timetable/mappings"`, `<option value="cls-8">Grade 8</option>`,
		`<optgroup label="Grade 7"><option value="sec-7a">Section 7A</option></optgroup>`,
		`<option value="sub-kh">Khmer</option>`, `<option value="stf-2">Michael Chen</option>`)
	if got := gateway.count("GET /api/v1/academic/years"); got != 0 {
		t.Errorf("the page listed the years %d times; mappings hold across years", got)
	}
}

// A mapping whose teacher is not in the active teachers list shows "Unknown teacher", never the ID.
func TestTimetableMappingOfATeacherWhoLeftShowsUnknownTeacher(t *testing.T) {
	_, body := examRequest(t, payrollApp(t, newFakeMappingsGateway()), "school_admin", http.MethodGet, mappingsPage, nil, false)
	assertContains(t, body, "Unknown teacher", `aria-label="Remove – Khmer, Grade 8, Unknown teacher"`)
	assertNotContains(t, body, "stf-gone")
}

// The list narrows by class and section; a section without its class is not sent. The new mapping
// dialog starts on the filtered class and section, so a "map a teacher first" link lands ready.
func TestTimetableMappingsFilterNarrowsTheListAndPreselectsTheDialog(t *testing.T) {
	for _, tt := range []struct {
		name, target, wantQuery string
		want                    []string
	}{
		{"no filter", mappingsPage, "", []string{`<option value="">All classes</option>`}},
		{"class", mappingsPage + "?class_id=cls-7", "class_id=cls-7",
			[]string{`<option value="cls-7" selected>Grade 7</option>`, `id="mapping-filter-section"`}},
		{"class and section", mappingsPage + "?class_id=cls-7&section_id=sec-7a", "class_id=cls-7&section_id=sec-7a",
			[]string{`<option value="sec-7a" selected>Section 7A</option>`}},
		{"section alone", mappingsPage + "?section_id=sec-7a", "", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gateway := newFakeMappingsGateway()
			list := gateway.overrides[mappingsCall]
			var gotQuery string
			gateway.overrides[mappingsCall] = func(w http.ResponseWriter, r *http.Request) {
				gotQuery = r.URL.RawQuery
				list(w, r)
			}
			_, body := examRequest(t, payrollApp(t, gateway), "school_admin", http.MethodGet, tt.target, nil, false)
			if gotQuery != tt.wantQuery {
				t.Errorf("list query = %q, want %q", gotQuery, tt.wantQuery)
			}
			if tt.wantQuery == "" {
				assertNotContains(t, body, `id="mapping-filter-section"`, ` selected>Section 7A`)
			}
			assertContains(t, body, tt.want...)
		})
	}
}

func TestTimetableMappingWritesSendOnlyWhatTheFormHolds(t *testing.T) {
	for i, w := range mappingWrites {
		for _, htmx := range []bool{true, false} {
			t.Run(w.name, func(t *testing.T) {
				gateway := newFakeMappingsGateway()
				app := payrollApp(t, gateway)
				form := mappingForm(i)
				// Hand-made fields never reach the backend.
				form.Set("school_id", "other-school")
				form.Set("id", "m-other")
				form.Set("form_token", examFormToken(t, app, mappingsPage, w.target))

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
				want := `{"class_id":"cls-7","section_id":"sec-7a","subject_id":"sub-math","teacher_id":"stf-2"}`
				if i == writeMappingDelete {
					want = ""
				}
				if got := strings.TrimSpace(gateway.body(w.call)); got != want && (want != "" || got != "null") {
					t.Errorf("body = %s, want %s", got, want)
				}
			})
		}
	}
}

// A mapping for the whole class sends no section.
func TestTimetableMappingForTheWholeClassSendsNoSection(t *testing.T) {
	gateway := newFakeMappingsGateway()
	app := payrollApp(t, gateway)
	form := mappingForm(writeMappingCreate)
	form.Set("section_id", "")
	form.Set("form_token", examFormToken(t, app, mappingsPage, mappingsPage))
	examRequest(t, app, "school_admin", http.MethodPost, mappingsPage, form, true)
	if got := strings.TrimSpace(gateway.body(mappingsCreate)); got != `{"class_id":"cls-7","subject_id":"sub-math","teacher_id":"stf-2"}` {
		t.Errorf("body = %s", got)
	}
}

func TestTimetableMappingsSuccessNoticeShowsOnTheReloadedPage(t *testing.T) {
	app := payrollApp(t, newFakeMappingsGateway())
	for notice, want := range map[string]string{"created": "Teacher mapped.", "deleted": "Mapping removed."} {
		_, body := examRequest(t, app, "school_admin", http.MethodGet, mappingsPage+"?notice="+notice, nil, false)
		assertContains(t, body, `role="status"`, want)
	}
}

func TestTimetableMappingFormTokenWorksOnce(t *testing.T) {
	for i, w := range mappingWrites {
		t.Run(w.name, func(t *testing.T) {
			gateway := newFakeMappingsGateway()
			app := payrollApp(t, gateway)
			form := mappingForm(i)

			_, body := examRequest(t, app, "school_admin", http.MethodPost, w.target, form, true)
			assertContains(t, body, "This form has expired", `name="form_token"`)

			form.Set("form_token", examFormToken(t, app, mappingsPage, w.target))
			examRequest(t, app, "school_admin", http.MethodPost, w.target, form, true)
			_, body = examRequest(t, app, "school_admin", http.MethodPost, w.target, form, true)
			assertContains(t, body, "This form has expired")
			if got := gateway.count(w.call); got != 1 {
				t.Errorf("%s called %d times, want 1", w.call, got)
			}
		})
	}
}

// AC1: every backend refusal (apperr) shows in the dialog's error slot (en and km), never as a 500
// page, and the fresh form token lets the admin retry. A server error or an unreachable gateway shows
// the generic message without its detail.
func TestTimetableMappingRefusalsShowInTheDialog(t *testing.T) {
	for _, tt := range []struct {
		name    string
		write   int
		status  int
		message string
		en, km  string
	}{
		{"section of another class", writeMappingCreate, http.StatusBadRequest, "section does not belong to this class",
			"This section belongs to another class.", "ផ្នែកនេះជារបស់ថ្នាក់ផ្សេង។"},
		{"archived subject", writeMappingCreate, http.StatusBadRequest, "subject is archived",
			"This subject is archived. Restore it on the academic setup page first.", "មុខវិជ្ជានេះត្រូវបានរក្សាទុកក្នុងបណ្ណសារ។"},
		{"class gone", writeMappingCreate, http.StatusNotFound, "class not found",
			"This class was not found. Reload the page.", "រកមិនឃើញថ្នាក់នេះទេ។"},
		{"section gone", writeMappingCreate, http.StatusNotFound, "section not found",
			"This section was not found.", "រកមិនឃើញផ្នែកនេះទេ។"},
		{"subject gone", writeMappingCreate, http.StatusNotFound, "subject not found",
			"This subject was not found.", "រកមិនឃើញមុខវិជ្ជានេះទេ។"},
		{"teacher gone", writeMappingCreate, http.StatusBadRequest, "staff member not found",
			"This teacher was not found.", "រកមិនឃើញគ្រូនេះទេ។"},
		{"not an active teacher", writeMappingCreate, http.StatusBadRequest, "teacher must be an active teacher of the school",
			"Only an active teacher of the school can be mapped.", "មានតែគ្រូសកម្មរបស់សាលាប៉ុណ្ណោះដែលអាចចាត់តាំងបាន។"},
		{"already mapped", writeMappingCreate, http.StatusConflict, "this teacher is already mapped to that subject of the class or section",
			"This teacher is already mapped to this subject for this class or section.", "គ្រូនេះត្រូវបានចាត់តាំងឱ្យបង្រៀនមុខវិជ្ជានេះក្នុងថ្នាក់ ឬផ្នែកនេះរួចហើយ។"},
		{"staff lookup down", writeMappingCreate, http.StatusServiceUnavailable, "staff records are temporarily unavailable",
			"Staff records are unavailable right now.", "កំណត់ត្រាបុគ្គលិកមិនអាចប្រើបានទេពេលនេះ។"},
		{"mapping already removed", writeMappingDelete, http.StatusNotFound, "curriculum mapping not found",
			"This mapping was already removed. Reload the page.", "ការចាត់តាំងនេះត្រូវបានដកចេញរួចហើយ។"},
		{"another refusal", writeMappingCreate, http.StatusConflict, "some new rule of the backend",
			"some new rule of the backend", "some new rule of the backend"},
		{"server error", writeMappingDelete, http.StatusInternalServerError, "pq: deadlock detected",
			"Your changes couldn&#39;t be saved", ""},
		{"gateway down", writeMappingCreate, http.StatusBadGateway, "dial tcp 10.0.0.1",
			"Your changes couldn&#39;t be saved", ""},
	} {
		w := mappingWrites[tt.write]
		for _, lang := range []string{"en", "km"} {
			want := tt.en
			if lang == "km" {
				want = tt.km
			}
			if want == "" {
				continue
			}
			t.Run(tt.name+" "+lang, func(t *testing.T) {
				gateway := newFakeMappingsGateway()
				saved := gateway.overrides[w.call]
				gateway.overrides[w.call] = examFail(tt.status, tt.message)
				if lang == "km" {
					khmerSchool(gateway)
				}
				app := payrollApp(t, gateway)
				form := mappingForm(tt.write)
				form.Set("form_token", examFormToken(t, app, mappingsPage, w.target))

				resp, body := examRequest(t, app, "school_admin", http.MethodPost, w.target, form, true)
				if resp.StatusCode != http.StatusOK {
					t.Errorf("status = %d, want the form error with 200", resp.StatusCode)
				}
				assertContains(t, body, `role="alert"`, want)
				assertNotContains(t, body, "admin.timetable.", "{mapping}")
				if tt.status >= http.StatusInternalServerError && tt.status != http.StatusServiceUnavailable {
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

// An empty picker is refused on the page, before any call; whether the IDs exist, and the section
// belongs to the class, is the backend's rule.
func TestTimetableMappingFormRejectsEmptyPickersBeforeTheBackend(t *testing.T) {
	for _, tt := range []struct {
		field, want string
	}{
		{"class_id", "Choose a class from the list."},
		{"subject_id", "Choose a subject from the list."},
		{"teacher_id", "Choose a teacher from the list."},
	} {
		t.Run(tt.field, func(t *testing.T) {
			gateway := newFakeMappingsGateway()
			app := payrollApp(t, gateway)
			form := mappingForm(writeMappingCreate)
			form.Set(tt.field, "  ")
			form.Set("form_token", examFormToken(t, app, mappingsPage, mappingsPage))
			_, body := examRequest(t, app, "school_admin", http.MethodPost, mappingsPage, form, true)
			assertContains(t, body, tt.want, `name="form_token"`)
			if got := gateway.count(mappingsCreate); got != 0 {
				t.Errorf("%s called %d times, want 0", mappingsCreate, got)
			}
		})
	}
}

// Empty, filtered-empty and error states. A failed list or picker load shows the list error, without
// the backend's detail or the new mapping button; a missing current year only drops the year's name.
func TestTimetableMappingsPageEmptyAndUnavailable(t *testing.T) {
	for _, tt := range []struct {
		name, call, target, want string
		reply                    http.HandlerFunc
	}{
		{"no mappings", mappingsCall, mappingsPage, "No teacher mappings yet", academicReply(http.StatusOK, []any{})},
		{"no mappings for the class", mappingsCall, mappingsPage + "?class_id=cls-8", "No mappings for this class yet", academicReply(http.StatusOK, []any{})},
		{"list 500", mappingsCall, mappingsPage, `data-testid="list-error"`, examFail(http.StatusInternalServerError, "pq: boom")},
		{"list 502", mappingsCall, mappingsPage, `data-testid="list-error"`, examFail(http.StatusBadGateway, "pq: boom")},
		{"list 503", mappingsCall, mappingsPage, `data-testid="list-error"`, examFail(http.StatusServiceUnavailable, "pq: boom")},
		{"teachers down", "GET /api/v1/staff", mappingsPage, `data-testid="list-error"`, examFail(http.StatusServiceUnavailable, "pq: boom")},
		{"sections down", "GET /api/v1/academic/sections", mappingsPage, `data-testid="list-error"`, examFail(http.StatusInternalServerError, "pq: boom")},
		{"no current year", "GET /api/v1/academic/years/active", mappingsPage, "Mappings hold across academic years.</p>", examFail(http.StatusNotFound, "pq: boom")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gateway := newFakeMappingsGateway()
			gateway.overrides[tt.call] = tt.reply
			resp, body := examRequest(t, payrollApp(t, gateway), "school_admin", http.MethodGet, tt.target, nil, false)
			if resp.StatusCode != http.StatusOK {
				t.Errorf("status = %d, want 200", resp.StatusCode)
			}
			assertContains(t, body, tt.want)
			assertNotContains(t, body, "pq: boom")
			switch {
			case strings.Contains(tt.want, "list-error"):
				assertNotContains(t, body, `data-modal="new"`, `data-testid="mappings-table"`)
			case tt.call == mappingsCall:
				assertContains(t, body, `data-modal="new"`)
				assertNotContains(t, body, `data-testid="mappings-table"`)
			default:
				assertContains(t, body, `data-testid="mappings-table"`)
			}
		})
	}
}

func TestTimetableMappingNamesAreEscaped(t *testing.T) {
	gateway := newFakeMappingsGateway()
	gateway.overrides[mappingsCall] = academicReply(http.StatusOK, []domain.ClassSubjectMapping{
		{ID: "m-x", ClassName: "<script>alert(1)</script>", SubjectName: "<img src=x onerror=alert(2)>", TeacherID: mappingID("stf-1")},
	})
	_, body := examRequest(t, payrollApp(t, gateway), "school_admin", http.MethodGet, mappingsPage, nil, false)
	assertNotContains(t, body, "<script>alert(1)", "<img src=x")
}

// AC2: teachers, students, parents and the super admin get the not-found page on every URL of the
// page, and none of their requests reaches the academic service.
func TestTimetableMappingsPageAndWritesAreNotFoundForOtherRoles(t *testing.T) {
	for _, role := range []string{"super_admin", "teacher", "parent", "student"} {
		gateway := newFakeMappingsGateway()
		app := payrollApp(t, gateway)
		check := func(method string, target string, form url.Values, htmx bool) {
			resp, body := examRequest(t, app, role, method, target, form, htmx)
			if resp.StatusCode != http.StatusNotFound {
				t.Errorf("%s %s %s = %d, want 404", role, method, target, resp.StatusCode)
			}
			assertNotContains(t, body, "Sarah Jenkins", "Teacher mapping")
		}
		check(http.MethodGet, mappingsPage, nil, false)
		check(http.MethodGet, mappingsPage, nil, true)
		check(http.MethodGet, mappingsPage+"?class_id=cls-7", nil, false)
		for i, w := range mappingWrites {
			check(http.MethodPost, w.target, mappingForm(i), false)
			check(http.MethodPost, w.target, mappingForm(i), true)
		}
		gateway.mu.Lock()
		for _, call := range gateway.calls {
			if strings.Contains(call, "/curriculum/") {
				t.Errorf("a %s reached %s", role, call)
			}
		}
		gateway.mu.Unlock()
	}
}

func TestTimetableMappingsPageIsKhmerForAKhmerSchool(t *testing.T) {
	gateway := newFakeMappingsGateway()
	khmerSchool(gateway)
	_, body := examRequest(t, payrollApp(t, gateway), "school_admin", http.MethodGet, mappingsPage, nil, false)
	assertContains(t, body, "ការចាត់តាំងគ្រូ", "ថ្នាក់ទាំងមូល", "គ្រូមិនស្គាល់", "ឆ្នាំបច្ចុប្បន្ន៖ 2026-2027",
		// The subject shows its Khmer name when it has one.
		"គណិតវិទ្យា", "ដក គណិតវិទ្យា, Grade 7, Sarah Jenkins ចេញឬ?", ">ដកចេញ</button>")
	assertNotContains(t, body, "admin.timetable.", "nav.timetableMappings", "{mapping}", "{year}")
}
