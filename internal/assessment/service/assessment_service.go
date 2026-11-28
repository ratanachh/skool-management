package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/pkg/apperr"
)

// DTOs for Assignments
type CreateAssignmentDTO struct {
	ClassID       string    `json:"class_id"`
	SectionID     string    `json:"section_id,omitempty"`
	SubjectID     string    `json:"subject_id"`
	TeacherID     string    `json:"teacher_id"`
	Title         string    `json:"title"`
	Description   string    `json:"description,omitempty"`
	DueDate       time.Time `json:"due_date"`
	MaxMarks      float64   `json:"max_marks"`
	AttachmentURL string    `json:"attachment_url,omitempty"`
}

type UpdateAssignmentDTO struct {
	Title         string                  `json:"title,omitempty"`
	Description   string                  `json:"description,omitempty"`
	DueDate       time.Time               `json:"due_date"`
	MaxMarks      float64                 `json:"max_marks,omitempty"`
	AttachmentURL string                  `json:"attachment_url,omitempty"`
	Status        domain.AssignmentStatus `json:"status,omitempty"`
}

type SubmitAssignmentDTO struct {
	StudentID         string `json:"student_id"`
	SubmissionFileURL string `json:"submission_file_url,omitempty"`
	SubmissionText    string `json:"submission_text,omitempty"`
}

type GradeSubmissionDTO struct {
	MarksObtained float64 `json:"marks_obtained"`
	Feedback      string  `json:"feedback,omitempty"`
	GradedBy      string  `json:"graded_by"`
	// ExpectedSubmittedAt is the submitted_at the grader saw. When given and the stored
	// submitted_at differs (the student resubmitted meanwhile), grading answers 409
	// ErrSubmissionChanged and nothing is written. Omit it to grade unconditionally.
	ExpectedSubmittedAt *time.Time `json:"expected_submitted_at,omitempty"`
}

// DTOs for Grading Scales
type CreateGradingScaleDTO struct {
	Name        string             `json:"name"`
	ScaleType   domain.ScaleType   `json:"scale_type"`
	Description string             `json:"description,omitempty"`
	Rules       []domain.GradeRule `json:"rules"`
	IsDefault   bool               `json:"is_default"`
}

// DTOs for Exams & Schedules
type CreateExamDTO struct {
	AcademicYearID string          `json:"academic_year_id"`
	TermID         string          `json:"term_id,omitempty"`
	Name           string          `json:"name"`
	ExamType       domain.ExamType `json:"exam_type"`
	StartDate      string          `json:"start_date"` // YYYY-MM-DD
	EndDate        string          `json:"end_date"`   // YYYY-MM-DD
	GradingScaleID string          `json:"grading_scale_id,omitempty"`
}

type CreateExamScheduleDTO struct {
	ClassID             string  `json:"class_id"`
	SubjectID           string  `json:"subject_id"`
	ExamDate            string  `json:"exam_date"`  // YYYY-MM-DD
	StartTime           string  `json:"start_time"` // "09:00"
	EndTime             string  `json:"end_time"`   // "12:00"
	MaxMarks            float64 `json:"max_marks"`
	PassMarks           float64 `json:"pass_marks"`
	WeightagePercentage float64 `json:"weightage_percentage"`
}

// DTOs for Marksheet & Results
type StudentMarkEntryDTO struct {
	StudentID     string  `json:"student_id"`
	MarksObtained float64 `json:"marks_obtained"`
	IsAbsent      bool    `json:"is_absent,omitempty"`
	Remarks       string  `json:"remarks,omitempty"`
}

type BatchMarksheetEntryDTO struct {
	ExamScheduleID string                `json:"exam_schedule_id"`
	Entries        []StudentMarkEntryDTO `json:"entries"`
}

type AssessmentService struct {
	repo           domain.AssessmentRepository
	attendanceRepo domain.AttendanceRepository
	txs            AssessmentTxRunner
	outbox         OutboxAppender
}

func NewAssessmentService(
	repo domain.AssessmentRepository,
	attendanceRepo domain.AttendanceRepository,
	txs AssessmentTxRunner,
	outboxStore OutboxAppender,
) *AssessmentService {
	return &AssessmentService{
		repo:           repo,
		attendanceRepo: attendanceRepo,
		txs:            txs,
		outbox:         outboxStore,
	}
}

// -------------------------------------------------------------
// 1. Homework Assignments
// -------------------------------------------------------------

func (s *AssessmentService) CreateAssignment(ctx context.Context, schoolID string, dto CreateAssignmentDTO) (*domain.Assignment, error) {
	asgn := &domain.Assignment{
		ID:            uuid.New().String(),
		SchoolID:      schoolID,
		ClassID:       dto.ClassID,
		SectionID:     dto.SectionID,
		SubjectID:     dto.SubjectID,
		TeacherID:     dto.TeacherID,
		Title:         dto.Title,
		Description:   dto.Description,
		DueDate:       dto.DueDate,
		MaxMarks:      dto.MaxMarks,
		AttachmentURL: dto.AttachmentURL,
		Status:        domain.AssignmentStatusPublished,
		CreatedAt:     time.Now(),
		UpdatedAt:     time.Now(),
	}

	if err := asgn.Validate(); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AssessmentRepository, tx pgx.Tx) error {
		if err := txRepo.CreateAssignment(ctx, asgn); err != nil {
			return err
		}
		return publishAssessmentEvent(ctx, s.outbox, tx, domain.EventAssignmentCreated, schoolID, domain.AssignmentChangedPayload{
			AssignmentID: asgn.ID, SchoolID: schoolID, ClassID: asgn.ClassID, SubjectID: asgn.SubjectID, Title: asgn.Title,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetAssignment(ctx, schoolID, asgn.ID)
}

func (s *AssessmentService) GetAssignment(ctx context.Context, schoolID string, id string) (*domain.Assignment, error) {
	return s.repo.GetAssignment(ctx, schoolID, id)
}

func (s *AssessmentService) ListAssignments(ctx context.Context, schoolID string, classID string, sectionID string, subjectID string, teacherID string) ([]*domain.Assignment, error) {
	return s.repo.ListAssignments(ctx, schoolID, classID, sectionID, subjectID, teacherID)
}

func (s *AssessmentService) UpdateAssignment(ctx context.Context, schoolID string, id string, dto UpdateAssignmentDTO) (*domain.Assignment, error) {
	existing, err := s.repo.GetAssignment(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}

	if dto.Title != "" {
		existing.Title = dto.Title
	}
	if dto.Description != "" {
		existing.Description = dto.Description
	}
	if !dto.DueDate.IsZero() {
		existing.DueDate = dto.DueDate
	}
	if dto.MaxMarks > 0 {
		existing.MaxMarks = dto.MaxMarks
	}
	if dto.AttachmentURL != "" {
		existing.AttachmentURL = dto.AttachmentURL
	}
	if dto.Status != "" {
		existing.Status = dto.Status
	}
	existing.UpdatedAt = time.Now()

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AssessmentRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateAssignment(ctx, existing); err != nil {
			return err
		}
		return publishAssessmentEvent(ctx, s.outbox, tx, domain.EventAssignmentUpdated, schoolID, domain.AssignmentChangedPayload{
			AssignmentID: existing.ID, SchoolID: schoolID, ClassID: existing.ClassID, SubjectID: existing.SubjectID, Title: existing.Title,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetAssignment(ctx, schoolID, id)
}

func (s *AssessmentService) DeleteAssignment(ctx context.Context, schoolID string, id string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AssessmentRepository, tx pgx.Tx) error {
		if err := txRepo.DeleteAssignment(ctx, schoolID, id); err != nil {
			return err
		}
		return publishAssessmentEvent(ctx, s.outbox, tx, domain.EventAssignmentDeleted, schoolID, domain.AssignmentChangedPayload{
			AssignmentID: id, SchoolID: schoolID,
		})
	})
}

// -------------------------------------------------------------
// 2. Submissions
// -------------------------------------------------------------

func (s *AssessmentService) SubmitAssignment(ctx context.Context, schoolID string, assignmentID string, dto SubmitAssignmentDTO) (*domain.AssignmentSubmission, error) {
	asgn, err := s.repo.GetAssignment(ctx, schoolID, assignmentID)
	if err != nil {
		return nil, err
	}
	sub, err := s.recordSubmission(ctx, schoolID, asgn, dto)
	if err != nil {
		return nil, err
	}
	return s.repo.GetSubmission(ctx, schoolID, sub.ID)
}

// recordSubmission writes dto as a submission to an assignment the caller has already loaded and
// authorized, together with its outbox event, in one transaction. It returns the submission it
// wrote; the repository upserts on (school_id, assignment_id, student_id), so on a resubmission
// the stored row keeps its original ID.
func (s *AssessmentService) recordSubmission(ctx context.Context, schoolID string, asgn *domain.Assignment, dto SubmitAssignmentDTO) (*domain.AssignmentSubmission, error) {
	assignmentID := asgn.ID
	now := time.Now()
	status := domain.SubmissionStatusSubmitted
	if now.After(asgn.DueDate) {
		status = domain.SubmissionStatusLate
	}

	sub := &domain.AssignmentSubmission{
		ID:                uuid.New().String(),
		SchoolID:          schoolID,
		AssignmentID:      assignmentID,
		StudentID:         dto.StudentID,
		SubmittedAt:       now,
		SubmissionFileURL: dto.SubmissionFileURL,
		SubmissionText:    dto.SubmissionText,
		Status:            status,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AssessmentRepository, tx pgx.Tx) error {
		if err := txRepo.SubmitAssignment(ctx, sub); err != nil {
			return err
		}
		return publishAssessmentEvent(ctx, s.outbox, tx, domain.EventSubmissionCreated, schoolID, domain.SubmissionCreatedPayload{
			SubmissionID: sub.ID, SchoolID: schoolID, AssignmentID: assignmentID, StudentID: sub.StudentID,
		})
	})
	if err != nil {
		return nil, err
	}
	return sub, nil
}

func (s *AssessmentService) ListSubmissions(ctx context.Context, schoolID string, assignmentID string) ([]*domain.AssignmentSubmission, error) {
	return s.repo.ListSubmissions(ctx, schoolID, assignmentID)
}

// ListSubmissionsByStudent returns every submission made by a single student, used by the Student Portal
// to merge submission/grading status onto the student's assigned homework list.
func (s *AssessmentService) ListSubmissionsByStudent(ctx context.Context, schoolID string, studentID string) ([]*domain.AssignmentSubmission, error) {
	return s.repo.ListSubmissionsByStudent(ctx, schoolID, studentID)
}

// GetSubmissionByStudent returns a single student's submission for a given assignment, if any.
func (s *AssessmentService) GetSubmissionByStudent(ctx context.Context, schoolID string, assignmentID string, studentID string) (*domain.AssignmentSubmission, error) {
	return s.repo.GetSubmissionByStudent(ctx, schoolID, assignmentID, studentID)
}

func (s *AssessmentService) GradeSubmission(ctx context.Context, schoolID string, submissionID string, dto GradeSubmissionDTO) (*domain.AssignmentSubmission, error) {
	if dto.MarksObtained < 0 {
		return nil, domain.ErrInvalidMarks
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AssessmentRepository, tx pgx.Tx) error {
		if err := gradeSubmission(ctx, txRepo, schoolID, submissionID, dto); err != nil {
			return err
		}
		return publishAssessmentEvent(ctx, s.outbox, tx, domain.EventSubmissionGraded, schoolID, domain.SubmissionGradedPayload{
			SubmissionID: submissionID, SchoolID: schoolID, MarksObtained: dto.MarksObtained, GradedBy: dto.GradedBy,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetSubmission(ctx, schoolID, submissionID)
}

// gradeSubmission writes the grade, guarded by dto.ExpectedSubmittedAt when the grader sent one.
// It reads the submission first, school-scoped, so an unknown submission and another school's
// both answer domain.ErrSubmissionNotFound, and marks above the assignment's max_marks are
// refused with domain.ErrMarksAboveMax before anything is written.
func gradeSubmission(ctx context.Context, repo domain.AssessmentRepository, schoolID string, submissionID string, dto GradeSubmissionDTO) error {
	sub, err := repo.GetSubmission(ctx, schoolID, submissionID)
	if err != nil {
		return err
	}
	if dto.MarksObtained > sub.MaxMarks {
		return domain.ErrMarksAboveMax
	}
	if dto.ExpectedSubmittedAt != nil {
		return repo.GradeSubmissionIfUnchanged(ctx, schoolID, submissionID, dto.MarksObtained, dto.Feedback, dto.GradedBy, *dto.ExpectedSubmittedAt)
	}
	return repo.GradeSubmission(ctx, schoolID, submissionID, dto.MarksObtained, dto.Feedback, dto.GradedBy)
}

// -------------------------------------------------------------
// 3. Grading Scales
// -------------------------------------------------------------

func (s *AssessmentService) CreateGradingScale(ctx context.Context, schoolID string, dto CreateGradingScaleDTO) (*domain.GradingScale, error) {
	if dto.Name == "" {
		return nil, apperr.New("grading scale name is required")
	}
	if dto.ScaleType == "" {
		dto.ScaleType = domain.ScaleTypeLetter
	}

	scale := &domain.GradingScale{
		ID:          uuid.New().String(),
		SchoolID:    schoolID,
		Name:        dto.Name,
		ScaleType:   dto.ScaleType,
		Description: dto.Description,
		Rules:       dto.Rules,
		IsDefault:   dto.IsDefault,
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AssessmentRepository, tx pgx.Tx) error {
		if err := txRepo.CreateGradingScale(ctx, scale); err != nil {
			return err
		}
		return publishAssessmentEvent(ctx, s.outbox, tx, domain.EventGradingScaleCreated, schoolID, domain.GradingScaleCreatedPayload{
			GradingScaleID: scale.ID, SchoolID: schoolID, Name: scale.Name,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetGradingScale(ctx, schoolID, scale.ID)
}

func (s *AssessmentService) GetGradingScale(ctx context.Context, schoolID string, id string) (*domain.GradingScale, error) {
	return s.repo.GetGradingScale(ctx, schoolID, id)
}

func (s *AssessmentService) ListGradingScales(ctx context.Context, schoolID string) ([]*domain.GradingScale, error) {
	return s.repo.ListGradingScales(ctx, schoolID)
}

// -------------------------------------------------------------
// 4. Exams & Exam Schedules
// -------------------------------------------------------------

func (s *AssessmentService) CreateExam(ctx context.Context, schoolID string, dto CreateExamDTO) (*domain.Exam, error) {
	exam := &domain.Exam{
		ID:             uuid.New().String(),
		SchoolID:       schoolID,
		AcademicYearID: dto.AcademicYearID,
		TermID:         dto.TermID,
		Name:           dto.Name,
		ExamType:       dto.ExamType,
		StartDate:      dto.StartDate,
		EndDate:        dto.EndDate,
		GradingScaleID: dto.GradingScaleID,
		Status:         domain.ExamStatusScheduled,
		CreatedAt:      time.Now(),
		UpdatedAt:      time.Now(),
	}

	if err := exam.Validate(); err != nil {
		return nil, err
	}
	if err := s.requireSchoolGradingScale(ctx, schoolID, exam.GradingScaleID); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AssessmentRepository, tx pgx.Tx) error {
		if err := txRepo.CreateExam(ctx, exam); err != nil {
			return err
		}
		return publishAssessmentEvent(ctx, s.outbox, tx, domain.EventExamCreated, schoolID, domain.ExamChangedPayload{
			ExamID: exam.ID, SchoolID: schoolID, AcademicYearID: exam.AcademicYearID, Name: exam.Name,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetExam(ctx, schoolID, exam.ID)
}

func (s *AssessmentService) GetExam(ctx context.Context, schoolID string, id string) (*domain.Exam, error) {
	return s.repo.GetExam(ctx, schoolID, id)
}

func (s *AssessmentService) ListExams(ctx context.Context, schoolID string, academicYearID string, termID string) ([]*domain.Exam, error) {
	return s.repo.ListExams(ctx, schoolID, academicYearID, termID)
}

func (s *AssessmentService) UpdateExam(ctx context.Context, schoolID string, id string, dto CreateExamDTO) (*domain.Exam, error) {
	existing, err := s.repo.GetExam(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}
	if dto.Name != "" {
		existing.Name = dto.Name
	}
	if dto.ExamType != "" {
		existing.ExamType = dto.ExamType
	}
	if dto.StartDate != "" {
		existing.StartDate = dto.StartDate
	}
	if dto.EndDate != "" {
		existing.EndDate = dto.EndDate
	}
	if dto.AcademicYearID != "" && dto.AcademicYearID != existing.AcademicYearID {
		// A term belongs to its year: moving the exam to another year takes the term sent with it,
		// or none, never the old year's term.
		existing.AcademicYearID = dto.AcademicYearID
		existing.TermID = dto.TermID
	} else if dto.TermID != "" {
		existing.TermID = dto.TermID
	}
	if dto.GradingScaleID != "" {
		if err := s.requireSchoolGradingScale(ctx, schoolID, dto.GradingScaleID); err != nil {
			return nil, err
		}
		existing.GradingScaleID = dto.GradingScaleID
	}
	if err := existing.Validate(); err != nil {
		return nil, err
	}
	existing.UpdatedAt = time.Now()

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AssessmentRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateExam(ctx, existing); err != nil {
			return err
		}
		return publishAssessmentEvent(ctx, s.outbox, tx, domain.EventExamUpdated, schoolID, domain.ExamChangedPayload{
			ExamID: existing.ID, SchoolID: schoolID, AcademicYearID: existing.AcademicYearID, Name: existing.Name,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetExam(ctx, schoolID, id)
}

// requireSchoolGradingScale checks that a grading scale id sent in an exam body belongs to the
// school. Another school's scale and an unknown id both answer domain.ErrGradingScaleNotFound, so the
// answer does not tell them apart. An empty id means "no scale" and is accepted.
func (s *AssessmentService) requireSchoolGradingScale(ctx context.Context, schoolID string, scaleID string) error {
	if scaleID == "" {
		return nil
	}
	if _, err := s.repo.GetGradingScale(ctx, schoolID, scaleID); err != nil {
		if errors.Is(err, domain.ErrGradingScaleNotFound) {
			return domain.ErrGradingScaleNotFound
		}
		return fmt.Errorf("check grading scale: %w", err)
	}
	return nil
}

// CreateExamSchedule adds a (class, subject) paper to the school's exam. The exam is loaded scoped to
// the school first: another school's exam and an unknown id both answer domain.ErrExamNotFound and
// nothing is written.
func (s *AssessmentService) CreateExamSchedule(ctx context.Context, schoolID string, examID string, dto CreateExamScheduleDTO) (*domain.ExamSchedule, error) {
	if _, err := s.repo.GetExam(ctx, schoolID, examID); err != nil {
		return nil, err
	}
	if dto.MaxMarks <= 0 {
		dto.MaxMarks = 100.0
	}
	if dto.PassMarks <= 0 {
		dto.PassMarks = 40.0
	}
	if dto.WeightagePercentage <= 0 {
		dto.WeightagePercentage = 100.0
	}

	sched := &domain.ExamSchedule{
		ID:                  uuid.New().String(),
		SchoolID:            schoolID,
		ExamID:              examID,
		ClassID:             dto.ClassID,
		SubjectID:           dto.SubjectID,
		ExamDate:            dto.ExamDate,
		StartTime:           dto.StartTime,
		EndTime:             dto.EndTime,
		MaxMarks:            dto.MaxMarks,
		PassMarks:           dto.PassMarks,
		WeightagePercentage: dto.WeightagePercentage,
		CreatedAt:           time.Now(),
		UpdatedAt:           time.Now(),
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AssessmentRepository, tx pgx.Tx) error {
		if err := txRepo.CreateExamSchedule(ctx, sched); err != nil {
			return err
		}
		return publishAssessmentEvent(ctx, s.outbox, tx, domain.EventExamScheduleCreated, schoolID, domain.ExamScheduleCreatedPayload{
			ExamScheduleID: sched.ID, SchoolID: schoolID, ExamID: examID, ClassID: sched.ClassID, SubjectID: sched.SubjectID,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetExamSchedule(ctx, schoolID, sched.ID)
}

// DeleteExamSchedule removes one paper from the school's exam. Another school's exam or schedule and
// unknown ids answer not found. A schedule that already has marks is kept (domain.ErrExamScheduleHasMarks),
// because removing it would delete those marks with it.
func (s *AssessmentService) DeleteExamSchedule(ctx context.Context, schoolID string, examID string, scheduleID string) error {
	if _, err := s.repo.GetExam(ctx, schoolID, examID); err != nil {
		return err
	}
	sched, err := s.repo.GetExamSchedule(ctx, schoolID, scheduleID)
	if err != nil {
		return err
	}
	if sched.ExamID != examID {
		return domain.ErrExamScheduleNotFound
	}
	hasMarks, err := s.repo.ExamScheduleHasResults(ctx, schoolID, scheduleID)
	if err != nil {
		return fmt.Errorf("check exam schedule marks: %w", err)
	}
	if hasMarks {
		return domain.ErrExamScheduleHasMarks
	}
	if err := s.repo.DeleteExamSchedule(ctx, schoolID, examID, scheduleID); err != nil {
		return fmt.Errorf("delete exam schedule: %w", err)
	}
	return nil
}

func (s *AssessmentService) ListExamSchedules(ctx context.Context, schoolID string, examID string, classID string) ([]*domain.ExamSchedule, error) {
	return s.repo.ListExamSchedules(ctx, schoolID, examID, classID)
}

// -------------------------------------------------------------
// 5. Results & Marksheet Processing
// -------------------------------------------------------------

func (s *AssessmentService) RecordBatchMarksheet(ctx context.Context, schoolID string, examID string, dto BatchMarksheetEntryDTO) (int, error) {
	sched, err := s.repo.GetExamSchedule(ctx, schoolID, dto.ExamScheduleID)
	if err != nil {
		return 0, fmt.Errorf("invalid exam schedule: %w", err)
	}

	exam, err := s.repo.GetExam(ctx, schoolID, examID)
	if err != nil {
		return 0, fmt.Errorf("invalid exam: %w", err)
	}

	// Fetch Grading Scale
	scale, err := s.repo.GetGradingScale(ctx, schoolID, exam.GradingScaleID)
	if err != nil || scale == nil {
		scale, _ = s.repo.GetDefaultGradingScale(ctx, schoolID)
	}

	var results []*domain.ExamResult
	for _, entry := range dto.Entries {
		pct := 0.0
		grade := "F"
		gpa := 0.0
		isPassed := false

		if !entry.IsAbsent && sched.MaxMarks > 0 {
			pct = (entry.MarksObtained / sched.MaxMarks) * 100.0
			grade, gpa = scale.CalculateGrade(pct)
			isPassed = entry.MarksObtained >= sched.PassMarks
		} else if entry.IsAbsent {
			grade = "ABS"
			gpa = 0.0
			isPassed = false
		}

		res := &domain.ExamResult{
			ID:             uuid.New().String(),
			SchoolID:       schoolID,
			ExamID:         examID,
			ExamScheduleID: dto.ExamScheduleID,
			StudentID:      entry.StudentID,
			MarksObtained:  entry.MarksObtained,
			MaxMarks:       sched.MaxMarks,
			Percentage:     pct,
			Grade:          grade,
			GPAPoint:       gpa,
			IsPassed:       isPassed,
			IsAbsent:       entry.IsAbsent,
			Remarks:        entry.Remarks,
			CreatedAt:      time.Now(),
			UpdatedAt:      time.Now(),
		}
		results = append(results, res)
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AssessmentRepository, tx pgx.Tx) error {
		if err := txRepo.UpsertBatchExamResults(ctx, results); err != nil {
			return err
		}
		return publishAssessmentEvent(ctx, s.outbox, tx, domain.EventMarksheetRecorded, schoolID, domain.MarksheetRecordedPayload{
			SchoolID: schoolID, ExamID: examID, ExamScheduleID: dto.ExamScheduleID, ResultsCount: len(results),
		})
	})
	if err != nil {
		return 0, err
	}
	return len(results), nil
}

func (s *AssessmentService) ListExamResults(ctx context.Context, schoolID string, examID string, scheduleID string, studentID string) ([]*domain.ExamResult, error) {
	return s.repo.ListExamResults(ctx, schoolID, examID, scheduleID, studentID)
}

// -------------------------------------------------------------
// 6. Automated Report Cards
// -------------------------------------------------------------

func (s *AssessmentService) GenerateStudentReportCard(ctx context.Context, schoolID string, examID string, studentID string) (*domain.StudentReportCard, error) {
	exam, err := s.repo.GetExam(ctx, schoolID, examID)
	if err != nil {
		return nil, fmt.Errorf("exam not found: %w", err)
	}

	results, err := s.repo.GetStudentExamResults(ctx, schoolID, examID, studentID)
	if err != nil {
		return nil, fmt.Errorf("failed fetching student exam results: %w", err)
	}
	if len(results) == 0 {
		return nil, apperr.New("no recorded marks found for student in this exam")
	}

	// Fetch Grading Scale
	scale, err := s.repo.GetGradingScale(ctx, schoolID, exam.GradingScaleID)
	if err != nil || scale == nil {
		scale, _ = s.repo.GetDefaultGradingScale(ctx, schoolID)
	}

	var subjectReports []domain.SubjectScoreReport
	totalObtained := 0.0
	totalMax := 0.0
	totalGPA := 0.0

	for _, r := range results {
		subjectReports = append(subjectReports, domain.SubjectScoreReport{
			SubjectID:     r.SubjectID,
			MarksObtained: r.MarksObtained,
			MaxMarks:      r.MaxMarks,
			Percentage:    r.Percentage,
			Grade:         r.Grade,
			GPAPoint:      r.GPAPoint,
			IsPassed:      r.IsPassed,
			TeacherRemark: r.Remarks,
		})
		totalObtained += r.MarksObtained
		totalMax += r.MaxMarks
		totalGPA += r.GPAPoint
	}

	overallPct := 0.0
	overallGPA := 0.0
	if totalMax > 0 {
		overallPct = (totalObtained / totalMax) * 100.0
	}
	if len(results) > 0 {
		overallGPA = totalGPA / float64(len(results))
	}
	overallGrade, _ := scale.CalculateGrade(overallPct)

	// Fetch Attendance Percentage for this student
	attendancePct := 100.0
	if s.attendanceRepo != nil {
		stats, attErr := s.attendanceRepo.GetStudentAttendanceHistory(ctx, schoolID, studentID, exam.StartDate, exam.EndDate)
		if attErr == nil && len(stats) > 0 {
			presentCount := 0
			for _, st := range stats {
				if st.Status == domain.StatusPresent || st.Status == domain.StatusLate {
					presentCount++
				}
			}
			attendancePct = (float64(presentCount) / float64(len(stats))) * 100.0
		}
	}

	return &domain.StudentReportCard{
		SchoolID:             schoolID,
		ExamID:               examID,
		ExamName:             exam.Name,
		AcademicYearID:       exam.AcademicYearID,
		StudentID:            studentID,
		Subjects:             subjectReports,
		TotalMarksObtained:   totalObtained,
		TotalMaxMarks:        totalMax,
		OverallPercentage:    overallPct,
		OverallGPA:           overallGPA,
		OverallGrade:         overallGrade,
		AttendancePercentage: attendancePct,
		PrincipalRemarks:     "Demonstrates commendable academic effort and continuous improvement.",
		GeneratedAt:          time.Now(),
	}, nil
}

func (s *AssessmentService) GenerateClassReportCards(ctx context.Context, schoolID string, examID string, classID string) ([]*domain.StudentReportCard, error) {
	classResults, err := s.repo.GetClassExamResults(ctx, schoolID, examID, classID)
	if err != nil {
		return nil, fmt.Errorf("failed fetching class exam results: %w", err)
	}

	// Group results by student
	studentResultsMap := make(map[string][]*domain.ExamResult)
	for _, r := range classResults {
		studentResultsMap[r.StudentID] = append(studentResultsMap[r.StudentID], r)
	}

	exam, err := s.repo.GetExam(ctx, schoolID, examID)
	if err != nil {
		return nil, err
	}
	scale, _ := s.repo.GetDefaultGradingScale(ctx, schoolID)

	var reportCards []*domain.StudentReportCard
	for studentID, results := range studentResultsMap {
		var subjectReports []domain.SubjectScoreReport
		totalObtained := 0.0
		totalMax := 0.0
		totalGPA := 0.0

		for _, r := range results {
			subjectReports = append(subjectReports, domain.SubjectScoreReport{
				SubjectID:     r.SubjectID,
				MarksObtained: r.MarksObtained,
				MaxMarks:      r.MaxMarks,
				Percentage:    r.Percentage,
				Grade:         r.Grade,
				GPAPoint:      r.GPAPoint,
				IsPassed:      r.IsPassed,
				TeacherRemark: r.Remarks,
			})
			totalObtained += r.MarksObtained
			totalMax += r.MaxMarks
			totalGPA += r.GPAPoint
		}

		overallPct := 0.0
		overallGPA := 0.0
		if totalMax > 0 {
			overallPct = (totalObtained / totalMax) * 100.0
		}
		if len(results) > 0 {
			overallGPA = totalGPA / float64(len(results))
		}
		overallGrade, _ := scale.CalculateGrade(overallPct)

		reportCards = append(reportCards, &domain.StudentReportCard{
			SchoolID:           schoolID,
			ExamID:             examID,
			ExamName:           exam.Name,
			AcademicYearID:     exam.AcademicYearID,
			StudentID:          studentID,
			ClassID:            classID,
			Subjects:           subjectReports,
			TotalMarksObtained: totalObtained,
			TotalMaxMarks:      totalMax,
			OverallPercentage:  overallPct,
			OverallGPA:         overallGPA,
			OverallGrade:       overallGrade,
			TotalClassStudents: len(studentResultsMap),
			GeneratedAt:        time.Now(),
		})
	}

	// Calculate and assign class ranks by overall percentage
	sort.Slice(reportCards, func(i int, j int) bool {
		return reportCards[i].OverallPercentage > reportCards[j].OverallPercentage
	})
	for i, rc := range reportCards {
		rc.ClassRank = i + 1
	}

	return reportCards, nil
}
