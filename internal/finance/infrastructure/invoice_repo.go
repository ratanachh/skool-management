package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/finance/domain"
)

const invoiceColumns = `
	id, school_id, student_id, COALESCE(student_name, ''), COALESCE(class_id, ''), COALESCE(class_name, ''),
	COALESCE(section_id, ''), COALESCE(section_name, ''), COALESCE(guardian_name, ''),
	COALESCE(guardian_phone, ''), COALESCE(guardian_email, ''), academic_year_id, period_label,
	issue_date, due_date, sub_total, discount_total, late_fine_total, total_amount, amount_paid,
	amount_due, status, COALESCE(cancelled_reason, ''), cancelled_at, created_at, updated_at
`

func (r *PostgresFinanceRepository) scanInvoice(row pgx.Row) (*domain.Invoice, error) {
	var inv domain.Invoice
	var status string
	err := row.Scan(
		&inv.ID, &inv.SchoolID, &inv.StudentID, &inv.StudentName, &inv.ClassID, &inv.ClassName,
		&inv.SectionID, &inv.SectionName, &inv.GuardianName, &inv.GuardianPhone, &inv.GuardianEmail,
		&inv.AcademicYearID, &inv.PeriodLabel, &inv.IssueDate, &inv.DueDate, &inv.SubTotal,
		&inv.DiscountTotal, &inv.LateFineTotal, &inv.TotalAmount, &inv.AmountPaid, &inv.AmountDue,
		&status, &inv.CancelledReason, &inv.CancelledAt, &inv.CreatedAt, &inv.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	inv.Status = domain.InvoiceStatus(status)
	return &inv, nil
}

func (r *PostgresFinanceRepository) listLineItems(ctx context.Context, schoolID string, invoiceID string) ([]domain.InvoiceLineItem, error) {
	rows, err := r.db.Query(ctx, `
		SELECT COALESCE(fee_structure_id, ''), fee_head_type, COALESCE(description, ''), amount, discount_amount, net_amount
		FROM invoice_line_items
		WHERE invoice_id = $1 AND school_id = $2
		ORDER BY created_at ASC
	`, invoiceID, schoolID)
	if err != nil {
		return nil, fmt.Errorf("failed to list invoice line items: %w", err)
	}
	defer rows.Close()

	var items []domain.InvoiceLineItem
	for rows.Next() {
		var li domain.InvoiceLineItem
		var feeHeadType string
		if err := rows.Scan(&li.FeeStructureID, &feeHeadType, &li.Description, &li.Amount, &li.DiscountAmount, &li.NetAmount); err != nil {
			return nil, err
		}
		li.FeeHeadType = domain.FeeHeadType(feeHeadType)
		items = append(items, li)
	}
	return items, rows.Err()
}

// CreateInvoice persists an invoice and its line items atomically. If this repository is already
// bound to an enclosing transaction (r.db is a pgx.Tx — see RunInTx), it participates in that
// transaction directly instead of opening a second, unrelated one on another connection; called
// standalone (r.db is the plain pool), it manages its own transaction as before.
func (r *PostgresFinanceRepository) CreateInvoice(ctx context.Context, inv *domain.Invoice) error {
	if tx, ok := r.db.(pgx.Tx); ok {
		return createInvoiceTx(ctx, tx, inv)
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin invoice transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	if err := createInvoiceTx(ctx, tx, inv); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("failed to commit invoice transaction: %w", err)
	}
	return nil
}

func createInvoiceTx(ctx context.Context, tx pgx.Tx, inv *domain.Invoice) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO invoices (
			id, school_id, student_id, student_name, class_id, class_name, section_id, section_name,
			guardian_name, guardian_phone, guardian_email, academic_year_id, period_label,
			issue_date, due_date, sub_total, discount_total, late_fine_total, total_amount,
			amount_paid, amount_due, status, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24)
	`,
		inv.ID, inv.SchoolID, inv.StudentID, inv.StudentName, inv.ClassID, inv.ClassName, inv.SectionID, inv.SectionName,
		inv.GuardianName, inv.GuardianPhone, inv.GuardianEmail, inv.AcademicYearID, inv.PeriodLabel,
		inv.IssueDate, inv.DueDate, inv.SubTotal, inv.DiscountTotal, inv.LateFineTotal, inv.TotalAmount,
		inv.AmountPaid, inv.AmountDue, string(inv.Status), inv.CreatedAt, inv.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert invoice: %w", err)
	}
	return insertLineItems(ctx, tx, inv.SchoolID, inv.ID, inv.LineItems)
}

func insertLineItems(ctx context.Context, tx pgx.Tx, schoolID string, invoiceID string, items []domain.InvoiceLineItem) error {
	for _, li := range items {
		var feeStructureID *string
		if li.FeeStructureID != "" {
			feeStructureID = &li.FeeStructureID
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO invoice_line_items (id, invoice_id, school_id, fee_structure_id, fee_head_type, description, amount, discount_amount, net_amount)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		`, uuid.New().String(), invoiceID, schoolID, feeStructureID, string(li.FeeHeadType), li.Description, li.Amount, li.DiscountAmount, li.NetAmount)
		if err != nil {
			return fmt.Errorf("failed to insert invoice line item: %w", err)
		}
	}
	return nil
}

func (r *PostgresFinanceRepository) GetInvoice(ctx context.Context, schoolID string, id string) (*domain.Invoice, error) {
	return r.getInvoice(ctx, schoolID, id, "")
}

// GetInvoiceForUpdate reads schoolID's invoice and locks its row (SELECT ... FOR UPDATE) until the
// enclosing transaction ends, so a payment's read-check-apply cannot interleave with another
// payment or a cancellation of the same invoice. It is only meaningful on a repository bound to a
// RunInTx transaction; outside one the lock is released as soon as the statement completes.
func (r *PostgresFinanceRepository) GetInvoiceForUpdate(ctx context.Context, schoolID string, id string) (*domain.Invoice, error) {
	return r.getInvoice(ctx, schoolID, id, " FOR UPDATE")
}

func (r *PostgresFinanceRepository) getInvoice(ctx context.Context, schoolID string, id string, lock string) (*domain.Invoice, error) {
	query := `SELECT ` + invoiceColumns + ` FROM invoices WHERE id = $1 AND school_id = $2` + lock
	inv, err := r.scanInvoice(r.db.QueryRow(ctx, query, id, schoolID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrInvoiceNotFound
		}
		return nil, fmt.Errorf("failed to get invoice: %w", err)
	}
	items, err := r.listLineItems(ctx, inv.SchoolID, inv.ID)
	if err != nil {
		return nil, err
	}
	inv.LineItems = items
	return inv, nil
}

func (r *PostgresFinanceRepository) ListInvoices(ctx context.Context, schoolID string, studentID string, classID string, status string) ([]*domain.Invoice, error) {
	query := `
		SELECT ` + invoiceColumns + `
		FROM invoices
		WHERE school_id = $1
		  AND (student_id = $2 OR $2 = '')
		  AND (class_id = $3 OR $3 = '')
		  AND (status = $4 OR $4 = '')
		ORDER BY issue_date DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, studentID, classID, status)
	if err != nil {
		return nil, fmt.Errorf("failed to list invoices: %w", err)
	}
	defer rows.Close()

	var list []*domain.Invoice
	for rows.Next() {
		inv, err := r.scanInvoice(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, inv)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Line items are fetched per-invoice via a second round trip to keep the list query simple;
	// invoice lists are admin/self-service pages, not a hot path needing a single-query join.
	for _, inv := range list {
		items, err := r.listLineItems(ctx, inv.SchoolID, inv.ID)
		if err != nil {
			return nil, err
		}
		inv.LineItems = items
	}
	return list, nil
}

// UpdateInvoice persists an invoice's mutable fields (totals, status, cancellation) and replaces its
// line items atomically. The invoice ID and creation metadata are never changed. Like
// CreateInvoice, it participates in an enclosing transaction (RunInTx) when one is bound to
// r.db, rather than opening a second one.
func (r *PostgresFinanceRepository) UpdateInvoice(ctx context.Context, inv *domain.Invoice) error {
	if tx, ok := r.db.(pgx.Tx); ok {
		return updateInvoiceTx(ctx, tx, inv)
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin invoice update transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	if err := updateInvoiceTx(ctx, tx, inv); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("failed to commit invoice update transaction: %w", err)
	}
	return nil
}

func updateInvoiceTx(ctx context.Context, tx pgx.Tx, inv *domain.Invoice) error {
	tag, err := tx.Exec(ctx, `
		UPDATE invoices
		SET sub_total = $2, discount_total = $3, late_fine_total = $4, total_amount = $5,
		    amount_paid = $6, amount_due = $7, status = $8, cancelled_reason = $9, cancelled_at = $10,
		    updated_at = NOW()
		WHERE id = $1 AND school_id = $11
	`,
		inv.ID, inv.SubTotal, inv.DiscountTotal, inv.LateFineTotal, inv.TotalAmount,
		inv.AmountPaid, inv.AmountDue, string(inv.Status), nullIfEmpty(inv.CancelledReason), inv.CancelledAt, inv.SchoolID,
	)
	if err != nil {
		return fmt.Errorf("failed to update invoice: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrInvoiceNotFound
	}

	if _, err := tx.Exec(ctx, `DELETE FROM invoice_line_items WHERE invoice_id = $1 AND school_id = $2`, inv.ID, inv.SchoolID); err != nil {
		return fmt.Errorf("failed to clear invoice line items: %w", err)
	}
	return insertLineItems(ctx, tx, inv.SchoolID, inv.ID, inv.LineItems)
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (r *PostgresFinanceRepository) ExistsInvoiceForPeriod(ctx context.Context, schoolID string, studentID string, academicYearID string, periodLabel string) (bool, error) {
	var exists bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM invoices
			WHERE school_id = $1 AND student_id = $2 AND academic_year_id = $3 AND period_label = $4
		)
	`, schoolID, studentID, academicYearID, periodLabel).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("failed to check existing invoice: %w", err)
	}
	return exists, nil
}

func (r *PostgresFinanceRepository) ListOverdueCandidates(ctx context.Context, schoolID string, asOf time.Time) ([]*domain.Invoice, error) {
	query := `
		SELECT ` + invoiceColumns + `
		FROM invoices
		WHERE school_id = $1
		  AND status IN ('PENDING', 'PARTIALLY_PAID', 'OVERDUE')
		  AND amount_due > 0
	`
	rows, err := r.db.Query(ctx, query, schoolID)
	if err != nil {
		return nil, fmt.Errorf("failed to list overdue candidates: %w", err)
	}
	defer rows.Close()

	var list []*domain.Invoice
	for rows.Next() {
		inv, err := r.scanInvoice(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, inv)
	}
	return list, rows.Err()
}

func (r *PostgresFinanceRepository) ListDefaulters(ctx context.Context, schoolID string, classID string, minDaysOverdue int, asOf time.Time) ([]*domain.DefaulterEntry, error) {
	query := `
		SELECT
			id, student_id, COALESCE(student_name, ''), COALESCE(class_name, ''), COALESCE(section_name, ''),
			period_label, due_date, amount_due,
			COALESCE(guardian_name, ''), COALESCE(guardian_phone, ''), COALESCE(guardian_email, '')
		FROM invoices
		WHERE school_id = $1
		  AND (class_id = $2 OR $2 = '')
		  AND status IN ('PENDING', 'PARTIALLY_PAID', 'OVERDUE')
		  AND amount_due > 0
		  AND due_date <= $3
		ORDER BY due_date ASC
	`
	cutoff := asOf.AddDate(0, 0, -minDaysOverdue)
	rows, err := r.db.Query(ctx, query, schoolID, classID, cutoff)
	if err != nil {
		return nil, fmt.Errorf("failed to list defaulters: %w", err)
	}
	defer rows.Close()

	var list []*domain.DefaulterEntry
	for rows.Next() {
		var e domain.DefaulterEntry
		var dueDate time.Time
		if err := rows.Scan(
			&e.InvoiceID, &e.StudentID, &e.StudentName, &e.ClassName, &e.SectionName,
			&e.PeriodLabel, &dueDate, &e.AmountDue,
			&e.GuardianName, &e.GuardianPhone, &e.GuardianEmail,
		); err != nil {
			return nil, err
		}
		e.DueDate = dueDate.Format("2006-01-02")
		e.DaysOverdue = int(asOf.Sub(dueDate).Hours() / 24)
		list = append(list, &e)
	}
	return list, rows.Err()
}

func (r *PostgresFinanceRepository) GetCollectionSummary(ctx context.Context, schoolID string, startDate string, endDate string) (*domain.CollectionSummary, error) {
	summary := &domain.CollectionSummary{SchoolID: schoolID, StartDate: startDate, EndDate: endDate}

	err := r.db.QueryRow(ctx, `
		SELECT
			COALESCE(SUM(total_amount), 0), COALESCE(SUM(amount_due), 0), COALESCE(SUM(discount_total), 0),
			COALESCE(SUM(late_fine_total), 0), COUNT(*),
			COUNT(*) FILTER (WHERE status = 'PAID')
		FROM invoices
		WHERE school_id = $1
		  AND status <> 'CANCELLED'
		  AND ($2 = '' OR issue_date >= $2::date)
		  AND ($3 = '' OR issue_date <= $3::date)
	`, schoolID, startDate, endDate).Scan(
		&summary.TotalInvoiced, &summary.TotalOutstanding, &summary.TotalDiscounts,
		&summary.TotalLateFines, &summary.InvoiceCount, &summary.PaidInvoiceCount,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to aggregate invoice totals: %w", err)
	}

	err = r.db.QueryRow(ctx, `
		SELECT COALESCE(SUM(amount), 0), COUNT(*)
		FROM payments
		WHERE school_id = $1
		  AND status = 'CONFIRMED'
		  AND ($2 = '' OR paid_at >= $2::date)
		  AND ($3 = '' OR paid_at < ($3::date + INTERVAL '1 day'))
	`, schoolID, startDate, endDate).Scan(&summary.TotalCollected, &summary.PaymentCount)
	if err != nil {
		return nil, fmt.Errorf("failed to aggregate payment totals: %w", err)
	}

	return summary, nil
}
