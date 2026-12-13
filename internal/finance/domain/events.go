package domain

// Event type names published by finance-service. Framework-free, no eventbus/pgx imports, per
// the domain-purity rule.
const (
	EventFeeStructureCreated = "finance.fee_structure.created.v1"
	EventFeeStructureUpdated = "finance.fee_structure.updated.v1"
	EventFeeStructureDeleted = "finance.fee_structure.deleted.v1"

	EventStudentDiscountCreated = "finance.student_discount.created.v1"
	EventStudentDiscountUpdated = "finance.student_discount.updated.v1"
	EventStudentDiscountDeleted = "finance.student_discount.deleted.v1"

	EventInvoicesBatchGenerated   = "finance.invoices.batch_generated.v1"
	EventInvoicesOverdueRefreshed = "finance.invoices.overdue_refreshed.v1"
	EventInvoiceCancelled         = "finance.invoice.cancelled.v1"

	EventPaymentRecorded  = "finance.payment.recorded.v1"
	EventPaymentInitiated = "finance.payment.initiated.v1"
	EventPaymentConfirmed = "finance.payment.confirmed.v1"
	EventPaymentFailed    = "finance.payment.failed.v1"

	EventReminderSent = "finance.reminder.sent.v1"
)

// FeeStructureChangedPayload backs EventFeeStructureCreated/Updated/Deleted.
type FeeStructureChangedPayload struct {
	FeeStructureID string  `json:"fee_structure_id"`
	SchoolID       string  `json:"school_id"`
	Name           string  `json:"name,omitempty"`
	Amount         float64 `json:"amount,omitempty"`
}

// StudentDiscountChangedPayload backs EventStudentDiscountCreated/Updated/Deleted.
type StudentDiscountChangedPayload struct {
	StudentDiscountID string  `json:"student_discount_id"`
	SchoolID          string  `json:"school_id"`
	StudentID         string  `json:"student_id,omitempty"`
	Value             float64 `json:"value,omitempty"`
}

// InvoiceStudentRef pairs an invoice ID with the student it belongs to.
type InvoiceStudentRef struct {
	InvoiceID string `json:"invoice_id"`
	StudentID string `json:"student_id"`
}

// InvoicesBatchGeneratedPayload backs EventInvoicesBatchGenerated.
type InvoicesBatchGeneratedPayload struct {
	SchoolID     string              `json:"school_id"`
	ClassID      string              `json:"class_id"`
	PeriodLabel  string              `json:"period_label"`
	CreatedCount int                 `json:"created_count"`
	SkippedCount int                 `json:"skipped_count"`
	InvoiceIDs   []string            `json:"invoice_ids,omitempty"`
	Invoices     []InvoiceStudentRef `json:"invoices,omitempty"`
}

// InvoicesOverdueRefreshedPayload backs EventInvoicesOverdueRefreshed.
type InvoicesOverdueRefreshedPayload struct {
	SchoolID       string              `json:"school_id"`
	RefreshedCount int                 `json:"refreshed_count"`
	Invoices       []InvoiceStudentRef `json:"invoices,omitempty"`
}

// InvoiceCancelledPayload backs EventInvoiceCancelled.
type InvoiceCancelledPayload struct {
	InvoiceID string `json:"invoice_id"`
	SchoolID  string `json:"school_id"`
	Reason    string `json:"reason,omitempty"`
}

// PaymentChangedPayload backs EventPaymentRecorded/Initiated/Confirmed/Failed.
type PaymentChangedPayload struct {
	PaymentID string  `json:"payment_id"`
	SchoolID  string  `json:"school_id"`
	InvoiceID string  `json:"invoice_id"`
	Amount    float64 `json:"amount"`
	Mode      string  `json:"mode,omitempty"`
}

// ReminderSentPayload backs EventReminderSent.
type ReminderSentPayload struct {
	ReminderLogID string `json:"reminder_log_id"`
	SchoolID      string `json:"school_id"`
	InvoiceID     string `json:"invoice_id"`
	Channel       string `json:"channel"`
}
