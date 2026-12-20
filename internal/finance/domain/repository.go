package domain

import (
	"context"
	"time"
)

// FinanceRepository defines persistence operations for fee structures, invoices, payments,
// discounts, and financial reporting.
type FinanceRepository interface {
	// Fee Structures
	CreateFeeStructure(ctx context.Context, fs *FeeStructure) error
	GetFeeStructure(ctx context.Context, schoolID string, id string) (*FeeStructure, error)
	// GetFeeStructureForUpdate reads schoolID's fee structure and locks its row until the
	// surrounding transaction ends, so an update's read-modify-write cannot lose a concurrent
	// update. Only valid on a repository bound to a RunInTx transaction.
	GetFeeStructureForUpdate(ctx context.Context, schoolID string, id string) (*FeeStructure, error)
	ListFeeStructures(ctx context.Context, schoolID string, academicYearID string, classID string, activeOnly bool) ([]*FeeStructure, error)
	UpdateFeeStructure(ctx context.Context, fs *FeeStructure) error
	DeleteFeeStructure(ctx context.Context, schoolID string, id string) error

	// Student Discounts & Scholarships
	CreateStudentDiscount(ctx context.Context, d *StudentDiscount) error
	GetStudentDiscount(ctx context.Context, schoolID string, id string) (*StudentDiscount, error)
	// GetStudentDiscountForUpdate is GetStudentDiscount with the row locked until the surrounding
	// transaction ends. Only valid on a repository bound to a RunInTx transaction.
	GetStudentDiscountForUpdate(ctx context.Context, schoolID string, id string) (*StudentDiscount, error)
	ListStudentDiscounts(ctx context.Context, schoolID string, studentID string, activeOnly bool) ([]*StudentDiscount, error)
	UpdateStudentDiscount(ctx context.Context, d *StudentDiscount) error
	DeleteStudentDiscount(ctx context.Context, schoolID string, id string) error

	// Invoices
	CreateInvoice(ctx context.Context, inv *Invoice) error
	GetInvoice(ctx context.Context, schoolID string, id string) (*Invoice, error)
	// GetInvoiceForUpdate reads schoolID's invoice and locks its row until the surrounding
	// transaction ends, so a payment's read-check-apply cannot race another payment or a
	// cancellation. Only valid on a repository bound to a RunInTx transaction.
	GetInvoiceForUpdate(ctx context.Context, schoolID string, id string) (*Invoice, error)
	ListInvoices(ctx context.Context, schoolID string, studentID string, classID string, status string) ([]*Invoice, error)
	UpdateInvoice(ctx context.Context, inv *Invoice) error
	ExistsInvoiceForPeriod(ctx context.Context, schoolID string, studentID string, academicYearID string, periodLabel string) (bool, error)
	ListOverdueCandidates(ctx context.Context, schoolID string, asOf time.Time) ([]*Invoice, error)
	ListDefaulters(ctx context.Context, schoolID string, classID string, minDaysOverdue int, asOf time.Time) ([]*DefaulterEntry, error)
	GetCollectionSummary(ctx context.Context, schoolID string, startDate string, endDate string) (*CollectionSummary, error)

	// Payments
	CreatePayment(ctx context.Context, p *Payment) error
	GetPayment(ctx context.Context, schoolID string, id string) (*Payment, error)
	ListPaymentsByInvoice(ctx context.Context, schoolID string, invoiceID string) ([]*Payment, error)
	ListPayments(ctx context.Context, schoolID string, studentID string, startDate string, endDate string) ([]*Payment, error)
	UpdatePaymentStatus(ctx context.Context, schoolID string, id string, status PaymentStatus) error

	// Fee Reminders
	CreateReminderLog(ctx context.Context, log *FeeReminderLog) error
	ListReminderLogs(ctx context.Context, schoolID string, invoiceID string) ([]*FeeReminderLog, error)
}
