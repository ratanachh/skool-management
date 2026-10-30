package domain_test

import (
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/billing/domain"
)

func TestPlatformInvoice_RecalculateTotals(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		lineItems       []domain.PlatformInvoiceLineItem
		amountPaid      float64
		wantTotalAmount float64
		wantAmountDue   float64
		wantStatus      domain.PlatformInvoiceStatus
	}{
		{
			name:            "unpaid",
			lineItems:       []domain.PlatformInvoiceLineItem{{Amount: 500}},
			wantTotalAmount: 500,
			wantAmountDue:   500,
			wantStatus:      domain.InvoiceStatusPending,
		},
		{
			name:            "fully paid",
			lineItems:       []domain.PlatformInvoiceLineItem{{Amount: 500}},
			amountPaid:      500,
			wantTotalAmount: 500,
			wantAmountDue:   0,
			wantStatus:      domain.InvoiceStatusPaid,
		},
		{
			name:            "partially paid",
			lineItems:       []domain.PlatformInvoiceLineItem{{Amount: 500}},
			amountPaid:      200,
			wantTotalAmount: 500,
			wantAmountDue:   300,
			wantStatus:      domain.InvoiceStatusPartiallyPaid,
		},
		{
			// Regression test: a fully coupon/credit-discounted invoice with zero payment must
			// read PAID, not PENDING (see the same bug fixed in the 5.1 finance-service invoice).
			name:            "fully discounted with zero payment reads as PAID",
			lineItems:       []domain.PlatformInvoiceLineItem{{Amount: 500, DiscountAmount: 500}},
			amountPaid:      0,
			wantTotalAmount: 0,
			wantAmountDue:   0,
			wantStatus:      domain.InvoiceStatusPaid,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inv := &domain.PlatformInvoice{LineItems: tt.lineItems, AmountPaid: tt.amountPaid}
			inv.RecalculateTotals()

			if inv.TotalAmount != tt.wantTotalAmount {
				t.Errorf("TotalAmount = %v, want %v", inv.TotalAmount, tt.wantTotalAmount)
			}
			if inv.AmountDue != tt.wantAmountDue {
				t.Errorf("AmountDue = %v, want %v", inv.AmountDue, tt.wantAmountDue)
			}
			if inv.Status != tt.wantStatus {
				t.Errorf("Status = %v, want %v", inv.Status, tt.wantStatus)
			}
		})
	}
}

func TestPlatformInvoice_RefreshOverdueStatus(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 9, 24, 0, 0, 0, 0, time.UTC)
	pastDue := now.AddDate(0, 0, -5)
	futureDue := now.AddDate(0, 0, 5)

	tests := []struct {
		name        string
		status      domain.PlatformInvoiceStatus
		dueDate     time.Time
		amountDue   float64
		wantChanged bool
		wantStatus  domain.PlatformInvoiceStatus
	}{
		{"pending past due becomes overdue", domain.InvoiceStatusPending, pastDue, 100, true, domain.InvoiceStatusOverdue},
		{"pending not yet due stays pending", domain.InvoiceStatusPending, futureDue, 100, false, domain.InvoiceStatusPending},
		{"paid never becomes overdue", domain.InvoiceStatusPaid, pastDue, 0, false, domain.InvoiceStatusPaid},
		{"cancelled never becomes overdue", domain.InvoiceStatusCancelled, pastDue, 100, false, domain.InvoiceStatusCancelled},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inv := &domain.PlatformInvoice{Status: tt.status, DueDate: tt.dueDate, AmountDue: tt.amountDue}
			changed := inv.RefreshOverdueStatus(now)
			if changed != tt.wantChanged {
				t.Errorf("RefreshOverdueStatus() changed = %v, want %v", changed, tt.wantChanged)
			}
			if inv.Status != tt.wantStatus {
				t.Errorf("Status = %v, want %v", inv.Status, tt.wantStatus)
			}
		})
	}
}
