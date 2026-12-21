package infrastructure

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/academic/domain"
)

// -------------------------------------------------------------
// Lesson Plans & Curriculum Progress
// -------------------------------------------------------------

func (r *PostgresAcademicRepository) CreateLessonPlan(ctx context.Context, plan *domain.LessonPlan) error {
	query := `
		INSERT INTO lesson_plans (
			id, school_id, teacher_id, academic_year_id, class_id, section_id,
			subject_id, title, unit_chapter, topic, learning_objectives,
			planned_activities, resources_needed, duration_periods,
			target_date, completed_date, status, completion_percentage,
			created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20)
	`
	var sectionID *string
	if plan.SectionID != "" {
		sectionID = &plan.SectionID
	}

	_, err := r.db.Exec(ctx, query,
		plan.ID, plan.SchoolID, plan.TeacherID, plan.AcademicYearID, plan.ClassID, sectionID,
		plan.SubjectID, plan.Title, plan.UnitChapter, plan.Topic, plan.LearningObjectives,
		plan.PlannedActivities, plan.ResourcesNeeded, plan.DurationPeriods,
		plan.TargetDate, plan.CompletedDate, string(plan.Status), plan.CompletionPercentage,
		plan.CreatedAt, plan.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert lesson plan: %w", err)
	}
	return nil
}

func (r *PostgresAcademicRepository) GetLessonPlan(ctx context.Context, schoolID string, id string) (*domain.LessonPlan, error) {
	query := `
		SELECT 
			lp.id, lp.school_id, lp.teacher_id, lp.academic_year_id,
			lp.class_id, c.name, COALESCE(lp.section_id, ''), COALESCE(sec.name, ''),
			lp.subject_id, sub.name, sub.name_km, lp.title, COALESCE(lp.unit_chapter, ''),
			COALESCE(lp.topic, ''), COALESCE(lp.learning_objectives, ''),
			COALESCE(lp.planned_activities, ''), COALESCE(lp.resources_needed, ''),
			lp.duration_periods, lp.target_date, lp.completed_date,
			lp.status, lp.completion_percentage, lp.created_at, lp.updated_at
		FROM lesson_plans lp
		INNER JOIN classes c ON lp.class_id = c.id
		LEFT JOIN sections sec ON lp.section_id = sec.id
		INNER JOIN subjects sub ON lp.subject_id = sub.id
		WHERE lp.id = $1 AND lp.school_id = $2
	`
	var lp domain.LessonPlan
	var statusStr string

	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&lp.ID, &lp.SchoolID, &lp.TeacherID, &lp.AcademicYearID,
		&lp.ClassID, &lp.ClassName, &lp.SectionID, &lp.SectionName,
		&lp.SubjectID, &lp.SubjectName, &lp.SubjectNameKm, &lp.Title, &lp.UnitChapter,
		&lp.Topic, &lp.LearningObjectives,
		&lp.PlannedActivities, &lp.ResourcesNeeded,
		&lp.DurationPeriods, &lp.TargetDate, &lp.CompletedDate,
		&statusStr, &lp.CompletionPercentage, &lp.CreatedAt, &lp.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrLessonPlanNotFound
		}
		return nil, fmt.Errorf("failed to get lesson plan: %w", err)
	}
	lp.Status = domain.LessonPlanStatus(statusStr)
	return &lp, nil
}

func (r *PostgresAcademicRepository) ListLessonPlans(ctx context.Context, schoolID string, teacherID string, classID string, subjectID string, status string) ([]*domain.LessonPlan, error) {
	query := `
		SELECT 
			lp.id, lp.school_id, lp.teacher_id, lp.academic_year_id,
			lp.class_id, c.name, COALESCE(lp.section_id, ''), COALESCE(sec.name, ''),
			lp.subject_id, sub.name, sub.name_km, lp.title, COALESCE(lp.unit_chapter, ''),
			COALESCE(lp.topic, ''), COALESCE(lp.learning_objectives, ''),
			COALESCE(lp.planned_activities, ''), COALESCE(lp.resources_needed, ''),
			lp.duration_periods, lp.target_date, lp.completed_date,
			lp.status, lp.completion_percentage, lp.created_at, lp.updated_at
		FROM lesson_plans lp
		INNER JOIN classes c ON lp.class_id = c.id
		LEFT JOIN sections sec ON lp.section_id = sec.id
		INNER JOIN subjects sub ON lp.subject_id = sub.id
		WHERE lp.school_id = $1
		  AND (lp.teacher_id = $2 OR $2 = '')
		  AND (lp.class_id = $3 OR $3 = '')
		  AND (lp.subject_id = $4 OR $4 = '')
		  AND (lp.status = $5 OR $5 = '')
		ORDER BY lp.target_date ASC NULLS LAST, lp.created_at DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, teacherID, classID, subjectID, status)
	if err != nil {
		return nil, fmt.Errorf("failed to query lesson plans: %w", err)
	}
	defer rows.Close()

	var list []*domain.LessonPlan
	for rows.Next() {
		var lp domain.LessonPlan
		var statusStr string
		if err := rows.Scan(
			&lp.ID, &lp.SchoolID, &lp.TeacherID, &lp.AcademicYearID,
			&lp.ClassID, &lp.ClassName, &lp.SectionID, &lp.SectionName,
			&lp.SubjectID, &lp.SubjectName, &lp.SubjectNameKm, &lp.Title, &lp.UnitChapter,
			&lp.Topic, &lp.LearningObjectives,
			&lp.PlannedActivities, &lp.ResourcesNeeded,
			&lp.DurationPeriods, &lp.TargetDate, &lp.CompletedDate,
			&statusStr, &lp.CompletionPercentage, &lp.CreatedAt, &lp.UpdatedAt,
		); err != nil {
			return nil, err
		}
		lp.Status = domain.LessonPlanStatus(statusStr)
		list = append(list, &lp)
	}
	return list, nil
}

func (r *PostgresAcademicRepository) UpdateLessonPlan(ctx context.Context, plan *domain.LessonPlan) error {
	query := `
		UPDATE lesson_plans
		SET title = $2, unit_chapter = $3, topic = $4, learning_objectives = $5,
		    planned_activities = $6, resources_needed = $7, duration_periods = $8,
		    target_date = $9, completed_date = $10, status = $11,
		    completion_percentage = $12, updated_at = NOW()
		WHERE id = $1 AND school_id = $13
	`
	tag, err := r.db.Exec(ctx, query,
		plan.ID, plan.Title, plan.UnitChapter, plan.Topic, plan.LearningObjectives,
		plan.PlannedActivities, plan.ResourcesNeeded, plan.DurationPeriods,
		plan.TargetDate, plan.CompletedDate, string(plan.Status),
		plan.CompletionPercentage, plan.SchoolID,
	)
	if err != nil {
		return fmt.Errorf("failed to update lesson plan: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrLessonPlanNotFound
	}
	return nil
}

func (r *PostgresAcademicRepository) DeleteLessonPlan(ctx context.Context, schoolID string, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM lesson_plans WHERE id = $1 AND school_id = $2`, id, schoolID)
	if err != nil {
		return fmt.Errorf("failed to delete lesson plan: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrLessonPlanNotFound
	}
	return nil
}
