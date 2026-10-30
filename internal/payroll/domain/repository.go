package domain

import "context"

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

	// Payroll Runs
	CreatePayrollRun(ctx context.Context, run *PayrollRun) error
	GetPayrollRun(ctx context.Context, schoolID string, id string) (*PayrollRun, error)
	ListPayrollRuns(ctx context.Context, schoolID string, status string) ([]*PayrollRun, error)
	UpdatePayrollRun(ctx context.Context, run *PayrollRun) error
	ExistsPayrollRunForPeriod(ctx context.Context, schoolID string, periodLabel string) (bool, error)

	// Payslips
	CreatePayslip(ctx context.Context, p *Payslip) error
	GetPayslip(ctx context.Context, schoolID string, id string) (*Payslip, error)
	GetPayslipByRunAndStaff(ctx context.Context, schoolID string, runID string, staffID string) (*Payslip, error)
	ListPayslipsByRun(ctx context.Context, schoolID string, runID string) ([]*Payslip, error)
	ListPayslipsByStaff(ctx context.Context, schoolID string, staffID string) ([]*Payslip, error)
	UpdatePayslip(ctx context.Context, p *Payslip) error
}
