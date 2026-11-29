package service

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/pkg/apperr"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/logger"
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
	Title                string                  `json:"title,omitempty"`
	UnitChapter          string                  `json:"unit_chapter,omitempty"`
	Topic                string                  `json:"topic,omitempty"`
	LearningObjectives   string                  `json:"learning_objectives,omitempty"`
	PlannedActivities    string                  `json:"planned_activities,omitempty"`
	ResourcesNeeded      string                  `json:"resources_needed,omitempty"`
	DurationPeriods      int                     `json:"duration_periods,omitempty"`
	TargetDate           *time.Time              `json:"target_date,omitempty"`
	CompletedDate        *time.Time              `json:"completed_date,omitempty"`
	Status               domain.LessonPlanStatus `json:"status,omitempty"`
	CompletionPercentage int                     `json:"completion_percentage,omitempty"`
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
}

type AcademicService struct {
	repo   domain.AcademicRepository
	txs    TxRunner
	outbox OutboxAppender
	staff  StaffDirectory
}

// Option customizes an AcademicService.
type Option func(*AcademicService)

// WithStaffDirectory gives the service the lookup that checks teacher and head teacher IDs. Without
// it every create that names a staff member fails with domain.ErrStaffLookupUnavailable.
func WithStaffDirectory(staff StaffDirectory) Option {
	return func(s *AcademicService) { s.staff = staff }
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

// SyncInitialAcademicStructures populates default classes, sections, and subjects for demo schools
func (s *AcademicService) SyncInitialAcademicStructures(ctx context.Context, schoolID string) error {
	if schoolID == "" {
		schoolID = "tenant-greenwood-uuid-001"
	}

	existingClasses, err := s.repo.ListClasses(ctx, schoolID)
	if err == nil && len(existingClasses) > 0 {
		return nil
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

	// 1. Seed Academic Years & Terms
	for _, y := range seedData.AcademicYears {
		yearID := uuid.New().String()
		year := &domain.AcademicYear{
			ID:        yearID,
			SchoolID:  schoolID,
			Name:      y.Name,
			StartDate: y.StartDate,
			EndDate:   y.EndDate,
			IsCurrent: y.IsCurrent,
			CreatedAt: time.Now(),
			UpdatedAt: time.Now(),
		}
		_ = s.repo.CreateAcademicYear(ctx, year)

		for _, t := range y.Terms {
			term := &domain.AcademicTerm{
				ID:             uuid.New().String(),
				SchoolID:       schoolID,
				AcademicYearID: yearID,
				Name:           t.Name,
				StartDate:      t.StartDate,
				EndDate:        t.EndDate,
				ExamStartDate:  t.ExamStartDate,
				ExamEndDate:    t.ExamEndDate,
				IsCurrent:      t.IsCurrent,
				CreatedAt:      time.Now(),
				UpdatedAt:      time.Now(),
			}
			_ = s.repo.CreateAcademicTerm(ctx, term)
		}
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

// -------------------------------------------------------------
// Academic Years & Terms
// -------------------------------------------------------------

func (s *AcademicService) ListAcademicYears(ctx context.Context, schoolID string) ([]*domain.AcademicYear, error) {
	return s.repo.ListAcademicYears(ctx, schoolID)
}

func (s *AcademicService) GetAcademicYear(ctx context.Context, schoolID string, id string) (*domain.AcademicYear, error) {
	return s.repo.GetAcademicYear(ctx, schoolID, id)
}

func (s *AcademicService) GetActiveAcademicYear(ctx context.Context, schoolID string) (*domain.AcademicYear, error) {
	return s.repo.GetActiveAcademicYear(ctx, schoolID)
}

func (s *AcademicService) CreateAcademicYear(ctx context.Context, schoolID string, dto CreateAcademicYearDTO) (*domain.AcademicYear, error) {
	year := &domain.AcademicYear{
		ID:        uuid.New().String(),
		SchoolID:  schoolID,
		Name:      dto.Name,
		StartDate: dto.StartDate,
		EndDate:   dto.EndDate,
		IsCurrent: dto.IsCurrent,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	if err := year.Validate(); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.CreateAcademicYear(ctx, year); err != nil {
			return err
		}
		if dto.IsCurrent {
			if err := txRepo.SetActiveAcademicYear(ctx, schoolID, year.ID); err != nil {
				return err
			}
		}
		return s.publish(ctx, tx, domain.EventAcademicYearCreated, schoolID, domain.AcademicYearChangedPayload{
			AcademicYearID: year.ID, SchoolID: schoolID, Name: year.Name, IsCurrent: dto.IsCurrent,
		})
	})
	if err != nil {
		return nil, err
	}
	return year, nil
}

func (s *AcademicService) SetActiveAcademicYear(ctx context.Context, schoolID string, yearID string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.SetActiveAcademicYear(ctx, schoolID, yearID); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventAcademicYearActivated, schoolID, domain.AcademicYearChangedPayload{
			AcademicYearID: yearID, SchoolID: schoolID, IsCurrent: true,
		})
	})
}

func (s *AcademicService) ListAcademicTerms(ctx context.Context, schoolID string, academicYearID string) ([]*domain.AcademicTerm, error) {
	return s.repo.ListAcademicTerms(ctx, schoolID, academicYearID)
}

func (s *AcademicService) CreateAcademicTerm(ctx context.Context, schoolID string, dto CreateTermDTO) (*domain.AcademicTerm, error) {
	term := &domain.AcademicTerm{
		ID:             uuid.New().String(),
		SchoolID:       schoolID,
		AcademicYearID: dto.AcademicYearID,
		Name:           dto.Name,
		StartDate:      dto.StartDate,
		EndDate:        dto.EndDate,
		ExamStartDate:  dto.ExamStartDate,
		ExamEndDate:    dto.ExamEndDate,
		IsCurrent:      dto.IsCurrent,
		CreatedAt:      time.Now(),
		UpdatedAt:      time.Now(),
	}

	if err := term.Validate(); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.LockParents(ctx, schoolID, domain.ParentRefs{AcademicYearID: term.AcademicYearID}); err != nil {
			return err
		}
		if err := txRepo.CreateAcademicTerm(ctx, term); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventAcademicTermCreated, schoolID, domain.AcademicTermCreatedPayload{
			AcademicTermID: term.ID, SchoolID: schoolID, AcademicYearID: term.AcademicYearID, Name: term.Name,
		})
	})
	if err != nil {
		return nil, err
	}
	return term, nil
}

// -------------------------------------------------------------
// Classes & Sections
// -------------------------------------------------------------

func (s *AcademicService) ListClasses(ctx context.Context, schoolID string) ([]*domain.GradeClass, error) {
	return s.repo.ListClasses(ctx, schoolID)
}

func (s *AcademicService) GetClass(ctx context.Context, schoolID string, id string) (*domain.GradeClass, error) {
	return s.repo.GetClass(ctx, schoolID, id)
}

func (s *AcademicService) CreateClass(ctx context.Context, schoolID string, dto CreateClassDTO) (*domain.GradeClass, error) {
	class := &domain.GradeClass{
		ID:          uuid.New().String(),
		SchoolID:    schoolID,
		Name:        dto.Name,
		Code:        dto.Code,
		GradeLevel:  dto.GradeLevel,
		Description: dto.Description,
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}

	if err := class.Validate(); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.CreateClass(ctx, class); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventClassCreated, schoolID, domain.ClassChangedPayload{
			ClassID: class.ID, SchoolID: schoolID, Name: class.Name, Code: class.Code,
		})
	})
	if err != nil {
		return nil, err
	}
	return class, nil
}

func (s *AcademicService) ListSections(ctx context.Context, schoolID string, classID string) ([]*domain.Section, error) {
	return s.repo.ListSections(ctx, schoolID, classID)
}

func (s *AcademicService) GetSection(ctx context.Context, schoolID string, id string) (*domain.Section, error) {
	return s.repo.GetSection(ctx, schoolID, id)
}

func (s *AcademicService) CreateSection(ctx context.Context, schoolID string, dto CreateSectionDTO) (*domain.Section, error) {
	if dto.Capacity <= 0 {
		dto.Capacity = 35
	}

	section := &domain.Section{
		ID:            uuid.New().String(),
		SchoolID:      schoolID,
		ClassID:       dto.ClassID,
		Name:          dto.Name,
		Capacity:      dto.Capacity,
		RoomNumber:    dto.RoomNumber,
		HeadTeacherID: dto.HeadTeacherID,
		CreatedAt:     time.Now(),
		UpdatedAt:     time.Now(),
	}

	if err := section.Validate(); err != nil {
		return nil, err
	}

	if err := s.checkHeadTeacher(ctx, schoolID, section.HeadTeacherID); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.LockParents(ctx, schoolID, domain.ParentRefs{ClassID: section.ClassID}); err != nil {
			return err
		}
		if err := txRepo.CreateSection(ctx, section); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventSectionCreated, schoolID, domain.SectionChangedPayload{
			SectionID: section.ID, SchoolID: schoolID, ClassID: section.ClassID, Name: section.Name,
		})
	})
	if err != nil {
		return nil, err
	}
	return section, nil
}

// -------------------------------------------------------------
// Subjects Catalog
// -------------------------------------------------------------

func (s *AcademicService) ListSubjects(ctx context.Context, schoolID string) ([]*domain.Subject, error) {
	return s.repo.ListSubjects(ctx, schoolID)
}

// MaxSubjectLookupIDs caps the ids one ListSubjectsByIDs call may ask for.
const MaxSubjectLookupIDs = 100

// ErrTooManySubjectIDs is returned when a lookup asks for more than MaxSubjectLookupIDs ids.
var ErrTooManySubjectIDs = apperr.New(fmt.Sprintf("at most %d subject ids can be looked up per call", MaxSubjectLookupIDs))

// ListSubjectsByIDs returns the school's subjects among ids, for other services that store only a
// subject ID (assessment-service, via pkg/academicclient). Blank and repeated ids are dropped; with
// none left it returns an empty list without querying.
func (s *AcademicService) ListSubjectsByIDs(ctx context.Context, schoolID string, ids []string) ([]*domain.Subject, error) {
	if len(ids) > MaxSubjectLookupIDs {
		return nil, ErrTooManySubjectIDs
	}
	distinct := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" && !slices.Contains(distinct, id) {
			distinct = append(distinct, id)
		}
	}
	if len(distinct) == 0 {
		return []*domain.Subject{}, nil
	}
	subjects, err := s.repo.ListSubjectsByIDs(ctx, schoolID, distinct)
	if err != nil {
		return nil, fmt.Errorf("list subjects by ids: %w", err)
	}
	return subjects, nil
}

func (s *AcademicService) GetSubject(ctx context.Context, schoolID string, id string) (*domain.Subject, error) {
	return s.repo.GetSubject(ctx, schoolID, id)
}

func (s *AcademicService) CreateSubject(ctx context.Context, schoolID string, dto CreateSubjectDTO) (*domain.Subject, error) {
	if dto.Type == "" {
		dto.Type = domain.SubjectTypeCore
	}
	if dto.CreditHours <= 0 {
		dto.CreditHours = 1.0
	}
	if dto.WeeklyPeriods <= 0 {
		dto.WeeklyPeriods = 4
	}
	if dto.MaxMarks <= 0 {
		dto.MaxMarks = 100.0
	}
	if dto.PassMarks <= 0 {
		dto.PassMarks = 50.0
	}

	subject := &domain.Subject{
		ID:            uuid.New().String(),
		SchoolID:      schoolID,
		Code:          dto.Code,
		Name:          dto.Name,
		Type:          dto.Type,
		CreditHours:   dto.CreditHours,
		WeeklyPeriods: dto.WeeklyPeriods,
		PassMarks:     dto.PassMarks,
		MaxMarks:      dto.MaxMarks,
		Description:   dto.Description,
		CreatedAt:     time.Now(),
		UpdatedAt:     time.Now(),
	}

	if err := subject.Validate(); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.CreateSubject(ctx, subject); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventSubjectCreated, schoolID, domain.SubjectChangedPayload{
			SubjectID: subject.ID, SchoolID: schoolID, Code: subject.Code, Name: subject.Name,
		})
	})
	if err != nil {
		return nil, err
	}
	return subject, nil
}

// -------------------------------------------------------------
// Curriculum / Class-Subject Mappings
// -------------------------------------------------------------

func (s *AcademicService) ListClassSubjectMappings(ctx context.Context, schoolID string, classID string, sectionID string) ([]*domain.ClassSubjectMapping, error) {
	return s.repo.ListClassSubjectMappings(ctx, schoolID, classID, sectionID)
}

func (s *AcademicService) AssignClassSubject(ctx context.Context, schoolID string, dto AssignClassSubjectDTO) (*domain.ClassSubjectMapping, error) {
	if dto.ClassID == "" || dto.SubjectID == "" {
		return nil, apperr.New("class_id and subject_id are required")
	}

	var sectionID, teacherID string
	if dto.SectionID != nil {
		if *dto.SectionID == "" {
			return nil, domain.ErrSectionNotFound
		}
		sectionID = *dto.SectionID
	}
	if dto.TeacherID != nil {
		teacherID = *dto.TeacherID
	}
	if err := s.checkStaff(ctx, schoolID, teacherID); err != nil {
		return nil, err
	}

	mapping := &domain.ClassSubjectMapping{
		ID:         uuid.New().String(),
		SchoolID:   schoolID,
		ClassID:    dto.ClassID,
		SectionID:  dto.SectionID,
		SubjectID:  dto.SubjectID,
		TeacherID:  dto.TeacherID,
		IsElective: dto.IsElective,
		CreatedAt:  time.Now(),
		UpdatedAt:  time.Now(),
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.LockParents(ctx, schoolID, domain.ParentRefs{
			ClassID: mapping.ClassID, SectionID: sectionID, SubjectID: mapping.SubjectID,
		}); err != nil {
			return err
		}
		if err := txRepo.CreateClassSubjectMapping(ctx, mapping); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventClassSubjectAssigned, schoolID, domain.ClassSubjectMappingPayload{
			MappingID: mapping.ID, SchoolID: schoolID, ClassID: mapping.ClassID, SubjectID: mapping.SubjectID,
		})
	})
	if err != nil {
		return nil, err
	}
	return mapping, nil
}

func (s *AcademicService) DeleteClassSubjectMapping(ctx context.Context, schoolID string, id string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.DeleteMapping(ctx, schoolID, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventClassSubjectUnassigned, schoolID, domain.ClassSubjectMappingPayload{
			MappingID: id, SchoolID: schoolID,
		})
	})
}

// -------------------------------------------------------------
// Timetable Periods (Bell Schedule)
// -------------------------------------------------------------

type CreatePeriodDTO struct {
	Name         string            `json:"name"`
	PeriodNumber int               `json:"period_number"`
	StartTime    string            `json:"start_time"`
	EndTime      string            `json:"end_time"`
	Type         domain.PeriodType `json:"type"`
	DayOfWeek    domain.DayOfWeek  `json:"day_of_week"`
}

type UpdatePeriodDTO struct {
	Name         string            `json:"name"`
	PeriodNumber int               `json:"period_number"`
	StartTime    string            `json:"start_time"`
	EndTime      string            `json:"end_time"`
	Type         domain.PeriodType `json:"type"`
	DayOfWeek    domain.DayOfWeek  `json:"day_of_week"`
}

type AssignSlotDTO struct {
	AcademicYearID string           `json:"academic_year_id"`
	AcademicTermID string           `json:"academic_term_id,omitempty"`
	ClassID        string           `json:"class_id"`
	SectionID      string           `json:"section_id,omitempty"`
	SubjectID      string           `json:"subject_id"`
	TeacherID      string           `json:"teacher_id,omitempty"`
	PeriodID       string           `json:"period_id"`
	DayOfWeek      domain.DayOfWeek `json:"day_of_week"`
	RoomNumber     string           `json:"room_number,omitempty"`
}

func (s *AcademicService) CreatePeriod(ctx context.Context, schoolID string, dto CreatePeriodDTO) (*domain.TimetablePeriod, error) {
	if dto.Type == "" {
		dto.Type = domain.PeriodTypeLesson
	}
	if dto.DayOfWeek == "" {
		dto.DayOfWeek = domain.DayAll
	}

	period := &domain.TimetablePeriod{
		ID:           uuid.New().String(),
		SchoolID:     schoolID,
		Name:         dto.Name,
		PeriodNumber: dto.PeriodNumber,
		StartTime:    dto.StartTime,
		EndTime:      dto.EndTime,
		Type:         dto.Type,
		DayOfWeek:    dto.DayOfWeek,
		CreatedAt:    time.Now(),
		UpdatedAt:    time.Now(),
	}

	if err := period.Validate(); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.CreatePeriod(ctx, period); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventPeriodCreated, schoolID, domain.PeriodChangedPayload{
			PeriodID: period.ID, SchoolID: schoolID, Name: period.Name,
		})
	})
	if err != nil {
		return nil, err
	}
	return period, nil
}

func (s *AcademicService) GetPeriod(ctx context.Context, schoolID string, id string) (*domain.TimetablePeriod, error) {
	return s.repo.GetPeriod(ctx, schoolID, id)
}

func (s *AcademicService) ListPeriods(ctx context.Context, schoolID string, dayOfWeek string) ([]*domain.TimetablePeriod, error) {
	return s.repo.ListPeriods(ctx, schoolID, dayOfWeek)
}

func (s *AcademicService) UpdatePeriod(ctx context.Context, schoolID string, id string, dto UpdatePeriodDTO) (*domain.TimetablePeriod, error) {
	existing, err := s.repo.GetPeriod(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}

	if dto.Name != "" {
		existing.Name = dto.Name
	}
	if dto.PeriodNumber > 0 {
		existing.PeriodNumber = dto.PeriodNumber
	}
	if dto.StartTime != "" {
		existing.StartTime = dto.StartTime
	}
	if dto.EndTime != "" {
		existing.EndTime = dto.EndTime
	}
	if dto.Type != "" {
		existing.Type = dto.Type
	}
	if dto.DayOfWeek != "" {
		existing.DayOfWeek = dto.DayOfWeek
	}
	existing.UpdatedAt = time.Now()

	if err := existing.Validate(); err != nil {
		return nil, err
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.UpdatePeriod(ctx, existing); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventPeriodUpdated, schoolID, domain.PeriodChangedPayload{
			PeriodID: existing.ID, SchoolID: schoolID, Name: existing.Name,
		})
	})
	if err != nil {
		return nil, err
	}
	return existing, nil
}

func (s *AcademicService) DeletePeriod(ctx context.Context, schoolID string, id string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.DeletePeriod(ctx, schoolID, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventPeriodDeleted, schoolID, domain.PeriodChangedPayload{
			PeriodID: id, SchoolID: schoolID,
		})
	})
}

// -------------------------------------------------------------
// Timetable Slots & Conflict Resolution
// -------------------------------------------------------------

func checkSlotConflict(ctx context.Context, repo domain.AcademicRepository, slot *domain.TimetableSlot) error {
	conflict, err := repo.CheckSlotConflict(ctx, slot.SchoolID, string(slot.DayOfWeek), slot.PeriodID, slot.TeacherID, slot.RoomNumber, slot.ClassID, slot.SectionID, "")
	if err != nil {
		return fmt.Errorf("failed checking schedule conflicts: %w", err)
	}
	if conflict == nil || !conflict.HasConflict {
		return nil
	}
	switch conflict.ConflictType {
	case "TEACHER":
		return apperr.WithDetail(domain.ErrTeacherConflict, conflict.Message)
	case "ROOM":
		return apperr.WithDetail(domain.ErrRoomConflict, conflict.Message)
	case "CLASS":
		return apperr.WithDetail(domain.ErrClassSlotConflict, conflict.Message)
	default:
		return apperr.Newf("scheduling conflict detected: %s", conflict.Message)
	}
}

func (s *AcademicService) AssignSlot(ctx context.Context, schoolID string, dto AssignSlotDTO) (*domain.TimetableSlot, error) {
	if dto.DayOfWeek == "" {
		dto.DayOfWeek = domain.DayMonday
	}

	slot := &domain.TimetableSlot{
		ID:             uuid.New().String(),
		SchoolID:       schoolID,
		AcademicYearID: dto.AcademicYearID,
		AcademicTermID: dto.AcademicTermID,
		ClassID:        dto.ClassID,
		SectionID:      dto.SectionID,
		SubjectID:      dto.SubjectID,
		TeacherID:      dto.TeacherID,
		PeriodID:       dto.PeriodID,
		DayOfWeek:      dto.DayOfWeek,
		RoomNumber:     dto.RoomNumber,
		CreatedAt:      time.Now(),
		UpdatedAt:      time.Now(),
	}

	if err := slot.Validate(); err != nil {
		return nil, err
	}

	if err := s.checkStaff(ctx, schoolID, slot.TeacherID); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.LockParents(ctx, schoolID, domain.ParentRefs{
			AcademicYearID: slot.AcademicYearID, TermID: slot.AcademicTermID, ClassID: slot.ClassID,
			SectionID: slot.SectionID, SubjectID: slot.SubjectID, PeriodID: slot.PeriodID,
		}); err != nil {
			return err
		}
		// The conflict check reads only records the parent check has already accepted.
		if err := checkSlotConflict(ctx, txRepo, slot); err != nil {
			return err
		}
		if err := txRepo.CreateSlot(ctx, slot); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventSlotAssigned, schoolID, domain.SlotChangedPayload{
			SlotID: slot.ID, SchoolID: schoolID, ClassID: slot.ClassID, SubjectID: slot.SubjectID, TeacherID: slot.TeacherID,
		})
	})
	if err != nil {
		return nil, err
	}

	// Return populated slot
	populated, err := s.repo.GetSlot(ctx, schoolID, slot.ID)
	if err == nil {
		return populated, nil
	}
	return slot, nil
}

func (s *AcademicService) GetSlot(ctx context.Context, schoolID string, id string) (*domain.TimetableSlot, error) {
	return s.repo.GetSlot(ctx, schoolID, id)
}

func (s *AcademicService) ListSlots(ctx context.Context, schoolID string, classID string, sectionID string, teacherID string, dayOfWeek string) ([]*domain.TimetableSlot, error) {
	return s.repo.ListSlots(ctx, schoolID, classID, sectionID, teacherID, dayOfWeek)
}

func (s *AcademicService) DeleteSlot(ctx context.Context, schoolID string, id string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.DeleteSlot(ctx, schoolID, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventSlotDeleted, schoolID, domain.SlotChangedPayload{
			SlotID: id, SchoolID: schoolID,
		})
	})
}

// -------------------------------------------------------------
// Schedule Aggregations & Grid Views
// -------------------------------------------------------------

func (s *AcademicService) GetClassTimetableGrid(ctx context.Context, schoolID string, classID string, sectionID string) (*domain.TimetableGrid, error) {
	class, err := s.repo.GetClass(ctx, schoolID, classID)
	if err != nil {
		return nil, fmt.Errorf("class not found: %w", err)
	}

	var sectionName string
	if sectionID != "" {
		sec, secErr := s.repo.GetSection(ctx, schoolID, sectionID)
		if secErr == nil && sec != nil {
			sectionName = sec.Name
		}
	}

	periods, err := s.repo.ListPeriods(ctx, schoolID, "")
	if err != nil {
		return nil, fmt.Errorf("failed fetching periods: %w", err)
	}

	slots, err := s.repo.ListSlots(ctx, schoolID, classID, sectionID, "", "")
	if err != nil {
		return nil, fmt.Errorf("failed fetching timetable slots: %w", err)
	}

	days := []domain.DayOfWeek{
		domain.DayMonday,
		domain.DayTuesday,
		domain.DayWednesday,
		domain.DayThursday,
		domain.DayFriday,
		domain.DaySaturday,
	}

	schedule := make(map[domain.DayOfWeek][]*domain.TimetableSlot)
	for _, d := range days {
		schedule[d] = make([]*domain.TimetableSlot, 0)
	}

	for _, slot := range slots {
		schedule[slot.DayOfWeek] = append(schedule[slot.DayOfWeek], slot)
	}

	return &domain.TimetableGrid{
		ClassID:     classID,
		ClassName:   class.Name,
		SectionID:   sectionID,
		SectionName: sectionName,
		Periods:     periods,
		Days:        days,
		Schedule:    schedule,
	}, nil
}

func (s *AcademicService) GetTeacherSchedule(ctx context.Context, schoolID string, teacherID string) (*domain.TeacherSchedule, error) {
	slots, err := s.repo.ListSlots(ctx, schoolID, "", "", teacherID, "")
	if err != nil {
		return nil, fmt.Errorf("failed fetching teacher timetable slots: %w", err)
	}

	return &domain.TeacherSchedule{
		TeacherID:    teacherID,
		TotalPeriods: len(slots),
		Slots:        slots,
	}, nil
}

// -------------------------------------------------------------
// Lesson Plans & Curriculum Tracking
// -------------------------------------------------------------

func (s *AcademicService) CreateLessonPlan(ctx context.Context, schoolID string, dto CreateLessonPlanDTO) (*domain.LessonPlan, error) {
	if dto.DurationPeriods <= 0 {
		dto.DurationPeriods = 1
	}

	plan := &domain.LessonPlan{
		ID:                   uuid.New().String(),
		SchoolID:             schoolID,
		TeacherID:            dto.TeacherID,
		AcademicYearID:       dto.AcademicYearID,
		ClassID:              dto.ClassID,
		SectionID:            dto.SectionID,
		SubjectID:            dto.SubjectID,
		Title:                dto.Title,
		UnitChapter:          dto.UnitChapter,
		Topic:                dto.Topic,
		LearningObjectives:   dto.LearningObjectives,
		PlannedActivities:    dto.PlannedActivities,
		ResourcesNeeded:      dto.ResourcesNeeded,
		DurationPeriods:      dto.DurationPeriods,
		TargetDate:           dto.TargetDate,
		Status:               domain.LessonPlanStatusPlanned,
		CompletionPercentage: 0,
		CreatedAt:            time.Now(),
		UpdatedAt:            time.Now(),
	}

	if err := plan.Validate(); err != nil {
		return nil, err
	}

	if err := s.checkStaff(ctx, schoolID, plan.TeacherID); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.LockParents(ctx, schoolID, domain.ParentRefs{
			AcademicYearID: plan.AcademicYearID, ClassID: plan.ClassID, SectionID: plan.SectionID, SubjectID: plan.SubjectID,
		}); err != nil {
			return err
		}
		if err := txRepo.CreateLessonPlan(ctx, plan); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventLessonPlanCreated, schoolID, domain.LessonPlanChangedPayload{
			LessonPlanID: plan.ID, SchoolID: schoolID, TeacherID: plan.TeacherID, Status: string(plan.Status),
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetLessonPlan(ctx, schoolID, plan.ID)
}

func (s *AcademicService) GetLessonPlan(ctx context.Context, schoolID string, id string) (*domain.LessonPlan, error) {
	return s.repo.GetLessonPlan(ctx, schoolID, id)
}

func (s *AcademicService) ListLessonPlans(ctx context.Context, schoolID string, teacherID string, classID string, subjectID string, status string) ([]*domain.LessonPlan, error) {
	return s.repo.ListLessonPlans(ctx, schoolID, teacherID, classID, subjectID, status)
}

func (s *AcademicService) UpdateLessonPlan(ctx context.Context, schoolID string, id string, dto UpdateLessonPlanDTO) (*domain.LessonPlan, error) {
	existing, err := s.repo.GetLessonPlan(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}

	if dto.Title != "" {
		existing.Title = dto.Title
	}
	if dto.UnitChapter != "" {
		existing.UnitChapter = dto.UnitChapter
	}
	if dto.Topic != "" {
		existing.Topic = dto.Topic
	}
	if dto.LearningObjectives != "" {
		existing.LearningObjectives = dto.LearningObjectives
	}
	if dto.PlannedActivities != "" {
		existing.PlannedActivities = dto.PlannedActivities
	}
	if dto.ResourcesNeeded != "" {
		existing.ResourcesNeeded = dto.ResourcesNeeded
	}
	if dto.DurationPeriods > 0 {
		existing.DurationPeriods = dto.DurationPeriods
	}
	if dto.TargetDate != nil {
		existing.TargetDate = dto.TargetDate
	}
	if dto.CompletedDate != nil {
		existing.CompletedDate = dto.CompletedDate
	}
	if dto.Status != "" {
		existing.Status = dto.Status
	}
	if dto.CompletionPercentage >= 0 {
		existing.CompletionPercentage = dto.CompletionPercentage
		if existing.CompletionPercentage == 100 && existing.Status != domain.LessonPlanStatusCompleted {
			existing.Status = domain.LessonPlanStatusCompleted
			now := time.Now()
			existing.CompletedDate = &now
		}
	}
	existing.UpdatedAt = time.Now()

	if err := existing.Validate(); err != nil {
		return nil, err
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateLessonPlan(ctx, existing); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventLessonPlanUpdated, schoolID, domain.LessonPlanChangedPayload{
			LessonPlanID: existing.ID, SchoolID: schoolID, TeacherID: existing.TeacherID, Status: string(existing.Status),
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetLessonPlan(ctx, schoolID, id)
}

func (s *AcademicService) DeleteLessonPlan(ctx context.Context, schoolID string, id string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.DeleteLessonPlan(ctx, schoolID, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventLessonPlanDeleted, schoolID, domain.LessonPlanChangedPayload{
			LessonPlanID: id, SchoolID: schoolID,
		})
	})
}

// -------------------------------------------------------------
// Study Materials & Digital Content
// -------------------------------------------------------------

func (s *AcademicService) CreateStudyMaterial(ctx context.Context, schoolID string, dto CreateStudyMaterialDTO) (*domain.StudyMaterial, error) {
	if dto.Status == "" {
		dto.Status = domain.MaterialStatusPublished
	}
	if dto.MaterialType == "" {
		dto.MaterialType = domain.MaterialTypeDocument
	}

	material := &domain.StudyMaterial{
		ID:            uuid.New().String(),
		SchoolID:      schoolID,
		TeacherID:     dto.TeacherID,
		ClassID:       dto.ClassID,
		SectionID:     dto.SectionID,
		SubjectID:     dto.SubjectID,
		LessonPlanID:  dto.LessonPlanID,
		Title:         dto.Title,
		Description:   dto.Description,
		MaterialType:  dto.MaterialType,
		FileURL:       dto.FileURL,
		FileSizeBytes: dto.FileSizeBytes,
		MimeType:      dto.MimeType,
		UnitChapter:   dto.UnitChapter,
		Topic:         dto.Topic,
		Status:        dto.Status,
		PublishAt:     dto.PublishAt,
		DownloadCount: 0,
		CreatedAt:     time.Now(),
		UpdatedAt:     time.Now(),
	}

	if err := material.Validate(); err != nil {
		return nil, err
	}

	if err := s.checkStaff(ctx, schoolID, material.TeacherID); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.LockParents(ctx, schoolID, domain.ParentRefs{
			ClassID: material.ClassID, SectionID: material.SectionID, SubjectID: material.SubjectID, LessonPlanID: material.LessonPlanID,
		}); err != nil {
			return err
		}
		if err := txRepo.CreateStudyMaterial(ctx, material); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventStudyMaterialCreated, schoolID, domain.StudyMaterialChangedPayload{
			StudyMaterialID: material.ID, SchoolID: schoolID, TeacherID: material.TeacherID, Title: material.Title,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetStudyMaterial(ctx, schoolID, material.ID)
}

func (s *AcademicService) GetStudyMaterial(ctx context.Context, schoolID string, id string) (*domain.StudyMaterial, error) {
	mat, err := s.repo.GetStudyMaterial(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}
	_ = s.repo.IncrementMaterialDownloadCount(ctx, schoolID, id)
	mat.DownloadCount++
	return mat, nil
}

func (s *AcademicService) ListStudyMaterials(ctx context.Context, schoolID string, teacherID string, classID string, subjectID string, status string) ([]*domain.StudyMaterial, error) {
	return s.repo.ListStudyMaterials(ctx, schoolID, teacherID, classID, subjectID, status)
}

func (s *AcademicService) UpdateStudyMaterial(ctx context.Context, schoolID string, id string, dto UpdateStudyMaterialDTO) (*domain.StudyMaterial, error) {
	existing, err := s.repo.GetStudyMaterial(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}

	if dto.Title != "" {
		existing.Title = dto.Title
	}
	if dto.Description != "" {
		existing.Description = dto.Description
	}
	if dto.MaterialType != "" {
		existing.MaterialType = dto.MaterialType
	}
	if dto.FileURL != "" {
		existing.FileURL = dto.FileURL
	}
	if dto.FileSizeBytes > 0 {
		existing.FileSizeBytes = dto.FileSizeBytes
	}
	if dto.MimeType != "" {
		existing.MimeType = dto.MimeType
	}
	if dto.UnitChapter != "" {
		existing.UnitChapter = dto.UnitChapter
	}
	if dto.Topic != "" {
		existing.Topic = dto.Topic
	}
	if dto.Status != "" {
		existing.Status = dto.Status
	}
	if dto.PublishAt != nil {
		existing.PublishAt = dto.PublishAt
	}
	existing.UpdatedAt = time.Now()

	if err := existing.Validate(); err != nil {
		return nil, err
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateStudyMaterial(ctx, existing); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventStudyMaterialUpdated, schoolID, domain.StudyMaterialChangedPayload{
			StudyMaterialID: existing.ID, SchoolID: schoolID, TeacherID: existing.TeacherID, Title: existing.Title,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetStudyMaterial(ctx, schoolID, id)
}

func (s *AcademicService) DeleteStudyMaterial(ctx context.Context, schoolID string, id string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.DeleteStudyMaterial(ctx, schoolID, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventStudyMaterialDeleted, schoolID, domain.StudyMaterialChangedPayload{
			StudyMaterialID: id, SchoolID: schoolID,
		})
	})
}

// -------------------------------------------------------------
// Teacher Academic Dashboard Aggregator
// -------------------------------------------------------------

func (s *AcademicService) GetTeacherDashboard(ctx context.Context, schoolID string, teacherID string, targetDate time.Time) (*domain.TeacherDashboard, error) {
	if targetDate.IsZero() {
		targetDate = time.Now()
	}

	// 1. Calculate DayOfWeek
	weekday := targetDate.Weekday()
	var day domain.DayOfWeek
	switch weekday {
	case time.Monday:
		day = domain.DayMonday
	case time.Tuesday:
		day = domain.DayTuesday
	case time.Wednesday:
		day = domain.DayWednesday
	case time.Thursday:
		day = domain.DayThursday
	case time.Friday:
		day = domain.DayFriday
	case time.Saturday:
		day = domain.DaySaturday
	default:
		day = domain.DayMonday
	}

	// 2. Fetch all periods and slots for this teacher
	allPeriods, err := s.repo.ListPeriods(ctx, schoolID, "")
	if err != nil {
		return nil, fmt.Errorf("failed fetching periods: %w", err)
	}

	slots, err := s.repo.ListSlots(ctx, schoolID, "", "", teacherID, string(day))
	if err != nil {
		return nil, fmt.Errorf("failed fetching teacher slots: %w", err)
	}

	periodMap := make(map[string]*domain.TimetablePeriod)
	for _, p := range allPeriods {
		periodMap[p.ID] = p
	}

	var todayPeriods []domain.TeacherScheduleSlot
	var currentPeriod, nextPeriod *domain.TeacherScheduleSlot

	currentTimeStr := targetDate.Format("15:04")

	for _, slot := range slots {
		p, exists := periodMap[slot.PeriodID]
		pName := slot.PeriodName
		pNum := slot.PeriodNumber
		startTime := slot.StartTime
		endTime := slot.EndTime

		if exists {
			pName = p.Name
			pNum = p.PeriodNumber
			startTime = p.StartTime
			endTime = p.EndTime
		}

		schedSlot := domain.TeacherScheduleSlot{
			SlotID:       slot.ID,
			DayOfWeek:    slot.DayOfWeek,
			PeriodID:     slot.PeriodID,
			PeriodName:   pName,
			PeriodNumber: pNum,
			StartTime:    startTime,
			EndTime:      endTime,
			ClassID:      slot.ClassID,
			ClassName:    slot.ClassName,
			SectionID:    slot.SectionID,
			SectionName:  slot.SectionName,
			SubjectID:    slot.SubjectID,
			SubjectCode:  slot.SubjectCode,
			SubjectName:  slot.SubjectName,
			RoomNumber:   slot.RoomNumber,
		}
		todayPeriods = append(todayPeriods, schedSlot)

		// Check if current period
		if startTime <= currentTimeStr && currentTimeStr <= endTime && currentPeriod == nil {
			cur := schedSlot
			currentPeriod = &cur
		} else if startTime > currentTimeStr && nextPeriod == nil {
			nxt := schedSlot
			nextPeriod = &nxt
		}
	}

	// 3. Fetch Lesson Plans for this teacher and calculate syllabus progress
	plans, err := s.repo.ListLessonPlans(ctx, schoolID, teacherID, "", "", "")
	if err != nil {
		plans = []*domain.LessonPlan{}
	}

	type subjProgressAccumulator struct {
		SubjectName string
		ClassName   string
		ClassID     string
		Total       int
		Completed   int
		TotalPct    int
	}
	progressMap := make(map[string]*subjProgressAccumulator)

	for _, lp := range plans {
		key := lp.SubjectID + ":" + lp.ClassID
		acc, ok := progressMap[key]
		if !ok {
			acc = &subjProgressAccumulator{
				SubjectName: lp.SubjectName,
				ClassID:     lp.ClassID,
				ClassName:   lp.ClassName,
			}
			progressMap[key] = acc
		}
		acc.Total++
		acc.TotalPct += lp.CompletionPercentage
		if lp.Status == domain.LessonPlanStatusCompleted || lp.CompletionPercentage >= 100 {
			acc.Completed++
		}
	}

	var syllabusProgress []domain.SyllabusSubjectProgress
	for subjIDClassID, acc := range progressMap {
		var subjID string
		for i, c := range subjIDClassID {
			if c == ':' {
				subjID = subjIDClassID[:i]
				break
			}
		}
		avgPct := 0.0
		if acc.Total > 0 {
			avgPct = float64(acc.TotalPct) / float64(acc.Total)
		}
		syllabusProgress = append(syllabusProgress, domain.SyllabusSubjectProgress{
			SubjectID:            subjID,
			SubjectName:          acc.SubjectName,
			ClassID:              acc.ClassID,
			ClassName:            acc.ClassName,
			TotalLessonPlans:     acc.Total,
			CompletedLessonPlans: acc.Completed,
			CompletionPercentage: avgPct,
		})
	}

	// 4. Fetch study materials published by this teacher
	materials, err := s.repo.ListStudyMaterials(ctx, schoolID, teacherID, "", "", "")
	if err != nil {
		materials = []*domain.StudyMaterial{}
	}

	return &domain.TeacherDashboard{
		TeacherID:            teacherID,
		TeacherName:          "",
		Date:                 targetDate.Format("2006-01-02"),
		DayOfWeek:            day,
		TodayPeriods:         todayPeriods,
		CurrentPeriod:        currentPeriod,
		NextPeriod:           nextPeriod,
		TotalTodayClasses:    len(todayPeriods),
		TotalLessonPlans:     len(plans),
		TotalStudyMaterials:  len(materials),
		SyllabusProgress:     syllabusProgress,
		PendingUngradedCount: 0,
	}, nil
}
