package domain

import "time"

// TeacherAssignment represents an assignment returned by GET /api/v1/assignments for a teacher.
type TeacherAssignment struct {
	ID              string    `json:"id"`
	SchoolID        string    `json:"school_id"`
	ClassID         string    `json:"class_id"`
	ClassName       string    `json:"class_name,omitempty"`
	SectionID       string    `json:"section_id,omitempty"`
	SectionName     string    `json:"section_name,omitempty"`
	SubjectID       string    `json:"subject_id"`
	SubjectName     string    `json:"subject_name,omitempty"`
	SubjectNameKm   string    `json:"subject_name_km,omitempty"`
	TeacherID       string    `json:"teacher_id"`
	Title           string    `json:"title"`
	Description     string    `json:"description,omitempty"`
	DueDate         time.Time `json:"due_date"`
	MaxMarks        float64   `json:"max_marks"`
	AttachmentURL   string    `json:"attachment_url,omitempty"`
	Status          string    `json:"status"`
	SubmissionCount int       `json:"submission_count"`
	SubmittedCount  int       `json:"submitted_count"`
	LateCount       int       `json:"late_count"`
	GradedCount     int       `json:"graded_count"`
}

// TeacherSubmission represents a student's submission returned by GET /api/v1/assignments/:id/submissions.
// Non-GRADED submissions omit marks_obtained and feedback.
type TeacherSubmission struct {
	ID                string     `json:"id"`
	SchoolID          string     `json:"school_id"`
	AssignmentID      string     `json:"assignment_id"`
	AssignmentTitle   string     `json:"assignment_title,omitempty"`
	StudentID         string     `json:"student_id"`
	StudentName       string     `json:"student_name,omitempty"`
	SubmittedAt       time.Time  `json:"submitted_at"`
	SubmissionFileURL string     `json:"submission_file_url,omitempty"`
	SubmissionText    string     `json:"submission_text,omitempty"`
	Status            string     `json:"status"`
	MarksObtained     *float64   `json:"marks_obtained,omitempty"`
	MaxMarks          float64    `json:"max_marks,omitempty"`
	Feedback          string     `json:"feedback,omitempty"`
	GradedBy          string     `json:"graded_by,omitempty"`
	GradedAt          *time.Time `json:"graded_at,omitempty"`
}

// GradeSubmissionRequest is the payload sent to PUT /api/v1/assignments/submissions/:submissionId/grade.
type GradeSubmissionRequest struct {
	MarksObtained       float64    `json:"marks_obtained"`
	Feedback            string     `json:"feedback,omitempty"`
	ExpectedSubmittedAt *time.Time `json:"expected_submitted_at,omitempty"`
}
