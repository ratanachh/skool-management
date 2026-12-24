package domain

// TimetablePeriod is one period of the school's bell schedule, as the academic service lists it
// (GET /api/v1/academic/timetable/periods). Times are clock times ("08:00").
type TimetablePeriod struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	PeriodNumber int    `json:"period_number"`
	StartTime    string `json:"start_time"`
	EndTime      string `json:"end_time"`
	Type         string `json:"type"`
	DayOfWeek    string `json:"day_of_week"`
}

// TimetablePeriodRequest is the body of a period create or edit: every field the page's form holds.
// No school or ID field: the school comes from the token and the ID from the path.
type TimetablePeriodRequest struct {
	Name         string `json:"name"`
	PeriodNumber int    `json:"period_number"`
	StartTime    string `json:"start_time"`
	EndTime      string `json:"end_time"`
	Type         string `json:"type"`
	DayOfWeek    string `json:"day_of_week"`
}

// Period types and days the academic service accepts. DayAll is a period held on every day.
const (
	PeriodTypeLesson   = "LESSON"
	PeriodTypeBreak    = "BREAK"
	PeriodTypeAssembly = "ASSEMBLY"
	DayAll             = "ALL"

	// TimetablePeriodNameMaxLength is the backend's longest period name.
	TimetablePeriodNameMaxLength = AcademicNameMaxLength
)

// PeriodTypes are the period types in the order a picker offers them.
var PeriodTypes = []string{PeriodTypeLesson, PeriodTypeBreak, PeriodTypeAssembly}

// PeriodDays are the days a period may be on, in the order a picker offers them: every day first.
var PeriodDays = []string{DayAll, "MONDAY", "TUESDAY", "WEDNESDAY", "THURSDAY", "FRIDAY", "SATURDAY", "SUNDAY"}
