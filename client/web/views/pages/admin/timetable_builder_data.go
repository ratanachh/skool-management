package admin

import (
	"net/url"
	"slices"
	"strings"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/components/ui"
)

// TimetableBuilderPath is the timetable builder page; its cell form, teacher field and writes live
// under it.
const TimetableBuilderPath = "/admin/timetable/builder"

// TimetableBuilderData is everything the timetable builder page shows: the year, term, class and
// section pickers, and the chosen class's week as rows of periods by days. Day is the one day the page
// shows on a narrow screen.
type TimetableBuilderData struct {
	Years     []domain.AcademicYear
	Terms     []domain.AcademicTerm
	Classes   []domain.GradeClass
	Sections  []domain.Section
	Filter    domain.TimetableGridFilter
	Day       string
	ClassName string
	Rows      []TimetableGridRow
	// TeacherNames are the active teachers' names by staff ID, for the lessons' cells.
	TeacherNames map[string]string
	LoadError    bool
	Toast        string
}

// TimetableGridRow is one period of the bell schedule with its cell on each day.
type TimetableGridRow struct {
	Period domain.TimetablePeriod
	Cells  []TimetableGridCell
}

// TimetableGridCell is one period of one day. Held is false when the period is on another day; Lesson
// is false for a break or an assembly, which take no lesson. Slot is the lesson booked there, if any.
type TimetableGridCell struct {
	Day    string
	Held   bool
	Lesson bool
	Slot   *domain.TimetableGridSlot
}

// TimetableCellData is the form of one cell: the lesson to book or change, with the pickers. Filter
// carries the grid's year, term, class and section; SectionID is the lesson's own section ("" for a
// whole-class lesson), which is the grid's for a new lesson.
type TimetableCellData struct {
	Filter      domain.TimetableGridFilter
	SectionID   string
	ClassName   string
	Day         string
	Period      domain.TimetablePeriod
	Slot        *domain.TimetableGridSlot
	Subjects    []domain.Subject
	SubjectID   string
	Teachers    []domain.StaffMember
	TeacherID   string
	Room        string
	SaveToken   string
	DeleteToken string
	// Error is a message shown instead of the form (a stale cell).
	Error string
}

// MappedTeachers are the teachers the timetable may offer for subjectID in a lesson of classID's
// section (sectionID "" for the whole class), owner decision Q8 (b): only teachers mapped to that
// class and subject. A section's lesson takes its section's mappings and the whole class's; a
// whole-class lesson only the whole class's. A mapping with no teacher, or whose teacher is not an
// active teacher, offers nobody, and a teacher mapped twice is offered once.
func MappedTeachers(mappings []domain.ClassSubjectMapping, classID string, sectionID string, subjectID string, teachers []domain.StaffMember) []domain.StaffMember {
	active := make(map[string]domain.StaffMember, len(teachers))
	for _, teacher := range teachers {
		active[teacher.ID] = teacher
	}
	offered := []domain.StaffMember{}
	for _, mapping := range mappings {
		if mapping.ClassID != classID || mapping.SubjectID != subjectID || mapping.TeacherID == nil {
			continue
		}
		mappingSection := ""
		if mapping.SectionID != nil {
			mappingSection = *mapping.SectionID
		}
		if mappingSection != "" && mappingSection != sectionID {
			continue
		}
		teacher, ok := active[strings.TrimSpace(*mapping.TeacherID)]
		if !ok || teacher.ID == "" || slices.ContainsFunc(offered, func(s domain.StaffMember) bool { return s.ID == teacher.ID }) {
			continue
		}
		offered = append(offered, teacher)
	}
	return offered
}

// TimetableGridRows lays the grid out as one row per period with a cell per day, Monday to Saturday.
func TimetableGridRows(grid *domain.TimetableGrid) []TimetableGridRow {
	if grid == nil {
		return nil
	}
	rows := make([]TimetableGridRow, 0, len(grid.Periods))
	for _, period := range grid.Periods {
		row := TimetableGridRow{Period: period}
		for _, day := range domain.TimetableGridDays {
			cell := TimetableGridCell{
				Day:    day,
				Held:   period.DayOfWeek == "" || period.DayOfWeek == domain.DayAll || strings.EqualFold(period.DayOfWeek, day),
				Lesson: period.Type == "" || period.Type == domain.PeriodTypeLesson,
			}
			for i := range grid.Schedule[day] {
				if grid.Schedule[day][i].PeriodID == period.ID {
					slot := grid.Schedule[day][i]
					cell.Slot = &slot
					break
				}
			}
			row.Cells = append(row.Cells, cell)
		}
		rows = append(rows, row)
	}
	return rows
}

// TimetableBuilderURL is the builder page of filter, showing day on a narrow screen, with notice.
func TimetableBuilderURL(filter domain.TimetableGridFilter, day string, notice string) string {
	query := filterQuery(filter)
	if day != "" {
		query.Set("day", day)
	}
	if notice != "" {
		query.Set("notice", notice)
	}
	return TimetableBuilderPath + "?" + query.Encode()
}

// timetableCellURL loads the form of one cell (and of its lesson, slotID, when it has one).
func timetableCellURL(filter domain.TimetableGridFilter, day string, periodID string, slotID string) string {
	query := filterQuery(filter)
	query.Set("day", day)
	query.Set("period_id", periodID)
	if slotID != "" {
		query.Set("slot_id", slotID)
	}
	return TimetableBuilderPath + "/cell?" + query.Encode()
}

// TimetableMapTeacherURL is the teacher mapping page on the class and section, where the admin maps a
// teacher when the subject has none (owner decision Q8 (b)).
func TimetableMapTeacherURL(classID string, sectionID string) string {
	return "/admin/timetable/mappings?" + url.Values{"class_id": {classID}, "section_id": {sectionID}}.Encode()
}

func filterQuery(filter domain.TimetableGridFilter) url.Values {
	query := url.Values{}
	for key, value := range map[string]string{"year_id": filter.YearID, "term_id": filter.TermID, "class_id": filter.ClassID, "section_id": filter.SectionID} {
		if value != "" {
			query.Set(key, value)
		}
	}
	// A whole-year grid says so, or the page would take the current term again.
	if filter.YearID != "" && filter.TermID == "" {
		query.Set("term_id", "")
	}
	return query
}

// timetableDayName is the day's name in lang.
func timetableDayName(lang string, day string) string {
	return i18n.T(lang, "admin.timetable.builder.day."+strings.ToLower(day))
}

// timetableSlotSubject is the lesson's subject in lang.
func timetableSlotSubject(lang string, slot *domain.TimetableGridSlot) string {
	return ui.SubjectNameIn(lang, slot.SubjectName, slot.SubjectNameKm)
}

// timetableTeacherName is the lesson's teacher, "No teacher" or "Unknown teacher" (one who left), never
// the raw ID.
func timetableTeacherName(lang string, teacherID string, names map[string]string) string {
	return MappingTeacherName(lang, &teacherID, names)
}

// timetableCellLabel names a cell for a screen reader: day, period and the lesson or "empty".
func timetableCellLabel(lang string, day string, period domain.TimetablePeriod, slot *domain.TimetableGridSlot) string {
	label := timetableDayName(lang, day) + ", " + period.Name + " " + period.StartTime + "–" + period.EndTime
	if slot == nil {
		return label + ": " + i18n.T(lang, "admin.timetable.builder.cell.empty")
	}
	return label + ": " + timetableSlotSubject(lang, slot)
}

// timetableCellClass hides every day but day on a narrow screen; from sm up all days show.
func timetableCellClass(day string, shown string) string {
	if day == shown {
		return ""
	}
	return "hidden sm:table-cell"
}

// timetableSectionsOf are the sections of classID, for the section picker.
func timetableSectionsOf(classID string, sections []domain.Section) []domain.Section {
	return mappingClassSections(classID, sections)
}

// timetableAccessNote is the confirmation that saving gives the teacher the class (ADR-004).
func timetableAccessNote(lang string, className string) string {
	return strings.ReplaceAll(i18n.T(lang, "admin.timetable.builder.accessNote"), "{class}", className)
}
