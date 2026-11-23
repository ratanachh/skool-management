package domain

import "time"

// portalDateLayout is the calendar-date form portal invoice dates use (api-contract 2.7).
const portalDateLayout = "2006-01-02"

// PortalInvoiceLine is the allow-listed view of an InvoiceLineItem served to the Student and
// Parent portals. It omits FeeStructureID, which is internal fee configuration.
type PortalInvoiceLine struct {
	FeeHeadType    FeeHeadType `json:"fee_head_type"`
	Description    string      `json:"description"`
	Amount         float64     `json:"amount"`
	DiscountAmount float64     `json:"discount_amount"`
	NetAmount      float64     `json:"net_amount"`
}

// PortalInvoice is the allow-listed view of an Invoice served to the Student and Parent portals
// (C-14). It carries money details only: no guardian contact fields, school or student IDs,
// cancellation notes or audit timestamps. Add a field here only after the compliance review
// allows it; never embed Invoice.
type PortalInvoice struct {
	ID            string              `json:"id"`
	PeriodLabel   string              `json:"period_label"`
	IssueDate     string              `json:"issue_date"`
	DueDate       string              `json:"due_date"`
	LineItems     []PortalInvoiceLine `json:"line_items"`
	SubTotal      float64             `json:"sub_total"`
	DiscountTotal float64             `json:"discount_total"`
	LateFineTotal float64             `json:"late_fine_total"`
	TotalAmount   float64             `json:"total_amount"`
	AmountPaid    float64             `json:"amount_paid"`
	AmountDue     float64             `json:"amount_due"`
	Status        InvoiceStatus       `json:"status"`
}

// ToPortalInvoice copies the allow-listed fields of inv into a PortalInvoice. LineItems is never
// nil, so an invoice without lines serialises as an empty JSON array.
func ToPortalInvoice(inv *Invoice) PortalInvoice {
	lines := make([]PortalInvoiceLine, 0, len(inv.LineItems))
	for _, li := range inv.LineItems {
		lines = append(lines, PortalInvoiceLine{
			FeeHeadType:    li.FeeHeadType,
			Description:    li.Description,
			Amount:         li.Amount,
			DiscountAmount: li.DiscountAmount,
			NetAmount:      li.NetAmount,
		})
	}
	return PortalInvoice{
		ID:            inv.ID,
		PeriodLabel:   inv.PeriodLabel,
		IssueDate:     formatPortalDate(inv.IssueDate),
		DueDate:       formatPortalDate(inv.DueDate),
		LineItems:     lines,
		SubTotal:      inv.SubTotal,
		DiscountTotal: inv.DiscountTotal,
		LateFineTotal: inv.LateFineTotal,
		TotalAmount:   inv.TotalAmount,
		AmountPaid:    inv.AmountPaid,
		AmountDue:     inv.AmountDue,
		Status:        inv.Status,
	}
}

// ToPortalInvoices maps a list of invoices to portal DTOs; a nil or empty input yields an empty,
// non-nil slice so the list serialises as [].
func ToPortalInvoices(invoices []*Invoice) []PortalInvoice {
	out := make([]PortalInvoice, 0, len(invoices))
	for _, inv := range invoices {
		if inv == nil {
			continue
		}
		out = append(out, ToPortalInvoice(inv))
	}
	return out
}

// formatPortalDate renders t as a calendar date in its own location, so a DATE column read at
// midnight never shifts a day; the zero time renders as "".
func formatPortalDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(portalDateLayout)
}
