package service

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/academic/domain"
)

// -------------------------------------------------------------
// Classes & Sections
// -------------------------------------------------------------

func (s *AcademicService) ListClasses(ctx context.Context, schoolID string) ([]*domain.GradeClass, error) {
	return s.repo.ListClasses(ctx, schoolID)
}

func (s *AcademicService) GetClass(ctx context.Context, schoolID string, id string) (*domain.GradeClass, error) {
	return s.repo.GetClass(ctx, schoolID, id)
}

func (s *AcademicService) CreateClass(ctx context.Context, schoolID string, actorID string, dto CreateClassDTO) (*domain.GradeClass, error) {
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
			ActorUserID: actorID,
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

func (s *AcademicService) CreateSection(ctx context.Context, schoolID string, actorID string, dto CreateSectionDTO) (*domain.Section, error) {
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
			ActorUserID: actorID,
		})
	})
	if err != nil {
		return nil, err
	}
	return section, nil
}
