package domain

import (
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrSalaryStructureNotFound = apperr.New("salary structure not found")
	ErrInvalidSalaryStructure  = apperr.New("school_id, staff_id, and a positive base_salary are required")
	ErrInvalidAllowanceType    = apperr.New("invalid allowance type")
	ErrInvalidDeductionType    = apperr.New("invalid deduction type")
	ErrInvalidComponentAmount  = apperr.New("allowance/deduction amount must be greater than 0 (and <= 100 for a percentage deduction)")
)

// AllowanceType categorizes a positive salary component.
type AllowanceType string

const (
	AllowanceHousing   AllowanceType = "HOUSING"
	AllowanceTransport AllowanceType = "TRANSPORT"
	AllowanceMedical   AllowanceType = "MEDICAL"
	AllowanceOther     AllowanceType = "OTHER"
)

func IsValidAllowanceType(t AllowanceType) bool {
	switch t {
	case AllowanceHousing, AllowanceTransport, AllowanceMedical, AllowanceOther:
		return true
	default:
		return false
	}
}

// DeductionType categorizes a standing (every-cycle) negative salary component. Unpaid-leave
// deductions are NOT part of this list — they're computed per payroll run from approved leave
// records, not configured as a standing structure component (see PayrollRun generation).
type DeductionType string

const (
	DeductionTax            DeductionType = "TAX"
	DeductionSocialSecurity DeductionType = "SOCIAL_SECURITY"
	DeductionPension        DeductionType = "PENSION"
	DeductionOther          DeductionType = "OTHER"
)

func IsValidDeductionType(t DeductionType) bool {
	switch t {
	case DeductionTax, DeductionSocialSecurity, DeductionPension, DeductionOther:
		return true
	default:
		return false
	}
}

// AllowanceItem is a flat, recurring addition to base salary.
type AllowanceItem struct {
	Type   AllowanceType `json:"type"`
	Name   string        `json:"name,omitempty"`
	Amount float64       `json:"amount"`
}

// DeductionItem is a recurring subtraction, either a flat amount or a percentage of gross salary
// (base + allowances) — e.g. tax and social security are typically percentage-based.
type DeductionItem struct {
	Type         DeductionType `json:"type"`
	Name         string        `json:"name,omitempty"`
	Amount       float64       `json:"amount"` // currency amount, or percentage points if IsPercentage
	IsPercentage bool          `json:"is_percentage"`
}

// ComputeAmount resolves a deduction item's currency value against a gross salary base.
func (d DeductionItem) ComputeAmount(gross float64) float64 {
	if d.IsPercentage {
		return gross * d.Amount / 100.0
	}
	return d.Amount
}

// SalaryStructure defines one staff member's recurring pay configuration: base salary plus
// allowances and standing deductions, effective from a given date. Only one structure may be
// IsActive per staff member at a time — GetActiveSalaryStructureByStaff resolves it.
type SalaryStructure struct {
	ID       string `json:"id"`
	SchoolID string `json:"school_id"`

	StaffID   string `json:"staff_id"`
	StaffName string `json:"staff_name,omitempty"`

	BaseSalary float64         `json:"base_salary"`
	Allowances []AllowanceItem `json:"allowances"`
	Deductions []DeductionItem `json:"deductions"`

	EffectiveFrom time.Time `json:"effective_from"`
	IsActive      bool      `json:"is_active"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (s *SalaryStructure) Validate() error {
	if s.SchoolID == "" || s.StaffID == "" || s.BaseSalary <= 0 {
		return ErrInvalidSalaryStructure
	}
	for i, a := range s.Allowances {
		if a.Type == "" {
			s.Allowances[i].Type = AllowanceOther
			a.Type = AllowanceOther
		}
		if !IsValidAllowanceType(a.Type) {
			return ErrInvalidAllowanceType
		}
		if a.Amount <= 0 {
			return ErrInvalidComponentAmount
		}
	}
	for i, d := range s.Deductions {
		if d.Type == "" {
			s.Deductions[i].Type = DeductionOther
			d.Type = DeductionOther
		}
		if !IsValidDeductionType(d.Type) {
			return ErrInvalidDeductionType
		}
		if d.Amount <= 0 || (d.IsPercentage && d.Amount > 100) {
			return ErrInvalidComponentAmount
		}
	}
	if s.Allowances == nil {
		s.Allowances = []AllowanceItem{}
	}
	if s.Deductions == nil {
		s.Deductions = []DeductionItem{}
	}
	if s.EffectiveFrom.IsZero() {
		s.EffectiveFrom = time.Now()
	}
	return nil
}

// ComputeGross returns BaseSalary + sum(Allowances).
func (s *SalaryStructure) ComputeGross() float64 {
	gross := s.BaseSalary
	for _, a := range s.Allowances {
		gross += a.Amount
	}
	return gross
}

// ComputeStandardDeductions returns the sum of every standing deduction item, evaluated against
// the given gross salary (for percentage-based items).
func (s *SalaryStructure) ComputeStandardDeductions(gross float64) float64 {
	var total float64
	for _, d := range s.Deductions {
		total += d.ComputeAmount(gross)
	}
	return total
}
