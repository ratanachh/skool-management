package infrastructure

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/academic/domain"
)

// -------------------------------------------------------------
// Academic Years
// -------------------------------------------------------------

// yearNameUnique is the index that keeps a year's name unique in its school (migration 000005).
const yearNameUnique = "uq_academic_years_school_name"

func (r *PostgresAcademicRepository) CreateAcademicYear(ctx context.Context, year *domain.AcademicYear) error {
	query := `
		INSERT INTO academic_years (id, school_id, name, start_date, end_date, is_current, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	`
	_, err := r.db.Exec(ctx, query,
		year.ID, year.SchoolID, year.Name, year.StartDate, year.EndDate, year.IsCurrent, year.CreatedAt, year.UpdatedAt,
	)
	if err != nil {
		if constraint, ok := uniqueViolation(err); ok && constraint == yearNameUnique {
			return domain.ErrDuplicateAcademicYear
		}
		return fmt.Errorf("failed to insert academic year: %w", err)
	}
	return nil
}

func (r *PostgresAcademicRepository) GetAcademicYear(ctx context.Context, schoolID string, id string) (*domain.AcademicYear, error) {
	query := `
		SELECT id, school_id, name, start_date, end_date, is_current, created_at, updated_at
		FROM academic_years
		WHERE id = $1 AND school_id = $2
	`
	var y domain.AcademicYear
	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&y.ID, &y.SchoolID, &y.Name, &y.StartDate, &y.EndDate, &y.IsCurrent, &y.CreatedAt, &y.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrAcademicYearNotFound
		}
		return nil, fmt.Errorf("failed to get academic year: %w", err)
	}
	return &y, nil
}

func (r *PostgresAcademicRepository) GetActiveAcademicYear(ctx context.Context, schoolID string) (*domain.AcademicYear, error) {
	query := `
		SELECT id, school_id, name, start_date, end_date, is_current, created_at, updated_at
		FROM academic_years
		WHERE school_id = $1 AND is_current = TRUE
		LIMIT 1
	`
	var y domain.AcademicYear
	err := r.db.QueryRow(ctx, query, schoolID).Scan(
		&y.ID, &y.SchoolID, &y.Name, &y.StartDate, &y.EndDate, &y.IsCurrent, &y.CreatedAt, &y.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrAcademicYearNotFound
		}
		return nil, fmt.Errorf("failed to get active academic year: %w", err)
	}
	return &y, nil
}

func (r *PostgresAcademicRepository) ListAcademicYears(ctx context.Context, schoolID string) ([]*domain.AcademicYear, error) {
	query := `
		SELECT id, school_id, name, start_date, end_date, is_current, created_at, updated_at
		FROM academic_years
		WHERE school_id = $1
		ORDER BY start_date DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID)
	if err != nil {
		return nil, fmt.Errorf("failed to query academic years: %w", err)
	}
	defer rows.Close()

	var list []*domain.AcademicYear
	for rows.Next() {
		var y domain.AcademicYear
		if err := rows.Scan(&y.ID, &y.SchoolID, &y.Name, &y.StartDate, &y.EndDate, &y.IsCurrent, &y.CreatedAt, &y.UpdatedAt); err != nil {
			return nil, err
		}
		list = append(list, &y)
	}
	return list, nil
}

func (r *PostgresAcademicRepository) UpdateAcademicYear(ctx context.Context, year *domain.AcademicYear) error {
	query := `
		UPDATE academic_years
		SET name = $2, start_date = $3, end_date = $4, is_current = $5, updated_at = NOW()
		WHERE id = $1 AND school_id = $6
	`
	tag, err := r.db.Exec(ctx, query, year.ID, year.Name, year.StartDate, year.EndDate, year.IsCurrent, year.SchoolID)
	if err != nil {
		if constraint, ok := uniqueViolation(err); ok && constraint == yearNameUnique {
			return domain.ErrDuplicateAcademicYear
		}
		return fmt.Errorf("failed to update academic year: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrAcademicYearNotFound
	}
	return nil
}

// SetActiveAcademicYear clears every other current flag for the school and sets the target year
// active. Uses r.db (not a hardcoded nested transaction) so the two statements stay atomic
// together with whatever transaction the caller is running in (see RunInTx) — a standalone call
// is not atomic on its own; callers that need that must go through RunInTx themselves, which the
// service layer does.
func (r *PostgresAcademicRepository) SetActiveAcademicYear(ctx context.Context, schoolID string, yearID string) error {
	// One calendar change per school at a time: two could otherwise each hold a year the other waits for.
	if _, err := r.db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('academic.calendar:' || $1, 0))`, schoolID); err != nil {
		return fmt.Errorf("failed to lock the school calendar: %w", err)
	}

	if _, err := r.db.Exec(ctx, `UPDATE academic_years SET is_current = FALSE WHERE school_id = $1`, schoolID); err != nil {
		return fmt.Errorf("failed to clear previous active academic year: %w", err)
	}

	tag, err := r.db.Exec(ctx, `UPDATE academic_years SET is_current = TRUE, updated_at = NOW() WHERE id = $1 AND school_id = $2`, yearID, schoolID)
	if err != nil {
		return fmt.Errorf("failed to set active academic year: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrAcademicYearNotFound
	}
	return nil
}

// -------------------------------------------------------------
// Academic Terms
// -------------------------------------------------------------

func (r *PostgresAcademicRepository) CreateAcademicTerm(ctx context.Context, term *domain.AcademicTerm) error {
	query := `
		INSERT INTO academic_terms (id, school_id, academic_year_id, name, start_date, end_date, exam_start_date, exam_end_date, is_current, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
	`
	_, err := r.db.Exec(ctx, query,
		term.ID, term.SchoolID, term.AcademicYearID, term.Name, term.StartDate, term.EndDate,
		term.ExamStartDate, term.ExamEndDate, term.IsCurrent, term.CreatedAt, term.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert academic term: %w", err)
	}
	return nil
}

func (r *PostgresAcademicRepository) GetAcademicTerm(ctx context.Context, schoolID string, id string) (*domain.AcademicTerm, error) {
	query := `
		SELECT id, school_id, academic_year_id, name, start_date, end_date, exam_start_date, exam_end_date, is_current, created_at, updated_at
		FROM academic_terms
		WHERE id = $1 AND school_id = $2
	`
	var t domain.AcademicTerm
	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&t.ID, &t.SchoolID, &t.AcademicYearID, &t.Name, &t.StartDate, &t.EndDate,
		&t.ExamStartDate, &t.ExamEndDate, &t.IsCurrent, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrAcademicTermNotFound
		}
		return nil, fmt.Errorf("failed to get academic term: %w", err)
	}
	return &t, nil
}

func (r *PostgresAcademicRepository) ListAcademicTerms(ctx context.Context, schoolID string, academicYearID string) ([]*domain.AcademicTerm, error) {
	query := `
		SELECT id, school_id, academic_year_id, name, start_date, end_date, exam_start_date, exam_end_date, is_current, created_at, updated_at
		FROM academic_terms
		WHERE school_id = $1 AND (academic_year_id = $2 OR $2 = '')
		ORDER BY start_date ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, academicYearID)
	if err != nil {
		return nil, fmt.Errorf("failed to list terms: %w", err)
	}
	defer rows.Close()

	var list []*domain.AcademicTerm
	for rows.Next() {
		var t domain.AcademicTerm
		if err := rows.Scan(
			&t.ID, &t.SchoolID, &t.AcademicYearID, &t.Name, &t.StartDate, &t.EndDate,
			&t.ExamStartDate, &t.ExamEndDate, &t.IsCurrent, &t.CreatedAt, &t.UpdatedAt,
		); err != nil {
			return nil, err
		}
		list = append(list, &t)
	}
	return list, nil
}

func (r *PostgresAcademicRepository) UpdateAcademicTerm(ctx context.Context, term *domain.AcademicTerm) error {
	query := `
		UPDATE academic_terms
		SET name = $2, start_date = $3, end_date = $4, exam_start_date = $5, exam_end_date = $6, is_current = $7, updated_at = NOW()
		WHERE id = $1 AND school_id = $8
	`
	tag, err := r.db.Exec(ctx, query, term.ID, term.Name, term.StartDate, term.EndDate, term.ExamStartDate, term.ExamEndDate, term.IsCurrent, term.SchoolID)
	if err != nil {
		return fmt.Errorf("failed to update term: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrAcademicTermNotFound
	}
	return nil
}
