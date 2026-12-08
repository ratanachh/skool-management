package service

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/academic/domain"
)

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
