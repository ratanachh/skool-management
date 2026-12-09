package domain

import (
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrInvoiceNotFound         = apperr.New("platform invoice not found")
	ErrInvalidInvoice          = apperr.New("tenant_id, subscription_id, and at least one line item are required")
	ErrInvoiceAlreadyCancelled = apperr.New("invoice is already cancelled")
	ErrInvalidInvoiceCancel    = apperr.New("a fully or partially paid invoice cannot be cancelled; refund payments first")
)

// PlatformInvoiceStatus represents the payment lifecycle state of a platform subscription invoice.
type PlatformInvoiceStatus string

const (
	InvoiceStatusPending       PlatformInvoiceStatus = "PENDING"
	InvoiceStatusPartiallyPaid PlatformInvoiceStatus = "PARTIALLY_PAID"
	InvoiceStatusPaid          PlatformInvoiceStatus = "PAID"
	InvoiceStatusOverdue       PlatformInvoiceStatus = "OVERDUE"
	InvoiceStatusCancelled     PlatformInvoiceStatus = "CANCELLED"
)

// PlatformInvoiceLineItem itemizes one charge on a platform invoice (subscription renewal,
// proration adjustment, etc).
type PlatformInvoiceLineItem struct {
	Description    string  `json:"description"`
	Amount         float64 `json:"amount"`          // gross amount before discount
	DiscountAmount float64 `json:"discount_amount"` // coupon + credit-balance discounts combined
	NetAmount      float64 `json:"net_amount"`      // Amount - DiscountAmount
}

// PlatformInvoice represents a billed statement for one tenant's subscription billing period.
type PlatformInvoice struct {
	ID             string `json:"id"`
	TenantID       string `json:"tenant_id"`
	TenantName     string `json:"tenant_name,omitempty"`
	SubscriptionID string `json:"subscription_id"`
	PeriodLabel    string `json:"period_label"` // e.g. "September 2026", "2026 Annual"

	IssueDate time.Time `json:"issue_date"`
	DueDate   time.Time `json:"due_date"`

	LineItems []PlatformInvoiceLineItem `json:"line_items"`

	SubTotal      float64 `json:"sub_total"`
	DiscountTotal float64 `json:"discount_total"`
	TotalAmount   float64 `json:"total_amount"`
	AmountPaid    float64 `json:"amount_paid"`
	AmountDue     float64 `json:"amount_due"`

	Status PlatformInvoiceStatus `json:"status"`

	CancelledReason string     `json:"cancelled_reason,omitempty"`
	CancelledAt     *time.Time `json:"cancelled_at,omitempty"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (inv *PlatformInvoice) Validate() error {
	if strings.TrimSpace(inv.TenantID) == "" || strings.TrimSpace(inv.SubscriptionID) == "" || len(inv.LineItems) == 0 {
		return ErrInvalidInvoice
	}
	if inv.DueDate.Before(inv.IssueDate) {
		return apperr.New("due_date cannot be before issue_date")
	}
	if inv.Status == "" {
		inv.Status = InvoiceStatusPending
	}
	return nil
}

// RecalculateTotals recomputes SubTotal/DiscountTotal/TotalAmount/AmountDue from LineItems and
// AmountPaid, then re-derives Status. Call after mutating LineItems or AmountPaid. The sums are
// exact: every amount is rounded to whole cents and added as int64 (see ToCents).
func (inv *PlatformInvoice) RecalculateTotals() {
	var subTotal, discountTotal int64
	for i := range inv.LineItems {
		li := &inv.LineItems[i]
		amount, discount := ToCents(li.Amount), ToCents(li.DiscountAmount)
		if discount > amount {
			discount = amount
		}
		li.Amount = FromCents(amount)
		li.DiscountAmount = FromCents(discount)
		li.NetAmount = FromCents(amount - discount)
		subTotal += amount
		discountTotal += discount
	}
	total := max(subTotal-discountTotal, 0)
	paid := ToCents(inv.AmountPaid)
	inv.SubTotal = FromCents(subTotal)
	inv.DiscountTotal = FromCents(discountTotal)
	inv.TotalAmount = FromCents(total)
	inv.AmountPaid = FromCents(paid)
	inv.AmountDue = FromCents(max(total-paid, 0))
	inv.refreshPaymentStatus()
}

// CheckPayable reports whether a payment of amount can be applied to the invoice as it stands:
// a CANCELLED or PAID invoice takes no payment (ErrInvoiceNotPayable), and the amount must be
// positive and no more than AmountDue, compared in whole cents (ErrPaymentExceedsDue).
func (inv *PlatformInvoice) CheckPayable(amount float64) error {
	if inv.Status == InvoiceStatusCancelled || inv.Status == InvoiceStatusPaid {
		return ErrInvoiceNotPayable
	}
	cents := ToCents(amount)
	if cents <= 0 || cents > ToCents(inv.AmountDue) {
		return ErrPaymentExceedsDue
	}
	return nil
}

// ApplyPayment checks the payment with CheckPayable, adds it to AmountPaid in whole cents and
// recalculates the totals and status.
func (inv *PlatformInvoice) ApplyPayment(amount float64) error {
	if err := inv.CheckPayable(amount); err != nil {
		return err
	}
	inv.AmountPaid = FromCents(ToCents(inv.AmountPaid) + ToCents(amount))
	inv.RecalculateTotals()
	return nil
}

func (inv *PlatformInvoice) refreshPaymentStatus() {
	if inv.Status == InvoiceStatusCancelled {
		return
	}
	switch {
	case inv.AmountDue <= 0:
		// Nothing left owing settles the invoice whether from an actual payment or from discounts/
		// credit fully covering it — checked before AmountPaid so a fully-credited, zero-payment
		// invoice reads as PAID rather than PENDING.
		inv.Status = InvoiceStatusPaid
	case inv.AmountPaid <= 0:
		if inv.Status != InvoiceStatusOverdue {
			inv.Status = InvoiceStatusPending
		}
	default:
		inv.Status = InvoiceStatusPartiallyPaid
	}
}

// RefreshOverdueStatus marks a still-unpaid/partially-paid invoice OVERDUE once asOf passes the
// due date, and reverts it if that no longer applies. Returns true if the status changed.
func (inv *PlatformInvoice) RefreshOverdueStatus(asOf time.Time) bool {
	if inv.Status == InvoiceStatusCancelled || inv.Status == InvoiceStatusPaid {
		return false
	}
	wasOverdue := inv.Status == InvoiceStatusOverdue
	isOverdue := inv.AmountDue > 0 && asOf.After(inv.DueDate)

	if isOverdue && !wasOverdue {
		inv.Status = InvoiceStatusOverdue
		return true
	}
	if !isOverdue && wasOverdue {
		if inv.AmountPaid <= 0 {
			inv.Status = InvoiceStatusPending
		} else {
			inv.Status = InvoiceStatusPartiallyPaid
		}
		return true
	}
	return false
}

// DaysOverdue returns how many whole days past the due date asOf is (0 if not overdue).
func (inv *PlatformInvoice) DaysOverdue(asOf time.Time) int {
	if !asOf.After(inv.DueDate) {
		return 0
	}
	return int(asOf.Sub(inv.DueDate).Hours() / 24)
}
