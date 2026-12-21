package admin

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/components/ui"
)

// Exam setup page data (ui-spec S-AD-EXAMS).

// ExamYearOption is an academic year with its terms, for the year and term selects.
type ExamYearOption struct {
	ID        string
	Name      string
	IsCurrent bool
	Terms     []ExamTermOption
}

// ExamTermOption is one term of an academic year.
type ExamTermOption struct {
	ID   string
	Name string
}

// ExamFormValues are the fields of the new and edit exam forms. There is no status field.
type ExamFormValues struct {
	Name      string
	Type      string
	YearID    string
	TermID    string
	StartDate string
	EndDate   string
}

// ExamListRow is one exam of the list with the names its IDs resolve to.
type ExamListRow struct {
	Exam          domain.Exam
	YearName      string
	TermName      string
	ScheduleCount int
	CountKnown    bool
}

// ExamsListData is the exam list page.
type ExamsListData struct {
	Rows       []ExamListRow
	Years      []ExamYearOption
	FilterYear string
	FilterTerm string
	LoadError  bool
	NewForm    ExamFormValues
	NewToken   string
}

// Filtered reports whether the list is narrowed by a filter, which changes its empty message.
func (d ExamsListData) Filtered() bool { return d.FilterYear != "" || d.FilterTerm != "" }

// ExamScheduleForm keeps the add-subject form's values across a failed add.
type ExamScheduleForm struct {
	ClassID   string
	SubjectID string
	ExamDate  string
	MaxMarks  string
}

// ExamDetailData is the exam detail page: details, grading scale, subjects and results cards.
type ExamDetailData struct {
	Exam     domain.Exam
	YearName string
	TermName string
	Years    []ExamYearOption
	EditForm ExamFormValues
	// EditToken is empty when the exam can't be edited (not SCHEDULED).
	EditToken string

	Scales      []domain.GradingScale
	ScalesError bool
	ScaleToken  string
	ScaleError  string
	ScaleToast  string

	Schedules      []domain.ExamSchedule
	SchedulesError bool
	Classes        []domain.GradeClass
	Subjects       []domain.Subject
	ListsError     bool
	ScheduleForm   ExamScheduleForm
	ScheduleError  string
	DuplicateError bool
	ScheduleToast  string
	ScheduleToken  string
	RemoveToken    string

	Toast string
}

// ReadOnly reports whether setup is closed: a published exam can't change.
func (d ExamDetailData) ReadOnly() bool { return d.Exam.IsPublished() }

// CanEdit reports whether the exam's details can be edited: SCHEDULED only (ui-spec S-AD-EXAMS).
func (d ExamDetailData) CanEdit() bool {
	return d.Exam.Status == domain.ExamStatusScheduled && d.EditToken != ""
}

// examTypeKeys maps the backend exam types to the shared formal Khmer and English labels.
var examTypeKeys = map[string]string{
	"MID_TERM":  "exam.type.midterm",
	"FINAL":     "exam.type.final",
	"QUIZ":      "exam.type.quiz",
	"UNIT_TEST": "exam.type.unitTest",
}

// ExamTypeLabel is the localized label of an exam type, or the raw value for an unknown type.
func ExamTypeLabel(lang string, examType string) string {
	if key, ok := examTypeKeys[examType]; ok {
		return i18n.T(lang, key)
	}
	return examType
}

// ExamStatusLabel maps a status to its key; an unknown status shows its raw value.
func ExamStatusLabel(lang string, status string) string {
	key := "admin.exams.status." + strings.ToLower(status)
	if text := i18n.T(lang, key); text != key {
		return text
	}
	return status
}

// ExamStatusVariant is SCHEDULED info, PUBLISHED success, anything else neutral.
func ExamStatusVariant(status string) string {
	switch status {
	case domain.ExamStatusScheduled:
		return "info"
	case domain.ExamStatusPublished:
		return "success"
	default:
		return "neutral"
	}
}

// ExamDate shows a YYYY-MM-DD date as "28 Nov 2026" / "28 វិច្ឆិកា 2026" (ui-spec I2-1.7).
func ExamDate(lang string, ymd string) string {
	// The backend may send a bare date or an RFC 3339 timestamp; the first ten characters are the date.
	if len(ymd) < 10 {
		return ymd
	}
	t, err := time.Parse("2006-01-02", ymd[:10])
	if err != nil {
		return ymd
	}
	if lang == "km" {
		// The Khmer month names are the payroll month keys (one source for month names).
		return fmt.Sprintf("%d %s %d", t.Day(), i18n.T(lang, "payroll.runs.monthName."+strconv.Itoa(int(t.Month()))), t.Year())
	}
	return t.Format("2 Jan 2006")
}

// ExamDateRange shows an exam's start and end dates.
func ExamDateRange(lang string, start string, end string) string {
	switch {
	case start == "" && end == "":
		return "—"
	case end == "" || end == start:
		return ExamDate(lang, start)
	case start == "":
		return ExamDate(lang, end)
	}
	return ExamDate(lang, start) + " – " + ExamDate(lang, end)
}

// YearTerm is "2026-2027 · Term 1", or just the year when the exam has no term.
func YearTerm(yearName string, termName string) string {
	if yearName == "" {
		yearName = "—"
	}
	if termName == "" {
		return yearName
	}
	return yearName + " · " + termName
}

// ScaleSummary is a scale's name and grade range, e.g. "Standard A–F · A–F · 6 grades".
func ScaleSummary(lang string, scale domain.GradingScale) string {
	if len(scale.Rules) == 0 {
		return scale.Name
	}
	rules := append([]domain.GradeRule(nil), scale.Rules...)
	sort.SliceStable(rules, func(i int, j int) bool { return rules[i].MaxScore > rules[j].MaxScore })
	span := rules[0].Grade
	if last := rules[len(rules)-1].Grade; last != span {
		span += "–" + last
	}
	return scale.Name + " · " + fmt.Sprintf(i18n.T(lang, "admin.exams.scale.summary"), span, len(rules))
}

// FormatMarks shows max marks without a trailing ".00".
func FormatMarks(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// ScheduleClassName prefers the class list's name, then the backend's, then the ID.
func (d ExamDetailData) ScheduleClassName(schedule domain.ExamSchedule) string {
	for _, class := range d.Classes {
		if class.ID == schedule.ClassID && class.Name != "" {
			return class.Name
		}
	}
	if schedule.ClassName != "" {
		return schedule.ClassName
	}
	return schedule.ClassID
}

// ScheduleSubjectName prefers the subject list's name in lang (ui.SubjectNameIn), then the backend's
// name, then the ID.
func (d ExamDetailData) ScheduleSubjectName(lang string, schedule domain.ExamSchedule) string {
	for _, subject := range d.Subjects {
		if subject.ID == schedule.SubjectID && subject.Name != "" {
			return ui.SubjectNameIn(lang, subject.Name, subject.NameKm)
		}
	}
	if schedule.SubjectName != "" {
		return schedule.SubjectName
	}
	return schedule.SubjectID
}

// SelectedScaleSummary is the summary of the exam's chosen scale, or "" when none is chosen.
func (d ExamDetailData) SelectedScaleSummary(lang string) string {
	for _, scale := range d.Scales {
		if scale.ID == d.Exam.GradingScaleID {
			return ScaleSummary(lang, scale)
		}
	}
	return ""
}
