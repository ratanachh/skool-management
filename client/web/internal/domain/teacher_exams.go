package domain

// Exam marksheet and publish types, mirroring the assessment-service JSON of
// GET /api/v1/exams/mine, GET/POST /api/v1/exams/:id/marksheet, and POST /api/v1/exams/:id/publish.

// Publish-blocked reason codes shared with the assessment service so UI availability and
// server-side publish enforcement stay aligned.
const (
	PublishBlockedNone               = ""
	PublishBlockedAlreadyPublished   = "already_published"
	PublishBlockedNoSchedules        = "no_schedules"
	PublishBlockedNotWholeClassOwner = "not_whole_class_owner"
)

// TeacherExamSchedule is one exam paper visible to the caller on GET /exams/mine or /marksheet.
type TeacherExamSchedule struct {
	ID          string `json:"id"`
	ClassID     string `json:"class_id"`
	ClassName   string `json:"class_name,omitempty"`
	SubjectID   string `json:"subject_id"`
	SubjectName string `json:"subject_name,omitempty"`
	// SubjectNameKm is the Khmer name; "" when none is entered or academic is down.
	SubjectNameKm string   `json:"subject_name_km"`
	SubjectCode   string   `json:"subject_code,omitempty"`
	ExamDate      string   `json:"exam_date"`
	MaxMarks      float64  `json:"max_marks"`
	PassMarks     float64  `json:"pass_marks"`
	SectionIDs    []string `json:"section_ids,omitempty"`
}

// TeacherExamSummary is one exam entry returned by GET /exams/mine.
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

// MarksheetPupilRow is one pupil's row on GET /exams/:id/marksheet. MarksObtained is nil when no
// mark has been entered yet.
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

// ExamMarksheetView is returned by GET /exams/:id/marksheet for teachers and school admins.
type ExamMarksheetView struct {
	Exam                 *Exam                 `json:"exam"`
	Schedules            []TeacherExamSchedule `json:"schedules"`
	SelectedScheduleID   string                `json:"selected_schedule_id,omitempty"`
	Pupils               []MarksheetPupilRow   `json:"pupils"`
	EnteredCount         int                   `json:"entered_count"`
	TotalCount           int                   `json:"total_count"`
	CanPublish           bool                  `json:"can_publish"`
	PublishBlockedReason string                `json:"publish_blocked_reason"`
}

// StudentMarkEntryRequest is one pupil's score entry in POST /exams/:id/marksheet.
type StudentMarkEntryRequest struct {
	StudentID     string  `json:"student_id"`
	MarksObtained float64 `json:"marks_obtained"`
	IsAbsent      bool    `json:"is_absent,omitempty"`
	Remarks       string  `json:"remarks,omitempty"`
}

// BatchMarksheetRequest is the body of POST /exams/:id/marksheet.
type BatchMarksheetRequest struct {
	ExamScheduleID string                    `json:"exam_schedule_id"`
	Entries        []StudentMarkEntryRequest `json:"entries"`
}

// BatchMarksheetResponse is the response data of POST /exams/:id/marksheet.
type BatchMarksheetResponse struct {
	RecordedCount int    `json:"recorded_count"`
	Status        string `json:"status"`
}
