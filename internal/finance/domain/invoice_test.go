package domain_test

import (
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/finance/domain"
)

func TestInvoice_RecalculateTotals(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		lineItems         []domain.InvoiceLineItem
		lateFineTotal     float64
		amountPaid        float64
		wantSubTotal      float64
		wantDiscountTotal float64
		wantTotalAmount   float64
		wantAmountDue     float64
		wantStatus        domain.InvoiceStatus
	}{
		{
			name: "no discounts, unpaid",
			lineItems: []domain.InvoiceLineItem{
				{Amount: 100, DiscountAmount: 0},
				{Amount: 50, DiscountAmount: 0},
			},
			wantSubTotal:      150,
			wantDiscountTotal: 0,
			wantTotalAmount:   150,
			wantAmountDue:     150,
			wantStatus:        domain.InvoiceStatusPending,
		},
		{
			name: "with discounts, unpaid",
			lineItems: []domain.InvoiceLineItem{
				{Amount: 100, DiscountAmount: 20},
			},
			wantSubTotal:      100,
			wantDiscountTotal: 20,
			wantTotalAmount:   80,
			wantAmountDue:     80,
			wantStatus:        domain.InvoiceStatusPending,
		},
		{
			name: "discount amount clamped to line amount",
			lineItems: []domain.InvoiceLineItem{
				{Amount: 100, DiscountAmount: 500}, // over-discount must not go negative
			},
			wantSubTotal:      100,
			wantDiscountTotal: 100,
			wantTotalAmount:   0,
			wantAmountDue:     0,
			wantStatus:        domain.InvoiceStatusPaid, // AmountDue <= 0 reads as fully paid
		},
		{
			name: "with late fine, unpaid",
			lineItems: []domain.InvoiceLineItem{
				{Amount: 100},
			},
			lateFineTotal:   10,
			wantSubTotal:    100,
			wantTotalAmount: 110,
			wantAmountDue:   110,
			wantStatus:      domain.InvoiceStatusPending,
		},
		{
			name: "fully paid",
			lineItems: []domain.InvoiceLineItem{
				{Amount: 100},
			},
			amountPaid:      100,
			wantSubTotal:    100,
			wantTotalAmount: 100,
			wantAmountDue:   0,
			wantStatus:      domain.InvoiceStatusPaid,
		},
		{
			name: "partially paid",
			lineItems: []domain.InvoiceLineItem{
				{Amount: 100},
			},
			amountPaid:      40,
			wantSubTotal:    100,
			wantTotalAmount: 100,
			wantAmountDue:   60,
			wantStatus:      domain.InvoiceStatusPartiallyPaid,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inv := &domain.Invoice{
				LineItems:     tt.lineItems,
				LateFineTotal: tt.lateFineTotal,
				AmountPaid:    tt.amountPaid,
			}
			inv.RecalculateTotals()

			if inv.SubTotal != tt.wantSubTotal {
				t.Errorf("SubTotal = %v, want %v", inv.SubTotal, tt.wantSubTotal)
			}
			if inv.DiscountTotal != tt.wantDiscountTotal {
				t.Errorf("DiscountTotal = %v, want %v", inv.DiscountTotal, tt.wantDiscountTotal)
			}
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

func TestInvoice_RefreshOverdueStatus(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 9, 24, 0, 0, 0, 0, time.UTC)
	pastDue := now.AddDate(0, 0, -5)
	futureDue := now.AddDate(0, 0, 5)

	tests := []struct {
		name        string
		status      domain.InvoiceStatus
		dueDate     time.Time
		amountDue   float64
		wantChanged bool
		wantStatus  domain.InvoiceStatus
	}{
		{
			name:        "pending invoice past due date becomes overdue",
			status:      domain.InvoiceStatusPending,
			dueDate:     pastDue,
			amountDue:   100,
			wantChanged: true,
			wantStatus:  domain.InvoiceStatusOverdue,
		},
		{
			name:        "pending invoice not yet due stays pending",
			status:      domain.InvoiceStatusPending,
			dueDate:     futureDue,
			amountDue:   100,
			wantChanged: false,
			wantStatus:  domain.InvoiceStatusPending,
		},
		{
			name:        "fully paid invoice never becomes overdue even if past due date",
			status:      domain.InvoiceStatusPaid,
			dueDate:     pastDue,
			amountDue:   0,
			wantChanged: false,
			wantStatus:  domain.InvoiceStatusPaid,
		},
		{
			name:        "cancelled invoice never becomes overdue",
			status:      domain.InvoiceStatusCancelled,
			dueDate:     pastDue,
			amountDue:   100,
			wantChanged: false,
			wantStatus:  domain.InvoiceStatusCancelled,
		},
		{
			name:        "overdue invoice with due date corrected into the future reverts to pending",
			status:      domain.InvoiceStatusOverdue,
			dueDate:     futureDue,
			amountDue:   100,
			wantChanged: true,
			wantStatus:  domain.InvoiceStatusPending,
		},
		{
			name:        "partially paid invoice past due becomes overdue",
			status:      domain.InvoiceStatusPartiallyPaid,
			dueDate:     pastDue,
			amountDue:   40,
			wantChanged: true,
			wantStatus:  domain.InvoiceStatusOverdue,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inv := &domain.Invoice{Status: tt.status, DueDate: tt.dueDate, AmountDue: tt.amountDue}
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

func TestFeeStructure_ComputeLateFine(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		lateFineType  domain.LateFineType
		lateFineValue float64
		graceDays     int
		subTotal      float64
		daysOverdue   int
		want          float64
	}{
		{
			name:        "no late fine rule configured",
			subTotal:    1000,
			daysOverdue: 10,
			want:        0,
		},
		{
			name:          "within grace period incurs no fine",
			lateFineType:  domain.LateFineTypeFlat,
			lateFineValue: 50,
			graceDays:     7,
			subTotal:      1000,
			daysOverdue:   5,
			want:          0,
		},
		{
			name:          "flat fine past grace period",
			lateFineType:  domain.LateFineTypeFlat,
			lateFineValue: 50,
			graceDays:     7,
			subTotal:      1000,
			daysOverdue:   10,
			want:          50,
		},
		{
			name:          "percentage fine past grace period",
			lateFineType:  domain.LateFineTypePercentage,
			lateFineValue: 5,
			graceDays:     0,
			subTotal:      1000,
			daysOverdue:   1,
			want:          50,
		},
		{
			name:          "exactly at grace boundary still incurs no fine",
			lateFineType:  domain.LateFineTypeFlat,
			lateFineValue: 50,
			graceDays:     7,
			subTotal:      1000,
			daysOverdue:   7,
			want:          0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fs := &domain.FeeStructure{LateFineType: tt.lateFineType, LateFineValue: tt.lateFineValue, LateFineGraceDays: tt.graceDays}
			got := fs.ComputeLateFine(tt.subTotal, tt.daysOverdue)
			if got != tt.want {
				t.Errorf("ComputeLateFine() = %v, want %v", got, tt.want)
			}
		})
	}
}
