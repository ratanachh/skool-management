package domain

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrAssignmentNotFound   = apperr.New("assignment not found")
	ErrSubmissionNotFound   = apperr.New("assignment submission not found")
	ErrGradingScaleNotFound = apperr.New("grading scale not found")
	ErrExamNotFound         = apperr.New("exam not found")
	ErrExamAlreadyPublished = apperr.New("exam already published")
	ErrExamPublished        = apperr.New("published exams cannot be modified")
	ErrExamNoSchedules      = apperr.New("cannot publish an exam with no schedules")
	ErrExamScheduleNotFound = apperr.New("exam schedule not found")
	// ErrExamScheduleHasMarks is returned when a schedule that already has marks is removed (409).
	ErrExamScheduleHasMarks = apperr.New("marks have been entered for this subject, so it cannot be removed")
	ErrExamResultNotFound   = apperr.New("exam result record not found")
	// ErrSubjectArchived refuses a new assignment, exam paper, mark or period record for a subject
	// academic-service has archived (400, the same text as academic-service). Existing rows stay readable.
	ErrSubjectArchived = apperr.New("subject is archived")
	// ErrSubjectUnknown refuses a new use of a subject academic-service does not return for the
	// caller's school (400). An unknown ID and another school's ID get this same answer, so it never
	// tells whether the ID exists elsewhere.
	ErrSubjectUnknown = apperr.New("subject not found for this school")
	// ErrSubjectRequired refuses a new assignment, exam paper, mark or period record whose subject_id
	// is empty or only whitespace (400). Nothing is written.
	ErrSubjectRequired = apperr.New("subject_id is required")
	// ErrSubjectUnavailable: academic-service could not say whether the subject is archived (fail closed, 503).
	ErrSubjectUnavailable = apperr.New("The subject cannot be checked right now. Try again in a moment.")
	// ErrExamOutsideTerm refuses an exam create or edit whose start_date or end_date falls outside the
	// dates of its term (400). Nothing is written.
	ErrExamOutsideTerm = apperr.New("exam dates must lie within the term")
	// ErrExamTermUnknown refuses an exam create or edit whose term_id academic-service does not return
	// for the caller's school (400). An unknown ID and another school's ID get this same answer.
	ErrExamTermUnknown = apperr.New("term not found for this school")
	// ErrInvalidExamDate refuses an exam with a term whose start_date or end_date is not a YYYY-MM-DD date (400).
	ErrInvalidExamDate = apperr.New("start_date and end_date must be dates in YYYY-MM-DD form")
	// ErrTermUnavailable: academic-service could not give the term's dates, so the exam dates cannot be
	// checked (fail closed, 503).
	ErrTermUnavailable = apperr.New("The term cannot be checked right now. Try again in a moment.")
	// ErrNoMarksForStudent: the pupil has no marks in the exam that the caller may read.
	ErrNoMarksForStudent      = apperr.New("no recorded marks found for student in this exam")
	ErrInvalidAssignmentTitle = apperr.New("assignment title is required")
	ErrInvalidExamName        = apperr.New("exam name is required")
	// ErrExamNameTooLong is returned for a name longer than ExamNameMaxLength characters
	// (exams.name is VARCHAR(150)).
	ErrExamNameTooLong = apperr.Newf("exam name must be at most %d characters", ExamNameMaxLength)
	ErrInvalidMarks    = apperr.New("marks must be greater than or equal to 0")
	// ErrMarksAboveMax is returned when a grade exceeds the assignment's max_marks (the grade
	// table: marks outside 0..max answer 400).
	ErrMarksAboveMax       = apperr.New("marks must not exceed the assignment's max marks")
	ErrDuplicateSubmission = apperr.New("student has already submitted this assignment")
	ErrEmptySubmission     = apperr.New("submission_text or submission_file_url is required")
	ErrDuplicateExamResult = apperr.New("marks for this student and exam paper already entered")
	// ErrSubmissionAlreadyGraded is returned when a student's submission has been GRADED: it can no
	// longer be resubmitted, so the teacher's grade is never shown next to work they did not grade.
	ErrSubmissionAlreadyGraded = apperr.New("this submission has already been graded and cannot be resubmitted")
	// ErrAssignmentClosed is returned when homework a student was allowed to hand in stops being
	// PUBLISHED, or stops being set for their class and section, before the write (409).
	ErrAssignmentClosed = apperr.New("this homework is closed")
	// ErrInvalidSubmissionLink is returned for a link that is not a plain https URL (400).
	ErrInvalidSubmissionLink = apperr.New("the link must start with https://")
	// ErrSubmissionChanged is returned when a grade carries an expected_submitted_at that no longer
	// matches the stored submitted_at: the student resubmitted while the teacher was grading (409).
	ErrSubmissionChanged = apperr.New("this submission changed while you were grading")
)

type AssignmentStatus string

const (
	AssignmentStatusDraft     AssignmentStatus = "DRAFT"
	AssignmentStatusPublished AssignmentStatus = "PUBLISHED"
	AssignmentStatusClosed    AssignmentStatus = "CLOSED"
)

type SubmissionStatus string

const (
	SubmissionStatusSubmitted SubmissionStatus = "SUBMITTED"
	SubmissionStatusGraded    SubmissionStatus = "GRADED"
	SubmissionStatusLate      SubmissionStatus = "LATE"
)

type ExamType string

const (
	ExamTypeMidTerm  ExamType = "MID_TERM"
	ExamTypeFinal    ExamType = "FINAL"
	ExamTypeQuiz     ExamType = "QUIZ"
	ExamTypeUnitTest ExamType = "UNIT_TEST"
)

type ExamStatus string

const (
	ExamStatusScheduled ExamStatus = "SCHEDULED"
	ExamStatusOngoing   ExamStatus = "ONGOING"
	ExamStatusCompleted ExamStatus = "COMPLETED"
	ExamStatusPublished ExamStatus = "PUBLISHED"
)

type ScaleType string

const (
	ScaleTypeLetter     ScaleType = "LETTER"     // A+, A, B, etc.
	ScaleTypeGPA        ScaleType = "GPA"        // 4.0, 3.5, etc.
	ScaleTypePercentage ScaleType = "PERCENTAGE" // 90-100%, etc.
)

// GradeRule defines an individual grade tier boundary within a grading scale
type GradeRule struct {
	MinScore    float64 `json:"min_score"`
	MaxScore    float64 `json:"max_score"`
	Grade       string  `json:"grade"`     // e.g. "A+", "A", "B", "F"
	GPAPoint    float64 `json:"gpa_point"` // e.g. 4.0, 3.7
	Description string  `json:"description,omitempty"`
}

// GradingScale defines a school's customizable grading scheme
type GradingScale struct {
	ID          string      `json:"id"`
	SchoolID    string      `json:"school_id"`
	Name        string      `json:"name"`
	ScaleType   ScaleType   `json:"scale_type"`
	Description string      `json:"description,omitempty"`
	Rules       []GradeRule `json:"rules"`
	IsDefault   bool        `json:"is_default"`
	CreatedAt   time.Time   `json:"created_at"`
	UpdatedAt   time.Time   `json:"updated_at"`
}

func (s *GradingScale) CalculateGrade(percentage float64) (string, float64) {
	for _, rule := range s.Rules {
		if percentage >= rule.MinScore && percentage <= rule.MaxScore {
			return rule.Grade, rule.GPAPoint
		}
	}
	if percentage < 0 {
		return "F", 0.0
	}
	return "F", 0.0
}

// Assignment represents a teacher-assigned coursework task
type Assignment struct {
	ID          string `json:"id"`
	SchoolID    string `json:"school_id"`
	ClassID     string `json:"class_id"`
	ClassName   string `json:"class_name,omitempty"`
	SectionID   string `json:"section_id,omitempty"`
	SectionName string `json:"section_name,omitempty"`
	SubjectID   string `json:"subject_id"`
	// SubjectName and SubjectNameKm are filled at read time from academic-service; empty when the
	// lookup fails, and SubjectNameKm is also empty when no Khmer name is entered.
	SubjectName     string           `json:"subject_name,omitempty"`
	SubjectNameKm   string           `json:"subject_name_km,omitempty"`
	TeacherID       string           `json:"teacher_id"`
	TeacherName     string           `json:"teacher_name,omitempty"`
	Title           string           `json:"title"`
	Description     string           `json:"description,omitempty"`
	DueDate         time.Time        `json:"due_date"`
	MaxMarks        float64          `json:"max_marks"`
	AttachmentURL   string           `json:"attachment_url,omitempty"`
	Status          AssignmentStatus `json:"status"`
	SubmissionCount int              `json:"submission_count,omitempty"`
	// SubmittedCount, LateCount and GradedCount count the assignment's submissions by status,
	// only within the assignment's own school.
	SubmittedCount int       `json:"submitted_count"`
	LateCount      int       `json:"late_count"`
	GradedCount    int       `json:"graded_count"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func (a *Assignment) Validate() error {
	if strings.TrimSpace(a.SchoolID) == "" {
		return apperr.New("school_id is required")
	}
	if strings.TrimSpace(a.Title) == "" {
		return ErrInvalidAssignmentTitle
	}
	if strings.TrimSpace(a.ClassID) == "" || strings.TrimSpace(a.SubjectID) == "" || strings.TrimSpace(a.TeacherID) == "" {
		return apperr.New("class_id, subject_id, and teacher_id are required")
	}
	if a.MaxMarks <= 0 {
		a.MaxMarks = 100.0
	}
	if a.Status == "" {
		a.Status = AssignmentStatusPublished
	}
	return nil
}

// IsPublished reports whether the assignment is visible on the Student & Parent Portal.
func (a *Assignment) IsPublished() bool {
	return a != nil && a.Status == AssignmentStatusPublished
}

// IsVisibleToStudent reports whether a student enrolled in classID/sectionID sees the assignment
// on the portal: it is PUBLISHED, set for that class, and either class-wide (no section) or set
// for the student's own section. It is the same rule the homework list query applies.
func (a *Assignment) IsVisibleToStudent(classID string, sectionID string) bool {
	if !a.IsPublished() || classID == "" || a.ClassID != classID {
		return false
	}
	return a.SectionID == "" || a.SectionID == sectionID
}

// PortalAssignment is the allow-listed view of an assignment on the Student & Parent Portal. It
// omits school, class, section and teacher identifiers, the description, attachment and the
// submission count, so new Assignment fields never reach a portal client. ID is kept because the
// portal opens one assignment through /student/homework/:assignmentId/submission.
type PortalAssignment struct {
	ID        string `json:"id"`
	SubjectID string `json:"subject_id"`
	// SubjectName is filled at read time from academic-service; empty when the lookup fails.
	SubjectName string `json:"subject_name,omitempty"`
	// SubjectNameKm is the Khmer name, filled the same way; "" when none is entered or the lookup fails.
	SubjectNameKm string           `json:"subject_name_km,omitempty"`
	Title         string           `json:"title"`
	DueDate       time.Time        `json:"due_date"`
	Status        AssignmentStatus `json:"status"`
}

// PortalHomeworkSubmission is the allow-listed view of the caller's own submission: its status,
// grade and feedback. It omits the submission and student identifiers, the grader and the content.
type PortalHomeworkSubmission struct {
	Status        SubmissionStatus `json:"status"`
	SubmittedAt   time.Time        `json:"submitted_at"`
	MarksObtained *float64         `json:"marks_obtained,omitempty"`
	MaxMarks      float64          `json:"max_marks,omitempty"`
	Feedback      string           `json:"feedback,omitempty"`
	GradedAt      *time.Time       `json:"graded_at,omitempty"`
}

// PortalHomeworkItem pairs a portal assignment with the caller's own submission, if any.
type PortalHomeworkItem struct {
	Assignment PortalAssignment          `json:"assignment"`
	Submission *PortalHomeworkSubmission `json:"submission,omitempty"`
}

// NewPortalHomeworkItem copies the portal-visible fields of an assignment and of the student's
// own submission (nil when the student has not submitted).
func NewPortalHomeworkItem(a *Assignment, sub *AssignmentSubmission) PortalHomeworkItem {
	item := PortalHomeworkItem{
		Assignment: PortalAssignment{
			ID:        a.ID,
			SubjectID: a.SubjectID,
			Title:     a.Title,
			DueDate:   a.DueDate,
			Status:    a.Status,
		},
	}
	if sub != nil {
		g := sub.GradeView()
		item.Submission = &PortalHomeworkSubmission{
			Status:        g.Status,
			SubmittedAt:   g.SubmittedAt,
			MarksObtained: g.MarksObtained,
			MaxMarks:      g.MaxMarks,
			Feedback:      g.Feedback,
			GradedAt:      g.GradedAt,
		}
	}
	return item
}

// AssignmentSubmission represents a student's submitted coursework
type AssignmentSubmission struct {
	ID                string           `json:"id"`
	SchoolID          string           `json:"school_id"`
	AssignmentID      string           `json:"assignment_id"`
	AssignmentTitle   string           `json:"assignment_title,omitempty"`
	StudentID         string           `json:"student_id"`
	StudentName       string           `json:"student_name,omitempty"`
	SubmittedAt       time.Time        `json:"submitted_at"`
	SubmissionFileURL string           `json:"submission_file_url,omitempty"`
	SubmissionText    string           `json:"submission_text,omitempty"`
	Status            SubmissionStatus `json:"status"`
	MarksObtained     *float64         `json:"marks_obtained,omitempty"`
	MaxMarks          float64          `json:"max_marks,omitempty"`
	Feedback          string           `json:"feedback,omitempty"`
	GradedBy          string           `json:"graded_by,omitempty"`
	GradedAt          *time.Time       `json:"graded_at,omitempty"`
	CreatedAt         time.Time        `json:"created_at"`
	UpdatedAt         time.Time        `json:"updated_at"`
}

// PortalSubmission is the allow-listed view of the caller's own submission for one assignment on
// the Student Portal. It omits the submission, school and student identifiers, the student name,
// the grader and the assignment title, so new AssignmentSubmission fields never reach a portal
// client. The submitted content is kept because it is the student's own work.
type PortalSubmission struct {
	AssignmentID      string           `json:"assignment_id"`
	Status            SubmissionStatus `json:"status"`
	SubmittedAt       time.Time        `json:"submitted_at"`
	SubmissionText    string           `json:"submission_text,omitempty"`
	SubmissionFileURL string           `json:"submission_file_url,omitempty"`
	MarksObtained     *float64         `json:"marks_obtained,omitempty"`
	MaxMarks          float64          `json:"max_marks,omitempty"`
	Feedback          string           `json:"feedback,omitempty"`
	GradedAt          *time.Time       `json:"graded_at,omitempty"`
}

// IsGraded reports whether the submission's current status is GRADED.
func (s *AssignmentSubmission) IsGraded() bool {
	return s != nil && s.Status == SubmissionStatusGraded
}

// GradeView returns a copy of the submission that carries marks_obtained, feedback, graded_at and
// graded_by only when the status is GRADED. A SUBMITTED or LATE submission never shows a
// mark, so a stale grade from earlier work can never reach a reader. Every staff and portal view
// of a submission goes through it.
func (s *AssignmentSubmission) GradeView() *AssignmentSubmission {
	if s == nil {
		return nil
	}
	v := *s
	if !v.IsGraded() {
		v.MarksObtained = nil
		v.Feedback = ""
		v.GradedAt = nil
		v.GradedBy = ""
	}
	return &v
}

// NewPortalSubmission copies the portal-visible fields of a submission. Marks, feedback and
// graded_at are present only when the submission is GRADED.
func NewPortalSubmission(sub *AssignmentSubmission) PortalSubmission {
	sub = sub.GradeView()
	return PortalSubmission{
		AssignmentID:      sub.AssignmentID,
		Status:            sub.Status,
		SubmittedAt:       sub.SubmittedAt,
		SubmissionText:    sub.SubmissionText,
		SubmissionFileURL: sub.SubmissionFileURL,
		MarksObtained:     sub.MarksObtained,
		MaxMarks:          sub.MaxMarks,
		Feedback:          sub.Feedback,
		GradedAt:          sub.GradedAt,
	}
}

// Exam represents a formal test evaluation term
type Exam struct {
	ID             string     `json:"id"`
	SchoolID       string     `json:"school_id"`
	AcademicYearID string     `json:"academic_year_id"`
	TermID         string     `json:"term_id,omitempty"`
	Name           string     `json:"name"`
	ExamType       ExamType   `json:"exam_type"`
	StartDate      string     `json:"start_date"` // YYYY-MM-DD
	EndDate        string     `json:"end_date"`   // YYYY-MM-DD
	GradingScaleID string     `json:"grading_scale_id,omitempty"`
	Status         ExamStatus `json:"status"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	// OutsideTerm is set on reads (GET /exams, /exams/:id) when a later edit of the exam's term left
	// start_date or end_date outside the term's dates. It is worked out at read time, never stored, and
	// left out when the term's dates could not be looked up.
	OutsideTerm bool `json:"outside_term,omitempty"`
}

// ExamNameMaxLength is the longest exam name the database stores (exams.name VARCHAR(150)).
const ExamNameMaxLength = 150

func (e *Exam) Validate() error {
	if strings.TrimSpace(e.SchoolID) == "" {
		return apperr.New("school_id is required")
	}
	if strings.TrimSpace(e.Name) == "" {
		return ErrInvalidExamName
	}
	if utf8.RuneCountInString(e.Name) > ExamNameMaxLength {
		return ErrExamNameTooLong
	}
	if strings.TrimSpace(e.AcademicYearID) == "" {
		return apperr.New("academic_year_id is required")
	}
	if e.ExamType == "" {
		e.ExamType = ExamTypeMidTerm
	}
	if e.Status == "" {
		e.Status = ExamStatusScheduled
	}
	return nil
}

// IsPublished reports whether the school has released the exam to students and guardians. Only a
// published exam, its results and its report cards may be shown on the portal.
func (e *Exam) IsPublished() bool {
	return e != nil && e.Status == ExamStatusPublished
}

// Publish-blocked reason codes shared by POST /exams/:id/publish, GET /exams/mine, and
// GET /exams/:id/marksheet so UI availability and publish enforcement always agree.
const (
	PublishBlockedNone               = ""
	PublishBlockedAlreadyPublished   = "already_published"
	PublishBlockedNoSchedules        = "no_schedules"
	PublishBlockedNotWholeClassOwner = "not_whole_class_owner"
)

// CanPublishExam reports whether caller scope may publish exam given all of its schedules, and
// returns the blocked reason code when false.
func CanPublishExam(exam *Exam, schedules []*ExamSchedule, scope Scope) (bool, string) {
	if exam.IsPublished() {
		return false, PublishBlockedAlreadyPublished
	}
	if len(schedules) == 0 {
		return false, PublishBlockedNoSchedules
	}
	if !scope.IsAdmin() {
		for _, sched := range schedules {
			if sched == nil || !scope.CanTeachWholeClass(sched.ClassID, sched.SubjectID) {
				return false, PublishBlockedNotWholeClassOwner
			}
		}
	}
	return true, PublishBlockedNone
}

// PortalExam is the allow-listed view of an exam returned on the Student & Parent Portal. It omits
// school_id, grading_scale_id and the timestamps, so new Exam fields never reach a portal client.
type PortalExam struct {
	ID             string     `json:"id"`
	AcademicYearID string     `json:"academic_year_id"`
	TermID         string     `json:"term_id"`
	Name           string     `json:"name"`
	ExamType       ExamType   `json:"exam_type"`
	StartDate      string     `json:"start_date"`
	EndDate        string     `json:"end_date"`
	Status         ExamStatus `json:"status"`
}

// NewPortalExam copies the portal-visible fields of an exam.
func NewPortalExam(e *Exam) PortalExam {
	return PortalExam{
		ID:             e.ID,
		AcademicYearID: e.AcademicYearID,
		TermID:         e.TermID,
		Name:           e.Name,
		ExamType:       e.ExamType,
		StartDate:      e.StartDate,
		EndDate:        e.EndDate,
		Status:         e.Status,
	}
}

// ExamSchedule represents an individual scheduled examination paper for a class and subject
type ExamSchedule struct {
	ID                  string    `json:"id"`
	SchoolID            string    `json:"school_id"`
	ExamID              string    `json:"exam_id"`
	ExamName            string    `json:"exam_name,omitempty"`
	ClassID             string    `json:"class_id"`
	ClassName           string    `json:"class_name,omitempty"`
	SubjectID           string    `json:"subject_id"`
	SubjectName         string    `json:"subject_name,omitempty"`
	ExamDate            string    `json:"exam_date"`  // YYYY-MM-DD
	StartTime           string    `json:"start_time"` // "09:00"
	EndTime             string    `json:"end_time"`   // "12:00"
	MaxMarks            float64   `json:"max_marks"`
	PassMarks           float64   `json:"pass_marks"`
	WeightagePercentage float64   `json:"weightage_percentage"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// ExamResult represents recorded marks for a single student on an exam paper
type ExamResult struct {
	ID             string    `json:"id"`
	SchoolID       string    `json:"school_id"`
	ExamID         string    `json:"exam_id"`
	ExamScheduleID string    `json:"exam_schedule_id"`
	StudentID      string    `json:"student_id"`
	StudentName    string    `json:"student_name,omitempty"`
	RollNumber     string    `json:"roll_number,omitempty"`
	SubjectID      string    `json:"subject_id,omitempty"`
	SubjectName    string    `json:"subject_name,omitempty"`
	SubjectNameKm  string    `json:"subject_name_km,omitempty"`
	MarksObtained  float64   `json:"marks_obtained"`
	MaxMarks       float64   `json:"max_marks"`
	Percentage     float64   `json:"percentage"`
	Grade          string    `json:"grade"`
	GPAPoint       float64   `json:"gpa_point"`
	IsPassed       bool      `json:"is_passed"`
	IsAbsent       bool      `json:"is_absent"`
	Remarks        string    `json:"remarks,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// SubjectScoreReport itemizes a student's performance in one subject for report cards
type SubjectScoreReport struct {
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

// StudentReportCard aggregates term-wide academic performance, rank, and attendance
type StudentReportCard struct {
	SchoolID             string               `json:"school_id"`
	ExamID               string               `json:"exam_id"`
	ExamName             string               `json:"exam_name"`
	AcademicYearID       string               `json:"academic_year_id"`
	StudentID            string               `json:"student_id"`
	StudentName          string               `json:"student_name"`
	RollNumber           string               `json:"roll_number,omitempty"`
	ClassID              string               `json:"class_id"`
	ClassName            string               `json:"class_name"`
	SectionID            string               `json:"section_id,omitempty"`
	SectionName          string               `json:"section_name,omitempty"`
	Subjects             []SubjectScoreReport `json:"subjects"`
	TotalMarksObtained   float64              `json:"total_marks_obtained"`
	TotalMaxMarks        float64              `json:"total_max_marks"`
	OverallPercentage    float64              `json:"overall_percentage"`
	OverallGPA           float64              `json:"overall_gpa"`
	OverallGrade         string               `json:"overall_grade"`
	ClassRank            int                  `json:"class_rank,omitempty"`
	TotalClassStudents   int                  `json:"total_class_students,omitempty"`
	AttendancePercentage float64              `json:"attendance_percentage,omitempty"`
	PrincipalRemarks     string               `json:"principal_remarks,omitempty"`
	GeneratedAt          time.Time            `json:"generated_at"`
}
