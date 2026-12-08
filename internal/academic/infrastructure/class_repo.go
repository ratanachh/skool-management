package infrastructure

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/academic/domain"
)

// -------------------------------------------------------------
// Classes
// -------------------------------------------------------------

func (r *PostgresAcademicRepository) CreateClass(ctx context.Context, class *domain.GradeClass) error {
	query := `
		INSERT INTO classes (id, school_id, name, code, grade_level, description, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	`
	_, err := r.db.Exec(ctx, query,
		class.ID, class.SchoolID, class.Name, class.Code, class.GradeLevel, class.Description, class.CreatedAt, class.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert class: %w", err)
	}
	return nil
}

func (r *PostgresAcademicRepository) GetClass(ctx context.Context, schoolID string, id string) (*domain.GradeClass, error) {
	query := `
		SELECT id, school_id, name, code, grade_level, COALESCE(description, ''), created_at, updated_at
		FROM classes
		WHERE id = $1 AND school_id = $2
	`
	var c domain.GradeClass
	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&c.ID, &c.SchoolID, &c.Name, &c.Code, &c.GradeLevel, &c.Description, &c.CreatedAt, &c.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrClassNotFound
		}
		return nil, fmt.Errorf("failed to get class: %w", err)
	}
	return &c, nil
}

func (r *PostgresAcademicRepository) ListClasses(ctx context.Context, schoolID string) ([]*domain.GradeClass, error) {
	query := `
		SELECT id, school_id, name, code, grade_level, COALESCE(description, ''), created_at, updated_at
		FROM classes
		WHERE school_id = $1
		ORDER BY grade_level ASC, name ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID)
	if err != nil {
		return nil, fmt.Errorf("failed to list classes: %w", err)
	}
	defer rows.Close()

	var list []*domain.GradeClass
	for rows.Next() {
		var c domain.GradeClass
		if err := rows.Scan(&c.ID, &c.SchoolID, &c.Name, &c.Code, &c.GradeLevel, &c.Description, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		list = append(list, &c)
	}
	return list, nil
}

func (r *PostgresAcademicRepository) UpdateClass(ctx context.Context, class *domain.GradeClass) error {
	query := `
		UPDATE classes
		SET name = $2, code = $3, grade_level = $4, description = $5, updated_at = NOW()
		WHERE id = $1 AND school_id = $6
	`
	tag, err := r.db.Exec(ctx, query, class.ID, class.Name, class.Code, class.GradeLevel, class.Description, class.SchoolID)
	if err != nil {
		return fmt.Errorf("failed to update class: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrClassNotFound
	}
	return nil
}

// -------------------------------------------------------------
// Sections
// -------------------------------------------------------------

func (r *PostgresAcademicRepository) CreateSection(ctx context.Context, section *domain.Section) error {
	query := `
		INSERT INTO sections (id, school_id, class_id, name, capacity, room_number, head_teacher_id, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`
	_, err := r.db.Exec(ctx, query,
		section.ID, section.SchoolID, section.ClassID, section.Name, section.Capacity,
		section.RoomNumber, section.HeadTeacherID, section.CreatedAt, section.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert section: %w", err)
	}
	return nil
}

func (r *PostgresAcademicRepository) GetSection(ctx context.Context, schoolID string, id string) (*domain.Section, error) {
	query := `
		SELECT id, school_id, class_id, name, capacity, COALESCE(room_number, ''), COALESCE(head_teacher_id, ''), created_at, updated_at
		FROM sections
		WHERE id = $1 AND school_id = $2
	`
	var s domain.Section
	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&s.ID, &s.SchoolID, &s.ClassID, &s.Name, &s.Capacity, &s.RoomNumber, &s.HeadTeacherID, &s.CreatedAt, &s.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrSectionNotFound
		}
		return nil, fmt.Errorf("failed to get section: %w", err)
	}
	return &s, nil
}

func (r *PostgresAcademicRepository) ListSections(ctx context.Context, schoolID string, classID string) ([]*domain.Section, error) {
	query := `
		SELECT id, school_id, class_id, name, capacity, COALESCE(room_number, ''), COALESCE(head_teacher_id, ''), created_at, updated_at
		FROM sections
		WHERE school_id = $1 AND (class_id = $2 OR $2 = '')
		ORDER BY name ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, classID)
	if err != nil {
		return nil, fmt.Errorf("failed to list sections: %w", err)
	}
	defer rows.Close()

	var list []*domain.Section
	for rows.Next() {
		var s domain.Section
		if err := rows.Scan(&s.ID, &s.SchoolID, &s.ClassID, &s.Name, &s.Capacity, &s.RoomNumber, &s.HeadTeacherID, &s.CreatedAt, &s.UpdatedAt); err != nil {
			return nil, err
		}
		list = append(list, &s)
	}
	return list, nil
}

func (r *PostgresAcademicRepository) UpdateSection(ctx context.Context, section *domain.Section) error {
	query := `
		UPDATE sections
		SET name = $2, capacity = $3, room_number = $4, head_teacher_id = $5, updated_at = NOW()
		WHERE id = $1 AND school_id = $6
	`
	tag, err := r.db.Exec(ctx, query, section.ID, section.Name, section.Capacity, section.RoomNumber, section.HeadTeacherID, section.SchoolID)
	if err != nil {
		return fmt.Errorf("failed to update section: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrSectionNotFound
	}
	return nil
}
