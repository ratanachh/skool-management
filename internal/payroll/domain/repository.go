package domain

import (
	"context"
	"time"
)

// PayrollRepository defines persistence operations for salary structures, payroll runs, and
// payslips.
type PayrollRepository interface {
	// Salary Structures
	CreateSalaryStructure(ctx context.Context, ss *SalaryStructure) error
	GetSalaryStructure(ctx context.Context, schoolID string, id string) (*SalaryStructure, error)
	GetActiveSalaryStructureByStaff(ctx context.Context, schoolID string, staffID string) (*SalaryStructure, error)
	ListSalaryStructures(ctx context.Context, schoolID string, staffID string, activeOnly bool) ([]*SalaryStructure, error)
	UpdateSalaryStructure(ctx context.Context, ss *SalaryStructure) error
	DeleteSalaryStructure(ctx context.Context, schoolID string, id string) error
	// EndActiveSalaryStructures deactivates the active salary structures of a staff member of
	// schoolID and returns those it ended (none when there were none).
	EndActiveSalaryStructures(ctx context.Context, schoolID string, staffID string) ([]*SalaryStructure, error)

	// Payroll Runs
	CreatePayrollRun(ctx context.Context, run *PayrollRun) error
	GetPayrollRun(ctx context.Context, schoolID string, id string) (*PayrollRun, error)
	ListPayrollRuns(ctx context.Context, schoolID string, status string) ([]*PayrollRun, error)
	UpdatePayrollRun(ctx context.Context, run *PayrollRun) error
	// GetPayrollRunForUpdate is GetPayrollRun with the row locked (SELECT ... FOR UPDATE) until the
	// surrounding transaction ends. Only meaningful on a transaction-bound repository.
	GetPayrollRunForUpdate(ctx context.Context, schoolID string, id string) (*PayrollRun, error)
	// LockPayrollPeriods serialises run creation for one school until the surrounding transaction
	// ends, so an overlap check and the insert that follows it cannot interleave with another.
	LockPayrollPeriods(ctx context.Context, schoolID string) error
	// ExistsActivePayrollRunForPeriod reports whether schoolID has a run that is not CANCELLED
	// with the same label or with a date range sharing at least one day with [start, end].
	ExistsActivePayrollRunForPeriod(ctx context.Context, schoolID string, periodLabel string, start time.Time, end time.Time) (bool, error)

	// Payslips
	CreatePayslip(ctx context.Context, p *Payslip) error
	GetPayslip(ctx context.Context, schoolID string, id string) (*Payslip, error)
	// GetPayslipForUpdate is GetPayslip with the row locked until the surrounding transaction ends.
	GetPayslipForUpdate(ctx context.Context, schoolID string, id string) (*Payslip, error)
	GetPayslipByRunAndStaff(ctx context.Context, schoolID string, runID string, staffID string) (*Payslip, error)
	ListPayslipsByRun(ctx context.Context, schoolID string, runID string) ([]*Payslip, error)
	ListPayslipsByStaff(ctx context.Context, schoolID string, staffID string) ([]*Payslip, error)
	UpdatePayslip(ctx context.Context, p *Payslip) error
}
