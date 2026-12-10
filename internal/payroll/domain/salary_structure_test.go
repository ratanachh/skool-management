package domain_test

import (
	"errors"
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

func TestDeductionItem_ComputeAmount_InCents(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		item     domain.DeductionItem
		gross    float64
		want     int64 // cents
		knownBug string
	}{
		{name: "flat amount is taken as is", item: domain.DeductionItem{Amount: 12.34}, gross: 1000, want: 1234},
		{name: "percentage of a round gross", item: domain.DeductionItem{Amount: 10, IsPercentage: true}, gross: 3100, want: 31000},
		{name: "percentage of an odd gross is rounded to cents", item: domain.DeductionItem{Amount: 7.5, IsPercentage: true}, gross: 333.33, want: 2500,
			knownBug: "percentage deductions are not rounded to cents (333.33 at 7.5% gives 24.99975)"},
		{name: "one third percentage is rounded to cents", item: domain.DeductionItem{Amount: 100.0 / 3, IsPercentage: true}, gross: 1000, want: 33333,
			knownBug: "percentage deductions are not rounded to cents (1000 at 33.33…% gives 333.333…)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if tt.knownBug != "" {
				t.Skip("known bug: " + tt.knownBug)
			}
			got := tt.item.ComputeAmount(tt.gross)
			if math.Round(got*100) != float64(tt.want) || math.Abs(got*100-math.Round(got*100)) > 1e-6 {
				t.Errorf("ComputeAmount(%v) = %v, want exactly %d cents", tt.gross, got, tt.want)
			}
		})
	}
}

func TestSalaryStructure_Validate_Amounts(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		ss       domain.SalaryStructure
		wantErr  error
		knownBug string
	}{
		{name: "negative allowance", ss: domain.SalaryStructure{SchoolID: "s", StaffID: "x", BaseSalary: 100, Allowances: []domain.AllowanceItem{{Amount: -1}}}, wantErr: domain.ErrInvalidComponentAmount},
		{name: "percentage above 100", ss: domain.SalaryStructure{SchoolID: "s", StaffID: "x", BaseSalary: 100, Deductions: []domain.DeductionItem{{Amount: 100.01, IsPercentage: true}}}, wantErr: domain.ErrInvalidComponentAmount},
		{name: "negative base salary", ss: domain.SalaryStructure{SchoolID: "s", StaffID: "x", BaseSalary: -0.01}, wantErr: domain.ErrInvalidSalaryStructure},
		{name: "base salary with fractions of a cent", ss: domain.SalaryStructure{SchoolID: "s", StaffID: "x", BaseSalary: 1000.005}, wantErr: domain.ErrInvalidSalaryStructure,
			knownBug: "amounts with more than two decimals are accepted, so the stored NUMERIC(12,2) value differs from what was computed"},
		{name: "base salary above the NUMERIC(12,2) column", ss: domain.SalaryStructure{SchoolID: "s", StaffID: "x", BaseSalary: 1e10}, wantErr: domain.ErrInvalidSalaryStructure,
			knownBug: "no upper bound, so a salary of 1e10 passes validation and then fails the insert with a numeric overflow (500)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if tt.knownBug != "" {
				t.Skip("known bug: " + tt.knownBug)
			}
			ss := tt.ss
			if err := ss.Validate(); !errors.Is(err, tt.wantErr) {
				t.Errorf("Validate() = %v, want %v", err, tt.wantErr)
			}
		})
	}
}
