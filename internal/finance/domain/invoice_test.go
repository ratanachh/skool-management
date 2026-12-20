package domain_test

import (
	"errors"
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
		// A percentage fine rounds once to the cent, half away from zero, on exact cents. The fine
		// is one charge once the grace period is over: it does not grow with the days overdue.
		{name: "10 percent of 33.35 is 3.335, rounded half up to 3.34", lateFineType: domain.LateFineTypePercentage, lateFineValue: 10, subTotal: 33.35, daysOverdue: 1, want: 3.34},
		{name: "5 percent of 120.45 one day past grace is 6.0225, rounded to 6.02", lateFineType: domain.LateFineTypePercentage, lateFineValue: 5, graceDays: 3, subTotal: 120.45, daysOverdue: 4, want: 6.02},
		{name: "5 percent of 120.45 thirty days overdue is still 6.02", lateFineType: domain.LateFineTypePercentage, lateFineValue: 5, graceDays: 3, subTotal: 120.45, daysOverdue: 30, want: 6.02},
		{name: "5 percent of 120.45 inside the grace period is nothing", lateFineType: domain.LateFineTypePercentage, lateFineValue: 5, graceDays: 3, subTotal: 120.45, daysOverdue: 3, want: 0},
		{name: "2.5 percent of 120.45 is 3.01125, rounded to 3.01", lateFineType: domain.LateFineTypePercentage, lateFineValue: 2.5, subTotal: 120.45, daysOverdue: 10, want: 3.01},
		{name: "10 percent of 1.45 is 0.145, rounded half up to 0.15", lateFineType: domain.LateFineTypePercentage, lateFineValue: 10, subTotal: 1.45, daysOverdue: 10, want: 0.15},
		{name: "1.15 percent of 30.00 is 0.345, rounded half up to 0.35", lateFineType: domain.LateFineTypePercentage, lateFineValue: 1.15, subTotal: 30, daysOverdue: 10, want: 0.35},
		{name: "1.5 percent of 0.70 is 0.0105, rounded to 0.01", lateFineType: domain.LateFineTypePercentage, lateFineValue: 1.5, subTotal: 0.70, daysOverdue: 10, want: 0.01},
		{name: "a flat fine is a whole number of cents", lateFineType: domain.LateFineTypeFlat, lateFineValue: 0.30000000000000004, subTotal: 100, daysOverdue: 10, want: 0.30},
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

func TestInvoice_Validate(t *testing.T) {
	t.Parallel()

	issue := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	item := []domain.InvoiceLineItem{{FeeHeadType: domain.FeeHeadTuition, Amount: 100, NetAmount: 100}}
	tests := []struct {
		name       string
		inv        domain.Invoice
		wantErr    bool
		wantStatus domain.InvoiceStatus
	}{
		{name: "valid invoice defaults to PENDING", inv: domain.Invoice{SchoolID: "s1", StudentID: "std-1", LineItems: item, IssueDate: issue, DueDate: issue.AddDate(0, 0, 14)}, wantStatus: domain.InvoiceStatusPending},
		{name: "due on the issue date is allowed", inv: domain.Invoice{SchoolID: "s1", StudentID: "std-1", LineItems: item, IssueDate: issue, DueDate: issue}, wantStatus: domain.InvoiceStatusPending},
		{name: "explicit status is kept", inv: domain.Invoice{SchoolID: "s1", StudentID: "std-1", LineItems: item, IssueDate: issue, DueDate: issue, Status: domain.InvoiceStatusPaid}, wantStatus: domain.InvoiceStatusPaid},
		{name: "missing school_id", inv: domain.Invoice{StudentID: "std-1", LineItems: item, IssueDate: issue, DueDate: issue}, wantErr: true},
		{name: "blank student_id", inv: domain.Invoice{SchoolID: "s1", StudentID: " ", LineItems: item, IssueDate: issue, DueDate: issue}, wantErr: true},
		{name: "no line items", inv: domain.Invoice{SchoolID: "s1", StudentID: "std-1", IssueDate: issue, DueDate: issue}, wantErr: true},
		{name: "due before issue", inv: domain.Invoice{SchoolID: "s1", StudentID: "std-1", LineItems: item, IssueDate: issue, DueDate: issue.AddDate(0, 0, -1)}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inv := tt.inv
			err := inv.Validate()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && inv.Status != tt.wantStatus {
				t.Errorf("Status = %q, want %q", inv.Status, tt.wantStatus)
			}
		})
	}
}

func TestInvoice_DaysOverdue(t *testing.T) {
	t.Parallel()

	due := time.Date(2026, 9, 15, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		asOf time.Time
		want int
	}{
		{name: "before the due date", asOf: due.AddDate(0, 0, -3), want: 0},
		{name: "exactly at the due date", asOf: due, want: 0},
		{name: "part of the first day late counts as zero whole days", asOf: due.Add(23 * time.Hour), want: 0},
		{name: "one whole day late", asOf: due.AddDate(0, 0, 1), want: 1},
		{name: "thirty days late", asOf: due.AddDate(0, 0, 30).Add(5 * time.Hour), want: 30},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inv := domain.Invoice{DueDate: due}
			if got := inv.DaysOverdue(tt.asOf); got != tt.want {
				t.Errorf("DaysOverdue() = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestInvoice_RecalculateTotals_FullPaymentOfCentAmountsSettlesTheInvoice(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		lines []float64
		paid  float64
	}{
		{name: "two lines whose float sum overshoots", lines: []float64{120.45, 80.15}, paid: 200.60},
		{name: "a large line plus a small one", lines: []float64{1000.10, 0.20}, paid: 1000.30},
		{name: "ten and twenty cents", lines: []float64{0.10, 0.20}, paid: 0.30},
		{name: "two lines whose float sum undershoots", lines: []float64{10.10, 20.20}, paid: 30.30},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inv := domain.Invoice{Status: domain.InvoiceStatusPending, AmountPaid: tt.paid}
			for _, a := range tt.lines {
				inv.LineItems = append(inv.LineItems, domain.InvoiceLineItem{FeeHeadType: domain.FeeHeadTuition, Amount: a})
			}
			inv.RecalculateTotals()
			if inv.Status != domain.InvoiceStatusPaid || inv.AmountDue != 0 {
				t.Errorf("paying %v in full left status=%s due=%g; want PAID with nothing due", tt.paid, inv.Status, inv.AmountDue)
			}
		})
	}
}

func TestInvoice_ApplyPayment(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		status     domain.InvoiceStatus
		paid       float64
		amount     float64
		wantErr    error
		wantPaid   float64
		wantDue    float64
		wantStatus domain.InvoiceStatus
	}{
		{name: "part payment", status: domain.InvoiceStatusPending, amount: 100, wantPaid: 100, wantDue: 100.60, wantStatus: domain.InvoiceStatusPartiallyPaid},
		{name: "exact remainder in cents settles it", status: domain.InvoiceStatusPartiallyPaid, paid: 120.45, amount: 80.15, wantPaid: 200.60, wantDue: 0, wantStatus: domain.InvoiceStatusPaid},
		{name: "one cent more than due is refused", status: domain.InvoiceStatusPending, amount: 200.61, wantErr: domain.ErrPaymentExceedsDue, wantDue: 200.60, wantStatus: domain.InvoiceStatusPending},
		{name: "anything on a settled invoice is refused", status: domain.InvoiceStatusPaid, paid: 200.60, amount: 0.01, wantErr: domain.ErrPaymentExceedsDue, wantPaid: 200.60, wantStatus: domain.InvoiceStatusPaid},
		{name: "zero is refused", status: domain.InvoiceStatusPending, amount: 0, wantErr: domain.ErrPaymentExceedsDue, wantDue: 200.60, wantStatus: domain.InvoiceStatusPending},
		{name: "negative is refused", status: domain.InvoiceStatusPending, amount: -5, wantErr: domain.ErrPaymentExceedsDue, wantDue: 200.60, wantStatus: domain.InvoiceStatusPending},
		{name: "a cancelled invoice accepts nothing", status: domain.InvoiceStatusCancelled, amount: 50, wantErr: domain.ErrInvoiceNotPayable, wantDue: 200.60, wantStatus: domain.InvoiceStatusCancelled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inv := domain.Invoice{Status: tt.status, AmountPaid: tt.paid, LineItems: []domain.InvoiceLineItem{
				{FeeHeadType: domain.FeeHeadTuition, Amount: 120.45}, {FeeHeadType: domain.FeeHeadTransport, Amount: 80.15},
			}}
			inv.RecalculateTotals()

			err := inv.ApplyPayment(tt.amount)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("ApplyPayment(%v) error = %v, want %v", tt.amount, err, tt.wantErr)
			}
			if inv.AmountPaid != tt.wantPaid || inv.AmountDue != tt.wantDue || inv.Status != tt.wantStatus {
				t.Errorf("after ApplyPayment(%v): paid=%v due=%v status=%s; want paid=%v due=%v status=%s",
					tt.amount, inv.AmountPaid, inv.AmountDue, inv.Status, tt.wantPaid, tt.wantDue, tt.wantStatus)
			}
		})
	}
}
