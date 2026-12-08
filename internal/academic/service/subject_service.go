package service

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/pkg/apperr"
)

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
