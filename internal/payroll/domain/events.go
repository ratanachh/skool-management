package domain

// Event type names published by payroll (hosted in member-service, sharing its database and
// outbox_events table — see migrations/member/000006). Framework-free, no eventbus/pgx imports.
const (
	EventSalaryStructureCreated = "payroll.salary_structure.created.v1"
	EventSalaryStructureUpdated = "payroll.salary_structure.updated.v1"
	EventSalaryStructureDeleted = "payroll.salary_structure.deleted.v1"

	EventPayrollRunGenerated = "payroll.run.generated.v1"
	EventPayrollRunSubmitted = "payroll.run.submitted.v1"
	EventPayrollRunApproved  = "payroll.run.approved.v1"
	EventPayrollRunPaid      = "payroll.run.paid.v1"
	EventPayrollRunCancelled = "payroll.run.cancelled.v1"
	EventPayslipAdjusted     = "payroll.payslip.adjusted.v1"
)

// SalaryStructureChangedPayload backs EventSalaryStructureCreated/Updated/Deleted.
type SalaryStructureChangedPayload struct {
	SalaryStructureID string  `json:"salary_structure_id"`
	SchoolID          string  `json:"school_id"`
	StaffID           string  `json:"staff_id"`
	BaseSalary        float64 `json:"base_salary,omitempty"`
}

// PayrollRunGeneratedPayload backs EventPayrollRunGenerated.
type PayrollRunGeneratedPayload struct {
	RunID           string  `json:"run_id"`
	SchoolID        string  `json:"school_id"`
	PeriodLabel     string  `json:"period_label"`
	PayslipsCreated int     `json:"payslips_created"`
	TotalNetAmount  float64 `json:"total_net_amount"`
}

// PayrollRunStatusChangedPayload backs EventPayrollRunSubmitted/Approved/Paid/Cancelled.
type PayrollRunStatusChangedPayload struct {
	RunID    string `json:"run_id"`
	SchoolID string `json:"school_id"`
	Status   string `json:"status"`
}

// PayslipAdjustedPayload backs EventPayslipAdjusted.
type PayslipAdjustedPayload struct {
	PayslipID string  `json:"payslip_id"`
	SchoolID  string  `json:"school_id"`
	RunID     string  `json:"run_id"`
	Category  string  `json:"category"`
	Amount    float64 `json:"amount"`
}
