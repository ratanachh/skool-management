package domain_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/payroll/domain"
)

func near(a, b float64) bool { return math.Abs(a-b) < 0.0001 }

func TestPayrollRun_CanTransitionTo(t *testing.T) {
	t.Parallel()
	tests := []struct {
		from, to domain.PayrollRunStatus
		want     bool
	}{
		{domain.PayrollRunStatusDraft, domain.PayrollRunStatusPendingApproval, true},
		{domain.PayrollRunStatusDraft, domain.PayrollRunStatusApproved, false},
		{domain.PayrollRunStatusDraft, domain.PayrollRunStatusCancelled, true},
		{domain.PayrollRunStatusPendingApproval, domain.PayrollRunStatusApproved, true},
		{domain.PayrollRunStatusPendingApproval, domain.PayrollRunStatusPaid, false},
		{domain.PayrollRunStatusApproved, domain.PayrollRunStatusPaid, true},
		{domain.PayrollRunStatusApproved, domain.PayrollRunStatusCancelled, false},
		{domain.PayrollRunStatusPaid, domain.PayrollRunStatusCancelled, false},
		{domain.PayrollRunStatusCancelled, domain.PayrollRunStatusDraft, false},
	}
	for _, tt := range tests {
		r := &domain.PayrollRun{Status: tt.from}
		if got := r.CanTransitionTo(tt.to); got != tt.want {
			t.Errorf("%s -> %s: got %v want %v", tt.from, tt.to, got, tt.want)
		}
	}
}

func TestPayrollRun_Validate(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		run  domain.PayrollRun
		err  error
	}{
		{"ok", domain.PayrollRun{SchoolID: "s", PeriodLabel: "Sep", PeriodStart: start, PeriodEnd: end}, nil},
		{"missing label", domain.PayrollRun{SchoolID: "s", PeriodStart: start, PeriodEnd: end}, domain.ErrInvalidPayrollRun},
		{"end before start", domain.PayrollRun{SchoolID: "s", PeriodLabel: "x", PeriodStart: end, PeriodEnd: start}, domain.ErrInvalidPayrollRunPeriod},
	}
	for _, tt := range tests {
		if err := tt.run.Validate(); !errors.Is(err, tt.err) {
			t.Errorf("%s: got %v want %v", tt.name, err, tt.err)
		}
	}
}

func TestPayrollRun_IsEditable(t *testing.T) {
	t.Parallel()
	if !(&domain.PayrollRun{Status: domain.PayrollRunStatusDraft}).IsEditable() {
		t.Error("draft should be editable")
	}
	if (&domain.PayrollRun{Status: domain.PayrollRunStatusPendingApproval}).IsEditable() {
		t.Error("pending approval must be frozen")
	}
}

func TestSalaryStructure_ComputeAndValidate(t *testing.T) {
	t.Parallel()
	ss := &domain.SalaryStructure{
		SchoolID: "s", StaffID: "st", BaseSalary: 1000,
		Allowances: []domain.AllowanceItem{{Type: domain.AllowanceHousing, Amount: 200}},
		Deductions: []domain.DeductionItem{
			{Type: domain.DeductionTax, Amount: 10, IsPercentage: true},
			{Type: domain.DeductionOther, Amount: 20},
		},
	}
	if err := ss.Validate(); err != nil {
		t.Fatal(err)
	}
	gross := ss.ComputeGross()
	if !near(gross, 1200) {
		t.Errorf("gross = %v", gross)
	}
	if got := ss.ComputeStandardDeductions(gross); !near(got, 140) {
		t.Errorf("deductions = %v", got)
	}

	bad := []domain.SalaryStructure{
		{SchoolID: "s", StaffID: "st", BaseSalary: 0},
		{SchoolID: "s", StaffID: "st", BaseSalary: 1, Deductions: []domain.DeductionItem{{Type: domain.DeductionTax, Amount: 150, IsPercentage: true}}},
		{SchoolID: "s", StaffID: "st", BaseSalary: 1, Allowances: []domain.AllowanceItem{{Type: "BOGUS", Amount: 5}}},
	}
	for i := range bad {
		if err := bad[i].Validate(); err == nil {
			t.Errorf("case %d: expected validation error", i)
		}
	}
}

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
