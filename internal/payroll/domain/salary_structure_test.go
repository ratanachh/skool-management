package domain_test

import (
	"math"
	"testing"

	"github.com/ratanachh/skool-management/internal/payroll/domain"
)

func near(a, b float64) bool { return math.Abs(a-b) < 0.0001 }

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
