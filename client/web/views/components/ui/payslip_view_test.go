package ui_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/views/components/ui"
)

func TestToMinorUnits_AvoidsFloatDrift(t *testing.T) {
	// Classic IEEE-754 float64 drift case: 0.1 + 0.2 == 0.30000000000000004
	totalMinor := ui.ToMinorUnits(0.1) + ui.ToMinorUnits(0.2)
	if totalMinor != 30 {
		t.Fatalf("totalMinor = %d, want 30", totalMinor)
	}
	if got := ui.FromMinorUnits(totalMinor); got != 0.3 {
		t.Fatalf("FromMinorUnits(30) = %v, want 0.3", got)
	}

	negMinor := ui.ToMinorUnits(-125.25) + ui.ToMinorUnits(-75.00)
	if negMinor != -20025 {
		t.Fatalf("negMinor = %d, want -20025", negMinor)
	}
	if got := ui.FromMinorUnits(negMinor); got != -200.25 {
		t.Fatalf("FromMinorUnits(-20025) = %v, want -200.25", got)
	}
}

func TestBuildPayslipDetail_MinorUnitSubtotals(t *testing.T) {
	p := &domain.Payslip{
		ID:              "ps-1",
		StaffName:       "Sokha Teacher",
		EmployeeCode:    "EMP-101",
		BaseSalary:      1000.10,
		GrossAmount:     1100.30,
		TotalDeductions: 50.30,
		NetAmount:       1050.00,
		LineItems: []domain.PayslipLineItem{
			{Category: domain.LineItemAllowance, Name: "Transport", Amount: 100.20},
			{Category: domain.LineItemDeduction, Name: "Tax", Amount: -50.30},
		},
	}

	detail := ui.BuildPayslipDetail(p, "November 2026", "payroll.runs.status.DRAFT", "neutral", "payroll.runDetail.adjustmentsEmpty")
	if len(detail.Groups) != 3 {
		t.Fatalf("groups = %d, want 3 (Earnings, Deductions, Adjustments)", len(detail.Groups))
	}
	if detail.Groups[0].Subtotal != 1100.30 {
		t.Errorf("earnings subtotal = %v, want 1100.30", detail.Groups[0].Subtotal)
	}
	if detail.Groups[1].Subtotal != -50.30 {
		t.Errorf("deductions subtotal = %v, want -50.30", detail.Groups[1].Subtotal)
	}
	if detail.Groups[2].EmptyKey != "payroll.runDetail.adjustmentsEmpty" {
		t.Errorf("adjustments empty key = %q", detail.Groups[2].EmptyKey)
	}

	var buf bytes.Buffer
	if err := ui.PayslipView("en", "USD", detail, nil).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render PayslipView: %v", err)
	}
	html := buf.String()
	for _, want := range []string{"EMP-101", "$1,000.10", "$100.20", "$1,100.30", "-$50.30", "No adjustments", "$1,050.00"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q in rendered PayslipView", want)
		}
	}
}
