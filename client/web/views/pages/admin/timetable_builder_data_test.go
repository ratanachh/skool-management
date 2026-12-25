package admin_test

import (
	"slices"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
)

// The teacher picker offers only active teachers mapped to the class and subject: a section's lesson
// takes its section's and the whole class's mappings, a whole-class lesson only the whole class's; a
// mapping without a teacher or with a teacher who left offers nobody, and a teacher mapped twice
// shows once.
func TestMappedTeachersOffersOnlyTheClassAndSubjectsMappedTeachers(t *testing.T) {
	t.Parallel()
	id := func(v string) *string { return &v }
	mappings := []domain.ClassSubjectMapping{
		{ID: "whole", ClassID: "cls", SubjectID: "math", TeacherID: id("stf-1")},
		{ID: "section", ClassID: "cls", SectionID: id("sec-a"), SubjectID: "math", TeacherID: id("stf-2")},
		{ID: "same teacher again", ClassID: "cls", SectionID: id("sec-a"), SubjectID: "math", TeacherID: id("stf-1")},
		{ID: "other section", ClassID: "cls", SectionID: id("sec-b"), SubjectID: "math", TeacherID: id("stf-3")},
		{ID: "no teacher", ClassID: "cls", SubjectID: "math"},
		{ID: "empty teacher", ClassID: "cls", SubjectID: "math", TeacherID: id(" ")},
		{ID: "teacher who left", ClassID: "cls", SubjectID: "math", TeacherID: id("stf-gone")},
		{ID: "other subject", ClassID: "cls", SubjectID: "khmer", TeacherID: id("stf-4")},
		{ID: "other class", ClassID: "cls-2", SubjectID: "math", TeacherID: id("stf-5")},
	}
	teachers := []domain.StaffMember{{ID: "stf-1"}, {ID: "stf-2"}, {ID: "stf-3"}, {ID: "stf-4"}, {ID: "stf-5"}}
	tests := []struct {
		name, section, subject string
		want                   []string
	}{
		{"a section's lesson", "sec-a", "math", []string{"stf-1", "stf-2"}},
		{"another section's lesson", "sec-b", "math", []string{"stf-1", "stf-3"}},
		{"a whole-class lesson", "", "math", []string{"stf-1"}},
		{"another subject", "sec-a", "khmer", []string{"stf-4"}},
		{"a subject with no mapping", "sec-a", "art", []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := []string{}
			for _, teacher := range admin.MappedTeachers(mappings, "cls", tt.section, tt.subject, teachers) {
				got = append(got, teacher.ID)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("offered %v, want %v", got, tt.want)
			}
		})
	}
}

// The grid is a row per period with a cell per day, Monday to Saturday: a period of one day is held on
// that day only, a break takes no lesson, and each lesson sits in its period and day.
func TestTimetableGridRowsPlacesEachLessonInItsPeriodAndDay(t *testing.T) {
	t.Parallel()
	grid := &domain.TimetableGrid{
		Periods: []domain.TimetablePeriod{
			{ID: "p1", Type: domain.PeriodTypeLesson, DayOfWeek: domain.DayAll},
			{ID: "brk", Type: domain.PeriodTypeBreak, DayOfWeek: domain.DayAll},
			{ID: "fri", Type: domain.PeriodTypeAssembly, DayOfWeek: "FRIDAY"},
		},
		Schedule: map[string][]domain.TimetableGridSlot{
			"TUESDAY": {{ID: "s1", PeriodID: "p1"}},
		},
	}
	rows := admin.TimetableGridRows(grid)
	if len(rows) != 3 || len(rows[0].Cells) != 6 {
		t.Fatalf("rows = %d, cells = %d, want 3 rows of 6", len(rows), len(rows[0].Cells))
	}
	for _, check := range []struct {
		name                 string
		cell                 admin.TimetableGridCell
		held, lesson, booked bool
	}{
		{"Monday, period 1", rows[0].Cells[0], true, true, false},
		{"Tuesday, period 1", rows[0].Cells[1], true, true, true},
		{"Monday, break", rows[1].Cells[0], true, false, false},
		{"Monday, Friday's assembly", rows[2].Cells[0], false, false, false},
		{"Friday, Friday's assembly", rows[2].Cells[4], true, false, false},
	} {
		if check.cell.Held != check.held || check.cell.Lesson != check.lesson || (check.cell.Slot != nil) != check.booked {
			t.Errorf("%s: %+v, want held %v lesson %v booked %v", check.name, check.cell, check.held, check.lesson, check.booked)
		}
	}
	if rows[0].Cells[1].Slot.ID != "s1" {
		t.Errorf("Tuesday's lesson = %+v", rows[0].Cells[1].Slot)
	}
	if admin.TimetableGridRows(nil) != nil {
		t.Error("no grid must give no rows")
	}
}

// The builder's URLs keep the grid; a whole-year grid says so with an empty term, and the "map a teacher
// first" link opens the mapping page on the class and section.
func TestTimetableBuilderURLsKeepTheGrid(t *testing.T) {
	t.Parallel()
	filter := domain.TimetableGridFilter{YearID: "yr", TermID: "tm", ClassID: "cls", SectionID: "sec"}
	if got, want := admin.TimetableBuilderURL(filter, "TUESDAY", "saved"),
		"/admin/timetable/builder?class_id=cls&day=TUESDAY&notice=saved&section_id=sec&term_id=tm&year_id=yr"; got != want {
		t.Errorf("url = %s, want %s", got, want)
	}
	filter.TermID = ""
	if got, want := admin.TimetableBuilderURL(filter, "", ""), "/admin/timetable/builder?class_id=cls&section_id=sec&term_id=&year_id=yr"; got != want {
		t.Errorf("whole-year url = %s, want %s", got, want)
	}
	if got, want := admin.TimetableMapTeacherURL("cls 1", ""), "/admin/timetable/mappings?class_id=cls+1&section_id="; got != want {
		t.Errorf("map url = %s, want %s", got, want)
	}
}
