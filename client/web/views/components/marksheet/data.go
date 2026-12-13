package marksheet

import (
	"fmt"
	"strings"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
)

// MarksheetProps configures the shared exam marksheet component for teacher and admin portals.
type MarksheetProps struct {
	Lang          string
	BasePath      string
	BackURL       string
	BackLabel     string
	SaveAction    string
	PublishAction string
	SaveToken     string
	PublishToken  string
	Toast         string
	ErrorMsg      string
	View          domain.ExamMarksheetView
}

// IsPublished returns true when the exam is published and marks are read-only.
func (p MarksheetProps) IsPublished() bool {
	return strings.EqualFold(p.View.Exam.Status, "PUBLISHED")
}

// SelectedSchedule returns the currently selected schedule, if any.
func (p MarksheetProps) SelectedSchedule() (domain.TeacherExamSchedule, bool) {
	for _, s := range p.View.Schedules {
		if s.ID == p.View.SelectedScheduleID {
			return s, true
		}
	}
	if len(p.View.Schedules) > 0 {
		return p.View.Schedules[0], true
	}
	return domain.TeacherExamSchedule{}, false
}

// StatusVariant returns the ui.Badge variant for an exam status.
func StatusVariant(status string) string {
	switch strings.ToUpper(status) {
	case "PUBLISHED":
		return "emerald"
	case "ARCHIVED":
		return "amber"
	default:
		return "zinc"
	}
}

// StatusLabel returns the localized label for an exam status.
func StatusLabel(lang string, status string) string {
	switch strings.ToUpper(status) {
	case "PUBLISHED":
		return i18n.T(lang, "admin.exams.status.published")
	case "ARCHIVED":
		return i18n.T(lang, "admin.exams.status.archived")
	default:
		return i18n.T(lang, "admin.exams.status.draft")
	}
}

// PublishBlockedMessage returns the localized message for publish_blocked_reason.
func PublishBlockedMessage(lang string, reason string) string {
	switch reason {
	case "not_whole_class_owner":
		return i18n.T(lang, "teacher.exams.blocked.notWholeClassOwner")
	case "no_schedules":
		return i18n.T(lang, "teacher.exams.blocked.noSchedules")
	case "already_published":
		return i18n.T(lang, "teacher.exams.blocked.alreadyPublished")
	default:
		return ""
	}
}

// FormatMarks formats a float64 score cleanly without trailing ".00".
func FormatMarks(v float64) string {
	if v == float64(int64(v)) {
		return fmt.Sprintf("%d", int64(v))
	}
	return fmt.Sprintf("%.1f", v)
}

// PupilMarksValue returns the string value for a pupil's mark input.
func PupilMarksValue(p domain.MarksheetPupilRow) string {
	if p.MarksObtained == nil {
		return ""
	}
	return FormatMarks(*p.MarksObtained)
}

// ScheduleLabel returns a readable label for a schedule tab.
func ScheduleLabel(s domain.TeacherExamSchedule) string {
	subj := s.SubjectName
	if subj == "" {
		subj = s.SubjectCode
	}
	if subj == "" {
		subj = s.SubjectID
	}
	if s.ClassName != "" {
		return subj + " · " + s.ClassName
	}
	return subj
}
