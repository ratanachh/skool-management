package domain

// AttendanceRosterStudent is one pupil of GET /api/v1/attendance/roster.
type AttendanceRosterStudent struct {
	StudentID   string `json:"student_id"`
	DisplayName string `json:"display_name"`
	RollNumber  string `json:"roll_number"`
	Status      string `json:"status"`
}

// AttendanceRoster is a section's register for one date, mode and period, with the caller's date
// window (GET /api/v1/attendance/roster).
type AttendanceRoster struct {
	ClassID      string                    `json:"class_id"`
	SectionID    string                    `json:"section_id"`
	Date         string                    `json:"date"`
	Mode         string                    `json:"mode"`
	PeriodID     string                    `json:"period_id"`
	AlreadySaved bool                      `json:"already_saved"`
	MinDate      string                    `json:"min_date"`
	MaxDate      string                    `json:"max_date"`
	Students     []AttendanceRosterStudent `json:"students"`
}

// AttendanceRosterQuery names the register to read. Date "" is the school's today.
type AttendanceRosterQuery struct {
	ClassID   string
	SectionID string
	Date      string
	Mode      string
	PeriodID  string
	SubjectID string
}

// AttendanceBatchRecord is one pupil's status in a save.
type AttendanceBatchRecord struct {
	StudentID string `json:"student_id"`
	Status    string `json:"status"`
}

// AttendanceBatchRequest is the body of POST /api/v1/attendance/batch. It has no taker field: the
// backend takes the recorder from the token.
type AttendanceBatchRequest struct {
	ClassID        string                  `json:"class_id"`
	SectionID      string                  `json:"section_id"`
	Date           string                  `json:"date"`
	AttendanceMode string                  `json:"attendance_mode"`
	PeriodID       string                  `json:"period_id,omitempty"`
	SubjectID      string                  `json:"subject_id,omitempty"`
	Records        []AttendanceBatchRecord `json:"records"`
}

// AttendanceBatchResult is the answer of POST /api/v1/attendance/batch.
type AttendanceBatchResult struct {
	TotalProcessed int `json:"total_processed"`
	PresentCount   int `json:"present_count"`
	AbsentCount    int `json:"absent_count"`
	LateCount      int `json:"late_count"`
}
