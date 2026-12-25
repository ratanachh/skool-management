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

// ListSubjects returns the school's subjects; archived ones only when includeArchived (the setup page),
// since every picker offers active subjects only.
func (s *AcademicService) ListSubjects(ctx context.Context, schoolID string, includeArchived bool) ([]*domain.Subject, error) {
	return s.repo.ListSubjects(ctx, schoolID, includeArchived)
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

func (s *AcademicService) CreateSubject(ctx context.Context, schoolID string, actorID string, dto CreateSubjectDTO) (*domain.Subject, error) {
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
		NameKm:        strings.TrimSpace(dto.NameKm),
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
			ActorUserID: actorID,
		})
	})
	if err != nil {
		return nil, err
	}
	return subject, nil
}

// UpdateSubject replaces a subject's code and name, trimmed, and its Khmer name when the body names
// it (trimmed; "" clears it); no other field changes. An edit that changes no stored value writes
// nothing and publishes no event. A code another
// subject of the school has is ErrDuplicateSubjectCode (the code rule is the database's unique key, so
// an unchanged code never conflicts). An unknown or other school's ID is ErrSubjectNotFound.
func (s *AcademicService) UpdateSubject(ctx context.Context, schoolID string, actorID string, id string, dto UpdateSubjectDTO) (*domain.Subject, error) {
	var saved *domain.Subject
	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		old, err := txRepo.GetSubject(ctx, schoolID, id)
		if err != nil {
			return err
		}
		subject := *old
		subject.Code = strings.TrimSpace(dto.Code)
		subject.Name = strings.TrimSpace(dto.Name)
		if dto.NameKm != nil {
			subject.NameKm = strings.TrimSpace(*dto.NameKm)
		}
		if err := subject.ValidateEdit(); err != nil {
			return err
		}
		if subject.Code == old.Code && subject.Name == old.Name && subject.NameKm == old.NameKm {
			// Nothing stored changes: no write and no update event.
			saved = old
			return nil
		}
		if err := txRepo.UpdateSubjectNames(ctx, schoolID, id, subject.Code, subject.Name, subject.NameKm); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, domain.EventSubjectUpdated, schoolID, domain.SubjectUpdatedPayload{
			SubjectID: id, SchoolID: schoolID,
			ActorUserID: actorID,
		}); err != nil {
			return err
		}
		saved, err = txRepo.GetSubject(ctx, schoolID, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return saved, nil
}

// ArchiveSubject archives a subject of the school: it stays readable and keeps every existing use, but
// no new mapping, slot, lesson plan or study material may name it. Archiving an archived subject
// changes nothing and publishes nothing. An unknown or other school's ID is ErrSubjectNotFound.
func (s *AcademicService) ArchiveSubject(ctx context.Context, schoolID string, actorID string, id string) (*domain.Subject, error) {
	return s.setSubjectArchived(ctx, schoolID, actorID, id, true)
}

// RestoreSubject makes an archived subject of the school active again; restoring an active subject
// changes nothing and publishes nothing. An unknown or other school's ID is ErrSubjectNotFound.
func (s *AcademicService) RestoreSubject(ctx context.Context, schoolID string, actorID string, id string) (*domain.Subject, error) {
	return s.setSubjectArchived(ctx, schoolID, actorID, id, false)
}

func (s *AcademicService) setSubjectArchived(ctx context.Context, schoolID string, actorID string, id string, archived bool) (*domain.Subject, error) {
	event := domain.EventSubjectRestored
	if archived {
		event = domain.EventSubjectArchived
	}
	var saved *domain.Subject
	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		changed, err := txRepo.SetSubjectArchived(ctx, schoolID, id, archived)
		if err != nil {
			return err
		}
		if changed {
			if err := s.publish(ctx, tx, event, schoolID, domain.SubjectUpdatedPayload{SubjectID: id, SchoolID: schoolID, ActorUserID: actorID}); err != nil {
				return err
			}
		}
		saved, err = txRepo.GetSubject(ctx, schoolID, id)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("set subject archived: %w", err)
	}
	return saved, nil
}

// -------------------------------------------------------------
// Curriculum / Class-Subject Mappings
// -------------------------------------------------------------

func (s *AcademicService) ListClassSubjectMappings(ctx context.Context, schoolID string, classID string, sectionID string) ([]*domain.ClassSubjectMapping, error) {
	return s.repo.ListClassSubjectMappings(ctx, schoolID, classID, sectionID)
}

func (s *AcademicService) AssignClassSubject(ctx context.Context, schoolID string, actorID string, dto AssignClassSubjectDTO) (*domain.ClassSubjectMapping, error) {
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
	if err := s.checkActiveTeacher(ctx, schoolID, teacherID); err != nil {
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
			ActorUserID: actorID,
		})
	})
	if err != nil {
		return nil, err
	}
	return mapping, nil
}

func (s *AcademicService) DeleteClassSubjectMapping(ctx context.Context, schoolID string, actorID string, id string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.DeleteMapping(ctx, schoolID, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventClassSubjectUnassigned, schoolID, domain.ClassSubjectMappingPayload{
			MappingID: id, SchoolID: schoolID,
			ActorUserID: actorID,
		})
	})
}
