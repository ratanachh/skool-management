package domain_test

import (
	"errors"
	"math"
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

// cents converts a money figure to whole cents, rounding half away from zero like NUMERIC(…,2).
func cents(x float64) int64 { return int64(math.Round(x * 100)) }

// wholeCents reports whether x is already a whole number of cents, allowing only float residue.
func wholeCents(x float64) bool { return math.Abs(x*100-math.Round(x*100)) < 1e-6 }

func TestPayslip_RecalculateTotals_MoneyInCents(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		base     float64
		items    []domain.PayslipLineItem
		wantNet  int64 // cents
		knownBug string
	}{
		{name: "tenths add up to exact cents", base: 0.1,
			items:   []domain.PayslipLineItem{{Category: domain.LineItemAllowance, Amount: 0.2}},
			wantNet: 30},
		{name: "many small bonuses do not drift", base: 1000,
			items: func() []domain.PayslipLineItem {
				out := make([]domain.PayslipLineItem, 0, 100)
				for range 100 {
					out = append(out, domain.PayslipLineItem{Category: domain.LineItemBonus, Amount: 0.01})
				}
				return out
			}(),
			wantNet: 100100},
		{name: "large salary keeps its cents", base: 99_999_999.99,
			items:   []domain.PayslipLineItem{{Category: domain.LineItemAllowance, Amount: 0.01}, {Category: domain.LineItemDeduction, Amount: -0.03}},
			wantNet: 9_999_999_997},
		{name: "negative adjustment within net", base: 500,
			items:   []domain.PayslipLineItem{{Category: domain.LineItemAdjustment, Amount: -0.15}, {Category: domain.LineItemAdjustment, Amount: 0.05}},
			wantNet: 49990},
		{name: "adjustment larger than gross keeps net equal to gross minus deductions", base: 100,
			items:    []domain.PayslipLineItem{{Category: domain.LineItemAdjustment, Amount: -150}},
			wantNet:  0,
			knownBug: "net is floored at zero but total_deductions keeps the full amount, so gross + additions - deductions != net"},
		{name: "standing deductions above gross keep net equal to gross minus deductions", base: 100,
			items:    []domain.PayslipLineItem{{Category: domain.LineItemDeduction, Amount: -80}, {Category: domain.LineItemUnpaidLeave, Amount: -40}},
			wantNet:  0,
			knownBug: "net is floored at zero but total_deductions keeps the full amount, so gross + additions - deductions != net"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if tt.knownBug != "" {
				t.Skip("known bug: " + tt.knownBug)
			}
			p := &domain.Payslip{BaseSalary: tt.base, LineItems: tt.items}
			p.RecalculateTotals()
			if got := cents(p.NetAmount); got != tt.wantNet {
				t.Errorf("net = %d cents, want %d", got, tt.wantNet)
			}
			if cents(p.GrossAmount)+cents(p.TotalAdditions)-cents(p.TotalDeductions) != cents(p.NetAmount) {
				t.Errorf("gross %v + additions %v - deductions %v != net %v", p.GrossAmount, p.TotalAdditions, p.TotalDeductions, p.NetAmount)
			}
			sum := cents(p.BaseSalary)
			for _, li := range p.LineItems {
				sum += cents(li.Amount)
			}
			if sum != cents(p.NetAmount) {
				t.Errorf("base + line items = %d cents, net = %d cents", sum, cents(p.NetAmount))
			}
			for name, v := range map[string]float64{"gross": p.GrossAmount, "deductions": p.TotalDeductions, "additions": p.TotalAdditions, "net": p.NetAmount} {
				if !wholeCents(v) {
					t.Errorf("%s = %v is not a whole number of cents", name, v)
				}
			}
		})
	}
}

func TestPayslipLineItemCategory_IsAddition(t *testing.T) {
	t.Parallel()
	tests := []struct {
		category domain.PayslipLineItemCategory
		want     bool
	}{
		{domain.LineItemAllowance, true},
		{domain.LineItemBonus, true},
		{domain.LineItemOvertime, true},
		{domain.LineItemDeduction, false},
		{domain.LineItemUnpaidLeave, false},
		{domain.LineItemAdjustment, false},
		{"UNKNOWN", false},
	}
	for _, tt := range tests {
		if got := tt.category.IsAddition(); got != tt.want {
			t.Errorf("%s.IsAddition() = %v, want %v", tt.category, got, tt.want)
		}
	}
}
