package infrastructure

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ratanachh/skool-management/internal/member/domain"
)

// -------------------------------------------------------------
// Student Progressions & Promotions
// -------------------------------------------------------------

func (r *PostgresMemberRepository) RecordProgression(ctx context.Context, progression *domain.StudentProgression) error {
	query := `
		INSERT INTO student_progressions (
			id, school_id, student_id, from_academic_year_id, to_academic_year_id,
			from_class_id, to_class_id, from_section_id, to_section_id, action, notes,
			processed_by, created_at
		)
		SELECT $1::text, $2::text, $3::text, $4::text, $5::text, $6::text, $7::text, $8::text, $9::text,
		       $10::text, $11::text, $12::text, $13::timestamptz
		WHERE EXISTS (SELECT 1 FROM students WHERE id = $3 AND school_id = $2)
	`
	var fromYear, toYear, fromClass, toClass, fromSec, toSec, processedBy *string
	if progression.FromAcademicYearID != "" {
		fromYear = &progression.FromAcademicYearID
	}
	if progression.ToAcademicYearID != "" {
		toYear = &progression.ToAcademicYearID
	}
	if progression.FromClassID != "" {
		fromClass = &progression.FromClassID
	}
	if progression.ToClassID != "" {
		toClass = &progression.ToClassID
	}
	if progression.FromSectionID != "" {
		fromSec = &progression.FromSectionID
	}
	if progression.ToSectionID != "" {
		toSec = &progression.ToSectionID
	}
	if progression.ProcessedBy != "" {
		processedBy = &progression.ProcessedBy
	}

	// The row is written only for a student of the progression's school: inside a batch's
	// transaction, one foreign or unknown ID fails the whole batch.
	tag, err := r.db.Exec(ctx, query,
		progression.ID, progression.SchoolID, progression.StudentID, fromYear, toYear,
		fromClass, toClass, fromSec, toSec, string(progression.Action), progression.Notes,
		processedBy, progression.CreatedAt,
	)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "uq_student_progression_promoted_year" {
		return domain.ErrAlreadyPromoted
	}
	if err != nil {
		return fmt.Errorf("failed to record student progression: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrStudentNotFound
	}
	return nil
}

func (r *PostgresMemberRepository) ListStudentProgressions(ctx context.Context, schoolID string, studentID string) ([]*domain.StudentProgression, error) {
	query := `
		SELECT 
			sp.id, sp.school_id, sp.student_id, (s.first_name || ' ' || s.last_name) AS student_name,
			COALESCE(sp.from_academic_year_id, ''), COALESCE(sp.to_academic_year_id, ''),
			COALESCE(sp.from_class_id, ''), COALESCE(sp.to_class_id, ''),
			COALESCE(sp.from_section_id, ''), COALESCE(sp.to_section_id, ''),
			sp.action, COALESCE(sp.notes, ''), COALESCE(sp.processed_by, ''), sp.created_at
		FROM student_progressions sp
		INNER JOIN students s ON sp.student_id = s.id AND s.school_id = sp.school_id
		WHERE sp.student_id = $1 AND sp.school_id = $2
		ORDER BY sp.created_at DESC
	`
	rows, err := r.db.Query(ctx, query, studentID, schoolID)
	if err != nil {
		return nil, fmt.Errorf("failed to list student progressions: %w", err)
	}
	defer rows.Close()

	var list []*domain.StudentProgression
	for rows.Next() {
		var sp domain.StudentProgression
		var actionStr string

		if err := rows.Scan(
			&sp.ID, &sp.SchoolID, &sp.StudentID, &sp.StudentName,
			&sp.FromAcademicYearID, &sp.ToAcademicYearID,
			&sp.FromClassID, &sp.ToClassID,
			&sp.FromSectionID, &sp.ToSectionID,
			&actionStr, &sp.Notes, &sp.ProcessedBy, &sp.CreatedAt,
		); err != nil {
			return nil, err
		}

		sp.Action = domain.ProgressionAction(actionStr)
		list = append(list, &sp)
	}
	return list, nil
}
