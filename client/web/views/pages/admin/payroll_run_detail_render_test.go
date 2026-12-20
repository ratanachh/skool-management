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
			{StaffID: "st-1", StaffName: "Dara", BankName: "Demo Bank", BankAccountNumber: "001234", NetAmount: 1800, HasBankDetails: true},
		},
		DisbursementTotal: 1800,
	}

	var buf bytes.Buffer
	if err := admin.PayrollRunDetailContent("km", data).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render: %v", err)
	}
	html := buf.String()
	for _, want := range []string{"វិច្ឆិកា 2026", "ត្រឡប់ទៅបញ្ជីការបើកប្រាក់ខែ", "ការបើកប្រាក់", "បោះពុម្ព", "៛3,600", "៛1,800", "Demo Bank · 001234"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q in Khmer run detail", want)
		}
	}
	if strings.Contains(html, "payroll.runDetail.") {
		t.Error("an untranslated payroll.runDetail.* key was rendered")
	}
}

func TestPayrollRunDetailContent_DeductionShortfallAndLateLeaveHint(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		lang          string
		status        domain.PayrollRunStatus
		shortfall     float64
		wantShortfall string // rendered shortfall text; empty means none is shown
		wantHint      string // rendered late-leave hint; empty means none is shown
	}{
		{name: "approved run shows a non-zero shortfall", lang: "en", status: domain.PayrollRunStatusApproved, shortfall: 250.5,
			wantShortfall: "Not deducted (still owed)"},
		{name: "khmer shortfall label", lang: "km", status: domain.PayrollRunStatusPaid, shortfall: 10,
			wantShortfall: "មិនបានកាត់ (នៅជំពាក់)"},
		{name: "zero shortfall is not shown", lang: "en", status: domain.PayrollRunStatusApproved},
		{name: "draft run explains late-approved leave", lang: "en", status: domain.PayrollRunStatusDraft,
			wantHint: "Leave approved after this run was generated is not included"},
		{name: "khmer late-leave hint", lang: "km", status: domain.PayrollRunStatusDraft,
			wantHint: "ការឈប់សម្រាកដែលបានអនុម័តក្រោយពេលបង្កើតការបើកប្រាក់ខែនេះ"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			data := admin.PayrollRunDetailData{
				Run:      &domain.PayrollRun{ID: "run-1", PeriodLabel: "November 2026", Status: tt.status},
				Period:   "November 2026",
				Currency: "USD",
				Payslips: []domain.Payslip{{ID: "ps-1", StaffName: "Dara", NetAmount: 0}},
				Disbursement: []domain.DisbursementEntry{
					{StaffID: "st-1", StaffName: "Dara", BankName: "Demo Bank", BankAccountNumber: "001", HasBankDetails: true, DeductionShortfall: tt.shortfall},
				},
			}
			var buf bytes.Buffer
			if err := admin.PayrollRunDetailContent(tt.lang, data).Render(context.Background(), &buf); err != nil {
				t.Fatalf("render: %v", err)
			}
			html := buf.String()
			hasShortfall := strings.Contains(html, `data-testid="disbursement-shortfall"`)
			if hasShortfall != (tt.wantShortfall != "") {
				t.Errorf("shortfall shown = %v, want %v", hasShortfall, tt.wantShortfall != "")
			}
			if tt.wantShortfall != "" && !strings.Contains(html, tt.wantShortfall) {
				t.Errorf("missing shortfall label %q", tt.wantShortfall)
			}
			if tt.shortfall == 250.5 && !strings.Contains(html, "250.50") {
				t.Error("shortfall amount 250.50 not rendered")
			}
			hasHint := strings.Contains(html, `data-testid="late-leave-hint"`)
			if hasHint != (tt.wantHint != "") {
				t.Errorf("late-leave hint shown = %v, want %v", hasHint, tt.wantHint != "")
			}
			if tt.wantHint != "" && !strings.Contains(html, tt.wantHint) {
				t.Errorf("missing hint %q", tt.wantHint)
			}
		})
	}
}
