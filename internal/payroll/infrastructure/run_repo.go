package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/ratanachh/skool-management/internal/payroll/domain"
)

func (r *PostgresPayrollRepository) CreatePayrollRun(ctx context.Context, run *domain.PayrollRun) error {
	query := `
		INSERT INTO payroll_runs (
			id, school_id, period_label, period_start, period_end, status,
			generated_by_user_id, approved_by_user_id, approved_at, paid_at,
			total_gross_amount, total_deductions, total_net_amount, staff_count, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
	`
	_, err := r.db.Exec(ctx, query,
		run.ID, run.SchoolID, run.PeriodLabel, run.PeriodStart, run.PeriodEnd, string(run.Status),
		nullIfEmpty(run.GeneratedByUserID), nullIfEmpty(run.ApprovedByUserID), run.ApprovedAt, run.PaidAt,
		run.TotalGrossAmount, run.TotalDeductions, run.TotalNetAmount, run.StaffCount, run.CreatedAt, run.UpdatedAt,
	)
	if err != nil {
		// 23505: the partial unique index on the label; 23P01: the exclusion constraint on the dates
		// (migrations/payroll/000001). Either means a second active run for the same period.
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && (pgErr.Code == "23505" || pgErr.Code == "23P01") {
			return domain.ErrPayrollRunAlreadyExists
		}
		return fmt.Errorf("failed to insert payroll run: %w", err)
	}
	return nil
}

const payrollRunColumns = `
	id, school_id, period_label, period_start, period_end, status,
	COALESCE(generated_by_user_id, ''), COALESCE(approved_by_user_id, ''), approved_at, paid_at,
	total_gross_amount, total_deductions, total_net_amount, staff_count, created_at, updated_at
`

func (r *PostgresPayrollRepository) scanPayrollRun(row pgx.Row) (*domain.PayrollRun, error) {
	var run domain.PayrollRun
	var status string
	err := row.Scan(
		&run.ID, &run.SchoolID, &run.PeriodLabel, &run.PeriodStart, &run.PeriodEnd, &status,
		&run.GeneratedByUserID, &run.ApprovedByUserID, &run.ApprovedAt, &run.PaidAt,
		&run.TotalGrossAmount, &run.TotalDeductions, &run.TotalNetAmount, &run.StaffCount, &run.CreatedAt, &run.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	run.Status = domain.PayrollRunStatus(status)
	return &run, nil
}

func (r *PostgresPayrollRepository) GetPayrollRun(ctx context.Context, schoolID string, id string) (*domain.PayrollRun, error) {
	return r.getPayrollRun(ctx, schoolID, id, "")
}

// GetPayrollRunForUpdate reads schoolID's payroll run and locks its row (SELECT ... FOR UPDATE)
// until the surrounding transaction ends, so a status check holds until the write that follows.
func (r *PostgresPayrollRepository) GetPayrollRunForUpdate(ctx context.Context, schoolID string, id string) (*domain.PayrollRun, error) {
	return r.getPayrollRun(ctx, schoolID, id, " FOR UPDATE")
}

func (r *PostgresPayrollRepository) getPayrollRun(ctx context.Context, schoolID string, id string, lock string) (*domain.PayrollRun, error) {
	query := `SELECT ` + payrollRunColumns + ` FROM payroll_runs WHERE id = $1 AND school_id = $2` + lock
	run, err := r.scanPayrollRun(r.db.QueryRow(ctx, query, id, schoolID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrPayrollRunNotFound
		}
		return nil, fmt.Errorf("failed to get payroll run: %w", err)
	}
	return run, nil
}

func (r *PostgresPayrollRepository) ListPayrollRuns(ctx context.Context, schoolID string, status string) ([]*domain.PayrollRun, error) {
	query := `
		SELECT ` + payrollRunColumns + `
		FROM payroll_runs
		WHERE school_id = $1 AND (status = $2 OR $2 = '')
		ORDER BY period_start DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, status)
	if err != nil {
		return nil, fmt.Errorf("failed to list payroll runs: %w", err)
	}
	defer rows.Close()

	var list []*domain.PayrollRun
	for rows.Next() {
		run, err := r.scanPayrollRun(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, run)
	}
	return list, rows.Err()
}

func (r *PostgresPayrollRepository) UpdatePayrollRun(ctx context.Context, run *domain.PayrollRun) error {
	query := `
		UPDATE payroll_runs
		SET status = $2, approved_by_user_id = $3, approved_at = $4, paid_at = $5,
		    total_gross_amount = $6, total_deductions = $7, total_net_amount = $8, staff_count = $9, updated_at = NOW()
		WHERE id = $1 AND school_id = $10
	`
	tag, err := r.db.Exec(ctx, query,
		run.ID, string(run.Status), nullIfEmpty(run.ApprovedByUserID), run.ApprovedAt, run.PaidAt,
		run.TotalGrossAmount, run.TotalDeductions, run.TotalNetAmount, run.StaffCount, run.SchoolID,
	)
	if err != nil {
		return fmt.Errorf("failed to update payroll run: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrPayrollRunNotFound
	}
	return nil
}

// LockPayrollPeriods takes a transaction-scoped advisory lock keyed by school, so two run
// creations of one school check for overlapping periods and insert one after the other. The
// exclusion constraint on payroll_runs (migrations/payroll/000001) is the database backstop.
func (r *PostgresPayrollRepository) LockPayrollPeriods(ctx context.Context, schoolID string) error {
	if _, err := r.db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('payroll_runs:' || $1::text, 0))`, schoolID); err != nil {
		return fmt.Errorf("failed to lock payroll periods: %w", err)
	}
	return nil
}

// ExistsActivePayrollRunForPeriod reports whether schoolID has a run that is not CANCELLED with
// the same label, or whose inclusive date range shares at least one day with [start, end].
func (r *PostgresPayrollRepository) ExistsActivePayrollRunForPeriod(ctx context.Context, schoolID string, periodLabel string, start time.Time, end time.Time) (bool, error) {
	var exists bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM payroll_runs
			WHERE school_id = $1 AND status <> 'CANCELLED'
			  AND (period_label = $2 OR daterange(period_start, period_end, '[]') && daterange($3::date, $4::date, '[]'))
		)
	`, schoolID, periodLabel, start, end).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("failed to check for an overlapping payroll run: %w", err)
	}
	return exists, nil
}
