package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/apperr"
	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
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

// SubmitHomeworkDTO is what a student may send when handing in their own work. Who they are, their
// school and the submission's status never come from the request.
type SubmitHomeworkDTO struct {
	// SubmissionFileURL is an https link to the work.
	SubmissionFileURL string `json:"submission_file_url,omitempty"`
	SubmissionText    string `json:"submission_text,omitempty"`
}

type GradeSubmissionDTO struct {
	MarksObtained float64 `json:"marks_obtained"`
	Feedback      string  `json:"feedback,omitempty"`
	// Ignored: the grader is set from the token's staff ID (ADR-004 §5); the field
	// stays one increment for old clients, then goes.
	GradedBy string `json:"graded_by,omitempty"`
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
	scope          *TeacherScopeResolver
	subjects       SubjectLookup
	terms          TermLookup
}

// TermLookup gives the dates of the school's terms by ID (academic-service, pkg/academicclient).
// Unknown and other schools' IDs are missing from the map.
type TermLookup interface {
	TermDates(ctx context.Context, schoolID string, ids []string) (map[string]academicclient.Term, error)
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

// UseTeacherScope sets the teacher-scope resolver. Without one, TEACHER requests fail closed.
func (s *AssessmentService) UseTeacherScope(scope *TeacherScopeResolver) *AssessmentService {
	s.scope = scope
	return s
}

// UseSubjectLookup sets the academic-service subject lookup: it names subjects in teacher exam lists
// and refuses an archived subject on a new assignment, exam paper or mark. Without one those creates
// fail closed (domain.ErrSubjectUnavailable).
func (s *AssessmentService) UseSubjectLookup(subjects SubjectLookup) *AssessmentService {
	s.subjects = subjects
	return s
}

// UseTermLookup sets the academic-service term lookup: an exam create or edit with a term must keep
// its dates within the term's, and exam reads flag an exam a later term edit left outside. Without one,
// a create or edit that needs the check fails closed (domain.ErrTermUnavailable) and reads carry no flag.
func (s *AssessmentService) UseTermLookup(terms TermLookup) *AssessmentService {
	s.terms = terms
	return s
}

// -------------------------------------------------------------
// 1. Homework Assignments
// -------------------------------------------------------------

// CreateAssignment creates homework. A TEACHER may create it only for a (class, section, subject)
// they teach (for the whole class when no section is given), and is recorded as its teacher.
func (s *AssessmentService) CreateAssignment(ctx context.Context, caller Caller, dto CreateAssignmentDTO) (*domain.Assignment, error) {
	schoolID := caller.SchoolID
	dto.SubjectID = strings.TrimSpace(dto.SubjectID)
	if dto.SubjectID == "" {
		return nil, domain.ErrSubjectRequired
	}
	scope, err := s.scope.resolve(ctx, caller)
	if err != nil {
		return nil, err
	}
	if !scope.IsAdmin() {
		if !canChangeAssignment(scope, dto.ClassID, dto.SectionID, dto.SubjectID) {
			return nil, domain.ErrOutOfScope
		}
		dto.TeacherID = scope.StaffID()
	}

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
	if err := requireActiveSubject(ctx, s.subjects, schoolID, asgn.SubjectID); err != nil {
		return nil, err
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AssessmentRepository, tx pgx.Tx) error {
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

// GetAssignment returns one assignment. A TEACHER gets ErrAssignmentNotFound (404) for one they do
// not teach, so an out-of-scope single-record read looks the same as a missing one.
func (s *AssessmentService) GetAssignment(ctx context.Context, caller Caller, id string) (*domain.Assignment, error) {
	scope, err := s.scope.resolve(ctx, caller)
	if err != nil {
		return nil, err
	}
	asgn, err := s.repo.GetAssignment(ctx, caller.SchoolID, id)
	if err != nil {
		return nil, err
	}
	if !canSeeAssignment(scope, asgn) {
		return nil, domain.ErrAssignmentNotFound
	}
	s.fillAssignmentSubjects(ctx, caller.SchoolID, []*domain.Assignment{asgn})
	return asgn, nil
}

// ListAssignments lists the school's assignments by the given filters. A TEACHER sees only the
// ones whose (class, section, subject) they teach; an empty scope is an empty list.
func (s *AssessmentService) ListAssignments(ctx context.Context, caller Caller, classID string, sectionID string, subjectID string, teacherID string) ([]*domain.Assignment, error) {
	scope, err := s.scope.resolve(ctx, caller)
	if err != nil {
		return nil, err
	}
	list, err := s.repo.ListAssignments(ctx, caller.SchoolID, classID, sectionID, subjectID, teacherID)
	if err != nil {
		return nil, err
	}
	visible := list
	if !scope.IsAdmin() {
		visible = make([]*domain.Assignment, 0, len(list))
		for _, asgn := range list {
			if canSeeAssignment(scope, asgn) {
				visible = append(visible, asgn)
			}
		}
	}
	s.fillAssignmentSubjects(ctx, caller.SchoolID, visible)
	return visible, nil
}

// fillAssignmentSubjects sets SubjectName and SubjectNameKm on the assignments with one academic
// lookup for their distinct subjects. A failed or missing lookup leaves the names empty and never
// fails the read.
func (s *AssessmentService) fillAssignmentSubjects(ctx context.Context, schoolID string, list []*domain.Assignment) {
	ids := make([]string, 0, len(list))
	seen := make(map[string]struct{}, len(list))
	for _, asgn := range list {
		if _, dup := seen[asgn.SubjectID]; asgn.SubjectID == "" || dup {
			continue
		}
		seen[asgn.SubjectID] = struct{}{}
		ids = append(ids, asgn.SubjectID)
	}
	if len(ids) == 0 {
		return
	}
	names := s.lookupSubjectNames(ctx, schoolID, ids)
	for _, asgn := range list {
		if subject, ok := names[asgn.SubjectID]; ok {
			asgn.SubjectName = subject.Name
			asgn.SubjectNameKm = subject.NameKm
		}
	}
}

// loadChangeableAssignment loads an assignment for a write: 404 when it is missing or of another
// school, 403 when a TEACHER may not change it.
func (s *AssessmentService) loadChangeableAssignment(ctx context.Context, caller Caller, id string) (*domain.Assignment, error) {
	scope, err := s.scope.resolve(ctx, caller)
	if err != nil {
		return nil, err
	}
	asgn, err := s.repo.GetAssignment(ctx, caller.SchoolID, id)
	if err != nil {
		return nil, err
	}
	if !canChangeAssignment(scope, asgn.ClassID, asgn.SectionID, asgn.SubjectID) {
		return nil, domain.ErrOutOfScope
	}
	return asgn, nil
}

// UpdateAssignment changes an assignment the caller may change (see loadChangeableAssignment).
func (s *AssessmentService) UpdateAssignment(ctx context.Context, caller Caller, id string, dto UpdateAssignmentDTO) (*domain.Assignment, error) {
	schoolID := caller.SchoolID
	existing, err := s.loadChangeableAssignment(ctx, caller, id)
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

// DeleteAssignment deletes an assignment the caller may change (see loadChangeableAssignment).
func (s *AssessmentService) DeleteAssignment(ctx context.Context, caller Caller, id string) error {
	schoolID := caller.SchoolID
	if _, err := s.loadChangeableAssignment(ctx, caller, id); err != nil {
		return err
	}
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

// SubmitAssignment records a submission on a pupil's behalf (staff path). A TEACHER may do so only
// for an assignment they teach and a pupil of a section they teach it in.
func (s *AssessmentService) SubmitAssignment(ctx context.Context, caller Caller, assignmentID string, dto SubmitAssignmentDTO) (*domain.AssignmentSubmission, error) {
	schoolID := caller.SchoolID
	scope, err := s.scope.resolve(ctx, caller)
	if err != nil {
		return nil, err
	}
	asgn, err := s.repo.GetAssignment(ctx, schoolID, assignmentID)
	if err != nil {
		return nil, err
	}
	if !scope.IsAdmin() {
		if !canSeeAssignment(scope, asgn) {
			return nil, domain.ErrOutOfScope
		}
		if err := s.checkPupilInScope(ctx, scope, schoolID, asgn, dto.StudentID); err != nil {
			return nil, err
		}
	}
	sub, err := s.recordSubmission(ctx, schoolID, asgn, dto, nil)
	if err != nil {
		return nil, err
	}
	return s.repo.GetSubmission(ctx, schoolID, sub.ID)
}

// studentEnrolment is the class and section a student is enrolled in.
type studentEnrolment struct {
	classID   string
	sectionID string
}

// statusAt is the status of work handed in at now: LATE once the due date has passed.
func statusAt(now time.Time, due time.Time) domain.SubmissionStatus {
	if now.After(due) {
		return domain.SubmissionStatusLate
	}
	return domain.SubmissionStatusSubmitted
}

// recordSubmission writes dto as a submission to an assignment the caller has already loaded and
// authorized, together with its outbox event, in one transaction. It returns the submission it
// wrote; the repository upserts on (school_id, assignment_id, student_id), so on a resubmission
// the stored row keeps its original ID. A non-nil enrolment is the student's own hand-in: the
// transaction first locks the assignment and re-checks that it is still open to that class and
// section, and takes the due date from the locked row.
func (s *AssessmentService) recordSubmission(ctx context.Context, schoolID string, asgn *domain.Assignment, dto SubmitAssignmentDTO, enrolment *studentEnrolment) (*domain.AssignmentSubmission, error) {
	assignmentID := asgn.ID
	now := time.Now()

	sub := &domain.AssignmentSubmission{
		ID:                uuid.New().String(),
		SchoolID:          schoolID,
		AssignmentID:      assignmentID,
		StudentID:         dto.StudentID,
		SubmittedAt:       now,
		SubmissionFileURL: dto.SubmissionFileURL,
		SubmissionText:    dto.SubmissionText,
		Status:            statusAt(now, asgn.DueDate),
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AssessmentRepository, tx pgx.Tx) error {
		if enrolment != nil {
			due, err := txRepo.LockOpenAssignment(ctx, schoolID, assignmentID, enrolment.classID, enrolment.sectionID)
			if err != nil {
				return err
			}
			sub.Status = statusAt(now, due)
		}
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

// ListSubmissions lists an assignment's submissions. A TEACHER gets ErrAssignmentNotFound (404)
// for an assignment they do not teach at all, and of a class-wide assignment sees only the
// submissions of pupils in the sections they teach its subject in.
func (s *AssessmentService) ListSubmissions(ctx context.Context, caller Caller, assignmentID string) ([]*domain.AssignmentSubmission, error) {
	schoolID := caller.SchoolID
	scope, err := s.scope.resolve(ctx, caller)
	if err != nil {
		return nil, err
	}
	if scope.IsAdmin() {
		return s.listSubmissionsForAdmin(ctx, schoolID, assignmentID)
	}
	asgn, err := s.repo.GetAssignment(ctx, schoolID, assignmentID)
	if err != nil {
		return nil, err
	}
	if !canSeeAssignment(scope, asgn) {
		return nil, domain.ErrAssignmentNotFound
	}
	students, err := s.scope.ClassStudents(ctx, schoolID, asgn.ClassID)
	if err != nil {
		return nil, err
	}
	subs, err := s.repo.ListSubmissions(ctx, schoolID, assignmentID)
	if err != nil {
		return nil, err
	}
	visible := make([]*domain.AssignmentSubmission, 0, len(subs))
	for _, sub := range subs {
		st, ok := students[sub.StudentID]
		if ok && pupilFitsAssignment(asgn, st.SectionID) && scope.CanTeach(asgn.ClassID, st.SectionID, asgn.SubjectID) {
			sub.StudentName = st.FullName()
			visible = append(visible, sub)
		}
	}
	return visible, nil
}

// listSubmissionsForAdmin lists every submission of the assignment and names each pupil from one
// member-service lookup of the assignment's class. The names are best effort: when the lookup
// fails the list is still returned, with the names left empty, and the failure is logged.
func (s *AssessmentService) listSubmissionsForAdmin(ctx context.Context, schoolID string, assignmentID string) ([]*domain.AssignmentSubmission, error) {
	subs, err := s.repo.ListSubmissions(ctx, schoolID, assignmentID)
	if err != nil || len(subs) == 0 {
		return subs, err
	}
	asgn, err := s.repo.GetAssignment(ctx, schoolID, assignmentID)
	if err != nil {
		logger.Warn("Submission list returned without student names: assignment lookup failed",
			zap.String("school_id", schoolID), zap.String("assignment_id", assignmentID), zap.Error(err))
		return subs, nil
	}
	students, err := s.scope.ClassStudents(ctx, schoolID, asgn.ClassID)
	if err != nil {
		logger.Warn("Submission list returned without student names: member-service lookup failed",
			zap.String("school_id", schoolID), zap.String("assignment_id", assignmentID), zap.Error(err))
		return subs, nil
	}
	for _, sub := range subs {
		if st, ok := students[sub.StudentID]; ok {
			sub.StudentName = st.FullName()
		}
	}
	return subs, nil
}

// pupilFitsAssignment reports whether a pupil of section belongs to the assignment's audience.
func pupilFitsAssignment(asgn *domain.Assignment, section string) bool {
	return asgn.SectionID == "" || asgn.SectionID == section
}

// checkPupilInScope checks that studentID is a pupil of the assignment's class (and section, if it
// has one), in a section where the teacher teaches the assignment's subject.
func (s *AssessmentService) checkPupilInScope(ctx context.Context, scope domain.Scope, schoolID string, asgn *domain.Assignment, studentID string) error {
	sections, err := s.scope.StudentSections(ctx, schoolID, asgn.ClassID)
	if err != nil {
		return err
	}
	section, ok := sections[studentID]
	if !ok || !pupilFitsAssignment(asgn, section) || !scope.CanTeach(asgn.ClassID, section, asgn.SubjectID) {
		return domain.ErrOutOfScope
	}
	return nil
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

// GradeSubmission grades a submission. A TEACHER may grade only a submission of an assignment they
// teach, by a pupil of a section they teach it in (else 403). The grader is the caller's staff ID
// from the token, never the body.
func (s *AssessmentService) GradeSubmission(ctx context.Context, caller Caller, submissionID string, dto GradeSubmissionDTO) (*domain.AssignmentSubmission, error) {
	schoolID := caller.SchoolID
	if dto.MarksObtained < 0 {
		return nil, domain.ErrInvalidMarks
	}

	scope, err := s.scope.resolve(ctx, caller)
	if err != nil {
		return nil, err
	}
	dto.GradedBy = scope.StaffID()
	if !scope.IsAdmin() {
		sub, err := s.repo.GetSubmission(ctx, schoolID, submissionID)
		if err != nil {
			return nil, err
		}
		asgn, err := s.repo.GetAssignment(ctx, schoolID, sub.AssignmentID)
		if err != nil {
			return nil, err
		}
		if !canSeeAssignment(scope, asgn) {
			return nil, domain.ErrOutOfScope
		}
		if err := s.checkPupilInScope(ctx, scope, schoolID, asgn, sub.StudentID); err != nil {
			return nil, err
		}
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AssessmentRepository, tx pgx.Tx) error {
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
	if err := s.requireExamInTerm(ctx, schoolID, exam); err != nil {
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

// GetExam returns the school's exam, flagged outside_term when a later term edit left it outside its
// term (left out when the term lookup fails).
func (s *AssessmentService) GetExam(ctx context.Context, schoolID string, id string) (*domain.Exam, error) {
	exam, err := s.repo.GetExam(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}
	s.flagOutsideTerm(ctx, schoolID, []*domain.Exam{exam})
	return exam, nil
}

// ListExams returns the school's exams, each flagged outside_term as GetExam does.
func (s *AssessmentService) ListExams(ctx context.Context, schoolID string, academicYearID string, termID string) ([]*domain.Exam, error) {
	exams, err := s.repo.ListExams(ctx, schoolID, academicYearID, termID)
	if err != nil {
		return nil, err
	}
	s.flagOutsideTerm(ctx, schoolID, exams)
	return exams, nil
}

func (s *AssessmentService) UpdateExam(ctx context.Context, schoolID string, id string, dto CreateExamDTO) (*domain.Exam, error) {
	existing, err := s.repo.GetExam(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}
	if existing.IsPublished() {
		return nil, domain.ErrExamPublished
	}
	stored := *existing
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
	// The term rule is judged only when the edit changes one of its inputs, so an exam that a later
	// term edit left outside (flagged outside_term) can still be renamed.
	if existing.TermID != stored.TermID || existing.StartDate != stored.StartDate || existing.EndDate != stored.EndDate {
		if err := s.requireExamInTerm(ctx, schoolID, existing); err != nil {
			return nil, err
		}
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
	return s.GetExam(ctx, schoolID, id)
}

// requireExamInTerm refuses an exam whose start_date or end_date falls outside its term's dates (both
// ends inclusive): domain.ErrExamOutsideTerm (400). An exam without a term is not judged. A term
// academic-service does not return for the school, unknown or of another school, is
// domain.ErrExamTermUnknown (400). It asks academic-service on every call (no cache); a missing lookup
// or a failed call is domain.ErrTermUnavailable (503), never an allow.
func (s *AssessmentService) requireExamInTerm(ctx context.Context, schoolID string, exam *domain.Exam) error {
	termID := strings.TrimSpace(exam.TermID)
	if termID == "" {
		return nil
	}
	start, end, ok := examDays(exam)
	if !ok {
		return domain.ErrInvalidExamDate
	}
	if s.terms == nil {
		return fmt.Errorf("%w: term lookup is not configured", domain.ErrTermUnavailable)
	}
	ctx, cancel := context.WithTimeout(ctx, ScopeLookupTimeout)
	defer cancel()
	found, err := s.terms.TermDates(ctx, schoolID, []string{termID})
	if err != nil {
		return fmt.Errorf("%w: %w", domain.ErrTermUnavailable, err)
	}
	term, ok := found[termID]
	if !ok {
		return domain.ErrExamTermUnknown
	}
	if !term.Contains(start) || !term.Contains(end) {
		return domain.ErrExamOutsideTerm
	}
	return nil
}

// flagOutsideTerm sets OutsideTerm on each exam whose start_date or end_date lies outside its term's
// dates. A read never fails for it: without a lookup, or when the lookup fails, no exam is flagged.
func (s *AssessmentService) flagOutsideTerm(ctx context.Context, schoolID string, exams []*domain.Exam) {
	if s.terms == nil {
		return
	}
	ids := make([]string, 0, len(exams))
	seen := make(map[string]bool, len(exams))
	for _, e := range exams {
		if id := strings.TrimSpace(e.TermID); id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, ScopeLookupTimeout)
	defer cancel()
	terms := make(map[string]academicclient.Term, len(ids))
	for from := 0; from < len(ids); from += academicclient.MaxIDsPerCall {
		batch := ids[from:min(from+academicclient.MaxIDsPerCall, len(ids))]
		found, err := s.terms.TermDates(ctx, schoolID, batch)
		if err != nil {
			logger.Warn("Exams returned without outside_term: term lookup failed",
				zap.String("school_id", schoolID), zap.Error(err))
			return
		}
		for id, term := range found {
			terms[id] = term
		}
	}
	for _, e := range exams {
		term, ok := terms[strings.TrimSpace(e.TermID)]
		if !ok {
			continue
		}
		if start, end, ok := examDays(e); ok && (!term.Contains(start) || !term.Contains(end)) {
			e.OutsideTerm = true
		}
	}
}

// examDays parses the exam's start_date and end_date (YYYY-MM-DD).
func examDays(exam *domain.Exam) (time.Time, time.Time, bool) {
	start, err := time.Parse(time.DateOnly, strings.TrimSpace(exam.StartDate))
	if err != nil {
		return time.Time{}, time.Time{}, false
	}
	end, err := time.Parse(time.DateOnly, strings.TrimSpace(exam.EndDate))
	if err != nil {
		return time.Time{}, time.Time{}, false
	}
	return start, end, true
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
	dto.SubjectID = strings.TrimSpace(dto.SubjectID)
	exam, err := s.repo.GetExam(ctx, schoolID, examID)
	if err != nil {
		return nil, err
	}
	if exam.IsPublished() {
		return nil, domain.ErrExamPublished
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
	if err := requireActiveSubject(ctx, s.subjects, schoolID, sched.SubjectID); err != nil {
		return nil, err
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AssessmentRepository, tx pgx.Tx) error {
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
// because removing it would delete those marks with it; the repository checks and removes atomically.
func (s *AssessmentService) DeleteExamSchedule(ctx context.Context, schoolID string, examID string, scheduleID string) error {
	exam, err := s.repo.GetExam(ctx, schoolID, examID)
	if err != nil {
		return err
	}
	if exam.IsPublished() {
		return domain.ErrExamPublished
	}
	sched, err := s.repo.GetExamSchedule(ctx, schoolID, scheduleID)
	if err != nil {
		return err
	}
	if sched.ExamID != examID {
		return domain.ErrExamScheduleNotFound
	}
	if err := s.repo.DeleteExamSchedule(ctx, schoolID, examID, scheduleID); err != nil {
		return fmt.Errorf("delete exam schedule: %w", err)
	}
	return nil
}

func (s *AssessmentService) ListExamSchedules(ctx context.Context, schoolID string, examID string, classID string) ([]*domain.ExamSchedule, error) {
	return s.repo.ListExamSchedules(ctx, schoolID, examID, classID)
}

// TeacherExamSchedule is one exam paper visible to a teacher on GET /exams/mine.
type TeacherExamSchedule struct {
	ID          string `json:"id"`
	ClassID     string `json:"class_id"`
	ClassName   string `json:"class_name,omitempty"`
	SubjectID   string `json:"subject_id"`
	SubjectName string `json:"subject_name,omitempty"`
	// SubjectNameKm is the subject's Khmer name; "" when none is entered or academic is down.
	SubjectNameKm string   `json:"subject_name_km,omitempty"`
	SubjectCode   string   `json:"subject_code,omitempty"`
	ExamDate      string   `json:"exam_date"`
	MaxMarks      float64  `json:"max_marks"`
	PassMarks     float64  `json:"pass_marks"`
	SectionIDs    []string `json:"section_ids,omitempty"`
}

// TeacherExamSummary is one exam entry returned by GET /exams/mine.
type TeacherExamSummary struct {
	ID                   string            `json:"id"`
	AcademicYearID       string            `json:"academic_year_id"`
	TermID               string            `json:"term_id,omitempty"`
	Name                 string            `json:"name"`
	ExamType             domain.ExamType   `json:"exam_type"`
	StartDate            string            `json:"start_date"`
	EndDate              string            `json:"end_date"`
	Status               domain.ExamStatus `json:"status"`
	CanPublish           bool              `json:"can_publish"`
	PublishBlockedReason string            `json:"publish_blocked_reason"`
	// OutsideTerm is true when a later term edit left the exam's dates outside its term; left out when
	// they are inside or the term lookup failed.
	OutsideTerm bool                  `json:"outside_term,omitempty"`
	Schedules   []TeacherExamSchedule `json:"schedules"`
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
	Exam                 *domain.Exam          `json:"exam"`
	Schedules            []TeacherExamSchedule `json:"schedules"`
	SelectedScheduleID   string                `json:"selected_schedule_id,omitempty"`
	Pupils               []MarksheetPupilRow   `json:"pupils"`
	EnteredCount         int                   `json:"entered_count"`
	TotalCount           int                   `json:"total_count"`
	CanPublish           bool                  `json:"can_publish"`
	PublishBlockedReason string                `json:"publish_blocked_reason"`
}

// PublishExam transitions an exam to PUBLISHED and records assessment.exam.published.v1 in the
// outbox in the same transaction. SCHOOL_ADMIN may publish any exam with schedules; a TEACHER may
// publish only when they teach every schedule's subject across the whole class (ADR-004 §7).
func (s *AssessmentService) PublishExam(ctx context.Context, caller Caller, examID string) (*domain.Exam, error) {
	scope, err := s.scope.resolve(ctx, caller)
	if err != nil {
		return nil, err
	}
	exam, err := s.repo.GetExam(ctx, caller.SchoolID, examID)
	if err != nil {
		return nil, err
	}
	schedules, err := s.repo.ListExamSchedules(ctx, caller.SchoolID, examID, "")
	if err != nil {
		return nil, fmt.Errorf("list exam schedules: %w", err)
	}
	if ok, reason := domain.CanPublishExam(exam, schedules, scope); !ok {
		switch reason {
		case domain.PublishBlockedAlreadyPublished:
			return nil, domain.ErrExamAlreadyPublished
		case domain.PublishBlockedNoSchedules:
			return nil, domain.ErrExamNoSchedules
		default:
			return nil, domain.ErrOutOfScope
		}
	}

	payloadSchedules := make([]domain.ExamPublishedSchedule, 0, len(schedules))
	for _, sched := range schedules {
		payloadSchedules = append(payloadSchedules, domain.ExamPublishedSchedule{
			ClassID:   sched.ClassID,
			SubjectID: sched.SubjectID,
		})
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AssessmentRepository, tx pgx.Tx) error {
		updated, err := txRepo.PublishExam(ctx, caller.SchoolID, examID)
		if err != nil {
			return err
		}
		if !updated {
			return domain.ErrExamAlreadyPublished
		}
		return publishAssessmentEvent(ctx, s.outbox, tx, domain.EventExamPublished, caller.SchoolID, domain.ExamPublishedPayload{
			SchoolID:  caller.SchoolID,
			ExamID:    examID,
			Schedules: payloadSchedules,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetExam(ctx, caller.SchoolID, examID)
}

// ListMyExams returns exams with at least one schedule in the caller's G1 scope, filtered by
// optional status and academic_year_id.
func (s *AssessmentService) ListMyExams(ctx context.Context, caller Caller, status string, academicYearID string) ([]TeacherExamSummary, error) {
	scope, err := s.scope.resolve(ctx, caller)
	if err != nil {
		return nil, err
	}
	exams, err := s.repo.ListExamsFiltered(ctx, caller.SchoolID, academicYearID, status)
	if err != nil {
		return nil, err
	}
	if len(exams) == 0 {
		return []TeacherExamSummary{}, nil
	}

	examIDs := make([]string, 0, len(exams))
	for _, e := range exams {
		examIDs = append(examIDs, e.ID)
	}
	allSchedules, err := s.repo.ListExamSchedulesByExamIDs(ctx, caller.SchoolID, examIDs)
	if err != nil {
		return nil, err
	}

	byExam := make(map[string][]*domain.ExamSchedule, len(exams))
	subjectIDs := make([]string, 0, len(allSchedules))
	for _, sched := range allSchedules {
		byExam[sched.ExamID] = append(byExam[sched.ExamID], sched)
		subjectIDs = append(subjectIDs, sched.SubjectID)
	}
	subjectNames := s.lookupSubjectNames(ctx, caller.SchoolID, subjectIDs)
	s.flagOutsideTerm(ctx, caller.SchoolID, exams)

	out := make([]TeacherExamSummary, 0, len(exams))
	for _, e := range exams {
		examScheds := byExam[e.ID]
		visible := make([]TeacherExamSchedule, 0, len(examScheds))
		for _, sched := range examScheds {
			if !scope.IsAdmin() && !scope.CanTeachInAnySection(sched.ClassID, sched.SubjectID) {
				continue
			}
			visible = append(visible, toTeacherExamSchedule(sched, scope, subjectNames))
		}
		if len(visible) == 0 {
			continue
		}
		canPub, reason := domain.CanPublishExam(e, examScheds, scope)
		out = append(out, TeacherExamSummary{
			ID:                   e.ID,
			AcademicYearID:       e.AcademicYearID,
			TermID:               e.TermID,
			Name:                 e.Name,
			ExamType:             e.ExamType,
			StartDate:            e.StartDate,
			EndDate:              e.EndDate,
			Status:               e.Status,
			CanPublish:           canPub,
			PublishBlockedReason: reason,
			OutsideTerm:          e.OutsideTerm,
			Schedules:            visible,
		})
	}
	return out, nil
}

// GetExamMarksheet returns the exam's visible schedules, the selected schedule's pupils with saved
// marks (nil when not entered), entered/total counts, and publish availability.
func (s *AssessmentService) GetExamMarksheet(ctx context.Context, caller Caller, examID string, scheduleID string) (*ExamMarksheetView, error) {
	scope, err := s.scope.resolve(ctx, caller)
	if err != nil {
		return nil, err
	}
	exam, err := s.repo.GetExam(ctx, caller.SchoolID, examID)
	if err != nil {
		return nil, err
	}
	allSchedules, err := s.repo.ListExamSchedules(ctx, caller.SchoolID, examID, "")
	if err != nil {
		return nil, err
	}

	subjectIDs := make([]string, 0, len(allSchedules))
	for _, sched := range allSchedules {
		subjectIDs = append(subjectIDs, sched.SubjectID)
	}
	subjectNames := s.lookupSubjectNames(ctx, caller.SchoolID, subjectIDs)

	visibleRaw := make([]*domain.ExamSchedule, 0, len(allSchedules))
	visibleDTO := make([]TeacherExamSchedule, 0, len(allSchedules))
	for _, sched := range allSchedules {
		if !scope.IsAdmin() && !scope.CanTeachInAnySection(sched.ClassID, sched.SubjectID) {
			continue
		}
		visibleRaw = append(visibleRaw, sched)
		visibleDTO = append(visibleDTO, toTeacherExamSchedule(sched, scope, subjectNames))
	}
	if !scope.IsAdmin() && len(visibleRaw) == 0 {
		return nil, domain.ErrExamNotFound
	}

	var selected *domain.ExamSchedule
	if scheduleID != "" {
		for _, sched := range visibleRaw {
			if sched.ID == scheduleID {
				selected = sched
				break
			}
		}
		if selected == nil {
			return nil, domain.ErrExamNotFound
		}
	} else if len(visibleRaw) > 0 {
		selected = visibleRaw[0]
	}

	canPub, reason := domain.CanPublishExam(exam, allSchedules, scope)
	view := &ExamMarksheetView{
		Exam:                 exam,
		Schedules:            visibleDTO,
		Pupils:               []MarksheetPupilRow{},
		CanPublish:           canPub,
		PublishBlockedReason: reason,
	}
	if selected == nil {
		return view, nil
	}
	view.SelectedScheduleID = selected.ID

	students, err := s.scope.listClassStudents(ctx, caller.SchoolID, selected.ClassID)
	if err != nil {
		return nil, err
	}
	saved, err := s.repo.ListExamResults(ctx, caller.SchoolID, examID, selected.ID, "")
	if err != nil {
		return nil, err
	}
	byStudent := make(map[string]*domain.ExamResult, len(saved))
	for _, res := range saved {
		byStudent[res.StudentID] = res
	}

	for _, st := range students {
		if !scope.IsAdmin() && !scope.CanTeach(selected.ClassID, st.SectionID, selected.SubjectID) {
			continue
		}
		row := MarksheetPupilRow{
			StudentID:       st.ID,
			AdmissionNumber: st.AdmissionNumber,
			StudentName:     st.FullName(),
			SectionID:       st.SectionID,
			SectionName:     st.SectionName,
		}
		if res, ok := byStudent[st.ID]; ok {
			marks := res.MarksObtained
			row.MarksObtained = &marks
			row.IsAbsent = res.IsAbsent
			row.Grade = res.Grade
			row.Remarks = res.Remarks
			view.EnteredCount++
		}
		view.Pupils = append(view.Pupils, row)
	}
	view.TotalCount = len(view.Pupils)
	return view, nil
}

// lookupSubjectNames returns academic-service's subjects for the distinct ids, asked in batches of
// academicclient.MaxIDsPerCall, so a response with more distinct subjects than one call takes still
// gets its names. A read never fails for it: without a lookup the result is empty, and a failed batch
// logs one warning (tenant, request ID and the error, as PortalService.subjectNames does; never sent
// to the client) and empties the result. All batches together get ScopeLookupTimeout of their own,
// so a slow or down academic-service only drops the names and leaves the rest of the handler's
// budget to the calls that follow (the roster on GET /exams/:id/marksheet).
func (s *AssessmentService) lookupSubjectNames(ctx context.Context, schoolID string, ids []string) map[string]academicclient.Subject {
	names := map[string]academicclient.Subject{}
	if s.subjects == nil || len(ids) == 0 {
		return names
	}
	distinct := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id != "" && !seen[id] {
			seen[id] = true
			distinct = append(distinct, id)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, ScopeLookupTimeout)
	defer cancel()
	for from := 0; from < len(distinct); from += academicclient.MaxIDsPerCall {
		batch := distinct[from:min(from+academicclient.MaxIDsPerCall, len(distinct))]
		found, err := s.subjects.SubjectNames(ctx, schoolID, batch)
		if err != nil {
			requestID, _ := ctx.Value(requestIDKey{}).(string)
			logger.Warn("subject name lookup failed; responding without subject names",
				zap.String("tenant_id", schoolID), zap.String("request_id", requestID), zap.Error(err))
			return map[string]academicclient.Subject{}
		}
		for id, subject := range found {
			names[id] = subject
		}
	}
	return names
}

// requireActiveSubject refuses a subject that cannot take a new use (ADR-006 section 2, FU-I3-3,
// FU-I3-6). A subject academic-service does not return for the caller's school, whether unknown, of
// another school or malformed, is domain.ErrSubjectUnknown (400); an archived one is
// domain.ErrSubjectArchived, the same 400 as academic-service. It asks academic-service on every call
// (no cache); a missing lookup or a failed call is domain.ErrSubjectUnavailable (503), never an allow.
// An empty or whitespace id is domain.ErrSubjectRequired (400): every caller needs a subject, and a
// caller whose subject is optional (DAILY attendance) skips this check when none is given.
func requireActiveSubject(ctx context.Context, subjects SubjectLookup, schoolID string, subjectID string) error {
	subjectID = strings.TrimSpace(subjectID)
	if subjectID == "" {
		return domain.ErrSubjectRequired
	}
	if subjects == nil {
		return fmt.Errorf("%w: subject lookup is not configured", domain.ErrSubjectUnavailable)
	}
	ctx, cancel := context.WithTimeout(ctx, ScopeLookupTimeout)
	defer cancel()
	found, err := subjects.SubjectNames(ctx, schoolID, []string{subjectID})
	if err != nil {
		return fmt.Errorf("%w: %w", domain.ErrSubjectUnavailable, err)
	}
	subject, ok := found[subjectID]
	if !ok {
		return domain.ErrSubjectUnknown
	}
	if subject.Archived {
		return domain.ErrSubjectArchived
	}
	return nil
}

func toTeacherExamSchedule(sched *domain.ExamSchedule, scope domain.Scope, names map[string]academicclient.Subject) TeacherExamSchedule {
	sub := names[sched.SubjectID]
	subjectName := sched.SubjectName
	if sub.Name != "" {
		subjectName = sub.Name
	}
	return TeacherExamSchedule{
		ID:            sched.ID,
		ClassID:       sched.ClassID,
		ClassName:     sched.ClassName,
		SubjectID:     sched.SubjectID,
		SubjectName:   subjectName,
		SubjectNameKm: sub.NameKm,
		SubjectCode:   sub.Code,
		ExamDate:      sched.ExamDate,
		MaxMarks:      sched.MaxMarks,
		PassMarks:     sched.PassMarks,
		SectionIDs:    scope.SectionsFor(sched.ClassID, sched.SubjectID),
	}
}

// -------------------------------------------------------------
// 5. Results & Marksheet Processing
// -------------------------------------------------------------

// RecordBatchMarksheet records marks for one exam paper. A TEACHER must teach the paper's subject
// in the section of every pupil in the request; one miss rejects the whole request (403) and
// nothing is written. A pupil who is not in the paper's class is 400.
func (s *AssessmentService) RecordBatchMarksheet(ctx context.Context, caller Caller, examID string, dto BatchMarksheetEntryDTO) (int, error) {
	schoolID := caller.SchoolID
	sched, err := s.repo.GetExamSchedule(ctx, schoolID, dto.ExamScheduleID)
	if err != nil {
		return 0, fmt.Errorf("invalid exam schedule: %w", err)
	}
	if sched.ExamID != examID {
		return 0, fmt.Errorf("exam schedule %s is not part of exam %s: %w", dto.ExamScheduleID, examID, domain.ErrExamScheduleNotFound)
	}

	exam, err := s.repo.GetExam(ctx, schoolID, examID)
	if err != nil {
		return 0, fmt.Errorf("invalid exam: %w", err)
	}
	if exam.IsPublished() {
		return 0, domain.ErrExamPublished
	}

	for _, entry := range dto.Entries {
		if !entry.IsAbsent && (entry.MarksObtained < 0 || (sched.MaxMarks > 0 && entry.MarksObtained > sched.MaxMarks)) {
			return 0, domain.ErrMarksOutOfRange
		}
	}

	scope, err := s.scope.resolve(ctx, caller)
	if err != nil {
		return 0, err
	}
	if !scope.IsAdmin() {
		if !scope.CanTeachInAnySection(sched.ClassID, sched.SubjectID) {
			return 0, domain.ErrOutOfScope
		}
		sections, err := s.scope.StudentSections(ctx, schoolID, sched.ClassID)
		if err != nil {
			return 0, err
		}
		for _, entry := range dto.Entries {
			section, ok := sections[entry.StudentID]
			if !ok {
				return 0, domain.ErrStudentNotInClass
			}
			if !scope.CanTeach(sched.ClassID, section, sched.SubjectID) {
				return 0, domain.ErrOutOfScope
			}
		}
	}
	// Marks for a paper whose subject was archived since are refused; the stored ones stay readable.
	if err := requireActiveSubject(ctx, s.subjects, schoolID, sched.SubjectID); err != nil {
		return 0, err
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

// ListExamResults returns the exam's results the caller may read (examReadScope, visibleResults).
// Another school's exam is domain.ErrExamNotFound.
func (s *AssessmentService) ListExamResults(ctx context.Context, caller Caller, examID string, scheduleID string, studentID string) ([]*domain.ExamResult, error) {
	_, view, err := s.examReadScope(ctx, caller, examID)
	if err != nil {
		return nil, err
	}
	results, err := s.repo.ListExamResults(ctx, caller.SchoolID, examID, scheduleID, studentID)
	if err != nil {
		return nil, fmt.Errorf("list exam results: %w", err)
	}
	results, err = s.visibleResults(ctx, caller.SchoolID, view, results)
	if err != nil {
		return nil, err
	}
	if results == nil {
		results = []*domain.ExamResult{}
	}
	return results, nil
}

// listExamResults is the portal's read of a pupil's results: PortalService has already applied
// its own-child and self rules, so no teacher scope applies.
func (s *AssessmentService) listExamResults(ctx context.Context, schoolID string, examID string, studentID string) ([]*domain.ExamResult, error) {
	return s.repo.ListExamResults(ctx, schoolID, examID, "", studentID)
}

// examResultView is what one caller may read of an exam's results. For an admin every result; for a
// teacher only the results of schedules whose subject they teach, for the pupils of the sections
// they teach it in.
type examResultView struct {
	scope     domain.Scope
	schedules map[string]*domain.ExamSchedule // visible schedules by ID (teachers only)
	sections  map[string]map[string]string    // class ID -> pupil ID -> section ID, loaded on first use
}

// examReadScope resolves the caller's scope (503 when it cannot be resolved), loads the exam within
// the caller's school (another school's is domain.ErrExamNotFound) and, for a teacher, keeps the
// schedules they teach in at least one section. A teacher with none is domain.ErrExamNotFound.
func (s *AssessmentService) examReadScope(ctx context.Context, caller Caller, examID string) (*domain.Exam, *examResultView, error) {
	scope, err := s.scope.resolve(ctx, caller)
	if err != nil {
		return nil, nil, err
	}
	exam, err := s.repo.GetExam(ctx, caller.SchoolID, examID)
	if err != nil {
		return nil, nil, err
	}
	view := &examResultView{scope: scope}
	if scope.IsAdmin() {
		return exam, view, nil
	}
	schedules, err := s.repo.ListExamSchedules(ctx, caller.SchoolID, examID, "")
	if err != nil {
		return nil, nil, fmt.Errorf("list exam schedules: %w", err)
	}
	view.schedules = make(map[string]*domain.ExamSchedule, len(schedules))
	view.sections = make(map[string]map[string]string)
	for _, sched := range schedules {
		if scope.CanTeachInAnySection(sched.ClassID, sched.SubjectID) {
			view.schedules[sched.ID] = sched
		}
	}
	if len(view.schedules) == 0 {
		return nil, nil, domain.ErrExamNotFound
	}
	return exam, view, nil
}

// teachesInClass reports whether the view holds a visible schedule of classID.
func (v *examResultView) teachesInClass(classID string) bool {
	if v.scope.IsAdmin() {
		return true
	}
	for _, sched := range v.schedules {
		if sched.ClassID == classID {
			return true
		}
	}
	return false
}

// visibleResults keeps the results the view may read. For a teacher a result needs a visible
// schedule and a pupil who is in the schedule's class, in a section the teacher teaches the
// subject in. The pupils' sections come from member-service; a failure is domain.ErrScopeUnavailable.
func (s *AssessmentService) visibleResults(ctx context.Context, schoolID string, view *examResultView, results []*domain.ExamResult) ([]*domain.ExamResult, error) {
	if view.scope.IsAdmin() {
		return results, nil
	}
	out := make([]*domain.ExamResult, 0, len(results))
	for _, res := range results {
		sched, ok := view.schedules[res.ExamScheduleID]
		if !ok {
			continue
		}
		sections, ok := view.sections[sched.ClassID]
		if !ok {
			var err error
			sections, err = s.scope.StudentSections(ctx, schoolID, sched.ClassID)
			if err != nil {
				return nil, err
			}
			view.sections[sched.ClassID] = sections
		}
		sectionID, inClass := sections[res.StudentID]
		if !inClass || !view.scope.CanTeach(sched.ClassID, sectionID, sched.SubjectID) {
			continue
		}
		out = append(out, res)
	}
	return out, nil
}

// -------------------------------------------------------------
// 6. Automated Report Cards
// -------------------------------------------------------------

// GenerateStudentReportCard builds a pupil's report card from the results the caller may read: an
// admin's covers every subject, a teacher's only the subjects they teach the pupil. No readable
// marks is domain.ErrNoMarksForStudent; another school's exam, or one the teacher has no subject
// in, is domain.ErrExamNotFound.
func (s *AssessmentService) GenerateStudentReportCard(ctx context.Context, caller Caller, examID string, studentID string) (*domain.StudentReportCard, error) {
	exam, view, err := s.examReadScope(ctx, caller, examID)
	if err != nil {
		return nil, err
	}
	results, err := s.repo.GetStudentExamResults(ctx, caller.SchoolID, examID, studentID)
	if err != nil {
		return nil, fmt.Errorf("failed fetching student exam results: %w", err)
	}
	results, err = s.visibleResults(ctx, caller.SchoolID, view, results)
	if err != nil {
		return nil, err
	}
	keep := func(rec *domain.AttendanceRecord) bool {
		return view.scope.CanReadAttendance(rec.ClassID, rec.SectionID, rec.AttendanceMode, rec.SubjectID)
	}
	return s.buildStudentReportCard(ctx, caller.SchoolID, exam, studentID, results, keep)
}

// generateStudentReportCard is the portal's report card: PortalService has already applied its
// own-child and self rules, so every result and attendance record of the pupil counts.
func (s *AssessmentService) generateStudentReportCard(ctx context.Context, schoolID string, examID string, studentID string) (*domain.StudentReportCard, error) {
	exam, err := s.repo.GetExam(ctx, schoolID, examID)
	if err != nil {
		return nil, fmt.Errorf("exam not found: %w", err)
	}
	results, err := s.repo.GetStudentExamResults(ctx, schoolID, examID, studentID)
	if err != nil {
		return nil, fmt.Errorf("failed fetching student exam results: %w", err)
	}
	return s.buildStudentReportCard(ctx, schoolID, exam, studentID, results, nil)
}

// buildStudentReportCard computes the card from results. keepAttendance, when set, decides which of
// the pupil's attendance records count towards the attendance percentage.
func (s *AssessmentService) buildStudentReportCard(ctx context.Context, schoolID string, exam *domain.Exam, studentID string, results []*domain.ExamResult, keepAttendance func(*domain.AttendanceRecord) bool) (*domain.StudentReportCard, error) {
	if len(results) == 0 {
		return nil, domain.ErrNoMarksForStudent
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
		counted, presentCount := 0, 0
		for _, st := range stats {
			if attErr != nil || (keepAttendance != nil && !keepAttendance(st)) {
				continue
			}
			counted++
			if st.Status == domain.StatusPresent || st.Status == domain.StatusLate {
				presentCount++
			}
		}
		if counted > 0 {
			attendancePct = (float64(presentCount) / float64(counted)) * 100.0
		}
	}

	return &domain.StudentReportCard{
		SchoolID:             schoolID,
		ExamID:               exam.ID,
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

// GenerateClassReportCards builds the report cards of a class from the results the caller may read
// (see GenerateStudentReportCard); ranks are over those results. A teacher with no subject of the
// exam in the class is domain.ErrClassNotFound.
func (s *AssessmentService) GenerateClassReportCards(ctx context.Context, caller Caller, examID string, classID string) ([]*domain.StudentReportCard, error) {
	schoolID := caller.SchoolID
	exam, view, err := s.examReadScope(ctx, caller, examID)
	if err != nil {
		return nil, err
	}
	if !view.teachesInClass(classID) {
		return nil, domain.ErrClassNotFound
	}
	classResults, err := s.repo.GetClassExamResults(ctx, schoolID, examID, classID)
	if err != nil {
		return nil, fmt.Errorf("failed fetching class exam results: %w", err)
	}
	classResults, err = s.visibleResults(ctx, schoolID, view, classResults)
	if err != nil {
		return nil, err
	}

	// Group results by student
	studentResultsMap := make(map[string][]*domain.ExamResult)
	for _, r := range classResults {
		studentResultsMap[r.StudentID] = append(studentResultsMap[r.StudentID], r)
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
