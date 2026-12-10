package domain

import (
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrPayrollRunNotFound      = apperr.New("payroll run not found")
	ErrInvalidPayrollRun       = apperr.New("school_id, period_label, period_start, and period_end are required")
	ErrPayrollRunAlreadyExists = apperr.New("a payroll run already exists for this period or an overlapping one")
	ErrInvalidPayrollRunPeriod = apperr.New("period_end cannot be before period_start")
	ErrInvalidRunStatusChange  = apperr.New("invalid payroll run status transition")
	ErrPayrollRunNotEditable   = apperr.New("payslips can only be adjusted while the payroll run is in DRAFT")
	ErrPayrollRunAlreadyPaid   = apperr.New("payroll run is already marked paid")
)

// PayrollRunStatus represents the approval/disbursement lifecycle of a monthly payroll batch.
type PayrollRunStatus string

const (
	PayrollRunStatusDraft           PayrollRunStatus = "DRAFT"
	PayrollRunStatusPendingApproval PayrollRunStatus = "PENDING_APPROVAL"
	PayrollRunStatusApproved        PayrollRunStatus = "APPROVED"
	PayrollRunStatusPaid            PayrollRunStatus = "PAID"
	PayrollRunStatusCancelled       PayrollRunStatus = "CANCELLED"
)

// PayrollRun represents one batch monthly payroll cycle for a school: DRAFT payslips are generated
// from active salary structures + approved unpaid leave, optionally adjusted with bonuses/overtime,
// then submitted for approval, approved, and finally marked paid once disbursed.
type PayrollRun struct {
	ID       string `json:"id"`
	SchoolID string `json:"school_id"`

	PeriodLabel string    `json:"period_label"` // e.g. "September 2026"
	PeriodStart time.Time `json:"period_start"`
	PeriodEnd   time.Time `json:"period_end"`

	Status PayrollRunStatus `json:"status"`

	GeneratedByUserID string     `json:"generated_by_user_id,omitempty"`
	ApprovedByUserID  string     `json:"approved_by_user_id,omitempty"`
	ApprovedAt        *time.Time `json:"approved_at,omitempty"`
	PaidAt            *time.Time `json:"paid_at,omitempty"`

	TotalGrossAmount float64 `json:"total_gross_amount"`
	TotalDeductions  float64 `json:"total_deductions"`
	TotalNetAmount   float64 `json:"total_net_amount"`
	StaffCount       int     `json:"staff_count"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (r *PayrollRun) Validate() error {
	if r.SchoolID == "" || r.PeriodLabel == "" || r.PeriodStart.IsZero() || r.PeriodEnd.IsZero() {
		return ErrInvalidPayrollRun
	}
	if r.PeriodEnd.Before(r.PeriodStart) {
		return ErrInvalidPayrollRunPeriod
	}
	if r.Status == "" {
		r.Status = PayrollRunStatusDraft
	}
	return nil
}

// CanTransitionTo validates the payroll run's approval workflow state machine.
func (r *PayrollRun) CanTransitionTo(next PayrollRunStatus) bool {
	switch r.Status {
	case PayrollRunStatusDraft:
		return next == PayrollRunStatusPendingApproval || next == PayrollRunStatusCancelled
	case PayrollRunStatusPendingApproval:
		return next == PayrollRunStatusApproved || next == PayrollRunStatusDraft || next == PayrollRunStatusCancelled
	case PayrollRunStatusApproved:
		return next == PayrollRunStatusPaid
	case PayrollRunStatusPaid, PayrollRunStatusCancelled:
		return false // terminal states
	default:
		return false
	}
}

// IsEditable reports whether individual payslips may still be adjusted (bonuses, overtime,
// manual corrections) — only true while the run is in DRAFT.
func (r *PayrollRun) IsEditable() bool {
	return r.Status == PayrollRunStatusDraft
}
