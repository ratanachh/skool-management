package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/payroll/domain"
)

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
