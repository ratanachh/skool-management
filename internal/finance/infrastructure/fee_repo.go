package infrastructure

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/finance/domain"
)

// -------------------------------------------------------------
// Fee Structures
// -------------------------------------------------------------

func (r *PostgresFinanceRepository) CreateFeeStructure(ctx context.Context, fs *domain.FeeStructure) error {
	query := `
		INSERT INTO fee_structures (
			id, school_id, academic_year_id, class_id, name, fee_head_type, amount, cycle,
			due_day_offset, late_fine_type, late_fine_value, late_fine_grace_days,
			early_bird_discount_percentage, early_bird_discount_deadline_days, is_active,
			created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
	`
	var classID, lateFineType *string
	if fs.ClassID != "" {
		classID = &fs.ClassID
	}
	if fs.LateFineType != "" {
		s := string(fs.LateFineType)
		lateFineType = &s
	}
	_, err := r.db.Exec(ctx, query,
		fs.ID, fs.SchoolID, fs.AcademicYearID, classID, fs.Name, string(fs.FeeHeadType), fs.Amount, string(fs.Cycle),
		fs.DueDayOffset, lateFineType, fs.LateFineValue, fs.LateFineGraceDays,
		fs.EarlyBirdDiscountPercentage, fs.EarlyBirdDiscountDeadlineDays, fs.IsActive,
		fs.CreatedAt, fs.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert fee structure: %w", err)
	}
	return nil
}

func (r *PostgresFinanceRepository) scanFeeStructure(row pgx.Row) (*domain.FeeStructure, error) {
	var fs domain.FeeStructure
	var feeHeadType, cycle string
	var lateFineType *string
	err := row.Scan(
		&fs.ID, &fs.SchoolID, &fs.AcademicYearID, &fs.ClassID, &fs.Name, &feeHeadType, &fs.Amount, &cycle,
		&fs.DueDayOffset, &lateFineType, &fs.LateFineValue, &fs.LateFineGraceDays,
		&fs.EarlyBirdDiscountPercentage, &fs.EarlyBirdDiscountDeadlineDays, &fs.IsActive,
		&fs.CreatedAt, &fs.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	fs.FeeHeadType = domain.FeeHeadType(feeHeadType)
	fs.Cycle = domain.FeeCycle(cycle)
	if lateFineType != nil {
		fs.LateFineType = domain.LateFineType(*lateFineType)
	}
	return &fs, nil
}

const feeStructureColumns = `
	id, school_id, academic_year_id, COALESCE(class_id, ''), name, fee_head_type, amount, cycle,
	due_day_offset, late_fine_type, late_fine_value, late_fine_grace_days,
	early_bird_discount_percentage, early_bird_discount_deadline_days, is_active,
	created_at, updated_at
`

func (r *PostgresFinanceRepository) GetFeeStructure(ctx context.Context, schoolID string, id string) (*domain.FeeStructure, error) {
	return r.getFeeStructure(ctx, schoolID, id, "")
}

// GetFeeStructureForUpdate reads schoolID's fee structure and locks its row (SELECT ... FOR UPDATE)
// until the enclosing transaction ends. Only meaningful on a repository bound to a RunInTx
// transaction.
func (r *PostgresFinanceRepository) GetFeeStructureForUpdate(ctx context.Context, schoolID string, id string) (*domain.FeeStructure, error) {
	return r.getFeeStructure(ctx, schoolID, id, " FOR UPDATE")
}

func (r *PostgresFinanceRepository) getFeeStructure(ctx context.Context, schoolID string, id string, lock string) (*domain.FeeStructure, error) {
	query := `SELECT ` + feeStructureColumns + ` FROM fee_structures WHERE id = $1 AND school_id = $2` + lock
	fs, err := r.scanFeeStructure(r.db.QueryRow(ctx, query, id, schoolID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrFeeStructureNotFound
		}
		return nil, fmt.Errorf("failed to get fee structure: %w", err)
	}
	return fs, nil
}

func (r *PostgresFinanceRepository) ListFeeStructures(ctx context.Context, schoolID string, academicYearID string, classID string, activeOnly bool) ([]*domain.FeeStructure, error) {
	query := `
		SELECT ` + feeStructureColumns + `
		FROM fee_structures
		WHERE school_id = $1
		  AND (academic_year_id = $2 OR $2 = '')
		  AND (class_id = $3 OR $3 = '' OR class_id IS NULL)
		  AND (is_active = TRUE OR $4 = FALSE)
		ORDER BY name ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, academicYearID, classID, activeOnly)
	if err != nil {
		return nil, fmt.Errorf("failed to list fee structures: %w", err)
	}
	defer rows.Close()

	var list []*domain.FeeStructure
	for rows.Next() {
		fs, err := r.scanFeeStructure(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, fs)
	}
	return list, rows.Err()
}

func (r *PostgresFinanceRepository) UpdateFeeStructure(ctx context.Context, fs *domain.FeeStructure) error {
	query := `
		UPDATE fee_structures
		SET name = $2, fee_head_type = $3, amount = $4, cycle = $5, due_day_offset = $6,
		    late_fine_type = $7, late_fine_value = $8, late_fine_grace_days = $9,
		    early_bird_discount_percentage = $10, early_bird_discount_deadline_days = $11,
		    is_active = $12, updated_at = NOW()
		WHERE id = $1 AND school_id = $13
	`
	var lateFineType *string
	if fs.LateFineType != "" {
		s := string(fs.LateFineType)
		lateFineType = &s
	}
	tag, err := r.db.Exec(ctx, query,
		fs.ID, fs.Name, string(fs.FeeHeadType), fs.Amount, string(fs.Cycle), fs.DueDayOffset,
		lateFineType, fs.LateFineValue, fs.LateFineGraceDays,
		fs.EarlyBirdDiscountPercentage, fs.EarlyBirdDiscountDeadlineDays, fs.IsActive, fs.SchoolID,
	)
	if err != nil {
		return fmt.Errorf("failed to update fee structure: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrFeeStructureNotFound
	}
	return nil
}

func (r *PostgresFinanceRepository) DeleteFeeStructure(ctx context.Context, schoolID string, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM fee_structures WHERE id = $1 AND school_id = $2`, id, schoolID)
	if err != nil {
		return fmt.Errorf("failed to delete fee structure: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrFeeStructureNotFound
	}
	return nil
}

// -------------------------------------------------------------
// Student Discounts & Scholarships
// -------------------------------------------------------------

func (r *PostgresFinanceRepository) CreateStudentDiscount(ctx context.Context, d *domain.StudentDiscount) error {
	query := `
		INSERT INTO student_discounts (
			id, school_id, student_id, name, type, value, reason,
			applicable_fee_head_type, academic_year_id, is_active, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
	`
	var applicableFeeHead, academicYearID *string
	if d.ApplicableFeeHeadType != "" {
		s := string(d.ApplicableFeeHeadType)
		applicableFeeHead = &s
	}
	if d.AcademicYearID != "" {
		academicYearID = &d.AcademicYearID
	}
	_, err := r.db.Exec(ctx, query,
		d.ID, d.SchoolID, d.StudentID, d.Name, string(d.Type), d.Value, string(d.Reason),
		applicableFeeHead, academicYearID, d.IsActive, d.CreatedAt, d.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert student discount: %w", err)
	}
	return nil
}

const studentDiscountColumns = `
	id, school_id, student_id, name, type, value, reason,
	COALESCE(applicable_fee_head_type, ''), COALESCE(academic_year_id, ''), is_active,
	created_at, updated_at
`

func (r *PostgresFinanceRepository) scanStudentDiscount(row pgx.Row) (*domain.StudentDiscount, error) {
	var d domain.StudentDiscount
	var discountType, reason string
	err := row.Scan(
		&d.ID, &d.SchoolID, &d.StudentID, &d.Name, &discountType, &d.Value, &reason,
		&d.ApplicableFeeHeadType, &d.AcademicYearID, &d.IsActive, &d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	d.Type = domain.DiscountType(discountType)
	d.Reason = domain.DiscountReason(reason)
	return &d, nil
}

func (r *PostgresFinanceRepository) GetStudentDiscount(ctx context.Context, schoolID string, id string) (*domain.StudentDiscount, error) {
	return r.getStudentDiscount(ctx, schoolID, id, "")
}

// GetStudentDiscountForUpdate reads schoolID's student discount and locks its row (SELECT ... FOR
// UPDATE) until the enclosing transaction ends. Only meaningful on a repository bound to a RunInTx
// transaction.
func (r *PostgresFinanceRepository) GetStudentDiscountForUpdate(ctx context.Context, schoolID string, id string) (*domain.StudentDiscount, error) {
	return r.getStudentDiscount(ctx, schoolID, id, " FOR UPDATE")
}

func (r *PostgresFinanceRepository) getStudentDiscount(ctx context.Context, schoolID string, id string, lock string) (*domain.StudentDiscount, error) {
	query := `SELECT ` + studentDiscountColumns + ` FROM student_discounts WHERE id = $1 AND school_id = $2` + lock
	d, err := r.scanStudentDiscount(r.db.QueryRow(ctx, query, id, schoolID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrStudentDiscountNotFound
		}
		return nil, fmt.Errorf("failed to get student discount: %w", err)
	}
	return d, nil
}

func (r *PostgresFinanceRepository) ListStudentDiscounts(ctx context.Context, schoolID string, studentID string, activeOnly bool) ([]*domain.StudentDiscount, error) {
	query := `
		SELECT ` + studentDiscountColumns + `
		FROM student_discounts
		WHERE school_id = $1
		  AND (student_id = $2 OR $2 = '')
		  AND (is_active = TRUE OR $3 = FALSE)
		ORDER BY created_at DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, studentID, activeOnly)
	if err != nil {
		return nil, fmt.Errorf("failed to list student discounts: %w", err)
	}
	defer rows.Close()

	var list []*domain.StudentDiscount
	for rows.Next() {
		d, err := r.scanStudentDiscount(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, d)
	}
	return list, rows.Err()
}

func (r *PostgresFinanceRepository) UpdateStudentDiscount(ctx context.Context, d *domain.StudentDiscount) error {
	query := `
		UPDATE student_discounts
		SET name = $2, type = $3, value = $4, reason = $5, applicable_fee_head_type = $6,
		    academic_year_id = $7, is_active = $8, updated_at = NOW()
		WHERE id = $1 AND school_id = $9
	`
	var applicableFeeHead, academicYearID *string
	if d.ApplicableFeeHeadType != "" {
		s := string(d.ApplicableFeeHeadType)
		applicableFeeHead = &s
	}
	if d.AcademicYearID != "" {
		academicYearID = &d.AcademicYearID
	}
	tag, err := r.db.Exec(ctx, query,
		d.ID, d.Name, string(d.Type), d.Value, string(d.Reason), applicableFeeHead, academicYearID, d.IsActive, d.SchoolID,
	)
	if err != nil {
		return fmt.Errorf("failed to update student discount: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrStudentDiscountNotFound
	}
	return nil
}

func (r *PostgresFinanceRepository) DeleteStudentDiscount(ctx context.Context, schoolID string, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM student_discounts WHERE id = $1 AND school_id = $2`, id, schoolID)
	if err != nil {
		return fmt.Errorf("failed to delete student discount: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrStudentDiscountNotFound
	}
	return nil
}
