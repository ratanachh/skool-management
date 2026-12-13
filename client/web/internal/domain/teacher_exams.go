package domain

// TeacherExamSchedule is one exam paper returned by GET /api/v1/exams/mine and GET /api/v1/exams/:id/marksheet.
type TeacherExamSchedule struct {
	ID          string   `json:"id"`
	ClassID     string   `json:"class_id"`
	ClassName   string   `json:"class_name,omitempty"`
	SubjectID   string   `json:"subject_id"`
	SubjectName string   `json:"subject_name,omitempty"`
	SubjectCode string   `json:"subject_code,omitempty"`
	ExamDate    string   `json:"exam_date"`
	MaxMarks    float64  `json:"max_marks"`
	PassMarks   float64  `json:"pass_marks"`
	SectionIDs  []string `json:"section_ids,omitempty"`
}

// TeacherExamSummary is one exam entry returned by GET /api/v1/exams/mine.
type TeacherExamSummary struct {
	ID                   string                `json:"id"`
	AcademicYearID       string                `json:"academic_year_id"`
	TermID               string                `json:"term_id,omitempty"`
	Name                 string                `json:"name"`
	ExamType             string                `json:"exam_type"`
	StartDate            string                `json:"start_date"`
	EndDate              string                `json:"end_date"`
	Status               string                `json:"status"`
	CanPublish           bool                  `json:"can_publish"`
	PublishBlockedReason string                `json:"publish_blocked_reason"`
	Schedules            []TeacherExamSchedule `json:"schedules"`
}

// MarksheetPupilRow is one pupil row returned by GET /api/v1/exams/:id/marksheet.
type MarksheetPupilRow struct {
	StudentID       string   `json:"student_id"`
	AdmissionNumber string   `json:"admission_number,omitempty"`
	StudentName     string   `json:"student_name"`
	SectionID       string   `json:"section_id"`
	SectionName     string   `json:"section_name,omitempty"`
	MarksObtained   *float64 `json:"marks_obtained"`
	IsAbsent        bool     `json:"is_absent"`
	Grade           string   `json:"grade,omitempty"`
	Remarks         string   `json:"remarks,omitempty"`
}

// ExamMarksheetView is returned by GET /api/v1/exams/:id/marksheet.
type ExamMarksheetView struct {
	Exam                 Exam                  `json:"exam"`
	Schedules            []TeacherExamSchedule `json:"schedules"`
	SelectedScheduleID   string                `json:"selected_schedule_id,omitempty"`
	Pupils               []MarksheetPupilRow   `json:"pupils"`
	EnteredCount         int                   `json:"entered_count"`
	TotalCount           int                   `json:"total_count"`
	CanPublish           bool                  `json:"can_publish"`
	PublishBlockedReason string                `json:"publish_blocked_reason"`
}

// MarksheetEntryRequest is one student's mark entry sent to POST /api/v1/exams/:id/marksheet.
type MarksheetEntryRequest struct {
	StudentID     string  `json:"student_id"`
	MarksObtained float64 `json:"marks_obtained"`
	IsAbsent      bool    `json:"is_absent"`
	Remarks       string  `json:"remarks,omitempty"`
}

// SaveMarksheetRequest is the payload sent to POST /api/v1/exams/:id/marksheet.
type SaveMarksheetRequest struct {
	ExamScheduleID string                  `json:"exam_schedule_id"`
	Entries        []MarksheetEntryRequest `json:"entries"`
}
