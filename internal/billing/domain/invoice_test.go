package domain_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/billing/domain"
)

func TestPlatformInvoice_RecalculateTotals(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		status          domain.PlatformInvoiceStatus
		lineItems       []domain.PlatformInvoiceLineItem
		amountPaid      float64
		wantSubTotal    float64
		wantDiscount    float64
		wantTotalAmount float64
		wantAmountDue   float64
		wantStatus      domain.PlatformInvoiceStatus
	}{
		{
			name:            "unpaid",
			lineItems:       []domain.PlatformInvoiceLineItem{{Amount: 500}},
			wantSubTotal:    500,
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
			wantSubTotal:    500,
			wantDiscount:    500,
			wantTotalAmount: 0,
			wantAmountDue:   0,
			wantStatus:      domain.InvoiceStatusPaid,
		},
		{
			name: "several line items sum gross, discount and net separately",
			lineItems: []domain.PlatformInvoiceLineItem{
				{Amount: 300, DiscountAmount: 30},
				{Amount: 200.50, DiscountAmount: 0.50},
			},
			wantSubTotal:    500.50,
			wantDiscount:    30.50,
			wantTotalAmount: 470,
			wantAmountDue:   470,
			wantStatus:      domain.InvoiceStatusPending,
		},
		{
			name:            "a discount larger than the line amount is capped at the line amount",
			lineItems:       []domain.PlatformInvoiceLineItem{{Amount: 100, DiscountAmount: 150}},
			wantSubTotal:    100,
			wantDiscount:    100,
			wantTotalAmount: 0,
			wantAmountDue:   0,
			wantStatus:      domain.InvoiceStatusPaid,
		},
		{
			name:            "an overpayment never makes the amount due negative",
			lineItems:       []domain.PlatformInvoiceLineItem{{Amount: 100}},
			amountPaid:      150,
			wantSubTotal:    100,
			wantTotalAmount: 100,
			wantAmountDue:   0,
			wantStatus:      domain.InvoiceStatusPaid,
		},
		{
			name:            "a cent left owing keeps the invoice partially paid",
			lineItems:       []domain.PlatformInvoiceLineItem{{Amount: 100}},
			amountPaid:      99.99,
			wantSubTotal:    100,
			wantTotalAmount: 100,
			wantAmountDue:   0.01,
			wantStatus:      domain.InvoiceStatusPartiallyPaid,
		},
		{
			name:            "an unpaid overdue invoice stays overdue",
			status:          domain.InvoiceStatusOverdue,
			lineItems:       []domain.PlatformInvoiceLineItem{{Amount: 100}},
			wantSubTotal:    100,
			wantTotalAmount: 100,
			wantAmountDue:   100,
			wantStatus:      domain.InvoiceStatusOverdue,
		},
		{
			name:            "a cancelled invoice keeps its status when totals change",
			status:          domain.InvoiceStatusCancelled,
			lineItems:       []domain.PlatformInvoiceLineItem{{Amount: 100}},
			amountPaid:      100,
			wantSubTotal:    100,
			wantTotalAmount: 100,
			wantAmountDue:   0,
			wantStatus:      domain.InvoiceStatusCancelled,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inv := &domain.PlatformInvoice{Status: tt.status, LineItems: tt.lineItems, AmountPaid: tt.amountPaid}
			inv.RecalculateTotals()

			if tt.wantSubTotal != 0 && inv.SubTotal != tt.wantSubTotal {
				t.Errorf("SubTotal = %v, want %v", inv.SubTotal, tt.wantSubTotal)
			}
			if inv.DiscountTotal != tt.wantDiscount {
				t.Errorf("DiscountTotal = %v, want %v", inv.DiscountTotal, tt.wantDiscount)
			}
			for i, li := range inv.LineItems {
				if li.NetAmount != li.Amount-li.DiscountAmount {
					t.Errorf("line %d NetAmount = %v, want Amount-DiscountAmount = %v", i, li.NetAmount, li.Amount-li.DiscountAmount)
				}
			}

			if inv.TotalAmount != tt.wantTotalAmount {
				t.Errorf("TotalAmount = %v, want %v", inv.TotalAmount, tt.wantTotalAmount)
			}
			if !sameCents(inv.AmountDue, tt.wantAmountDue) {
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
		amountPaid  float64
		wantChanged bool
		wantStatus  domain.PlatformInvoiceStatus
	}{
		{"pending past due becomes overdue", domain.InvoiceStatusPending, pastDue, 100, 0, true, domain.InvoiceStatusOverdue},
		{"pending not yet due stays pending", domain.InvoiceStatusPending, futureDue, 100, 0, false, domain.InvoiceStatusPending},
		{"paid never becomes overdue", domain.InvoiceStatusPaid, pastDue, 0, 100, false, domain.InvoiceStatusPaid},
		{"cancelled never becomes overdue", domain.InvoiceStatusCancelled, pastDue, 100, 0, false, domain.InvoiceStatusCancelled},
		{"partially paid past due becomes overdue", domain.InvoiceStatusPartiallyPaid, pastDue, 40, 60, true, domain.InvoiceStatusOverdue},
		{"already overdue stays overdue without reporting a change", domain.InvoiceStatusOverdue, pastDue, 100, 0, false, domain.InvoiceStatusOverdue},
		{"overdue with a moved-out due date reverts to pending when nothing is paid", domain.InvoiceStatusOverdue, futureDue, 100, 0, true, domain.InvoiceStatusPending},
		{"overdue with a moved-out due date reverts to partially paid when something is paid", domain.InvoiceStatusOverdue, futureDue, 40, 60, true, domain.InvoiceStatusPartiallyPaid},
		{"nothing owing past the due date is not overdue", domain.InvoiceStatusPending, pastDue, 0, 0, false, domain.InvoiceStatusPending},
		{"due exactly now is not yet overdue", domain.InvoiceStatusPending, now, 100, 0, false, domain.InvoiceStatusPending},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inv := &domain.PlatformInvoice{Status: tt.status, DueDate: tt.dueDate, AmountDue: tt.amountDue, AmountPaid: tt.amountPaid}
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

func TestPlatformInvoice_Validate(t *testing.T) {
	t.Parallel()

	issue := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	valid := func() *domain.PlatformInvoice {
		return &domain.PlatformInvoice{
			TenantID: "tenant-a", SubscriptionID: "sub-a", IssueDate: issue, DueDate: issue.AddDate(0, 0, 14),
			LineItems: []domain.PlatformInvoiceLineItem{{Description: "Monthly", Amount: 100}},
		}
	}

	tests := []struct {
		name       string
		mutate     func(inv *domain.PlatformInvoice)
		wantErr    error
		wantAnyErr bool
		wantStatus domain.PlatformInvoiceStatus
	}{
		{name: "a complete invoice defaults to PENDING", mutate: func(*domain.PlatformInvoice) {}, wantStatus: domain.InvoiceStatusPending},
		{name: "an explicit status is kept", mutate: func(inv *domain.PlatformInvoice) { inv.Status = domain.InvoiceStatusOverdue }, wantStatus: domain.InvoiceStatusOverdue},
		{name: "due on the issue date is allowed", mutate: func(inv *domain.PlatformInvoice) { inv.DueDate = inv.IssueDate }, wantStatus: domain.InvoiceStatusPending},
		{name: "a blank tenant is rejected", mutate: func(inv *domain.PlatformInvoice) { inv.TenantID = "  " }, wantErr: domain.ErrInvalidInvoice},
		{name: "a blank subscription is rejected", mutate: func(inv *domain.PlatformInvoice) { inv.SubscriptionID = "" }, wantErr: domain.ErrInvalidInvoice},
		{name: "an invoice without line items is rejected", mutate: func(inv *domain.PlatformInvoice) { inv.LineItems = nil }, wantErr: domain.ErrInvalidInvoice},
		{name: "a due date before the issue date is rejected", mutate: func(inv *domain.PlatformInvoice) { inv.DueDate = inv.IssueDate.AddDate(0, 0, -1) }, wantAnyErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inv := valid()
			tt.mutate(inv)
			err := inv.Validate()
			switch {
			case tt.wantErr != nil:
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("Validate() = %v, want %v", err, tt.wantErr)
				}
			case tt.wantAnyErr:
				if err == nil {
					t.Fatal("Validate() = nil, want an error")
				}
			default:
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				if inv.Status != tt.wantStatus {
					t.Errorf("Status = %v, want %v", inv.Status, tt.wantStatus)
				}
			}
		})
	}
}

func TestPlatformInvoice_DaysOverdue(t *testing.T) {
	t.Parallel()

	due := time.Date(2026, 9, 10, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		asOf time.Time
		want int
	}{
		{"before the due date", due.AddDate(0, 0, -3), 0},
		{"on the due date", due, 0},
		{"less than a day late counts as zero whole days", due.Add(23 * time.Hour), 0},
		{"exactly one day late", due.AddDate(0, 0, 1), 1},
		{"ten and a half days late", due.Add(10*24*time.Hour + 12*time.Hour), 10},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inv := &domain.PlatformInvoice{DueDate: due}
			if got := inv.DaysOverdue(tt.asOf); got != tt.want {
				t.Errorf("DaysOverdue() = %d, want %d", got, tt.want)
			}
		})
	}
}

// sameCents compares two money amounts to the cent, the precision the database stores.
func sameCents(a float64, b float64) bool {
	return math.Round(a*100) == math.Round(b*100)
}

func TestPlatformInvoice_RecalculateTotalsSettlesCentAmountsExactly(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		lines []float64
		paid  float64
	}{
		{"120.45 + 80.15 paid with 200.60", []float64{120.45, 80.15}, 200.60},
		{"1000.10 + 0.20 paid with 1000.30", []float64{1000.10, 0.20}, 1000.30},
		{"0.10 + 0.20 paid with 0.30", []float64{0.10, 0.20}, 0.30},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inv := &domain.PlatformInvoice{AmountPaid: tt.paid}
			for _, amount := range tt.lines {
				inv.LineItems = append(inv.LineItems, domain.PlatformInvoiceLineItem{Description: "line", Amount: amount})
			}
			inv.RecalculateTotals()
			if inv.AmountDue != 0 || inv.Status != domain.InvoiceStatusPaid {
				t.Errorf("AmountDue = %v, Status = %s; want 0 and PAID", inv.AmountDue, inv.Status)
			}
		})
	}
}

func TestPlatformInvoice_ApplyPaymentChecksTheInvoiceCanTakeIt(t *testing.T) {
	t.Parallel()

	newInvoice := func(status domain.PlatformInvoiceStatus, paid float64) *domain.PlatformInvoice {
		inv := &domain.PlatformInvoice{
			Status:     status,
			AmountPaid: paid,
			LineItems:  []domain.PlatformInvoiceLineItem{{Description: "a", Amount: 120.45}, {Description: "b", Amount: 80.15}},
		}
		inv.RecalculateTotals()
		if status == domain.InvoiceStatusCancelled {
			inv.Status = status
		}
		return inv
	}

	tests := []struct {
		name       string
		status     domain.PlatformInvoiceStatus
		paid       float64
		amount     float64
		wantErr    error
		wantPaid   float64
		wantStatus domain.PlatformInvoiceStatus
	}{
		{name: "full payment settles the invoice", status: domain.InvoiceStatusPending, amount: 200.60, wantPaid: 200.60, wantStatus: domain.InvoiceStatusPaid},
		{name: "two parts that add up to the total settle it", status: domain.InvoiceStatusPending, paid: 120.45, amount: 80.15, wantPaid: 200.60, wantStatus: domain.InvoiceStatusPaid},
		{name: "a part payment leaves it partially paid", status: domain.InvoiceStatusPending, amount: 0.60, wantPaid: 0.60, wantStatus: domain.InvoiceStatusPartiallyPaid},
		{name: "one cent more than due is refused", status: domain.InvoiceStatusPending, amount: 200.61, wantErr: domain.ErrPaymentExceedsDue},
		{name: "a zero amount is refused", status: domain.InvoiceStatusPending, amount: 0, wantErr: domain.ErrPaymentExceedsDue},
		{name: "a negative amount is refused", status: domain.InvoiceStatusPending, amount: -5, wantErr: domain.ErrPaymentExceedsDue},
		{name: "a cancelled invoice takes no payment", status: domain.InvoiceStatusCancelled, amount: 10, wantErr: domain.ErrInvoiceNotPayable},
		{name: "a paid invoice takes no payment", status: domain.InvoiceStatusPending, paid: 200.60, amount: 0.01, wantErr: domain.ErrInvoiceNotPayable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inv := newInvoice(tt.status, tt.paid)
			before := inv.AmountPaid
			err := inv.ApplyPayment(tt.amount)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("ApplyPayment(%v) error = %v, want %v", tt.amount, err, tt.wantErr)
			}
			if tt.wantErr != nil {
				if inv.AmountPaid != before {
					t.Errorf("refused payment changed AmountPaid from %v to %v", before, inv.AmountPaid)
				}
				return
			}
			if inv.AmountPaid != tt.wantPaid || inv.Status != tt.wantStatus {
				t.Errorf("after ApplyPayment: paid %v status %s, want %v %s", inv.AmountPaid, inv.Status, tt.wantPaid, tt.wantStatus)
			}
		})
	}
}
