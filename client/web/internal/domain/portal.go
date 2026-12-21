package domain

import "time"

// PortalStudent is the allow-listed student profile returned by the parent and student portal
// routes (api-contract 2.6). Sensitive fields (KYC documents, medical notes,
// address, guardian contacts, user ID, timestamps) are strictly excluded.
type PortalStudent struct {
	ID              string `json:"id"`
	AdmissionNumber string `json:"admission_number"`
	FirstName       string `json:"first_name"`
	LastName        string `json:"last_name"`
	Gender          string `json:"gender"`
	DateOfBirth     string `json:"date_of_birth"` // YYYY-MM-DD
	ClassName       string `json:"class_name"`
	SectionName     string `json:"section_name"`
	RollNumber      string `json:"roll_number"`
	PhotoURL        string `json:"photo_url"`
	Status          string `json:"status"`
}

// FullName returns the display name for the student.
func (s PortalStudent) FullName() string {
	if s.FirstName == "" {
		return s.LastName
	}
	if s.LastName == "" {
		return s.FirstName
	}
	return s.FirstName + " " + s.LastName
}

// PortalInvoiceLine is the allow-listed invoice line item for portal views (api-contract 2.7).
// Internal configuration fields like FeeStructureID are omitted.
type PortalInvoiceLine struct {
	FeeHeadType    string  `json:"fee_head_type"`
	Description    string  `json:"description"`
	Amount         float64 `json:"amount"`
	DiscountAmount float64 `json:"discount_amount"`
	NetAmount      float64 `json:"net_amount"`
}

// PortalInvoice is the allow-listed view of an invoice served to student and parent portals
// (api-contract 2.7). It carries monetary and period fields only: no guardian
// contacts, school IDs, internal notes or payment histories.
type PortalInvoice struct {
	ID            string              `json:"id"`
	PeriodLabel   string              `json:"period_label"`
	IssueDate     string              `json:"issue_date"` // YYYY-MM-DD
	DueDate       string              `json:"due_date"`   // YYYY-MM-DD
	LineItems     []PortalInvoiceLine `json:"line_items"`
	SubTotal      float64             `json:"sub_total"`
	DiscountTotal float64             `json:"discount_total"`
	LateFineTotal float64             `json:"late_fine_total"`
	TotalAmount   float64             `json:"total_amount"`
	AmountPaid    float64             `json:"amount_paid"`
	AmountDue     float64             `json:"amount_due"`
	Status        string              `json:"status"`
}

// PortalExam is the allow-listed view of a published exam (api-contract 2.2).
// school_id, grading_scale_id, and timestamps are omitted.
type PortalExam struct {
	ID             string `json:"id"`
	AcademicYearID string `json:"academic_year_id"`
	TermID         string `json:"term_id"`
	Name           string `json:"name"`
	ExamType       string `json:"exam_type"`
	StartDate      string `json:"start_date"` // YYYY-MM-DD
	EndDate        string `json:"end_date"`   // YYYY-MM-DD
	Status         string `json:"status"`
}

// AttendanceRange specifies the date range filter for attendance history.
type AttendanceRange struct {
	StartDate string `json:"start_date"` // YYYY-MM-DD
	EndDate   string `json:"end_date"`   // YYYY-MM-DD
}

// PortalAttendanceStats provides aggregated attendance counts and rates for a student.
type PortalAttendanceStats struct {
	StudentID            string  `json:"student_id"`
	StudentName          string  `json:"student_name,omitempty"`
	TotalDaysRecorded    int     `json:"total_days_recorded"`
	PresentDays          int     `json:"present_days"`
	AbsentDays           int     `json:"absent_days"`
	LateDays             int     `json:"late_days"`
	ExcusedDays          int     `json:"excused_days"`
	AttendancePercentage float64 `json:"attendance_percentage"`
	IsHighRisk           bool    `json:"is_high_risk"`
}

// PortalAttendanceRecord represents an individual day's attendance entry.
type PortalAttendanceRecord struct {
	ID           string `json:"id"`
	Date         string `json:"date"` // YYYY-MM-DD
	Status       string `json:"status"`
	ArrivalTime  string `json:"arrival_time,omitempty"`
	ExcuseReason string `json:"excuse_reason,omitempty"`
	Remarks      string `json:"remarks,omitempty"`
}

// PortalAttendanceView combines student attendance stats with day-by-day logs.
type PortalAttendanceView struct {
	Stats   *PortalAttendanceStats   `json:"stats"`
	Records []PortalAttendanceRecord `json:"records"`
}

// PortalAssignment represents a coursework task visible to a student.
type PortalAssignment struct {
	ID            string    `json:"id"`
	ClassID       string    `json:"class_id,omitempty"`
	ClassName     string    `json:"class_name,omitempty"`
	SectionID     string    `json:"section_id,omitempty"`
	SectionName   string    `json:"section_name,omitempty"`
	SubjectID     string    `json:"subject_id,omitempty"`
	SubjectName   string    `json:"subject_name,omitempty"`
	SubjectNameKm string    `json:"subject_name_km"`
	TeacherID     string    `json:"teacher_id,omitempty"`
	TeacherName   string    `json:"teacher_name,omitempty"`
	Title         string    `json:"title"`
	Description   string    `json:"description,omitempty"`
	DueDate       time.Time `json:"due_date"`
	MaxMarks      float64   `json:"max_marks"`
	AttachmentURL string    `json:"attachment_url,omitempty"`
	Status        string    `json:"status"`
}

// PortalSubmission represents a student's submission and grading feedback.
type PortalSubmission struct {
	ID                string     `json:"id"`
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

// PortalHomeworkItem combines an assignment with the student's submission status.
type PortalHomeworkItem struct {
	Assignment *PortalAssignment `json:"assignment"`
	Submission *PortalSubmission `json:"submission,omitempty"`
}

// SubmitHomeworkRequest is what a student hands in. Who they are comes from the token.
type SubmitHomeworkRequest struct {
	SubmissionText    string `json:"submission_text,omitempty"`
	SubmissionFileURL string `json:"submission_file_url,omitempty"`
}

// PortalExamResult represents marks achieved on an individual examination paper.
type PortalExamResult struct {
	ID             string  `json:"id"`
	ExamID         string  `json:"exam_id"`
	ExamScheduleID string  `json:"exam_schedule_id,omitempty"`
	StudentID      string  `json:"student_id"`
	StudentName    string  `json:"student_name,omitempty"`
	RollNumber     string  `json:"roll_number,omitempty"`
	SubjectID      string  `json:"subject_id,omitempty"`
	SubjectName    string  `json:"subject_name,omitempty"`
	SubjectNameKm  string  `json:"subject_name_km"`
	MarksObtained  float64 `json:"marks_obtained"`
	MaxMarks       float64 `json:"max_marks"`
	Percentage     float64 `json:"percentage"`
	Grade          string  `json:"grade"`
	GPAPoint       float64 `json:"gpa_point"`
	IsPassed       bool    `json:"is_passed"`
	IsAbsent       bool    `json:"is_absent"`
	Remarks        string  `json:"remarks,omitempty"`
}

// PortalSubjectScoreReport itemizes performance in a single subject on a report card.
type PortalSubjectScoreReport struct {
	SubjectID     string  `json:"subject_id"`
	SubjectCode   string  `json:"subject_code,omitempty"`
	SubjectName   string  `json:"subject_name"`
	SubjectNameKm string  `json:"subject_name_km"`
	MarksObtained float64 `json:"marks_obtained"`
	MaxMarks      float64 `json:"max_marks"`
	Percentage    float64 `json:"percentage"`
	Grade         string  `json:"grade"`
	GPAPoint      float64 `json:"gpa_point"`
	IsPassed      bool    `json:"is_passed"`
	TeacherRemark string  `json:"teacher_remark,omitempty"`
}

// PortalReportCard aggregates term-wide academic performance for a student.
type PortalReportCard struct {
	ExamID               string                     `json:"exam_id"`
	ExamName             string                     `json:"exam_name"`
	AcademicYearID       string                     `json:"academic_year_id"`
	StudentID            string                     `json:"student_id"`
	StudentName          string                     `json:"student_name"`
	RollNumber           string                     `json:"roll_number,omitempty"`
	ClassID              string                     `json:"class_id,omitempty"`
	ClassName            string                     `json:"class_name"`
	SectionID            string                     `json:"section_id,omitempty"`
	SectionName          string                     `json:"section_name,omitempty"`
	Subjects             []PortalSubjectScoreReport `json:"subjects"`
	TotalMarksObtained   float64                    `json:"total_marks_obtained"`
	TotalMaxMarks        float64                    `json:"total_max_marks"`
	OverallPercentage    float64                    `json:"overall_percentage"`
	OverallGPA           float64                    `json:"overall_gpa"`
	OverallGrade         string                     `json:"overall_grade"`
	ClassRank            int                        `json:"class_rank,omitempty"`
	TotalClassStudents   int                        `json:"total_class_students,omitempty"`
	AttendancePercentage float64                    `json:"attendance_percentage,omitempty"`
	PrincipalRemarks     string                     `json:"principal_remarks,omitempty"`
}
