package service

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/academic/domain"
)

// -------------------------------------------------------------
// Study Materials & Digital Content
// -------------------------------------------------------------

// CreateStudyMaterial adds a material. A teacher adds one only in their own name, for a class they
// teach the subject in (a material with no class is the school admin's), and may link only their own
// lesson plan.
func (s *AcademicService) CreateStudyMaterial(ctx context.Context, schoolID string, caller Caller, dto CreateStudyMaterialDTO) (*domain.StudyMaterial, error) {
	teacherID, staffID, err := s.authorFor(ctx, schoolID, caller, dto.TeacherID, dto.ClassID, dto.SectionID, dto.SubjectID)
	if err != nil {
		return nil, err
	}
	dto.TeacherID = teacherID
	if staffID != "" && dto.LessonPlanID != "" {
		plan, err := s.repo.GetLessonPlan(ctx, schoolID, dto.LessonPlanID)
		switch {
		case errors.Is(err, domain.ErrLessonPlanNotFound):
			return nil, domain.ErrNotLessonAuthor
		case err != nil:
			return nil, err
		case plan.TeacherID != staffID:
			return nil, domain.ErrNotLessonAuthor
		}
	}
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

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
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

// GetStudyMaterial returns the material and counts the read. A school admin reads any material of
// the school, a teacher only their own, and students and parents only visible ones (filtered in SQL);
// anything else is domain.ErrMaterialNotFound.
func (s *AcademicService) GetStudyMaterial(ctx context.Context, schoolID string, caller Caller, id string) (*domain.StudyMaterial, error) {
	acc, err := s.accessOf(ctx, schoolID, caller)
	if err != nil {
		return nil, err
	}
	var mat *domain.StudyMaterial
	if acc.kind == accessLearner {
		mat, err = s.repo.GetVisibleStudyMaterial(ctx, schoolID, id)
	} else {
		mat, err = s.ownedStudyMaterial(ctx, schoolID, acc, id)
	}
	if err != nil {
		return nil, err
	}
	_ = s.repo.IncrementMaterialDownloadCount(ctx, schoolID, id)
	mat.DownloadCount++
	return mat, nil
}

func (s *AcademicService) ownedStudyMaterial(ctx context.Context, schoolID string, acc access, id string) (*domain.StudyMaterial, error) {
	mat, err := s.repo.GetStudyMaterial(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}
	if !acc.owns(mat.TeacherID) {
		return nil, domain.ErrMaterialNotFound
	}
	return mat, nil
}

// ListStudyMaterials lists every material of the school for a school admin, only their own for a
// teacher (their teacherID filter is replaced), and only visible ones for students and parents (the
// status filter is ignored for them).
func (s *AcademicService) ListStudyMaterials(ctx context.Context, schoolID string, caller Caller, teacherID string, classID string, subjectID string, status string) ([]*domain.StudyMaterial, error) {
	acc, err := s.accessOf(ctx, schoolID, caller)
	if err != nil {
		return nil, err
	}
	switch acc.kind {
	case accessAll:
		return s.repo.ListStudyMaterials(ctx, schoolID, teacherID, classID, subjectID, status)
	case accessOwn:
		if acc.staffID == "" {
			return []*domain.StudyMaterial{}, nil
		}
		return s.repo.ListStudyMaterials(ctx, schoolID, acc.staffID, classID, subjectID, status)
	default:
		return s.repo.ListVisibleStudyMaterials(ctx, schoolID, teacherID, classID, subjectID)
	}
}

func (s *AcademicService) UpdateStudyMaterial(ctx context.Context, schoolID string, caller Caller, id string, dto UpdateStudyMaterialDTO) (*domain.StudyMaterial, error) {
	acc, err := s.accessOf(ctx, schoolID, caller)
	if err != nil {
		return nil, err
	}
	existing, err := s.ownedStudyMaterial(ctx, schoolID, acc, id)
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

func (s *AcademicService) DeleteStudyMaterial(ctx context.Context, schoolID string, caller Caller, id string) error {
	acc, err := s.accessOf(ctx, schoolID, caller)
	if err != nil {
		return err
	}
	if _, err := s.ownedStudyMaterial(ctx, schoolID, acc, id); err != nil {
		return err
	}
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.DeleteStudyMaterial(ctx, schoolID, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventStudyMaterialDeleted, schoolID, domain.StudyMaterialChangedPayload{
			StudyMaterialID: id, SchoolID: schoolID,
		})
	})
}
