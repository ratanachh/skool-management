package domain

import (
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrPayslipNotFound         = apperr.New("payslip not found")
	ErrInvalidPayslip          = apperr.New("school_id, payroll_run_id, and staff_id are required")
	ErrInvalidAdjustment       = apperr.New("adjustment name and a non-zero amount are required")
	ErrInvalidLineItemCategory = apperr.New("invalid payslip line item category")
)

// PayslipLineItemCategory classifies one itemized line on a payslip.
type PayslipLineItemCategory string

const (
	LineItemAllowance   PayslipLineItemCategory = "ALLOWANCE"
	LineItemDeduction   PayslipLineItemCategory = "DEDUCTION"
	LineItemUnpaidLeave PayslipLineItemCategory = "UNPAID_LEAVE"
	LineItemBonus       PayslipLineItemCategory = "BONUS"
	LineItemOvertime    PayslipLineItemCategory = "OVERTIME"
	LineItemAdjustment  PayslipLineItemCategory = "ADJUSTMENT" // manual correction, positive or negative
	// LineItemDeductionShortfall is written only by RecalculateTotals: when deductions exceed
	// gross pay plus additions, deductions are capped at that amount (net pay is never negative)
	// and this positive line records the part that was not deducted, so it can be recovered later.
	LineItemDeductionShortfall PayslipLineItemCategory = "DEDUCTION_SHORTFALL"
)

func IsValidLineItemCategory(c PayslipLineItemCategory) bool {
	switch c {
	case LineItemAllowance, LineItemDeduction, LineItemUnpaidLeave, LineItemBonus, LineItemOvertime, LineItemAdjustment,
		LineItemDeductionShortfall:
		return true
	default:
		return false
	}
}

// IsAddition reports whether a line item category increases (true) or decreases (false) net pay.
// ADJUSTMENT can be either; its stored Amount sign is used directly rather than this method.
func (c PayslipLineItemCategory) IsAddition() bool {
	switch c {
	case LineItemAllowance, LineItemBonus, LineItemOvertime:
		return true
	default:
		return false
	}
}

// PayslipLineItem itemizes one component of a payslip. Amount is always stored as the signed
// contribution to net pay (positive for additions, negative for deductions/unpaid-leave), so
// summing every LineItems entry plus BaseSalary yields NetAmount directly.
type PayslipLineItem struct {
	Category PayslipLineItemCategory `json:"category"`
	Name     string                  `json:"name"`
	Amount   float64                 `json:"amount"`
}

// Payslip is one staff member's itemized pay statement for a single payroll run.
type Payslip struct {
	ID       string `json:"id"`
	SchoolID string `json:"school_id"`

	PayrollRunID string `json:"payroll_run_id"`
	StaffID      string `json:"staff_id"`
	StaffName    string `json:"staff_name,omitempty"`
	EmployeeCode string `json:"employee_code,omitempty"`
	Department   string `json:"department,omitempty"`
	Designation  string `json:"designation,omitempty"`
	PeriodLabel  string `json:"period_label"`

	BaseSalary      float64           `json:"base_salary"`
	LineItems       []PayslipLineItem `json:"line_items"`
	UnpaidLeaveDays int               `json:"unpaid_leave_days"`

	GrossAmount     float64 `json:"gross_amount"`     // BaseSalary + allowances
	TotalDeductions float64 `json:"total_deductions"` // standard deductions + unpaid leave (positive number)
	TotalAdditions  float64 `json:"total_additions"`  // bonuses + overtime + positive adjustments
	NetAmount       float64 `json:"net_amount"`

	Status PayrollRunStatus `json:"status"` // mirrors the owning PayrollRun's status

	BankAccountHolderName string     `json:"bank_account_holder_name,omitempty"`
	BankAccountNumber     string     `json:"bank_account_number,omitempty"`
	BankName              string     `json:"bank_name,omitempty"`
	DisbursedAt           *time.Time `json:"disbursed_at,omitempty"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (p *Payslip) Validate() error {
	if p.SchoolID == "" || p.PayrollRunID == "" || p.StaffID == "" {
		return ErrInvalidPayslip
	}
	for _, li := range p.LineItems {
		if !IsValidLineItemCategory(li.Category) {
			return ErrInvalidLineItemCategory
		}
	}
	if p.Status == "" {
		p.Status = PayrollRunStatusDraft
	}
	return nil
}

// RecalculateTotals recomputes GrossAmount/TotalDeductions/TotalAdditions/NetAmount from
// BaseSalary and LineItems. Call after mutating LineItems (e.g. adding a bonus/overtime/adjustment).
//
// Every figure is computed in whole cents, and each line is rounded once to cents. Deductions
// above gross pay plus additions are capped: net pay is never negative, TotalDeductions holds
// only what was actually deducted, and a DEDUCTION_SHORTFALL line records the remainder. So
// GrossAmount + TotalAdditions - TotalDeductions == NetAmount == BaseSalary + sum(LineItems),
// exactly, on every payslip.
func (p *Payslip) RecalculateTotals() {
	items := make([]PayslipLineItem, 0, len(p.LineItems)+1)
	gross := ToCents(p.BaseSalary)
	var deductions, additions int64

	for _, li := range p.LineItems {
		if li.Category == LineItemDeductionShortfall {
			continue // recomputed below from the current lines
		}
		amount := ToCents(li.Amount)
		li.Amount = FromCents(amount)
		items = append(items, li)
		switch li.Category {
		case LineItemAllowance:
			// Folded into GrossAmount only — kept out of TotalAdditions so the two figures never
			// double-count the same allowance (GrossAmount = BaseSalary + allowances already).
			gross += amount
		case LineItemDeduction, LineItemUnpaidLeave:
			deductions += -amount // stored negative; accumulate as a positive total
		case LineItemBonus, LineItemOvertime:
			additions += amount
		case LineItemAdjustment:
			if amount >= 0 {
				additions += amount
			} else {
				deductions += -amount
			}
		}
	}

	net := gross + additions - deductions
	if net < 0 {
		shortfall := -net
		items = append(items, PayslipLineItem{
			Category: LineItemDeductionShortfall, Name: "Deductions above pay, not deducted", Amount: FromCents(shortfall),
		})
		deductions -= shortfall
		net = 0
	}

	p.LineItems = items
	p.GrossAmount = FromCents(gross)
	p.TotalDeductions = FromCents(deductions)
	p.TotalAdditions = FromCents(additions)
	p.NetAmount = FromCents(net)
}

// FitsMoneyColumns reports whether every payslip total fits its NUMERIC(12,2) column, so a save
// is refused as invalid input instead of failing with a numeric overflow.
func (p *Payslip) FitsMoneyColumns() bool {
	for _, v := range []float64{p.GrossAmount, p.TotalDeductions, p.TotalAdditions, p.NetAmount} {
		if ToCents(v) > MaxMoneyCents {
			return false
		}
	}
	return true
}

// DeductionShortfall returns the amount of deductions that did not fit in this payslip's pay
// (zero when everything was deducted).
func (p *Payslip) DeductionShortfall() float64 {
	var cents int64
	for _, li := range p.LineItems {
		if li.Category == LineItemDeductionShortfall {
			cents += ToCents(li.Amount)
		}
	}
	return FromCents(cents)
}
