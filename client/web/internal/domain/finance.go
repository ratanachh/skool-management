package domain

import (
	"time"
)

// -------------------------------------------------------------
// Fee Structure Enums & Types
// -------------------------------------------------------------

// FeeHeadType categorizes what a fee is charged for.
type FeeHeadType string

const (
	FeeHeadTuition   FeeHeadType = "TUITION"
	FeeHeadAdmission FeeHeadType = "ADMISSION"
	FeeHeadExam      FeeHeadType = "EXAM"
	FeeHeadLab       FeeHeadType = "LAB"
	FeeHeadSports    FeeHeadType = "SPORTS"
	FeeHeadTransport FeeHeadType = "TRANSPORT"
	FeeHeadLibrary   FeeHeadType = "LIBRARY"
	FeeHeadOther     FeeHeadType = "OTHER"
)

// FeeCycle defines how often a fee structure recurs.
type FeeCycle string

const (
	FeeCycleMonthly FeeCycle = "MONTHLY"
	FeeCycleTermly  FeeCycle = "TERMLY"
	FeeCycleAnnual  FeeCycle = "ANNUAL"
	FeeCycleOneTime FeeCycle = "ONE_TIME"
)

// LateFineType defines whether a late fine is a flat amount or a percentage.
type LateFineType string

const (
	LateFineTypeFlat       LateFineType = "FLAT"
	LateFineTypePercentage LateFineType = "PERCENTAGE"
)

// FeeStructure defines a recurring or one-time fee head.
type FeeStructure struct {
	ID                            string       `json:"id"`
	SchoolID                      string       `json:"school_id"`
	AcademicYearID                string       `json:"academic_year_id"`
	ClassID                       string       `json:"class_id,omitempty"`
	ClassName                     string       `json:"class_name,omitempty"`
	Name                          string       `json:"name"`
	FeeHeadType                   FeeHeadType  `json:"fee_head_type"`
	Amount                        float64      `json:"amount"`
	Cycle                         FeeCycle     `json:"cycle"`
	DueDayOffset                  int          `json:"due_day_offset"`
	LateFineType                  LateFineType `json:"late_fine_type,omitempty"`
	LateFineValue                 float64      `json:"late_fine_value,omitempty"`
	LateFineGraceDays             int          `json:"late_fine_grace_days,omitempty"`
	EarlyBirdDiscountPercentage   float64      `json:"early_bird_discount_percentage,omitempty"`
	EarlyBirdDiscountDeadlineDays int          `json:"early_bird_discount_deadline_days,omitempty"`
	IsActive                      bool         `json:"is_active"`
	CreatedAt                     time.Time    `json:"created_at"`
	UpdatedAt                     time.Time    `json:"updated_at"`
}

// FeeStructureFilter filters fee structures.
type FeeStructureFilter struct {
	AcademicYearID string `json:"academic_year_id,omitempty"`
	ClassID        string `json:"class_id,omitempty"`
	ActiveOnly     bool   `json:"active_only,omitempty"`
}

// CreateFeeStructureRequest payload for creating a fee structure.
type CreateFeeStructureRequest struct {
	AcademicYearID                string       `json:"academic_year_id"`
	ClassID                       string       `json:"class_id,omitempty"`
	Name                          string       `json:"name"`
	FeeHeadType                   FeeHeadType  `json:"fee_head_type"`
	Amount                        float64      `json:"amount"`
	Cycle                         FeeCycle     `json:"cycle"`
	DueDayOffset                  int          `json:"due_day_offset,omitempty"`
	LateFineType                  LateFineType `json:"late_fine_type,omitempty"`
	LateFineValue                 float64      `json:"late_fine_value,omitempty"`
	LateFineGraceDays             int          `json:"late_fine_grace_days,omitempty"`
	EarlyBirdDiscountPercentage   float64      `json:"early_bird_discount_percentage,omitempty"`
	EarlyBirdDiscountDeadlineDays int          `json:"early_bird_discount_deadline_days,omitempty"`
}

// UpdateFeeStructureRequest payload for updating a fee structure.
type UpdateFeeStructureRequest struct {
	Name                          string       `json:"name"`
	FeeHeadType                   FeeHeadType  `json:"fee_head_type"`
	Amount                        float64      `json:"amount"`
	Cycle                         FeeCycle     `json:"cycle"`
	DueDayOffset                  int          `json:"due_day_offset"`
	LateFineType                  LateFineType `json:"late_fine_type,omitempty"`
	LateFineValue                 float64      `json:"late_fine_value,omitempty"`
	LateFineGraceDays             int          `json:"late_fine_grace_days,omitempty"`
	EarlyBirdDiscountPercentage   float64      `json:"early_bird_discount_percentage,omitempty"`
	EarlyBirdDiscountDeadlineDays int          `json:"early_bird_discount_deadline_days,omitempty"`
	IsActive                      *bool        `json:"is_active,omitempty"`
}

// -------------------------------------------------------------
// Discount Enums & Types
// -------------------------------------------------------------

// DiscountType defines whether a student discount is a flat amount or a percentage.
type DiscountType string

const (
	DiscountTypePercentage DiscountType = "PERCENTAGE"
	DiscountTypeFlat       DiscountType = "FLAT"
)

// DiscountReason categorizes why a concession was granted.
type DiscountReason string

const (
	DiscountReasonMerit        DiscountReason = "MERIT"
	DiscountReasonSibling      DiscountReason = "SIBLING"
	DiscountReasonFinancialAid DiscountReason = "FINANCIAL_AID"
	DiscountReasonStaffWard    DiscountReason = "STAFF_WARD"
	DiscountReasonOther        DiscountReason = "OTHER"
)

// StudentDiscount represents a discount granted to a student.
type StudentDiscount struct {
	ID                    string         `json:"id"`
	SchoolID              string         `json:"school_id"`
	StudentID             string         `json:"student_id"`
	StudentName           string         `json:"student_name,omitempty"`
	Name                  string         `json:"name"`
	Type                  DiscountType   `json:"type"`
	Value                 float64        `json:"value"`
	Reason                DiscountReason `json:"reason"`
	ApplicableFeeHeadType FeeHeadType    `json:"applicable_fee_head_type,omitempty"`
	AcademicYearID        string         `json:"academic_year_id,omitempty"`
	IsActive              bool           `json:"is_active"`
	CreatedAt             time.Time      `json:"created_at"`
	UpdatedAt             time.Time      `json:"updated_at"`
}

// CreateDiscountRequest payload for creating a discount.
type CreateDiscountRequest struct {
	StudentID             string         `json:"student_id"`
	Name                  string         `json:"name,omitempty"`
	Type                  DiscountType   `json:"type"`
	Value                 float64        `json:"value"`
	Reason                DiscountReason `json:"reason,omitempty"`
	ApplicableFeeHeadType FeeHeadType    `json:"applicable_fee_head_type,omitempty"`
	AcademicYearID        string         `json:"academic_year_id,omitempty"`
}

// UpdateDiscountRequest payload for updating a discount.
type UpdateDiscountRequest struct {
	Name                  string         `json:"name"`
	Type                  DiscountType   `json:"type"`
	Value                 float64        `json:"value"`
	Reason                DiscountReason `json:"reason"`
	ApplicableFeeHeadType FeeHeadType    `json:"applicable_fee_head_type,omitempty"`
	AcademicYearID        string         `json:"academic_year_id,omitempty"`
	IsActive              *bool          `json:"is_active,omitempty"`
}

// -------------------------------------------------------------
// Invoice Enums & Types
// -------------------------------------------------------------

// InvoiceStatus represents the lifecycle state of an invoice.
type InvoiceStatus string

const (
	InvoiceStatusPending       InvoiceStatus = "PENDING"
	InvoiceStatusPartiallyPaid InvoiceStatus = "PARTIALLY_PAID"
	InvoiceStatusPaid          InvoiceStatus = "PAID"
	InvoiceStatusOverdue       InvoiceStatus = "OVERDUE"
	InvoiceStatusCancelled     InvoiceStatus = "CANCELLED"
)

// InvoiceLineItem itemizes one fee head on an invoice.
type InvoiceLineItem struct {
	FeeStructureID string      `json:"fee_structure_id"`
	FeeHeadType    FeeHeadType `json:"fee_head_type"`
	Description    string      `json:"description"`
	Amount         float64     `json:"amount"`
	DiscountAmount float64     `json:"discount_amount"`
	NetAmount      float64     `json:"net_amount"`
}

// Invoice represents a billed fee statement.
type Invoice struct {
	ID              string            `json:"id"`
	SchoolID        string            `json:"school_id"`
	StudentID       string            `json:"student_id"`
	StudentName     string            `json:"student_name,omitempty"`
	ClassID         string            `json:"class_id,omitempty"`
	ClassName       string            `json:"class_name,omitempty"`
	SectionID       string            `json:"section_id,omitempty"`
	SectionName     string            `json:"section_name,omitempty"`
	GuardianName    string            `json:"guardian_name,omitempty"`
	GuardianPhone   string            `json:"guardian_phone,omitempty"`
	GuardianEmail   string            `json:"guardian_email,omitempty"`
	AcademicYearID  string            `json:"academic_year_id"`
	PeriodLabel     string            `json:"period_label"`
	IssueDate       time.Time         `json:"issue_date"`
	DueDate         time.Time         `json:"due_date"`
	LineItems       []InvoiceLineItem `json:"line_items"`
	SubTotal        float64           `json:"sub_total"`
	DiscountTotal   float64           `json:"discount_total"`
	LateFineTotal   float64           `json:"late_fine_total"`
	TotalAmount     float64           `json:"total_amount"`
	AmountPaid      float64           `json:"amount_paid"`
	AmountDue       float64           `json:"amount_due"`
	Status          InvoiceStatus     `json:"status"`
	CancelledReason string            `json:"cancelled_reason,omitempty"`
	CancelledAt     *time.Time        `json:"cancelled_at,omitempty"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
}

// InvoiceFilter filters invoices.
type InvoiceFilter struct {
	StudentID string `json:"student_id,omitempty"`
	ClassID   string `json:"class_id,omitempty"`
	Status    string `json:"status,omitempty"`
}

// GenerateInvoicesRequest payload for batch invoice generation.
type GenerateInvoicesRequest struct {
	AcademicYearID  string    `json:"academic_year_id"`
	ClassID         string    `json:"class_id"`
	SectionID       string    `json:"section_id,omitempty"`
	FeeStructureIDs []string  `json:"fee_structure_ids"`
	PeriodLabel     string    `json:"period_label"`
	IssueDate       time.Time `json:"issue_date"`
	DueDate         time.Time `json:"due_date"`
}

// BatchInvoiceResult summarizes batch invoice generation outcome.
type BatchInvoiceResult struct {
	Created      []Invoice `json:"created"`
	SkippedCount int       `json:"skipped_count"`
	SkippedIDs   []string  `json:"skipped_student_ids,omitempty"`
}

// -------------------------------------------------------------
// Payment Enums & Types
// -------------------------------------------------------------

// PaymentMode identifies how a payment was collected.
type PaymentMode string

const (
	PaymentModeCash         PaymentMode = "CASH"
	PaymentModeBankTransfer PaymentMode = "BANK_TRANSFER"
	PaymentModeABAPayway    PaymentMode = "ABA_PAYWAY"
	PaymentModeStripe       PaymentMode = "STRIPE"
	PaymentModePayPal       PaymentMode = "PAYPAL"
	PaymentModeBankQR       PaymentMode = "BANK_QR"
)

// PaymentStatus tracks payment status.
type PaymentStatus string

const (
	PaymentStatusRecorded  PaymentStatus = "RECORDED"
	PaymentStatusConfirmed PaymentStatus = "CONFIRMED"
	PaymentStatusFailed    PaymentStatus = "FAILED"
	PaymentStatusRefunded  PaymentStatus = "REFUNDED"
)

// Payment represents a payment collected against an invoice.
type Payment struct {
	ID               string        `json:"id"`
	SchoolID         string        `json:"school_id"`
	InvoiceID        string        `json:"invoice_id"`
	StudentID        string        `json:"student_id"`
	Amount           float64       `json:"amount"`
	Mode             PaymentMode   `json:"mode"`
	TransactionRef   string        `json:"transaction_ref,omitempty"`
	GatewayReference string        `json:"gateway_reference,omitempty"`
	Status           PaymentStatus `json:"status"`
	ReceivedByUserID string        `json:"received_by_user_id,omitempty"`
	Notes            string        `json:"notes,omitempty"`
	PaidAt           time.Time     `json:"paid_at"`
	CreatedAt        time.Time     `json:"created_at"`
	UpdatedAt        time.Time     `json:"updated_at"`
}

// OfflinePaymentRequest payload for recording an offline payment.
type OfflinePaymentRequest struct {
	Amount         float64     `json:"amount"`
	Mode           PaymentMode `json:"mode"`
	TransactionRef string      `json:"transaction_ref,omitempty"`
	Notes          string      `json:"notes,omitempty"`
}

// -------------------------------------------------------------
// Report Types
// -------------------------------------------------------------

// DefaulterEntry represents an overdue invoice in defaulters report.
type DefaulterEntry struct {
	InvoiceID     string  `json:"invoice_id"`
	StudentID     string  `json:"student_id"`
	StudentName   string  `json:"student_name"`
	ClassName     string  `json:"class_name,omitempty"`
	SectionName   string  `json:"section_name,omitempty"`
	PeriodLabel   string  `json:"period_label"`
	DueDate       string  `json:"due_date"`
	AmountDue     float64 `json:"amount_due"`
	DaysOverdue   int     `json:"days_overdue"`
	GuardianName  string  `json:"guardian_name,omitempty"`
	GuardianPhone string  `json:"guardian_phone,omitempty"`
	GuardianEmail string  `json:"guardian_email,omitempty"`
}
