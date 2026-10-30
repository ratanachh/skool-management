package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/payroll/domain"
)

func (r *PostgresPayrollRepository) CreatePayslip(ctx context.Context, p *domain.Payslip) error {
	lineItemsJSON, err := json.Marshal(p.LineItems)
	if err != nil {
		return fmt.Errorf("failed to marshal payslip line items: %w", err)
	}
	query := `
		INSERT INTO payslips (
			id, school_id, payroll_run_id, staff_id, staff_name, employee_code, department, designation,
			period_label, base_salary, line_items, unpaid_leave_days, gross_amount, total_deductions,
			total_additions, net_amount, status, bank_account_holder_name, bank_account_number, bank_name,
			disbursed_at, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23)
	`
	_, err = r.db.Exec(ctx, query,
		p.ID, p.SchoolID, p.PayrollRunID, p.StaffID, p.StaffName, p.EmployeeCode, p.Department, p.Designation,
		p.PeriodLabel, p.BaseSalary, lineItemsJSON, p.UnpaidLeaveDays, p.GrossAmount, p.TotalDeductions,
		p.TotalAdditions, p.NetAmount, string(p.Status), nullIfEmpty(p.BankAccountHolderName),
		nullIfEmpty(p.BankAccountNumber), nullIfEmpty(p.BankName), p.DisbursedAt, p.CreatedAt, p.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert payslip: %w", err)
	}
	return nil
}

const payslipColumns = `
	id, school_id, payroll_run_id, staff_id, COALESCE(staff_name, ''), COALESCE(employee_code, ''),
	COALESCE(department, ''), COALESCE(designation, ''), period_label, base_salary, line_items,
	unpaid_leave_days, gross_amount, total_deductions, total_additions, net_amount, status,
	COALESCE(bank_account_holder_name, ''), COALESCE(bank_account_number, ''), COALESCE(bank_name, ''),
	disbursed_at, created_at, updated_at
`

func (r *PostgresPayrollRepository) scanPayslip(row pgx.Row) (*domain.Payslip, error) {
	var p domain.Payslip
	var status string
	var lineItemsBytes []byte
	err := row.Scan(
		&p.ID, &p.SchoolID, &p.PayrollRunID, &p.StaffID, &p.StaffName, &p.EmployeeCode,
		&p.Department, &p.Designation, &p.PeriodLabel, &p.BaseSalary, &lineItemsBytes,
		&p.UnpaidLeaveDays, &p.GrossAmount, &p.TotalDeductions, &p.TotalAdditions, &p.NetAmount, &status,
		&p.BankAccountHolderName, &p.BankAccountNumber, &p.BankName,
		&p.DisbursedAt, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	p.Status = domain.PayrollRunStatus(status)
	_ = json.Unmarshal(lineItemsBytes, &p.LineItems)
	return &p, nil
}

func (r *PostgresPayrollRepository) GetPayslip(ctx context.Context, schoolID string, id string) (*domain.Payslip, error) {
	query := `SELECT ` + payslipColumns + ` FROM payslips WHERE id = $1 AND (school_id = $2 OR $2 = '')`
	p, err := r.scanPayslip(r.db.QueryRow(ctx, query, id, schoolID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrPayslipNotFound
		}
		return nil, fmt.Errorf("failed to get payslip: %w", err)
	}
	return p, nil
}

func (r *PostgresPayrollRepository) GetPayslipByRunAndStaff(ctx context.Context, schoolID string, runID string, staffID string) (*domain.Payslip, error) {
	query := `SELECT ` + payslipColumns + ` FROM payslips WHERE (school_id = $1 OR $1 = '') AND payroll_run_id = $2 AND staff_id = $3`
	p, err := r.scanPayslip(r.db.QueryRow(ctx, query, schoolID, runID, staffID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrPayslipNotFound
		}
		return nil, fmt.Errorf("failed to get payslip by run and staff: %w", err)
	}
	return p, nil
}

func (r *PostgresPayrollRepository) ListPayslipsByRun(ctx context.Context, schoolID string, runID string) ([]*domain.Payslip, error) {
	query := `SELECT ` + payslipColumns + ` FROM payslips WHERE (school_id = $1 OR $1 = '') AND payroll_run_id = $2 ORDER BY staff_name ASC`
	rows, err := r.db.Query(ctx, query, schoolID, runID)
	if err != nil {
		return nil, fmt.Errorf("failed to list payslips for run: %w", err)
	}
	defer rows.Close()
	return scanPayslipRows(rows)
}

func (r *PostgresPayrollRepository) ListPayslipsByStaff(ctx context.Context, schoolID string, staffID string) ([]*domain.Payslip, error) {
	query := `SELECT ` + payslipColumns + ` FROM payslips WHERE (school_id = $1 OR $1 = '') AND staff_id = $2 ORDER BY period_label DESC`
	rows, err := r.db.Query(ctx, query, schoolID, staffID)
	if err != nil {
		return nil, fmt.Errorf("failed to list payslips for staff: %w", err)
	}
	defer rows.Close()
	return scanPayslipRows(rows)
}

func scanPayslipRows(rows pgx.Rows) ([]*domain.Payslip, error) {
	var list []*domain.Payslip
	for rows.Next() {
		var p domain.Payslip
		var status string
		var lineItemsBytes []byte
		if err := rows.Scan(
			&p.ID, &p.SchoolID, &p.PayrollRunID, &p.StaffID, &p.StaffName, &p.EmployeeCode,
			&p.Department, &p.Designation, &p.PeriodLabel, &p.BaseSalary, &lineItemsBytes,
			&p.UnpaidLeaveDays, &p.GrossAmount, &p.TotalDeductions, &p.TotalAdditions, &p.NetAmount, &status,
			&p.BankAccountHolderName, &p.BankAccountNumber, &p.BankName,
			&p.DisbursedAt, &p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return nil, err
		}
		p.Status = domain.PayrollRunStatus(status)
		_ = json.Unmarshal(lineItemsBytes, &p.LineItems)
		list = append(list, &p)
	}
	return list, rows.Err()
}

func (r *PostgresPayrollRepository) UpdatePayslip(ctx context.Context, p *domain.Payslip) error {
	lineItemsJSON, err := json.Marshal(p.LineItems)
	if err != nil {
		return fmt.Errorf("failed to marshal payslip line items: %w", err)
	}
	query := `
		UPDATE payslips
		SET line_items = $2, unpaid_leave_days = $3, gross_amount = $4, total_deductions = $5,
		    total_additions = $6, net_amount = $7, status = $8, disbursed_at = $9, updated_at = NOW()
		WHERE id = $1 AND (school_id = $10 OR $10 = '')
	`
	tag, err := r.db.Exec(ctx, query,
		p.ID, lineItemsJSON, p.UnpaidLeaveDays, p.GrossAmount, p.TotalDeductions,
		p.TotalAdditions, p.NetAmount, string(p.Status), p.DisbursedAt, p.SchoolID,
	)
	if err != nil {
		return fmt.Errorf("failed to update payslip: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrPayslipNotFound
	}
	return nil
}
