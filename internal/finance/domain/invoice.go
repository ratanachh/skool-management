package domain

import (
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrInvoiceNotFound         = apperr.New("invoice not found")
	ErrInvalidInvoice          = apperr.New("school_id, student_id, and at least one line item are required")
	ErrInvoiceAlreadyExists    = apperr.New("an invoice already exists for this student and billing period")
	ErrInvoiceAlreadyCancelled = apperr.New("invoice is already cancelled")
	ErrInvalidInvoiceCancel    = apperr.New("a fully or partially paid invoice cannot be cancelled; refund payments first")
)

// InvoiceStatus represents the payment lifecycle state of an invoice
type InvoiceStatus string

const (
	InvoiceStatusPending       InvoiceStatus = "PENDING"
	InvoiceStatusPartiallyPaid InvoiceStatus = "PARTIALLY_PAID"
	InvoiceStatusPaid          InvoiceStatus = "PAID"
	InvoiceStatusOverdue       InvoiceStatus = "OVERDUE"
	InvoiceStatusCancelled     InvoiceStatus = "CANCELLED"
)

// InvoiceLineItem itemizes one fee head charged on an invoice
type InvoiceLineItem struct {
	FeeStructureID string      `json:"fee_structure_id"`
	FeeHeadType    FeeHeadType `json:"fee_head_type"`
	Description    string      `json:"description"`
	Amount         float64     `json:"amount"`          // gross fee amount before discount
	DiscountAmount float64     `json:"discount_amount"` // early-bird + student scholarship discounts combined
	NetAmount      float64     `json:"net_amount"`      // Amount - DiscountAmount
}

// Invoice represents a billed fee statement for a single student for one billing period, combining
// one or more fee-structure line items plus any applicable late fine, ready for payment collection.
// Guardian contact fields are denormalized from member-service at generation time so defaulter
// reports and reminders never require a live cross-service call.
type Invoice struct {
	ID       string `json:"id"`
	SchoolID string `json:"school_id"`

	StudentID   string `json:"student_id"`
	StudentName string `json:"student_name,omitempty"`
	ClassID     string `json:"class_id,omitempty"`
	ClassName   string `json:"class_name,omitempty"`
	SectionID   string `json:"section_id,omitempty"`
	SectionName string `json:"section_name,omitempty"`

	GuardianName  string `json:"guardian_name,omitempty"`
	GuardianPhone string `json:"guardian_phone,omitempty"`
	GuardianEmail string `json:"guardian_email,omitempty"`

	AcademicYearID string `json:"academic_year_id"`
	PeriodLabel    string `json:"period_label"` // e.g. "Term 1 2026-27", "September 2026"

	IssueDate time.Time `json:"issue_date"`
	DueDate   time.Time `json:"due_date"`

	LineItems []InvoiceLineItem `json:"line_items"`

	SubTotal      float64 `json:"sub_total"`      // sum of gross line amounts
	DiscountTotal float64 `json:"discount_total"` // sum of line discount amounts
	LateFineTotal float64 `json:"late_fine_total"`
	TotalAmount   float64 `json:"total_amount"` // SubTotal - DiscountTotal + LateFineTotal
	AmountPaid    float64 `json:"amount_paid"`
	AmountDue     float64 `json:"amount_due"` // TotalAmount - AmountPaid

	Status InvoiceStatus `json:"status"`

	CancelledReason string     `json:"cancelled_reason,omitempty"`
	CancelledAt     *time.Time `json:"cancelled_at,omitempty"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (inv *Invoice) Validate() error {
	if strings.TrimSpace(inv.SchoolID) == "" || strings.TrimSpace(inv.StudentID) == "" || len(inv.LineItems) == 0 {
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

// RecalculateTotals recomputes SubTotal/DiscountTotal/TotalAmount/AmountDue from LineItems,
// LateFineTotal, and AmountPaid. Call after mutating LineItems, LateFineTotal, or AmountPaid.
func (inv *Invoice) RecalculateTotals() {
	// All arithmetic is in whole cents (see money.go) so that amounts which add up on paper also
	// add up here: 120.45 + 80.15 paid with 200.60 must leave exactly 0 due, not 2.8e-14.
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
	total := max(subTotal-discountTotal+ToCents(inv.LateFineTotal), 0)
	paid := ToCents(inv.AmountPaid)
	due := max(total-paid, 0)

	inv.SubTotal = FromCents(subTotal)
	inv.DiscountTotal = FromCents(discountTotal)
	inv.LateFineTotal = RoundMoney(inv.LateFineTotal)
	inv.TotalAmount = FromCents(total)
	inv.AmountPaid = FromCents(paid)
	inv.AmountDue = FromCents(due)
	inv.refreshPaymentStatus()
}

// ApplyPayment checks a payment of amount against what is still owed and, if it fits, adds it to
// AmountPaid and recalculates totals and status. A cancelled invoice accepts nothing
// (ErrInvoiceNotPayable); a non-positive amount or one above AmountDue is refused
// (ErrPaymentExceedsDue). The comparison is in whole cents. Callers that persist the result must
// have read the invoice under a row lock (GetInvoiceForUpdate) in the same transaction.
func (inv *Invoice) ApplyPayment(amount float64) error {
	if err := inv.CheckPayable(amount); err != nil {
		return err
	}
	inv.AmountPaid = FromCents(ToCents(inv.AmountPaid) + ToCents(amount))
	inv.RecalculateTotals()
	return nil
}

// CheckPayable reports whether a payment of amount may be taken against this invoice right now,
// without changing it: ErrInvoiceNotPayable if cancelled, ErrPaymentExceedsDue if amount is not
// positive or is more than AmountDue (compared in whole cents).
func (inv *Invoice) CheckPayable(amount float64) error {
	if inv.Status == InvoiceStatusCancelled {
		return ErrInvoiceNotPayable
	}
	cents := ToCents(amount)
	if cents <= 0 || cents > ToCents(inv.AmountDue) {
		return ErrPaymentExceedsDue
	}
	return nil
}

// refreshPaymentStatus derives Status purely from AmountPaid vs TotalAmount, never overriding a
// terminal CANCELLED state. Overdue status is decided separately in RefreshOverdueStatus, which
// needs the current date and the grace-adjusted due date.
func (inv *Invoice) refreshPaymentStatus() {
	if inv.Status == InvoiceStatusCancelled {
		return
	}
	switch {
	case inv.AmountDue <= 0:
		// Nothing left owing settles the invoice whether that's from an actual payment or from
		// discounts covering the full amount — check this before AmountPaid so a fully-discounted,
		// zero-payment invoice reads as PAID rather than PENDING.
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
// due date, and clears the OVERDUE flag back to PENDING/PARTIALLY_PAID if it somehow no longer
// applies (e.g. the due date was corrected). Returns true if the status changed.
func (inv *Invoice) RefreshOverdueStatus(asOf time.Time) bool {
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
func (inv *Invoice) DaysOverdue(asOf time.Time) int {
	if !asOf.After(inv.DueDate) {
		return 0
	}
	return int(asOf.Sub(inv.DueDate).Hours() / 24)
}

// ComputeLateFine computes the late fine amount a FeeStructure's rule implies for this invoice's
// subtotal, given how many days overdue the invoice currently is. Returns 0 within the grace period.
// The fine is one charge once the grace period has passed, exact to the cent: a percentage fine is
// rounded once, half away from zero (PercentOfCents).
func (fs *FeeStructure) ComputeLateFine(subTotal float64, daysOverdue int) float64 {
	if daysOverdue <= fs.LateFineGraceDays || fs.LateFineType == "" || fs.LateFineValue <= 0 {
		return 0
	}
	if fs.LateFineType == LateFineTypePercentage {
		return FromCents(PercentOfCents(ToCents(subTotal), fs.LateFineValue))
	}
	return RoundMoney(fs.LateFineValue)
}
