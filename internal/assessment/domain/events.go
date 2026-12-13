package domain

import "time"

// Event type names published by assessment-service. Framework-free, no eventbus/pgx imports,
// per the domain-purity rule.
const (
	EventAttendanceRecorded = "assessment.attendance.recorded.v1"

	EventAssignmentCreated = "assessment.assignment.created.v1"
	EventAssignmentUpdated = "assessment.assignment.updated.v1"
	EventAssignmentDeleted = "assessment.assignment.deleted.v1"

	EventSubmissionCreated = "assessment.submission.created.v1"
	EventSubmissionGraded  = "assessment.submission.graded.v1"

	EventGradingScaleCreated = "assessment.grading_scale.created.v1"

	EventExamCreated         = "assessment.exam.created.v1"
	EventExamUpdated         = "assessment.exam.updated.v1"
	EventExamPublished       = "assessment.exam.published.v1"
	EventExamScheduleCreated = "assessment.exam_schedule.created.v1"

	EventMarksheetRecorded = "assessment.marksheet.recorded.v1"
)

// AttendanceRecordedPayload backs EventAttendanceRecorded.
type AttendanceRecordedPayload struct {
	SchoolID         string         `json:"school_id"`
	ClassID          string         `json:"class_id"`
	SectionID        string         `json:"section_id"`
	Date             string         `json:"date"`
	AttendanceMode   AttendanceMode `json:"attendance_mode,omitempty"`
	PeriodID         string         `json:"period_id,omitempty"`
	TotalProcessed   int            `json:"total_processed"`
	AbsentCount      int            `json:"absent_count"`
	AbsentStudentIDs []string       `json:"absent_student_ids,omitempty"`
	LateStudentIDs   []string       `json:"late_student_ids,omitempty"`
	RecordedAt       time.Time      `json:"recorded_at,omitempty"`
}

// AssignmentChangedPayload backs EventAssignmentCreated/Updated/Deleted.
type AssignmentChangedPayload struct {
	AssignmentID string `json:"assignment_id"`
	SchoolID     string `json:"school_id"`
	ClassID      string `json:"class_id,omitempty"`
	SubjectID    string `json:"subject_id,omitempty"`
	Title        string `json:"title,omitempty"`
}

// SubmissionCreatedPayload backs EventSubmissionCreated.
type SubmissionCreatedPayload struct {
	SubmissionID string `json:"submission_id"`
	SchoolID     string `json:"school_id"`
	AssignmentID string `json:"assignment_id"`
	StudentID    string `json:"student_id"`
}

// SubmissionGradedPayload backs EventSubmissionGraded.
type SubmissionGradedPayload struct {
	SubmissionID  string  `json:"submission_id"`
	SchoolID      string  `json:"school_id"`
	MarksObtained float64 `json:"marks_obtained"`
	GradedBy      string  `json:"graded_by,omitempty"`
}

// GradingScaleCreatedPayload backs EventGradingScaleCreated.
type GradingScaleCreatedPayload struct {
	GradingScaleID string `json:"grading_scale_id"`
	SchoolID       string `json:"school_id"`
	Name           string `json:"name"`
}

// ExamChangedPayload backs EventExamCreated/Updated.
type ExamChangedPayload struct {
	ExamID         string `json:"exam_id"`
	SchoolID       string `json:"school_id"`
	AcademicYearID string `json:"academic_year_id,omitempty"`
	Name           string `json:"name,omitempty"`
}

// ExamPublishedSchedule identifies one scheduled class/subject paper of a published exam.
// Exam schedules are whole-class, so no section ID is included.
type ExamPublishedSchedule struct {
	ClassID   string `json:"class_id"`
	SubjectID string `json:"subject_id"`
}

// ExamPublishedPayload backs EventExamPublished.
type ExamPublishedPayload struct {
	SchoolID  string                  `json:"school_id"`
	ExamID    string                  `json:"exam_id"`
	Schedules []ExamPublishedSchedule `json:"schedules"`
}

// ExamScheduleCreatedPayload backs EventExamScheduleCreated.
type ExamScheduleCreatedPayload struct {
	ExamScheduleID string `json:"exam_schedule_id"`
	SchoolID       string `json:"school_id"`
	ExamID         string `json:"exam_id"`
	ClassID        string `json:"class_id,omitempty"`
	SubjectID      string `json:"subject_id,omitempty"`
}

// MarksheetRecordedPayload backs EventMarksheetRecorded.
type MarksheetRecordedPayload struct {
	SchoolID       string `json:"school_id"`
	ExamID         string `json:"exam_id"`
	ExamScheduleID string `json:"exam_schedule_id"`
	ResultsCount   int    `json:"results_count"`
}
