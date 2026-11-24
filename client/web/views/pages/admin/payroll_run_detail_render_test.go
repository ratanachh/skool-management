package admin_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
)

func TestPayrollRunDetailContent_RendersInKhmer(t *testing.T) {
	run := &domain.PayrollRun{
		ID:                "run-1",
		PeriodLabel:       "November 2026",
		PeriodStart:       time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
		Status:            domain.PayrollRunStatusApproved,
		GeneratedByUserID: "usr-1",
		TotalGrossAmount:  4000,
		TotalDeductions:   400,
		TotalNetAmount:    3600,
		CreatedAt:         time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC),
	}
	data := admin.PayrollRunDetailData{
		Run:           run,
		Period:        "វិច្ឆិកា 2026",
		Currency:      "KHR",
		CurrentUserID: "usr-1",
		Payslips: []domain.Payslip{
			{ID: "ps-1", StaffName: "Dara", EmployeeCode: "EMP-01", GrossAmount: 2000, TotalDeductions: 200, NetAmount: 1800},
		},
		Disbursement: []domain.DisbursementEntry{
			{StaffID: "st-1", StaffName: "Dara", BankName: "ABA", BankAccountNumber: "001234", NetAmount: 1800, HasBankDetails: true},
		},
		DisbursementTotal: 1800,
	}

	var buf bytes.Buffer
	if err := admin.PayrollRunDetailContent("km", data).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render: %v", err)
	}
	html := buf.String()
	for _, want := range []string{"វិច្ឆិកា 2026", "ត្រឡប់ទៅបញ្ជីការបើកប្រាក់ខែ", "ការបើកប្រាក់", "បោះពុម្ព", "៛3,600", "៛1,800", "ABA · 001234"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q in Khmer run detail", want)
		}
	}
	if strings.Contains(html, "payroll.runDetail.") {
		t.Error("an untranslated payroll.runDetail.* key was rendered")
	}
}
