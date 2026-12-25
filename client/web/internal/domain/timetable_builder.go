package domain

// TimetableGrid is one class's (or section's) week, as the academic service builds it
// (GET /api/v1/academic/timetable/grid): the school's periods, the days, and each day's lessons. A
// section's grid also holds the whole class's lessons.
type TimetableGrid struct {
	ClassID     string                         `json:"class_id"`
	ClassName   string                         `json:"class_name"`
	SectionID   string                         `json:"section_id"`
	SectionName string                         `json:"section_name"`
	Periods     []TimetablePeriod              `json:"periods"`
	Days        []string                       `json:"days"`
	Schedule    map[string][]TimetableGridSlot `json:"schedule"`
}

// TimetableGridSlot is one lesson of the grid: a subject taught by a teacher in a room, in one period
// of one day. SectionID is "" for a lesson of the whole class.
type TimetableGridSlot struct {
	ID             string `json:"id"`
	AcademicYearID string `json:"academic_year_id"`
	AcademicTermID string `json:"academic_term_id"`
	SectionID      string `json:"section_id"`
	SubjectID      string `json:"subject_id"`
	SubjectCode    string `json:"subject_code"`
	SubjectName    string `json:"subject_name"`
	SubjectNameKm  string `json:"subject_name_km"`
	TeacherID      string `json:"teacher_id"`
	PeriodID       string `json:"period_id"`
	DayOfWeek      string `json:"day_of_week"`
	RoomNumber     string `json:"room_number"`
}

// TimetableGridFilter picks the grid to show: a year, a term of it ("" for the whole year), a class
// and one of its sections ("" for the whole class).
type TimetableGridFilter struct {
	YearID    string
	TermID    string
	ClassID   string
	SectionID string
}

// TimetableSlotRequest is the body of a lesson booking (POST /api/v1/academic/timetable/slots).
// ReplacesSlotID names the lesson the booking replaces: the backend removes it and books this one in
// one step, so a refused booking keeps the old lesson.
type TimetableSlotRequest struct {
	AcademicYearID string `json:"academic_year_id"`
	AcademicTermID string `json:"academic_term_id,omitempty"`
	ClassID        string `json:"class_id"`
	SectionID      string `json:"section_id,omitempty"`
	SubjectID      string `json:"subject_id"`
	TeacherID      string `json:"teacher_id,omitempty"`
	PeriodID       string `json:"period_id"`
	DayOfWeek      string `json:"day_of_week"`
	RoomNumber     string `json:"room_number,omitempty"`
	ReplacesSlotID string `json:"replaces_slot_id,omitempty"`
}

// TimetableGridDays are the days the grid shows, Monday to Saturday, in order.
var TimetableGridDays = []string{"MONDAY", "TUESDAY", "WEDNESDAY", "THURSDAY", "FRIDAY", "SATURDAY"}
