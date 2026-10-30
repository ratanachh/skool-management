package domain

// CollectionSummary aggregates fee collection totals for a school within a date range, used for
// real-time daily/monthly/termly collection dashboards.
type CollectionSummary struct {
	SchoolID  string `json:"school_id"`
	StartDate string `json:"start_date"`
	EndDate   string `json:"end_date"`

	TotalInvoiced    float64 `json:"total_invoiced"`
	TotalCollected   float64 `json:"total_collected"`
	TotalOutstanding float64 `json:"total_outstanding"`
	TotalDiscounts   float64 `json:"total_discounts"`
	TotalLateFines   float64 `json:"total_late_fines"`

	InvoiceCount     int `json:"invoice_count"`
	PaidInvoiceCount int `json:"paid_invoice_count"`
	PaymentCount     int `json:"payment_count"`
}

// DefaulterEntry identifies one overdue, unpaid (or partially paid) invoice for the outstanding
// fee defaulters list, with denormalized guardian contact details ready for a one-click reminder.
type DefaulterEntry struct {
	InvoiceID   string `json:"invoice_id"`
	StudentID   string `json:"student_id"`
	StudentName string `json:"student_name"`
	ClassName   string `json:"class_name,omitempty"`
	SectionName string `json:"section_name,omitempty"`

	PeriodLabel string  `json:"period_label"`
	DueDate     string  `json:"due_date"`
	AmountDue   float64 `json:"amount_due"`
	DaysOverdue int     `json:"days_overdue"`

	GuardianName  string `json:"guardian_name,omitempty"`
	GuardianPhone string `json:"guardian_phone,omitempty"`
	GuardianEmail string `json:"guardian_email,omitempty"`
}
