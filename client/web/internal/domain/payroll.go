package domain

import "time"

// AllowanceType categorizes a positive salary component.
type AllowanceType string

const (
	AllowanceHousing   AllowanceType = "HOUSING"
	AllowanceTransport AllowanceType = "TRANSPORT"
	AllowanceMedical   AllowanceType = "MEDICAL"
	AllowanceOther     AllowanceType = "OTHER"
)

// DeductionType categorizes a standing (every-cycle) negative salary component.
type DeductionType string

const (
	DeductionTax            DeductionType = "TAX"
	DeductionSocialSecurity DeductionType = "SOCIAL_SECURITY"
	DeductionPension        DeductionType = "PENSION"
	DeductionOther          DeductionType = "OTHER"
)

// AllowanceItem is a recurring addition to base salary.
type AllowanceItem struct {
	Type   AllowanceType `json:"type"`
	Name   string        `json:"name,omitempty"`
	Amount float64       `json:"amount"`
}

// DeductionItem is a recurring subtraction, either a flat amount or a percentage of gross.
type DeductionItem struct {
	Type         DeductionType `json:"type"`
	Name         string        `json:"name,omitempty"`
	Amount       float64       `json:"amount"`
	IsPercentage bool          `json:"is_percentage"`
}

// ComputeAmount calculates the currency amount of this deduction against a gross salary.
func (d DeductionItem) ComputeAmount(gross float64) float64 {
	if d.IsPercentage {
		return gross * d.Amount / 100.0
	}
	return d.Amount
}

// SalaryStructure defines one staff member's recurring pay configuration.
type SalaryStructure struct {
	ID            string          `json:"id"`
	SchoolID      string          `json:"school_id"`
	StaffID       string          `json:"staff_id"`
	StaffName     string          `json:"staff_name,omitempty"`
	EmployeeCode  string          `json:"employee_code,omitempty"`
	BaseSalary    float64         `json:"base_salary"`
	Allowances    []AllowanceItem `json:"allowances"`
	Deductions    []DeductionItem `json:"deductions"`
	EffectiveFrom time.Time       `json:"effective_from"`
	IsActive      bool            `json:"is_active"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
}

// ComputeGross returns base salary plus the sum of recurring allowances.
func (s SalaryStructure) ComputeGross() float64 {
	gross := s.BaseSalary
	for _, a := range s.Allowances {
		gross += a.Amount
	}
	return gross
}

// ComputeStandardDeductions computes the total deduction amount against gross salary.
func (s SalaryStructure) ComputeStandardDeductions(gross float64) float64 {
	var total float64
	for _, d := range s.Deductions {
		total += d.ComputeAmount(gross)
	}
	return total
}

// ComputeNet returns the estimated net pay (gross minus standard deductions).
func (s SalaryStructure) ComputeNet() float64 {
	gross := s.ComputeGross()
	return gross - s.ComputeStandardDeductions(gross)
}

// TotalAllowances returns the sum of allowances.
func (s SalaryStructure) TotalAllowances() float64 {
	var total float64
	for _, a := range s.Allowances {
		total += a.Amount
	}
	return total
}

// TotalDeductions returns the sum of deductions computed against gross.
func (s SalaryStructure) TotalDeductions() float64 {
	return s.ComputeStandardDeductions(s.ComputeGross())
}

// CreateSalaryStructureRequest is the payload of POST /api/v1/salary-structures.
type CreateSalaryStructureRequest struct {
	StaffID       string          `json:"staff_id"`
	BaseSalary    float64         `json:"base_salary"`
	Allowances    []AllowanceItem `json:"allowances,omitempty"`
	Deductions    []DeductionItem `json:"deductions,omitempty"`
	EffectiveFrom time.Time       `json:"effective_from"`
}

// UpdateSalaryStructureRequest is the payload of PUT /api/v1/salary-structures/:id.
type UpdateSalaryStructureRequest struct {
	BaseSalary    float64         `json:"base_salary"`
	Allowances    []AllowanceItem `json:"allowances,omitempty"`
	Deductions    []DeductionItem `json:"deductions,omitempty"`
	EffectiveFrom time.Time       `json:"effective_from"`
	IsActive      *bool           `json:"is_active,omitempty"`
}

// PayrollRunStatus represents the approval and disbursement lifecycle of a payroll batch.
type PayrollRunStatus string

const (
	PayrollRunStatusDraft           PayrollRunStatus = "DRAFT"
	PayrollRunStatusPendingApproval PayrollRunStatus = "PENDING_APPROVAL"
	PayrollRunStatusApproved        PayrollRunStatus = "APPROVED"
	PayrollRunStatusPaid            PayrollRunStatus = "PAID"
	PayrollRunStatusCancelled       PayrollRunStatus = "CANCELLED"
)

// PayrollRun represents one monthly payroll batch.
type PayrollRun struct {
	ID                string           `json:"id"`
	SchoolID          string           `json:"school_id"`
	PeriodLabel       string           `json:"period_label"`
	PeriodStart       time.Time        `json:"period_start"`
	PeriodEnd         time.Time        `json:"period_end"`
	Status            PayrollRunStatus `json:"status"`
	GeneratedByUserID string           `json:"generated_by_user_id,omitempty"`
	ApprovedByUserID  string           `json:"approved_by_user_id,omitempty"`
	ApprovedAt        *time.Time       `json:"approved_at,omitempty"`
	PaidAt            *time.Time       `json:"paid_at,omitempty"`
	TotalGrossAmount  float64          `json:"total_gross_amount"`
	TotalDeductions   float64          `json:"total_deductions"`
	TotalNetAmount    float64          `json:"total_net_amount"`
	StaffCount        int              `json:"staff_count"`
	CreatedAt         time.Time        `json:"created_at"`
	UpdatedAt         time.Time        `json:"updated_at"`
}

// CreatePayrollRunRequest is the payload of POST /api/v1/payroll-runs.
type CreatePayrollRunRequest struct {
	PeriodLabel string    `json:"period_label"`
	PeriodStart time.Time `json:"period_start"`
	PeriodEnd   time.Time `json:"period_end"`
	StaffIDs    []string  `json:"staff_ids,omitempty"`
}

// BatchPayrollResult summarizes the outcome of batch payroll run generation.
type BatchPayrollResult struct {
	Run             *PayrollRun `json:"run"`
	PayslipsCreated int         `json:"payslips_created"`
	SkippedStaffIDs []string    `json:"skipped_staff_ids,omitempty"`
}

// PayslipLineItemCategory classifies one itemized line on a payslip.
type PayslipLineItemCategory string

const (
	LineItemAllowance   PayslipLineItemCategory = "ALLOWANCE"
	LineItemDeduction   PayslipLineItemCategory = "DEDUCTION"
	LineItemUnpaidLeave PayslipLineItemCategory = "UNPAID_LEAVE"
	LineItemBonus       PayslipLineItemCategory = "BONUS"
	LineItemOvertime    PayslipLineItemCategory = "OVERTIME"
	LineItemAdjustment  PayslipLineItemCategory = "ADJUSTMENT"
)

// PayslipLineItem itemizes one component of a payslip.
type PayslipLineItem struct {
	Category PayslipLineItemCategory `json:"category"`
	Name     string                  `json:"name"`
	Amount   float64                 `json:"amount"`
}

// Payslip is one staff member's itemized statement for a payroll run.
type Payslip struct {
	ID                    string            `json:"id"`
	SchoolID              string            `json:"school_id"`
	PayrollRunID          string            `json:"payroll_run_id"`
	StaffID               string            `json:"staff_id"`
	StaffName             string            `json:"staff_name,omitempty"`
	EmployeeCode          string            `json:"employee_code,omitempty"`
	Department            string            `json:"department,omitempty"`
	Designation           string            `json:"designation,omitempty"`
	PeriodLabel           string            `json:"period_label"`
	BaseSalary            float64           `json:"base_salary"`
	LineItems             []PayslipLineItem `json:"line_items"`
	UnpaidLeaveDays       int               `json:"unpaid_leave_days"`
	GrossAmount           float64           `json:"gross_amount"`
	TotalDeductions       float64           `json:"total_deductions"`
	TotalAdditions        float64           `json:"total_additions"`
	NetAmount             float64           `json:"net_amount"`
	Status                PayrollRunStatus  `json:"status"`
	BankAccountHolderName string            `json:"bank_account_holder_name,omitempty"`
	BankAccountNumber     string            `json:"bank_account_number,omitempty"`
	BankName              string            `json:"bank_name,omitempty"`
	DisbursedAt           *time.Time        `json:"disbursed_at,omitempty"`
	CreatedAt             time.Time         `json:"created_at"`
	UpdatedAt             time.Time         `json:"updated_at"`
}

// PayslipAdjustmentRequest is the payload of POST /api/v1/payslips/:id/adjustments.
type PayslipAdjustmentRequest struct {
	Category PayslipLineItemCategory `json:"category"`
	Name     string                  `json:"name"`
	Amount   float64                 `json:"amount"`
}

// DisbursementEntry is one row in the bank batch-transfer report.
type DisbursementEntry struct {
	StaffID               string  `json:"staff_id"`
	StaffName             string  `json:"staff_name"`
	EmployeeCode          string  `json:"employee_code,omitempty"`
	BankAccountHolderName string  `json:"bank_account_holder_name,omitempty"`
	BankAccountNumber     string  `json:"bank_account_number,omitempty"`
	BankName              string  `json:"bank_name,omitempty"`
	NetAmount             float64 `json:"net_amount"`
	// DeductionShortfall is the part of the deductions that did not fit in the pay: not
	// transferred and still owed. Zero when everything was deducted.
	DeductionShortfall float64 `json:"deduction_shortfall"`
	HasBankDetails     bool    `json:"has_bank_details"`
}
