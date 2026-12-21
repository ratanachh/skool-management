package domain

// TeacherScopeSubject is one subject a teacher teaches in a class section.
type TeacherScopeSubject struct {
	SubjectID string `json:"subject_id"`
	Name      string `json:"name"`
	NameKm    string `json:"name_km"`
}

// TeacherScopeClass is one (class, section) entry returned by GET /academic/teachers/me/scope.
type TeacherScopeClass struct {
	ClassID       string                `json:"class_id"`
	ClassName     string                `json:"class_name"`
	SectionID     string                `json:"section_id"`
	SectionName   string                `json:"section_name"`
	IsHeadTeacher bool                  `json:"is_head_teacher"`
	CanTakeDaily  bool                  `json:"can_take_daily"`
	CanTakePeriod bool                  `json:"can_take_period"`
	Subjects      []TeacherScopeSubject `json:"subjects"`
}

// TeacherScopeView is the response of GET /academic/teachers/me/scope.
type TeacherScopeView struct {
	Classes []TeacherScopeClass `json:"classes"`
}

// TeacherScheduleSlot is a single scheduled period for today's teacher dashboard.
type TeacherScheduleSlot struct {
	SlotID        string `json:"slot_id"`
	DayOfWeek     string `json:"day_of_week"`
	PeriodID      string `json:"period_id"`
	PeriodName    string `json:"period_name"`
	PeriodNumber  int    `json:"period_number"`
	StartTime     string `json:"start_time"`
	EndTime       string `json:"end_time"`
	ClassID       string `json:"class_id"`
	ClassName     string `json:"class_name"`
	SectionID     string `json:"section_id,omitempty"`
	SectionName   string `json:"section_name,omitempty"`
	SubjectID     string `json:"subject_id"`
	SubjectCode   string `json:"subject_code,omitempty"`
	SubjectName   string `json:"subject_name,omitempty"`
	SubjectNameKm string `json:"subject_name_km"`
	RoomNumber    string `json:"room_number,omitempty"`
}

// TeacherDashboard is the response of GET /academic/teachers/me/dashboard.
// Lesson plans and study materials are intentionally excluded (backlog).
type TeacherDashboard struct {
	TeacherName          string                `json:"teacher_name"`
	Date                 string                `json:"date"`
	DayOfWeek            string                `json:"day_of_week"`
	TodayPeriods         []TeacherScheduleSlot `json:"today_periods"`
	CurrentPeriod        *TeacherScheduleSlot  `json:"current_period,omitempty"`
	NextPeriod           *TeacherScheduleSlot  `json:"next_period,omitempty"`
	TotalTodayClasses    int                   `json:"total_today_classes"`
	PendingUngradedCount int                   `json:"pending_ungraded_count"`
}

// TimetableSlot is one weekly slot returned by GET /academic/timetable/teachers/me.
type TimetableSlot struct {
	ID            string `json:"id"`
	ClassID       string `json:"class_id"`
	ClassName     string `json:"class_name,omitempty"`
	SectionID     string `json:"section_id,omitempty"`
	SectionName   string `json:"section_name,omitempty"`
	SubjectID     string `json:"subject_id"`
	SubjectCode   string `json:"subject_code,omitempty"`
	SubjectName   string `json:"subject_name,omitempty"`
	SubjectNameKm string `json:"subject_name_km"`
	PeriodID      string `json:"period_id"`
	PeriodName    string `json:"period_name,omitempty"`
	PeriodNumber  int    `json:"period_number,omitempty"`
	StartTime     string `json:"start_time,omitempty"`
	EndTime       string `json:"end_time,omitempty"`
	DayOfWeek     string `json:"day_of_week"`
	RoomNumber    string `json:"room_number,omitempty"`
}

// TeacherSchedule is the response of GET /academic/timetable/teachers/me.
type TeacherSchedule struct {
	TotalPeriods int             `json:"total_periods"`
	Slots        []TimetableSlot `json:"slots"`
}
