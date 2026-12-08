package domain_test

import (
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/payroll/domain"
)

func TestPayslip_RecalculateTotals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name                         string
		base                         float64
		items                        []domain.PayslipLineItem
		gross, deductions, adds, net float64
	}{
		{"base only", 1000, nil, 1000, 0, 0, 1000},
		{"allowance not double counted", 1000, []domain.PayslipLineItem{{Category: domain.LineItemAllowance, Amount: 200}}, 1200, 0, 0, 1200},
		{"full mix", 1000, []domain.PayslipLineItem{
			{Category: domain.LineItemAllowance, Amount: 200},
			{Category: domain.LineItemDeduction, Amount: -120},
			{Category: domain.LineItemUnpaidLeave, Amount: -50},
			{Category: domain.LineItemBonus, Amount: 100},
			{Category: domain.LineItemAdjustment, Amount: -30},
		}, 1200, 200, 100, 1100},
		{"net floors at zero", 100, []domain.PayslipLineItem{{Category: domain.LineItemDeduction, Amount: -500}}, 100, 500, 0, 0},
	}
	for _, tt := range tests {
		p := &domain.Payslip{BaseSalary: tt.base, LineItems: tt.items}
		p.RecalculateTotals()
		if !near(p.GrossAmount, tt.gross) || !near(p.TotalDeductions, tt.deductions) || !near(p.TotalAdditions, tt.adds) || !near(p.NetAmount, tt.net) {
			t.Errorf("%s: got gross=%v ded=%v add=%v net=%v", tt.name, p.GrossAmount, p.TotalDeductions, p.TotalAdditions, p.NetAmount)
		}
	}
}

func TestPayslip_Validate(t *testing.T) {
	t.Parallel()
	if err := (&domain.Payslip{}).Validate(); !errors.Is(err, domain.ErrInvalidPayslip) {
		t.Errorf("got %v", err)
	}
	p := &domain.Payslip{SchoolID: "s", PayrollRunID: "r", StaffID: "x", LineItems: []domain.PayslipLineItem{{Category: "NOPE"}}}
	if err := p.Validate(); !errors.Is(err, domain.ErrInvalidLineItemCategory) {
		t.Errorf("got %v", err)
	}
}
