package service

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"go.uber.org/zap"
)

//go:embed seeds/academic.json
var defaultAcademicJSON []byte

// DTOs for Academic Structure Management
type CreateAcademicYearDTO struct {
	Name      string    `json:"name"`
	StartDate time.Time `json:"start_date"`
	EndDate   time.Time `json:"end_date"`
	IsCurrent bool      `json:"is_current"`
	// Terms are saved with the year in the same transaction, under every term rule. At most one may
	// be current. Empty is the same as none.
	Terms []CreateYearTermDTO `json:"terms,omitempty"`
}

// CreateYearTermDTO is one term sent with a new academic year.
type CreateYearTermDTO struct {
	Name          string     `json:"name"`
	StartDate     time.Time  `json:"start_date"`
	EndDate       time.Time  `json:"end_date"`
	ExamStartDate *time.Time `json:"exam_start_date,omitempty"`
	ExamEndDate   *time.Time `json:"exam_end_date,omitempty"`
	IsCurrent     bool       `json:"is_current"`
}

type CreateTermDTO struct {
	AcademicYearID string     `json:"academic_year_id"`
	Name           string     `json:"name"`
	StartDate      time.Time  `json:"start_date"`
	EndDate        time.Time  `json:"end_date"`
	ExamStartDate  *time.Time `json:"exam_start_date,omitempty"`
	ExamEndDate    *time.Time `json:"exam_end_date,omitempty"`
	IsCurrent      bool       `json:"is_current"`
}

// UpdateAcademicYearDTO is the body of a year edit. It has no is_current or school field, so a body
// that sends them changes nothing.
type UpdateAcademicYearDTO struct {
	Name      string    `json:"name"`
	StartDate time.Time `json:"start_date"`
	EndDate   time.Time `json:"end_date"`
	// Terms are terms of this year edited with it, judged together on the end state. Unlisted terms
	// are kept. Empty is the same as none.
	Terms []UpdateYearTermDTO `json:"terms,omitempty"`
}

// UpdateYearTermDTO is one term of the year, named by ID, edited with the year.
type UpdateYearTermDTO struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	StartDate time.Time `json:"start_date"`
	EndDate   time.Time `json:"end_date"`
}

// UpdateTermDTO is the body of a term edit. It has no year, is_current, exam or school field.
type UpdateTermDTO struct {
	Name      string    `json:"name"`
	StartDate time.Time `json:"start_date"`
	EndDate   time.Time `json:"end_date"`
}

// UpdateSubjectDTO is the body of a subject edit: its code, name and Khmer name only. NameKm absent
// (nil) keeps the stored Khmer name; "" clears it.
type UpdateSubjectDTO struct {
	Code   string  `json:"code"`
	Name   string  `json:"name"`
	NameKm *string `json:"name_km,omitempty"`
}

type CreateClassDTO struct {
	Name        string `json:"name"`
	Code        string `json:"code"`
	GradeLevel  int    `json:"grade_level"`
	Description string `json:"description"`
}

type CreateSectionDTO struct {
	ClassID       string `json:"class_id"`
	Name          string `json:"name"`
	Capacity      int    `json:"capacity"`
	RoomNumber    string `json:"room_number,omitempty"`
	HeadTeacherID string `json:"head_teacher_id,omitempty"`
}

type CreateSubjectDTO struct {
	Code          string             `json:"code"`
	Name          string             `json:"name"`
	NameKm        string             `json:"name_km"` // optional Khmer name, trimmed
	Type          domain.SubjectType `json:"type"`
	CreditHours   float64            `json:"credit_hours"`
	WeeklyPeriods int                `json:"weekly_periods"`
	PassMarks     float64            `json:"pass_marks"`
	MaxMarks      float64            `json:"max_marks"`
	Description   string             `json:"description"`
}

type AssignClassSubjectDTO struct {
	ClassID    string  `json:"class_id"`
	SectionID  *string `json:"section_id,omitempty"`
	SubjectID  string  `json:"subject_id"`
	TeacherID  *string `json:"teacher_id,omitempty"`
	IsElective bool    `json:"is_elective"`
}

type CreateLessonPlanDTO struct {
	TeacherID          string     `json:"teacher_id"`
	AcademicYearID     string     `json:"academic_year_id"`
	ClassID            string     `json:"class_id"`
	SectionID          string     `json:"section_id,omitempty"`
	SubjectID          string     `json:"subject_id"`
	Title              string     `json:"title"`
	UnitChapter        string     `json:"unit_chapter,omitempty"`
	Topic              string     `json:"topic,omitempty"`
	LearningObjectives string     `json:"learning_objectives,omitempty"`
	PlannedActivities  string     `json:"planned_activities,omitempty"`
	ResourcesNeeded    string     `json:"resources_needed,omitempty"`
	DurationPeriods    int        `json:"duration_periods"`
	TargetDate         *time.Time `json:"target_date,omitempty"`
}

type UpdateLessonPlanDTO struct {
	Title              string                  `json:"title,omitempty"`
	UnitChapter        string                  `json:"unit_chapter,omitempty"`
	Topic              string                  `json:"topic,omitempty"`
	LearningObjectives string                  `json:"learning_objectives,omitempty"`
	PlannedActivities  string                  `json:"planned_activities,omitempty"`
	ResourcesNeeded    string                  `json:"resources_needed,omitempty"`
	DurationPeriods    int                     `json:"duration_periods,omitempty"`
	TargetDate         *time.Time              `json:"target_date,omitempty"`
	CompletedDate      *time.Time              `json:"completed_date,omitempty"`
	Status             domain.LessonPlanStatus `json:"status,omitempty"`
	// CompletionPercentage is nil when the request leaves it out: the stored progress is kept.
	CompletionPercentage *int `json:"completion_percentage,omitempty"`
}

type CreateStudyMaterialDTO struct {
	TeacherID     string                `json:"teacher_id"`
	ClassID       string                `json:"class_id,omitempty"`
	SectionID     string                `json:"section_id,omitempty"`
	SubjectID     string                `json:"subject_id"`
	LessonPlanID  string                `json:"lesson_plan_id,omitempty"`
	Title         string                `json:"title"`
	Description   string                `json:"description,omitempty"`
	MaterialType  domain.MaterialType   `json:"material_type"`
	FileURL       string                `json:"file_url"`
	FileSizeBytes int64                 `json:"file_size_bytes,omitempty"`
	MimeType      string                `json:"mime_type,omitempty"`
	UnitChapter   string                `json:"unit_chapter,omitempty"`
	Topic         string                `json:"topic,omitempty"`
	Status        domain.MaterialStatus `json:"status,omitempty"`
	PublishAt     *time.Time            `json:"publish_at,omitempty"`
}

type UpdateStudyMaterialDTO struct {
	Title         string                `json:"title,omitempty"`
	Description   string                `json:"description,omitempty"`
	MaterialType  domain.MaterialType   `json:"material_type,omitempty"`
	FileURL       string                `json:"file_url,omitempty"`
	FileSizeBytes int64                 `json:"file_size_bytes,omitempty"`
	MimeType      string                `json:"mime_type,omitempty"`
	UnitChapter   string                `json:"unit_chapter,omitempty"`
	Topic         string                `json:"topic,omitempty"`
	Status        domain.MaterialStatus `json:"status,omitempty"`
	PublishAt     *time.Time            `json:"publish_at,omitempty"`
}

// TxRunner is satisfied by *infrastructure.PostgresAcademicRepository.RunInTx. Declared here,
// not in domain/, because pgx.Tx is an infrastructure concern and domain/ must stay
// framework-free.
type TxRunner interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error) error
}

// OutboxAppender is satisfied by *outbox.Store.Append.
type OutboxAppender interface {
	Append(ctx context.Context, tx pgx.Tx, evt eventbus.Event) error
}

// StaffDirectory looks up a school's staff in member-service (pkg/memberclient.Client).
type StaffDirectory interface {
	StaffResolver
	ExistingStaff(ctx context.Context, schoolID string, staffIDs []string) ([]string, error)
	// ActiveTeachers returns which of staffIDs are ACTIVE teachers of the school.
	ActiveTeachers(ctx context.Context, schoolID string, staffIDs []string) ([]string, error)
}

// LearnerDirectory tells which students a student or parent user may see and where those students
// are enrolled; *memberclient.Client satisfies it.
type LearnerDirectory interface {
	GetAuthorizedStudents(ctx context.Context, schoolID string, userID string) (*memberclient.AuthorizedStudents, error)
	GetStudent(ctx context.Context, schoolID string, studentID string) (*memberclient.Student, error)
}

type AcademicService struct {
	repo     domain.AcademicRepository
	txs      TxRunner
	outbox   OutboxAppender
	staff    StaffDirectory
	scope    *TeacherScopeService
	learners LearnerDirectory
}

// Option customizes an AcademicService.
type Option func(*AcademicService)

// WithStaffDirectory gives the service the lookup that checks teacher and head teacher IDs. Without
// it every create that names a staff member fails with domain.ErrStaffLookupUnavailable.
func WithStaffDirectory(staff StaffDirectory) Option {
	return func(s *AcademicService) { s.staff = staff }
}

// WithTeacherScope gives the service the teacher-scope resolver (ADR-004) that lesson plans and study
// materials use to find a teacher's staff ID and grants. Without it every TEACHER request on them
// fails closed with domain.ErrTeacherScopeUnavailable.
func WithTeacherScope(scope *TeacherScopeService) Option {
	return func(s *AcademicService) { s.scope = scope }
}

// WithLearnerDirectory gives the service the member-service lookup that finds a student's or
// parent's classes for study materials. Without it every STUDENT and PARENT material request fails
// closed with domain.ErrLearnerScopeUnavailable.
func WithLearnerDirectory(learners LearnerDirectory) Option {
	return func(s *AcademicService) { s.learners = learners }
}

func NewAcademicService(repo domain.AcademicRepository, txs TxRunner, outboxStore OutboxAppender, opts ...Option) *AcademicService {
	s := &AcademicService{
		repo:   repo,
		txs:    txs,
		outbox: outboxStore,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// staffRefPattern is what a staff or user ID can look like. Anything else is refused before a lookup:
// a user ID becomes part of the lookup's URL path.
var staffRefPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// checkStaff verifies that staffID is a staff member of the school; an empty staffID names nobody and
// passes without a call. It runs before the transaction, so no row lock waits on another service.
func (s *AcademicService) checkStaff(ctx context.Context, schoolID string, staffID string) error {
	if staffID == "" {
		return nil
	}
	if !staffRefPattern.MatchString(staffID) {
		return domain.ErrStaffNotFound
	}
	if s.staff == nil {
		return fmt.Errorf("%w: staff directory is not configured", domain.ErrStaffLookupUnavailable)
	}
	existing, err := s.staff.ExistingStaff(ctx, schoolID, []string{staffID})
	if err != nil {
		return fmt.Errorf("%w: %w", domain.ErrStaffLookupUnavailable, err)
	}
	if !slices.Contains(existing, staffID) {
		return domain.ErrStaffNotFound
	}
	return nil
}

// checkActiveTeacher refuses a teacherID that is not an ACTIVE TEACHER of the school in
// member-service (ErrNotActiveTeacher). "" names no teacher and passes. It fails closed: when
// member-service cannot answer, the request is refused with ErrStaffLookupUnavailable.
func (s *AcademicService) checkActiveTeacher(ctx context.Context, schoolID string, teacherID string) error {
	if teacherID == "" {
		return nil
	}
	if !staffRefPattern.MatchString(teacherID) {
		return domain.ErrNotActiveTeacher
	}
	if s.staff == nil {
		return fmt.Errorf("%w: staff directory is not configured", domain.ErrStaffLookupUnavailable)
	}
	teachers, err := s.staff.ActiveTeachers(ctx, schoolID, []string{teacherID})
	if err != nil {
		return fmt.Errorf("%w: %w", domain.ErrStaffLookupUnavailable, err)
	}
	if !slices.Contains(teachers, teacherID) {
		return domain.ErrNotActiveTeacher
	}
	return nil
}

// checkHeadTeacher is checkStaff for a section's head teacher, which the admin page names by user ID
// when the teacher has a login. The value is stored as sent: what it resolves to is only a check.
func (s *AcademicService) checkHeadTeacher(ctx context.Context, schoolID string, headTeacherID string) error {
	err := s.checkStaff(ctx, schoolID, headTeacherID)
	if !errors.Is(err, domain.ErrStaffNotFound) || !staffRefPattern.MatchString(headTeacherID) {
		return err
	}
	staffID, err := s.staff.StaffByUser(ctx, schoolID, headTeacherID)
	if err != nil {
		return fmt.Errorf("%w: %w", domain.ErrStaffLookupUnavailable, err)
	}
	if staffID == "" {
		return domain.ErrStaffNotFound
	}
	return nil
}

// publish builds an event and appends it to the outbox within tx — the standard tail call for
// every mutating method below.
func (s *AcademicService) publish(ctx context.Context, tx pgx.Tx, eventType string, schoolID string, payload any) error {
	evt, err := eventbus.NewEvent(eventType, schoolID, "academic-service", payload)
	if err != nil {
		return fmt.Errorf("failed to build %s event: %w", eventType, err)
	}
	return s.outbox.Append(ctx, tx, evt)
}

// SyncInitialAcademicStructures populates the default calendar, classes, sections and subjects of a
// demo school. The calendar (years and terms) is seeded only into a school with no academic year at
// all, in one transaction under the calendar lock: any error rolls all of it back and is returned.
// Classes, sections and subjects are seeded only into a school with no class.
func (s *AcademicService) SyncInitialAcademicStructures(ctx context.Context, schoolID string) error {
	if schoolID == "" {
		schoolID = "tenant-greenwood-uuid-001"
	}

	type SeedStructure struct {
		AcademicYears []struct {
			Name      string    `json:"name"`
			StartDate time.Time `json:"start_date"`
			EndDate   time.Time `json:"end_date"`
			IsCurrent bool      `json:"is_current"`
			Terms     []struct {
				Name          string     `json:"name"`
				StartDate     time.Time  `json:"start_date"`
				EndDate       time.Time  `json:"end_date"`
				ExamStartDate *time.Time `json:"exam_start_date"`
				ExamEndDate   *time.Time `json:"exam_end_date"`
				IsCurrent     bool       `json:"is_current"`
			} `json:"terms"`
		} `json:"academic_years"`
		Classes []struct {
			Name        string `json:"name"`
			Code        string `json:"code"`
			GradeLevel  int    `json:"grade_level"`
			Description string `json:"description"`
			Sections    []struct {
				Name          string `json:"name"`
				Capacity      int    `json:"capacity"`
				RoomNumber    string `json:"room_number"`
				HeadTeacherID string `json:"head_teacher_id"`
			} `json:"sections"`
		} `json:"classes"`
		Subjects []domain.Subject `json:"subjects"`
	}

	var seedData SeedStructure
	if err := json.Unmarshal(defaultAcademicJSON, &seedData); err != nil {
		return fmt.Errorf("failed to parse academic seed data: %w", err)
	}

	// 1. The calendar: all or nothing, and only for a school with no academic year at all.
	if err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, _ pgx.Tx) error {
		if err := lockCalendar(ctx, txRepo, schoolID); err != nil {
			return err
		}
		existing, err := txRepo.ListAcademicYears(ctx, schoolID)
		if err != nil {
			return fmt.Errorf("list the school's academic years: %w", err)
		}
		if len(existing) > 0 {
			// A year an admin made, current or not, is never overruled: a school whose only year is
			// not current keeps no current year until the admin chooses one.
			return nil
		}
		for _, y := range seedData.AcademicYears {
			year := &domain.AcademicYear{
				ID:        uuid.New().String(),
				SchoolID:  schoolID,
				Name:      y.Name,
				StartDate: y.StartDate,
				EndDate:   y.EndDate,
				IsCurrent: y.IsCurrent,
				CreatedAt: time.Now(),
				UpdatedAt: time.Now(),
			}
			if err := insertAcademicYear(ctx, txRepo, year); err != nil {
				return fmt.Errorf("seed academic year %q: %w", y.Name, err)
			}
			for _, t := range y.Terms {
				term := &domain.AcademicTerm{
					ID:             uuid.New().String(),
					SchoolID:       schoolID,
					AcademicYearID: year.ID,
					Name:           t.Name,
					StartDate:      t.StartDate,
					EndDate:        t.EndDate,
					ExamStartDate:  t.ExamStartDate,
					ExamEndDate:    t.ExamEndDate,
					IsCurrent:      t.IsCurrent,
					CreatedAt:      time.Now(),
					UpdatedAt:      time.Now(),
				}
				if err := insertAcademicTerm(ctx, txRepo, term); err != nil {
					return fmt.Errorf("seed academic term %q: %w", t.Name, err)
				}
			}
		}
		return nil
	}); err != nil {
		return fmt.Errorf("failed to seed the academic calendar: %w", err)
	}

	// Classes, sections and subjects keep their own gate: a run that failed after the calendar was
	// saved still adds them the next time.
	existingClasses, err := s.repo.ListClasses(ctx, schoolID)
	if err == nil && len(existingClasses) > 0 {
		return nil
	}

	// 2. Seed Classes & Sections
	var seededClasses []*domain.GradeClass
	for _, c := range seedData.Classes {
		classID := uuid.New().String()
		class := &domain.GradeClass{
			ID:          classID,
			SchoolID:    schoolID,
			Name:        c.Name,
			Code:        c.Code,
			GradeLevel:  c.GradeLevel,
			Description: c.Description,
			CreatedAt:   time.Now(),
			UpdatedAt:   time.Now(),
		}
		if err := s.repo.CreateClass(ctx, class); err == nil {
			seededClasses = append(seededClasses, class)
		}

		for _, sec := range c.Sections {
			section := &domain.Section{
				ID:            uuid.New().String(),
				SchoolID:      schoolID,
				ClassID:       classID,
				Name:          sec.Name,
				Capacity:      sec.Capacity,
				RoomNumber:    sec.RoomNumber,
				HeadTeacherID: sec.HeadTeacherID,
				CreatedAt:     time.Now(),
				UpdatedAt:     time.Now(),
			}
			_ = s.repo.CreateSection(ctx, section)
		}
	}

	// 3. Seed Subjects Catalog
	var seededSubjects []*domain.Subject
	for _, subj := range seedData.Subjects {
		subject := &domain.Subject{
			ID:            uuid.New().String(),
			SchoolID:      schoolID,
			Code:          subj.Code,
			Name:          subj.Name,
			Type:          subj.Type,
			CreditHours:   subj.CreditHours,
			WeeklyPeriods: subj.WeeklyPeriods,
			PassMarks:     subj.PassMarks,
			MaxMarks:      subj.MaxMarks,
			Description:   subj.Description,
			CreatedAt:     time.Now(),
			UpdatedAt:     time.Now(),
		}
		if err := s.repo.CreateSubject(ctx, subject); err == nil {
			seededSubjects = append(seededSubjects, subject)
		}
	}

	// 4. Seed Initial Class-Subject Curriculum Mappings
	if len(seededClasses) > 0 && len(seededSubjects) > 0 {
		for _, subj := range seededSubjects {
			_ = s.repo.CreateClassSubjectMapping(ctx, &domain.ClassSubjectMapping{
				ID:        uuid.New().String(),
				SchoolID:  schoolID,
				ClassID:   seededClasses[0].ID,
				SubjectID: subj.ID,
				CreatedAt: time.Now(),
				UpdatedAt: time.Now(),
			})
		}
	}

	logger.Info("Seeded default academic structures successfully", zap.String("school_id", schoolID))
	return nil
}
