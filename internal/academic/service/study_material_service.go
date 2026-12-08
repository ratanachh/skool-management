package service

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/academic/domain"
)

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
