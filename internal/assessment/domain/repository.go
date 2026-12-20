package domain

import (
	"context"
	"time"
)

// AttendanceRepository defines database persistence operations for attendance records
type AttendanceRepository interface {
	UpsertBatchAttendance(ctx context.Context, records []*AttendanceRecord) error
	GetAttendanceRecord(ctx context.Context, schoolID string, id string) (*AttendanceRecord, error)
	ListAttendanceRecords(ctx context.Context, schoolID string, classID string, sectionID string, date string, periodID string) ([]*AttendanceRecord, error)
	// ListRegisterStatuses returns the saved status of each of studentIDs for one register: the same
	// key as the upsert (school, student, date, mode, period). Students with no record are absent from
	// the map.
	ListRegisterStatuses(ctx context.Context, schoolID string, date string, mode AttendanceMode, periodID string, studentIDs []string) (map[string]AttendanceStatus, error)
	GetStudentAttendanceHistory(ctx context.Context, schoolID string, studentID string, startDate string, endDate string) ([]*AttendanceRecord, error)
	GetSectionAttendanceSummary(ctx context.Context, schoolID string, classID string, sectionID string, date string) (*AttendanceSummary, error)
	ListSectionAttendanceSummaries(ctx context.Context, schoolID string, date string) ([]*AttendanceSummary, error)
	GetLowAttendanceStudents(ctx context.Context, schoolID string, classID string, sectionID string, threshold float64) ([]*LowAttendanceAlert, error)
	// GetLowAttendanceStudentsInScope is GetLowAttendanceStudents counting only the records a teacher
	// with grants may read (Scope.CanReadAttendance) in the sections they may see (Scope.CanSeeSection).
	GetLowAttendanceStudentsInScope(ctx context.Context, schoolID string, classID string, sectionID string, threshold float64, grants []ScopeGrant) ([]*LowAttendanceAlert, error)
	DeleteAttendanceRecord(ctx context.Context, schoolID string, id string) error
}

// AssessmentRepository defines comprehensive persistence for assignments, exams, grading scales, and marksheets
type AssessmentRepository interface {
	// 1. Homework Assignments
	CreateAssignment(ctx context.Context, asgn *Assignment) error
	GetAssignment(ctx context.Context, schoolID string, id string) (*Assignment, error)
	ListAssignments(ctx context.Context, schoolID string, classID string, sectionID string, subjectID string, teacherID string) ([]*Assignment, error)
	// ListPublishedAssignmentsForStudent returns the school's PUBLISHED assignments for classID
	// that are class-wide (no section) or set for sectionID, optionally narrowed to subjectID,
	// earliest due date first.
	ListPublishedAssignmentsForStudent(ctx context.Context, schoolID string, classID string, sectionID string, subjectID string) ([]*Assignment, error)
	UpdateAssignment(ctx context.Context, asgn *Assignment) error
	DeleteAssignment(ctx context.Context, schoolID string, id string) error

	// 2. Submissions
	SubmitAssignment(ctx context.Context, sub *AssignmentSubmission) error
	// LockOpenAssignment locks the assignment row against changes until the transaction ends and
	// returns its due date. It returns ErrAssignmentClosed unless the assignment belongs to the
	// school, is PUBLISHED and is set for the class and section. Call it inside RunInTx.
	LockOpenAssignment(ctx context.Context, schoolID string, id string, classID string, sectionID string) (time.Time, error)
	GetSubmission(ctx context.Context, schoolID string, id string) (*AssignmentSubmission, error)
	ListSubmissions(ctx context.Context, schoolID string, assignmentID string) ([]*AssignmentSubmission, error)
	ListSubmissionsByStudent(ctx context.Context, schoolID string, studentID string) ([]*AssignmentSubmission, error)
	GetSubmissionByStudent(ctx context.Context, schoolID string, assignmentID string, studentID string) (*AssignmentSubmission, error)
	GradeSubmission(ctx context.Context, schoolID string, id string, marks float64, feedback string, gradedBy string) error
	// GradeSubmissionIfUnchanged grades only while the stored submitted_at equals
	// expectedSubmittedAt, in the same statement; ErrSubmissionChanged when it differs.
	GradeSubmissionIfUnchanged(ctx context.Context, schoolID string, id string, marks float64, feedback string, gradedBy string, expectedSubmittedAt time.Time) error

	// 3. Grading Scales
	CreateGradingScale(ctx context.Context, scale *GradingScale) error
	GetGradingScale(ctx context.Context, schoolID string, id string) (*GradingScale, error)
	GetDefaultGradingScale(ctx context.Context, schoolID string) (*GradingScale, error)
	ListGradingScales(ctx context.Context, schoolID string) ([]*GradingScale, error)

	// 4. Exams & Schedules
	CreateExam(ctx context.Context, exam *Exam) error
	GetExam(ctx context.Context, schoolID string, id string) (*Exam, error)
	ListExams(ctx context.Context, schoolID string, academicYearID string, termID string) ([]*Exam, error)
	ListExamsFiltered(ctx context.Context, schoolID string, academicYearID string, status string) ([]*Exam, error)
	UpdateExam(ctx context.Context, exam *Exam) error
	// PublishExam transitions the school's exam to PUBLISHED when not already published.
	// Returns false when the exam is already PUBLISHED (or missing).
	PublishExam(ctx context.Context, schoolID string, id string) (bool, error)
	CreateExamSchedule(ctx context.Context, sched *ExamSchedule) error
	GetExamSchedule(ctx context.Context, schoolID string, id string) (*ExamSchedule, error)
	ListExamSchedules(ctx context.Context, schoolID string, examID string, classID string) ([]*ExamSchedule, error)
	ListExamSchedulesByExamIDs(ctx context.Context, schoolID string, examIDs []string) ([]*ExamSchedule, error)
	// DeleteExamSchedule removes the school's schedule of examID; ErrExamScheduleNotFound when no row
	// matched, ErrExamScheduleHasMarks when marks are stored for it. The marks check and the removal
	// are atomic, so a mark saved at the same moment is never removed with the schedule.
	DeleteExamSchedule(ctx context.Context, schoolID string, examID string, id string) error
	// ListPublishedExamsForClass returns the school's PUBLISHED exams that have at least one
	// schedule for classID, newest start date first.
	ListPublishedExamsForClass(ctx context.Context, schoolID string, classID string) ([]*Exam, error)
	// IsExamScheduledForClass reports whether the school's exam has at least one schedule for classID.
	IsExamScheduledForClass(ctx context.Context, schoolID string, examID string, classID string) (bool, error)

	// 5. Results & Marksheets
	UpsertBatchExamResults(ctx context.Context, results []*ExamResult) error
	ListExamResults(ctx context.Context, schoolID string, examID string, examScheduleID string, studentID string) ([]*ExamResult, error)
	GetStudentExamResults(ctx context.Context, schoolID string, examID string, studentID string) ([]*ExamResult, error)
	GetClassExamResults(ctx context.Context, schoolID string, examID string, classID string) ([]*ExamResult, error)
}
