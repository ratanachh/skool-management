package infrastructure

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/academic/domain"
)

// -------------------------------------------------------------
// Subjects Catalog
// -------------------------------------------------------------

// subjectCodeUnique keeps a subject code unique in its school (migration 000001).
const subjectCodeUnique = "uq_subjects_school_code"

func (r *PostgresAcademicRepository) CreateSubject(ctx context.Context, subject *domain.Subject) error {
	query := `
		INSERT INTO subjects (id, school_id, code, name, name_km, type, credit_hours, weekly_periods, pass_marks, max_marks, description, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
	`
	_, err := r.db.Exec(ctx, query,
		subject.ID, subject.SchoolID, subject.Code, subject.Name, subject.NameKm, string(subject.Type),
		subject.CreditHours, subject.WeeklyPeriods, subject.PassMarks, subject.MaxMarks,
		subject.Description, subject.CreatedAt, subject.UpdatedAt,
	)
	if err != nil {
		if constraint, ok := uniqueViolation(err); ok && constraint == subjectCodeUnique {
			return domain.ErrDuplicateSubjectCode
		}
		return fmt.Errorf("failed to insert subject: %w", err)
	}
	return nil
}

// subjectColumns are the columns scanSubject reads, in its order.
const subjectColumns = `id, school_id, code, name, name_km, type, credit_hours, weekly_periods, pass_marks, max_marks,
	COALESCE(description, ''), archived_at, created_at, updated_at`

// scanSubject reads one row of subjectColumns.
func scanSubject(row pgx.Row) (*domain.Subject, error) {
	var s domain.Subject
	var subType string
	if err := row.Scan(
		&s.ID, &s.SchoolID, &s.Code, &s.Name, &s.NameKm, &subType, &s.CreditHours, &s.WeeklyPeriods,
		&s.PassMarks, &s.MaxMarks, &s.Description, &s.ArchivedAt, &s.CreatedAt, &s.UpdatedAt,
	); err != nil {
		return nil, err
	}
	s.Type = domain.SubjectType(subType)
	return &s, nil
}

func (r *PostgresAcademicRepository) GetSubject(ctx context.Context, schoolID string, id string) (*domain.Subject, error) {
	s, err := scanSubject(r.db.QueryRow(ctx, `SELECT `+subjectColumns+` FROM subjects WHERE id = $1 AND school_id = $2`, id, schoolID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrSubjectNotFound
		}
		return nil, fmt.Errorf("failed to get subject: %w", err)
	}
	return s, nil
}

func (r *PostgresAcademicRepository) ListSubjects(ctx context.Context, schoolID string, includeArchived bool) ([]*domain.Subject, error) {
	query := `SELECT ` + subjectColumns + ` FROM subjects WHERE school_id = $1 AND ($2 OR archived_at IS NULL) ORDER BY code ASC`
	rows, err := r.db.Query(ctx, query, schoolID, includeArchived)
	if err != nil {
		return nil, fmt.Errorf("failed to list subjects: %w", err)
	}
	defer rows.Close()

	var list []*domain.Subject
	for rows.Next() {
		s, err := scanSubject(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan subject: %w", err)
		}
		list = append(list, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to list subjects: %w", err)
	}
	return list, nil
}

func (r *PostgresAcademicRepository) ListSubjectsByIDs(ctx context.Context, schoolID string, ids []string) ([]*domain.Subject, error) {
	// Archived subjects are included: they still name existing records (history, ADR-001).
	query := `SELECT ` + subjectColumns + ` FROM subjects WHERE school_id = $1 AND id = ANY($2) ORDER BY code ASC`
	rows, err := r.db.Query(ctx, query, schoolID, ids)
	if err != nil {
		return nil, fmt.Errorf("failed to list subjects by ids: %w", err)
	}
	defer rows.Close()

	list := []*domain.Subject{}
	for rows.Next() {
		s, err := scanSubject(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan subject: %w", err)
		}
		list = append(list, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to list subjects by ids: %w", err)
	}
	return list, nil
}

// UpdateSubjectNames sets the subject's code, name and Khmer name and stamps updated_at; no other column.
func (r *PostgresAcademicRepository) UpdateSubjectNames(ctx context.Context, schoolID string, id string, code string, name string, nameKm string) error {
	tag, err := r.db.Exec(ctx,
		`UPDATE subjects SET code = $3, name = $4, name_km = $5, updated_at = NOW() WHERE id = $1 AND school_id = $2`,
		id, schoolID, code, name, nameKm)
	if err != nil {
		if constraint, ok := uniqueViolation(err); ok && constraint == subjectCodeUnique {
			return domain.ErrDuplicateSubjectCode
		}
		return fmt.Errorf("failed to update subject: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrSubjectNotFound
	}
	return nil
}

// SetSubjectArchived stamps archived_at (archived) or clears it (restore), with updated_at, only when the
// state changes. The UPDATE takes the row lock that a create's FOR SHARE lock (LockParents) waits for,
// and the reverse, so an archive and a new use of the subject never interleave.
func (r *PostgresAcademicRepository) SetSubjectArchived(ctx context.Context, schoolID string, id string, archived bool) (bool, error) {
	if !domain.IsWellFormedID(id) {
		return false, domain.ErrSubjectNotFound
	}
	query := `UPDATE subjects SET archived_at = NOW(), updated_at = NOW() WHERE id = $1 AND school_id = $2 AND archived_at IS NULL`
	if !archived {
		query = `UPDATE subjects SET archived_at = NULL, updated_at = NOW() WHERE id = $1 AND school_id = $2 AND archived_at IS NOT NULL`
	}
	tag, err := r.db.Exec(ctx, query, id, schoolID)
	if err != nil {
		return false, fmt.Errorf("failed to set subject archived: %w", err)
	}
	if tag.RowsAffected() == 1 {
		return true, nil
	}
	// Nothing changed: either the subject is already in that state, or it is not the school's.
	var exists bool
	if err := r.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM subjects WHERE id = $1 AND school_id = $2)`, id, schoolID).Scan(&exists); err != nil {
		return false, fmt.Errorf("failed to find subject: %w", err)
	}
	if !exists {
		return false, domain.ErrSubjectNotFound
	}
	return false, nil
}

// -------------------------------------------------------------
// Class-Subject Curriculum Mappings
// -------------------------------------------------------------

func (r *PostgresAcademicRepository) CreateClassSubjectMapping(ctx context.Context, mapping *domain.ClassSubjectMapping) error {
	query := `
		INSERT INTO class_subject_mappings (id, school_id, class_id, section_id, subject_id, teacher_id, is_elective, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`
	_, err := r.db.Exec(ctx, query,
		mapping.ID, mapping.SchoolID, mapping.ClassID, mapping.SectionID,
		mapping.SubjectID, mapping.TeacherID, mapping.IsElective, mapping.CreatedAt, mapping.UpdatedAt,
	)
	if name, ok := uniqueViolation(err); ok && name == "uq_class_subject_mappings" {
		return domain.ErrDuplicateMapping
	}
	if err != nil {
		return fmt.Errorf("failed to insert class subject mapping: %w", err)
	}
	return nil
}

func (r *PostgresAcademicRepository) ListClassSubjectMappings(ctx context.Context, schoolID string, classID string, sectionID string) ([]*domain.ClassSubjectMapping, error) {
	query := `
		SELECT 
			m.id, m.school_id, m.class_id, c.name, m.section_id, COALESCE(sec.name, ''),
			m.subject_id, s.code, s.name, s.name_km, m.teacher_id, m.is_elective, m.created_at, m.updated_at
		FROM class_subject_mappings m
		INNER JOIN classes c ON m.class_id = c.id
		LEFT JOIN sections sec ON m.section_id = sec.id
		INNER JOIN subjects s ON m.subject_id = s.id
		WHERE m.school_id = $1
		  AND (m.class_id = $2 OR $2 = '')
		  AND (m.section_id = $3 OR $3 = '' OR m.section_id IS NULL)
		ORDER BY c.grade_level ASC, s.code ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, classID, sectionID)
	if err != nil {
		return nil, fmt.Errorf("failed to query curriculum mappings: %w", err)
	}
	defer rows.Close()

	var list []*domain.ClassSubjectMapping
	for rows.Next() {
		var m domain.ClassSubjectMapping
		if err := rows.Scan(
			&m.ID, &m.SchoolID, &m.ClassID, &m.ClassName, &m.SectionID, &m.SectionName,
			&m.SubjectID, &m.SubjectCode, &m.SubjectName, &m.SubjectNameKm, &m.TeacherID, &m.IsElective,
			&m.CreatedAt, &m.UpdatedAt,
		); err != nil {
			return nil, err
		}
		list = append(list, &m)
	}
	return list, nil
}

func (r *PostgresAcademicRepository) DeleteMapping(ctx context.Context, schoolID string, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM class_subject_mappings WHERE id = $1 AND school_id = $2`, id, schoolID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrMappingNotFound
	}
	return nil
}
