package handler_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

const (
	builderPage     = "/admin/timetable/builder"
	builderSave     = "/admin/timetable/builder/slots"
	builderDelete   = "/admin/timetable/builder/slots/s-1/delete"
	gridCall        = "GET /api/v1/academic/timetable/grid"
	slotsCreate     = "POST /api/v1/academic/timetable/slots"
	slotsDelete     = "DELETE /api/v1/academic/timetable/slots/s-1"
	builderSection  = builderPage + "?year_id=yr-26&term_id=tm-1&class_id=cls-7&section_id=sec-7a"
	builderCellBase = builderPage + "/cell?year_id=yr-26&term_id=tm-1&class_id=cls-7&section_id=sec-7a&period_id=p1"
)

// builderLessonCell is Monday's first period of Grade 7 Section 7A, where the whole class has its
// Mathematics lesson with Sarah Jenkins; builderEmptyCell is Tuesday's, which has no lesson.
var builderLessonCell, builderEmptyCell = builderCellBase + "&day=MONDAY&slot_id=s-1", builderCellBase + "&day=TUESDAY"

// newFakeTimetableGateway is the teacher mapping fake (Sarah Jenkins mapped to Grade 7's Mathematics,
// Michael Chen to Section 7A's Khmer) with Grade 7's week: a lesson period every day, a break, and a
// Friday-only period; Monday's first period holds the whole class's Mathematics lesson. The grid's
// query is kept in gridQuery.
func newFakeTimetableGateway(gridQuery *string) *fakeExamGateway {
	g := newFakeMappingsGateway()
	g.overrides[gridCall] = func(w http.ResponseWriter, r *http.Request) {
		if gridQuery != nil {
			*gridQuery = r.URL.RawQuery
		}
		academicReply(http.StatusOK, domain.TimetableGrid{
			ClassID: "cls-7", ClassName: "Grade 7", SectionID: r.URL.Query().Get("section_id"), SectionName: "Section 7A",
			Periods: []domain.TimetablePeriod{
				{ID: "p1", Name: "Period 1", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:45", Type: "LESSON", DayOfWeek: "ALL"},
				{ID: "brk", Name: "Break", PeriodNumber: 2, StartTime: "08:45", EndTime: "09:00", Type: "BREAK", DayOfWeek: "ALL"},
				{ID: "p-fri", Name: "Club", PeriodNumber: 3, StartTime: "09:00", EndTime: "09:45", Type: "LESSON", DayOfWeek: "FRIDAY"},
			},
			Days: domain.TimetableGridDays,
			Schedule: map[string][]domain.TimetableGridSlot{
				"MONDAY": {{ID: "s-1", AcademicYearID: "yr-26", AcademicTermID: "tm-1", SubjectID: "sub-math", SubjectName: "Mathematics", SubjectNameKm: "គណិតវិទ្យា",
					TeacherID: "stf-1", PeriodID: "p1", DayOfWeek: "MONDAY", RoomNumber: "R1"}},
			},
		})(w, r)
	}
	g.overrides[slotsCreate] = academicReply(http.StatusCreated, map[string]string{"id": "s-new"})
	g.overrides[slotsDelete] = academicReply(http.StatusOK, map[string]string{"message": "deleted"})
	return g
}

// lessonForm is a cell's save form as the page sends it: the grid, the cell and the lesson.
func lessonForm(cell string, subject string, teacher string) url.Values {
	query, _ := url.ParseQuery(strings.SplitN(cell, "?", 2)[1])
	form := url.Values{
		"year_id": {query.Get("year_id")}, "term_id": {query.Get("term_id")}, "class_id": {query.Get("class_id")},
		"grid_section_id": {query.Get("section_id")}, "section_id": {query.Get("section_id")},
		"day": {query.Get("day")}, "period_id": {query.Get("period_id")},
		"subject_id": {subject}, "teacher_id": {teacher}, "room_number": {" R2 "},
	}
	if slot := query.Get("slot_id"); slot != "" {
		form.Set("replaces_slot_id", slot)
		form.Set("section_id", "")
	}
	return form
}

// AC1: picking a year, term, class and section shows that grid (days by periods) from the grid route,
// each lesson with its subject, teacher and room, a break and another day's period without a form.
func TestTimetableBuilderShowsTheChosenClasssWeek(t *testing.T) {
	var query string
	gateway := newFakeTimetableGateway(&query)
	resp, body := examRequest(t, payrollApp(t, gateway), "school_admin", http.MethodGet, builderSection, nil, false)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if want := "academic_term_id=tm-1&academic_year_id=yr-26&class_id=cls-7&section_id=sec-7a"; query != want {
		t.Errorf("grid query = %q, want %q", query, want)
	}
	assertContains(t, body, `data-testid="timetable-grid"`, "Monday", "Saturday", "Period 1", "08:00–08:45",
		"Mathematics", "Sarah Jenkins", "Room R1", ">Break</span>", `aria-label="No period on this day"`,
		`hx-get="/admin/timetable/builder/cell?class_id=cls-7&amp;day=MONDAY&amp;period_id=p1&amp;section_id=sec-7a&amp;slot_id=s-1&amp;term_id=tm-1&amp;year_id=yr-26"`,
		`aria-label="Tuesday, Period 1 08:00–08:45: no lesson"`,
		`<option value="tm-1" selected>Term 1</option>`, `<option value="sec-7a" selected>Section 7A</option>`)
	assertNotContains(t, body, "stf-1")
}

// The page opens on the current year and term; a whole-year choice stays whole-year; a class or section
// the school does not have is dropped, and with no class no grid is asked for.
func TestTimetableBuilderStartsOnTheCurrentYearAndTerm(t *testing.T) {
	for _, tt := range []struct {
		name, target, wantQuery string
		want                    []string
	}{
		{"no choice yet", builderPage, "", []string{`<option value="yr-26" selected>`, `<option value="tm-2" selected>`, "Choose a class to see its timetable."}},
		{"a class", builderPage + "?class_id=cls-7", "academic_term_id=tm-2&academic_year_id=yr-26&class_id=cls-7", nil},
		{"the whole year", builderPage + "?year_id=yr-26&term_id=&class_id=cls-7", "academic_year_id=yr-26&class_id=cls-7", nil},
		{"an unknown year", builderPage + "?year_id=yr-x&class_id=cls-7", "academic_term_id=tm-2&academic_year_id=yr-26&class_id=cls-7", nil},
		{"another class's section", builderPage + "?class_id=cls-8&section_id=sec-7a", "academic_term_id=tm-2&academic_year_id=yr-26&class_id=cls-8", nil},
		{"an unknown class", builderPage + "?class_id=cls-x", "", []string{"Choose a class to see its timetable."}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			query := "none"
			gateway := newFakeTimetableGateway(&query)
			gateway.overrides["GET /api/v1/academic/terms"] = academicReply(http.StatusOK, []domain.AcademicTerm{{ID: "tm-1", Name: "Term 1"}, {ID: "tm-2", Name: "Term 2", IsCurrent: true}})
			_, body := examRequest(t, payrollApp(t, gateway), "school_admin", http.MethodGet, tt.target, nil, false)
			if tt.wantQuery == "" && gateway.count(gridCall) != 0 {
				t.Errorf("the grid was asked for (%s) with no class", query)
			}
			if tt.wantQuery != "" && query != tt.wantQuery {
				t.Errorf("grid query = %q, want %q", query, tt.wantQuery)
			}
			assertContains(t, body, tt.want...)
		})
	}
}

// AC2, AC4 and owner decision Q8 (b): a lesson's form holds its subject, a teacher picker of only the
// teachers mapped to that class and subject, and its room; it replaces the lesson, offers Remove, and
// says the teacher gains access to the class.
func TestTimetableCellFormOffersOnlyMappedTeachersAndSaysTheTeacherGainsAccess(t *testing.T) {
	app := payrollApp(t, newFakeTimetableGateway(nil))
	_, body := examRequest(t, app, "school_admin", http.MethodGet, builderLessonCell, nil, true)
	assertContains(t, body, `data-testid="timetable-cell-form"`, `hx-post="/admin/timetable/builder/slots"`,
		`<option value="sub-math" selected>Mathematics</option>`, `<option value="stf-1" selected>Sarah Jenkins</option>`,
		`name="replaces_slot_id" value="s-1"`, `value="R1"`, `hx-post="/admin/timetable/builder/slots/s-1/delete"`,
		"Grade 7 Section 7A · Monday · Period 1 08:00–08:45",
		"Saving gives the chosen teacher access to Grade 7 Section 7A for this subject")
	// Michael Chen is mapped to Khmer only: Mathematics never offers him.
	assertNotContains(t, body, "Michael Chen")

	_, body = examRequest(t, app, "school_admin", http.MethodGet, builderEmptyCell, nil, true)
	assertContains(t, body, `data-testid="timetable-cell-form"`, "Tuesday", `hx-get="/admin/timetable/builder/teachers"`)
	assertNotContains(t, body, "replaces_slot_id", "/delete")
}

// Owner decision Q8 (b): choosing a subject reloads the teacher picker with the teachers mapped to the
// class (and section) and subject; with none it says to map a teacher first and links to the mapping
// page on this class and section.
func TestTimetableTeacherPickerFollowsTheSubjectsMappings(t *testing.T) {
	app := payrollApp(t, newFakeTimetableGateway(nil))
	for _, tt := range []struct {
		name, query string
		want, not   []string
	}{
		{"a section's subject", "class_id=cls-7&section_id=sec-7a&subject_id=sub-kh",
			[]string{`<option value="stf-2">Michael Chen</option>`}, []string{"Sarah Jenkins", "Map a teacher first"}},
		{"a whole-class mapping in a section", "class_id=cls-7&section_id=sec-7a&subject_id=sub-math&teacher_id=stf-1",
			[]string{`<option value="stf-1" selected>Sarah Jenkins</option>`}, []string{"Michael Chen"}},
		{"no mapping for the whole class", "class_id=cls-7&section_id=&subject_id=sub-kh",
			[]string{`data-testid="timetable-map-first"`, `href="/admin/timetable/mappings?class_id=cls-7&amp;section_id="`},
			[]string{"Michael Chen", `name="teacher_id"`}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, body := examRequest(t, app, "school_admin", http.MethodGet, builderPage+"/teachers?"+tt.query, nil, true)
			assertContains(t, body, tt.want...)
			assertNotContains(t, body, tt.not...)
		})
	}
}

// AC2 and AC3: saving sends the cell's lesson and reloads the same grid on its day; a changed lesson is
// one booking that names the lesson it replaces, never a separate delete.
func TestTimetableSlotSaveSendsTheLessonAndReloadsTheGrid(t *testing.T) {
	for _, tt := range []struct {
		name, cell, subject, teacher, body string
	}{
		{"a new lesson", builderEmptyCell, "sub-kh", "stf-2",
			`{"academic_year_id":"yr-26","academic_term_id":"tm-1","class_id":"cls-7","section_id":"sec-7a","subject_id":"sub-kh","teacher_id":"stf-2","period_id":"p1","day_of_week":"TUESDAY","room_number":"R2"}`},
		{"a changed lesson", builderLessonCell, "sub-math", "stf-1",
			`{"academic_year_id":"yr-26","academic_term_id":"tm-1","class_id":"cls-7","subject_id":"sub-math","teacher_id":"stf-1","period_id":"p1","day_of_week":"MONDAY","room_number":"R2","replaces_slot_id":"s-1"}`},
	} {
		for _, htmx := range []bool{true, false} {
			t.Run(tt.name, func(t *testing.T) {
				gateway := newFakeTimetableGateway(nil)
				app := payrollApp(t, gateway)
				form := lessonForm(tt.cell, tt.subject, tt.teacher)
				form.Set("school_id", "other-school")
				form.Set("form_token", examFormToken(t, app, tt.cell, builderSave))

				resp, _ := examRequest(t, app, "school_admin", http.MethodPost, builderSave, form, htmx)
				status, header := http.StatusSeeOther, "Location"
				if htmx {
					status, header = http.StatusOK, "HX-Redirect"
				}
				day := form.Get("day")
				want := "/admin/timetable/builder?class_id=cls-7&day=" + day + "&notice=saved&section_id=sec-7a&term_id=tm-1&year_id=yr-26"
				if resp.StatusCode != status || resp.Header.Get(header) != want {
					t.Errorf("status %d, %s %q, want %q", resp.StatusCode, header, resp.Header.Get(header), want)
				}
				if got := strings.TrimSpace(gateway.body(slotsCreate)); got != tt.body {
					t.Errorf("body = %s\nwant   %s", got, tt.body)
				}
				if gateway.count(slotsCreate) != 1 || gateway.count(slotsDelete) != 0 {
					t.Errorf("bookings %d, deletes %d, want one booking and no delete", gateway.count(slotsCreate), gateway.count(slotsDelete))
				}
			})
		}
	}
}

// Owner decision Q8 (b): a teacher not mapped to the class and subject (a hand-made form) is refused on
// the page, and nothing reaches the backend.
func TestTimetableSlotSaveRefusesAnUnmappedTeacherBeforeTheBackend(t *testing.T) {
	for _, tt := range []struct{ name, subject, teacher, want string }{
		{"teacher of another subject", "sub-math", "stf-2", "This teacher is not mapped to this subject for this class."},
		{"no subject", "", "stf-1", "Choose a subject."},
		{"no teacher", "sub-math", "", "Choose a teacher."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gateway := newFakeTimetableGateway(nil)
			app := payrollApp(t, gateway)
			form := lessonForm(builderEmptyCell, tt.subject, tt.teacher)
			form.Set("form_token", examFormToken(t, app, builderEmptyCell, builderSave))
			_, body := examRequest(t, app, "school_admin", http.MethodPost, builderSave, form, true)
			assertContains(t, body, `role="alert"`, tt.want, `name="form_token"`)
			if got := gateway.count(slotsCreate); got != 0 {
				t.Errorf("the backend was asked %d times", got)
			}
		})
	}
}

// AC2 and AC3: a teacher, room or class double booking shows the backend's message on the cell, in
// English and Khmer, with a fresh token to retry; a changed lesson that is refused sent no delete, so
// the old lesson stays. A server error shows the generic message without its detail.
func TestTimetableSlotRefusalsShowOnTheCell(t *testing.T) {
	for _, tt := range []struct {
		name, cell string
		status     int
		message    string
		en, km     string
	}{
		{"teacher booked", builderEmptyCell, http.StatusConflict, "teacher is already assigned to another class in this period: Grade 8 at 08:00",
			"Not saved, the period is already booked: teacher is already assigned to another class in this period: Grade 8 at 08:00",
			"មិនបានរក្សាទុកទេ ម៉ោងនេះត្រូវបានកក់រួចហើយ៖ teacher is already assigned"},
		{"room taken on a change", builderLessonCell, http.StatusConflict, "room is already occupied by another class in this period: Room R2",
			"Not saved, the period is already booked: room is already occupied", "ម៉ោងនេះត្រូវបានកក់រួចហើយ"},
		{"class booked", builderEmptyCell, http.StatusConflict, "class or section already has a scheduled subject in this period: Khmer",
			"Not saved, the period is already booked: class or section already has", "ម៉ោងនេះត្រូវបានកក់រួចហើយ"},
		{"lesson already changed", builderLessonCell, http.StatusBadRequest, "timetable slot not found",
			"This lesson was changed or removed. Reload the page.", "មេរៀននេះត្រូវបានផ្លាស់ប្ដូរ"},
		{"archived subject", builderEmptyCell, http.StatusBadRequest, "subject is archived",
			"This subject is archived.", "មុខវិជ្ជានេះត្រូវបានរក្សាទុកក្នុងបណ្ណសារ"},
		{"server error", builderEmptyCell, http.StatusInternalServerError, "pq: deadlock detected",
			"Your changes couldn&#39;t be saved", ""},
	} {
		for _, lang := range []string{"en", "km"} {
			want := tt.en
			if lang == "km" {
				want = tt.km
			}
			if want == "" {
				continue
			}
			t.Run(tt.name+" "+lang, func(t *testing.T) {
				gateway := newFakeTimetableGateway(nil)
				gateway.overrides[slotsCreate] = examFail(tt.status, tt.message)
				if lang == "km" {
					khmerSchool(gateway)
				}
				app := payrollApp(t, gateway)
				subject, teacher := "sub-kh", "stf-2"
				if tt.cell == builderLessonCell {
					subject, teacher = "sub-math", "stf-1"
				}
				form := lessonForm(tt.cell, subject, teacher)
				form.Set("form_token", examFormToken(t, app, tt.cell, builderSave))
				resp, body := examRequest(t, app, "school_admin", http.MethodPost, builderSave, form, true)
				if resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Redirect") != "" {
					t.Errorf("status = %d, HX-Redirect %q, want the form error", resp.StatusCode, resp.Header.Get("HX-Redirect"))
				}
				assertContains(t, body, `role="alert"`, want, `name="form_token"`)
				assertNotContains(t, body, "admin.timetable.")
				if tt.status >= http.StatusInternalServerError {
					assertNotContains(t, body, tt.message)
				}
				if got := gateway.count(slotsDelete); got != 0 {
					t.Errorf("a refused booking sent %d deletes; the old lesson must stay", got)
				}
			})
		}
	}
}

// AC2 and AC5: Remove deletes the lesson and reloads the same grid; its note says the teacher loses the
// class unless something else grants it.
func TestTimetableSlotRemoveDeletesTheLesson(t *testing.T) {
	gateway := newFakeTimetableGateway(nil)
	app := payrollApp(t, gateway)
	_, cell := examRequest(t, app, "school_admin", http.MethodGet, builderLessonCell, nil, true)
	assertContains(t, cell, "Removing the lesson also removes the teacher&#39;s access to this class and subject")
	form := lessonForm(builderLessonCell, "", "")
	form.Set("form_token", examFormToken(t, app, builderLessonCell, builderDelete))
	resp, _ := examRequest(t, app, "school_admin", http.MethodPost, builderDelete, form, true)
	want := "/admin/timetable/builder?class_id=cls-7&day=MONDAY&notice=deleted&section_id=sec-7a&term_id=tm-1&year_id=yr-26"
	if got := resp.Header.Get("HX-Redirect"); got != want {
		t.Errorf("HX-Redirect = %q, want %q", got, want)
	}
	if gateway.count(slotsDelete) != 1 || gateway.count(slotsCreate) != 0 {
		t.Errorf("deletes %d, bookings %d, want one delete", gateway.count(slotsDelete), gateway.count(slotsCreate))
	}
	_, body := examRequest(t, app, "school_admin", http.MethodGet, want, nil, false)
	assertContains(t, body, `role="status"`, "Lesson removed.")
}

// A cell's form token works once, for its own lesson only.
func TestTimetableSlotFormTokenWorksOnce(t *testing.T) {
	gateway := newFakeTimetableGateway(nil)
	app := payrollApp(t, gateway)
	form := lessonForm(builderEmptyCell, "sub-kh", "stf-2")
	_, body := examRequest(t, app, "school_admin", http.MethodPost, builderSave, form, true)
	assertContains(t, body, "This form has expired")

	form.Set("form_token", examFormToken(t, app, builderEmptyCell, builderSave))
	examRequest(t, app, "school_admin", http.MethodPost, builderSave, form, true)
	_, body = examRequest(t, app, "school_admin", http.MethodPost, builderSave, form, true)
	assertContains(t, body, "This form has expired")

	// A new lesson's token cannot replace a lesson.
	form = lessonForm(builderLessonCell, "sub-math", "stf-1")
	form.Set("form_token", examFormToken(t, app, builderEmptyCell, builderSave))
	_, body = examRequest(t, app, "school_admin", http.MethodPost, builderSave, form, true)
	assertContains(t, body, "This form has expired")
	if got := gateway.count(slotsCreate); got != 1 {
		t.Errorf("bookings = %d, want 1", got)
	}
}

// A cell the grid no longer holds (a lesson changed in another tab, an unknown period) says to reload
// instead of offering a form.
func TestTimetableCellOfAChangedLessonSaysToReload(t *testing.T) {
	app := payrollApp(t, newFakeTimetableGateway(nil))
	for _, target := range []string{
		builderCellBase + "&day=MONDAY&slot_id=s-gone",
		builderCellBase + "&day=TUESDAY&slot_id=s-1",
		strings.Replace(builderEmptyCell, "period_id=p1", "period_id=p-x", 1),
		strings.Replace(builderEmptyCell, "day=TUESDAY", "day=SUNDAY", 1),
	} {
		_, body := examRequest(t, app, "school_admin", http.MethodGet, target, nil, true)
		assertContains(t, body, "This lesson was changed or removed. Reload the page.")
		assertNotContains(t, body, `data-testid="timetable-cell-form"`)
	}
}

// AC6: on a narrow screen one day shows at a time, chosen by the day links; every other day's column is
// hidden below sm and shows from sm up.
func TestTimetableBuilderShowsOneDayAtATimeOnANarrowScreen(t *testing.T) {
	app := payrollApp(t, newFakeTimetableGateway(nil))
	_, body := examRequest(t, app, "school_admin", http.MethodGet, builderSection+"&day=WEDNESDAY", nil, false)
	assertContains(t, body, `data-testid="timetable-day-picker"`,
		`href="/admin/timetable/builder?class_id=cls-7&amp;day=WEDNESDAY&amp;section_id=sec-7a&amp;term_id=tm-1&amp;year_id=yr-26" aria-current="page"`,
		`<th scope="col" class="px-3 py-3 hidden sm:table-cell">Monday</th>`, `<th scope="col" class="px-3 py-3 ">Wednesday</th>`)
	_, body = examRequest(t, app, "school_admin", http.MethodGet, builderSection, nil, false)
	assertContains(t, body, `<th scope="col" class="px-3 py-3 ">Monday</th>`)
}

// Teachers, students, parents and the super admin get the not-found page on every URL of the builder,
// and none of their requests reaches the academic service.
func TestTimetableBuilderIsNotFoundForOtherRoles(t *testing.T) {
	for _, role := range []string{"super_admin", "teacher", "parent", "student"} {
		gateway := newFakeTimetableGateway(nil)
		app := payrollApp(t, gateway)
		for _, call := range []struct {
			method, target string
			form           url.Values
		}{
			{http.MethodGet, builderSection, nil},
			{http.MethodGet, builderLessonCell, nil},
			{http.MethodGet, builderPage + "/teachers?class_id=cls-7&subject_id=sub-math", nil},
			{http.MethodPost, builderSave, lessonForm(builderEmptyCell, "sub-kh", "stf-2")},
			{http.MethodPost, builderDelete, url.Values{}},
		} {
			resp, body := examRequest(t, app, role, call.method, call.target, call.form, true)
			if resp.StatusCode != http.StatusNotFound {
				t.Errorf("%s %s %s = %d, want 404", role, call.method, call.target, resp.StatusCode)
			}
			assertNotContains(t, body, "Sarah Jenkins", "Mathematics")
		}
		gateway.mu.Lock()
		for _, call := range gateway.calls {
			if strings.Contains(call, "/timetable/") || strings.Contains(call, "/curriculum/") {
				t.Errorf("a %s reached %s", role, call)
			}
		}
		gateway.mu.Unlock()
	}
}

func TestTimetableBuilderIsKhmerForAKhmerSchool(t *testing.T) {
	gateway := newFakeTimetableGateway(nil)
	khmerSchool(gateway)
	app := payrollApp(t, gateway)
	_, body := examRequest(t, app, "school_admin", http.MethodGet, builderSection, nil, false)
	assertContains(t, body, "កាលវិភាគ", "ច័ន្ទ", "សៅរ៍", "ពេញមួយឆ្នាំ", "គណិតវិទ្យា")
	assertNotContains(t, body, "admin.timetable.", "nav.timetableBuilder")
	_, body = examRequest(t, app, "school_admin", http.MethodGet, builderLessonCell, nil, true)
	assertContains(t, body, "ការរក្សាទុកផ្ដល់សិទ្ធិឱ្យគ្រូដែលបានជ្រើសចូលប្រើ Grade 7 Section 7A")
	assertNotContains(t, body, "admin.timetable.", "{class}")
}
