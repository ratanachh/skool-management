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

// qualifiedPayslipColumns is payslipColumns with every column prefixed by the alias p, for queries
// that join payroll_runs (which shares id, school_id, status, period_label and timestamps).
const qualifiedPayslipColumns = `
	p.id, p.school_id, p.payroll_run_id, p.staff_id, COALESCE(p.staff_name, ''), COALESCE(p.employee_code, ''),
	COALESCE(p.department, ''), COALESCE(p.designation, ''), p.period_label, p.base_salary, p.line_items,
	p.unpaid_leave_days, p.gross_amount, p.total_deductions, p.total_additions, p.net_amount, p.status,
	COALESCE(p.bank_account_holder_name, ''), COALESCE(p.bank_account_number, ''), COALESCE(p.bank_name, ''),
	p.disbursed_at, p.created_at, p.updated_at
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
	return r.getPayslip(ctx, schoolID, id, "")
}

// GetPayslipForUpdate reads schoolID's payslip and locks its row (SELECT ... FOR UPDATE) until the
// surrounding transaction ends, so a check made on it holds until the write that follows.
func (r *PostgresPayrollRepository) GetPayslipForUpdate(ctx context.Context, schoolID string, id string) (*domain.Payslip, error) {
	return r.getPayslip(ctx, schoolID, id, " FOR UPDATE")
}

func (r *PostgresPayrollRepository) getPayslip(ctx context.Context, schoolID string, id string, lock string) (*domain.Payslip, error) {
	query := `SELECT ` + payslipColumns + ` FROM payslips WHERE id = $1 AND school_id = $2` + lock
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
	query := `SELECT ` + payslipColumns + ` FROM payslips WHERE school_id = $1 AND payroll_run_id = $2 AND staff_id = $3`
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
	query := `SELECT ` + payslipColumns + ` FROM payslips WHERE school_id = $1 AND payroll_run_id = $2 ORDER BY staff_name ASC`
	rows, err := r.db.Query(ctx, query, schoolID, runID)
	if err != nil {
		return nil, fmt.Errorf("failed to list payslips for run: %w", err)
	}
	defer rows.Close()
	return scanPayslipRows(rows)
}

// ListPayslipsByStaff lists a staff member's payslips from final runs only (APPROVED or PAID). The
// run's status is the source of truth, not the payslip's mirrored copy, so the query joins
// payroll_runs on id and school_id. Callers that need every status use ListPayslipsByRun.
func (r *PostgresPayrollRepository) ListPayslipsByStaff(ctx context.Context, schoolID string, staffID string) ([]*domain.Payslip, error) {
	query := `SELECT ` + qualifiedPayslipColumns + `
		FROM payslips p
		JOIN payroll_runs r ON r.id = p.payroll_run_id AND r.school_id = p.school_id
		WHERE p.school_id = $1 AND r.school_id = $1 AND p.staff_id = $2 AND r.status IN ($3, $4)
		ORDER BY p.period_label DESC`
	rows, err := r.db.Query(ctx, query, schoolID, staffID,
		string(domain.PayrollRunStatusApproved), string(domain.PayrollRunStatusPaid))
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
		WHERE id = $1 AND school_id = $10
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
