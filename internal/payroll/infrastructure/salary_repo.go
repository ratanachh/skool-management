package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/payroll/domain"
)

func (r *PostgresPayrollRepository) CreateSalaryStructure(ctx context.Context, ss *domain.SalaryStructure) error {
	allowancesJSON, err := json.Marshal(ss.Allowances)
	if err != nil {
		return fmt.Errorf("failed to marshal allowances: %w", err)
	}
	deductionsJSON, err := json.Marshal(ss.Deductions)
	if err != nil {
		return fmt.Errorf("failed to marshal deductions: %w", err)
	}
	query := `
		INSERT INTO salary_structures (id, school_id, staff_id, base_salary, allowances, deductions, effective_from, is_active, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`
	_, err = r.db.Exec(ctx, query,
		ss.ID, ss.SchoolID, ss.StaffID, ss.BaseSalary, allowancesJSON, deductionsJSON,
		ss.EffectiveFrom, ss.IsActive, ss.CreatedAt, ss.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert salary structure: %w", err)
	}
	return nil
}

const salaryStructureColumns = `
	id, school_id, staff_id, base_salary, allowances, deductions, effective_from, is_active, created_at, updated_at
`

func (r *PostgresPayrollRepository) scanSalaryStructure(row pgx.Row) (*domain.SalaryStructure, error) {
	var ss domain.SalaryStructure
	var allowancesBytes, deductionsBytes []byte
	err := row.Scan(
		&ss.ID, &ss.SchoolID, &ss.StaffID, &ss.BaseSalary, &allowancesBytes, &deductionsBytes,
		&ss.EffectiveFrom, &ss.IsActive, &ss.CreatedAt, &ss.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(allowancesBytes, &ss.Allowances)
	_ = json.Unmarshal(deductionsBytes, &ss.Deductions)
	return &ss, nil
}

func (r *PostgresPayrollRepository) GetSalaryStructure(ctx context.Context, schoolID string, id string) (*domain.SalaryStructure, error) {
	query := `SELECT ` + salaryStructureColumns + ` FROM salary_structures WHERE id = $1 AND school_id = $2`
	ss, err := r.scanSalaryStructure(r.db.QueryRow(ctx, query, id, schoolID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrSalaryStructureNotFound
		}
		return nil, fmt.Errorf("failed to get salary structure: %w", err)
	}
	return ss, nil
}

func (r *PostgresPayrollRepository) GetActiveSalaryStructureByStaff(ctx context.Context, schoolID string, staffID string) (*domain.SalaryStructure, error) {
	query := `
		SELECT ` + salaryStructureColumns + `
		FROM salary_structures
		WHERE school_id = $1 AND staff_id = $2 AND is_active = TRUE
		ORDER BY effective_from DESC
		LIMIT 1
	`
	ss, err := r.scanSalaryStructure(r.db.QueryRow(ctx, query, schoolID, staffID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrSalaryStructureNotFound
		}
		return nil, fmt.Errorf("failed to get active salary structure: %w", err)
	}
	return ss, nil
}

func (r *PostgresPayrollRepository) ListSalaryStructures(ctx context.Context, schoolID string, staffID string, activeOnly bool) ([]*domain.SalaryStructure, error) {
	query := `
		SELECT ` + salaryStructureColumns + `
		FROM salary_structures
		WHERE school_id = $1
		  AND (staff_id = $2 OR $2 = '')
		  AND (is_active = TRUE OR $3 = FALSE)
		ORDER BY effective_from DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, staffID, activeOnly)
	if err != nil {
		return nil, fmt.Errorf("failed to list salary structures: %w", err)
	}
	defer rows.Close()

	var list []*domain.SalaryStructure
	for rows.Next() {
		ss, err := r.scanSalaryStructure(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, ss)
	}
	return list, rows.Err()
}

func (r *PostgresPayrollRepository) UpdateSalaryStructure(ctx context.Context, ss *domain.SalaryStructure) error {
	allowancesJSON, err := json.Marshal(ss.Allowances)
	if err != nil {
		return fmt.Errorf("failed to marshal allowances: %w", err)
	}
	deductionsJSON, err := json.Marshal(ss.Deductions)
	if err != nil {
		return fmt.Errorf("failed to marshal deductions: %w", err)
	}
	query := `
		UPDATE salary_structures
		SET base_salary = $2, allowances = $3, deductions = $4, effective_from = $5, is_active = $6, updated_at = NOW()
		WHERE id = $1 AND school_id = $7
	`
	tag, err := r.db.Exec(ctx, query, ss.ID, ss.BaseSalary, allowancesJSON, deductionsJSON, ss.EffectiveFrom, ss.IsActive, ss.SchoolID)
	if err != nil {
		return fmt.Errorf("failed to update salary structure: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrSalaryStructureNotFound
	}
	return nil
}

func (r *PostgresPayrollRepository) DeleteSalaryStructure(ctx context.Context, schoolID string, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM salary_structures WHERE id = $1 AND school_id = $2`, id, schoolID)
	if err != nil {
		return fmt.Errorf("failed to delete salary structure: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrSalaryStructureNotFound
	}
	return nil
}

func (r *PostgresPayrollRepository) EndActiveSalaryStructures(ctx context.Context, schoolID string, staffID string) ([]*domain.SalaryStructure, error) {
	query := `
		UPDATE salary_structures
		SET is_active = FALSE, updated_at = NOW()
		WHERE school_id = $1 AND staff_id = $2 AND is_active = TRUE
		RETURNING ` + salaryStructureColumns
	rows, err := r.db.Query(ctx, query, schoolID, staffID)
	if err != nil {
		return nil, fmt.Errorf("failed to end active salary structures: %w", err)
	}
	defer rows.Close()

	var ended []*domain.SalaryStructure
	for rows.Next() {
		ss, err := r.scanSalaryStructure(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to read an ended salary structure: %w", err)
		}
		ended = append(ended, ss)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to end active salary structures: %w", err)
	}
	return ended, nil
}
