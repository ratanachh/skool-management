package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/billing/domain"
)

const invoiceColumns = `
	id, tenant_id, COALESCE(tenant_name, ''), subscription_id, period_label, issue_date, due_date,
	sub_total, discount_total, total_amount, amount_paid, amount_due, status,
	COALESCE(cancelled_reason, ''), cancelled_at, created_at, updated_at
`

func (r *PostgresBillingRepository) scanInvoice(row pgx.Row) (*domain.PlatformInvoice, error) {
	var inv domain.PlatformInvoice
	var status string
	err := row.Scan(
		&inv.ID, &inv.TenantID, &inv.TenantName, &inv.SubscriptionID, &inv.PeriodLabel, &inv.IssueDate, &inv.DueDate,
		&inv.SubTotal, &inv.DiscountTotal, &inv.TotalAmount, &inv.AmountPaid, &inv.AmountDue, &status,
		&inv.CancelledReason, &inv.CancelledAt, &inv.CreatedAt, &inv.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	inv.Status = domain.PlatformInvoiceStatus(status)
	return &inv, nil
}

func (r *PostgresBillingRepository) listLineItems(ctx context.Context, invoiceID string) ([]domain.PlatformInvoiceLineItem, error) {
	rows, err := r.db.Query(ctx, `
		SELECT COALESCE(description, ''), amount, discount_amount, net_amount
		FROM platform_invoice_line_items
		WHERE invoice_id = $1
		ORDER BY position ASC
	`, invoiceID)
	if err != nil {
		return nil, fmt.Errorf("failed to list platform invoice line items: %w", err)
	}
	defer rows.Close()

	var items []domain.PlatformInvoiceLineItem
	for rows.Next() {
		var li domain.PlatformInvoiceLineItem
		if err := rows.Scan(&li.Description, &li.Amount, &li.DiscountAmount, &li.NetAmount); err != nil {
			return nil, err
		}
		items = append(items, li)
	}
	return items, rows.Err()
}

// insertLineItems stores items with their index as position, so listLineItems reads them back in
// this order (lines inserted in one transaction share created_at).
func insertLineItems(ctx context.Context, tx pgx.Tx, invoiceID string, items []domain.PlatformInvoiceLineItem) error {
	for position, li := range items {
		_, err := tx.Exec(ctx, `
			INSERT INTO platform_invoice_line_items (id, invoice_id, position, description, amount, discount_amount, net_amount)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
		`, uuid.New().String(), invoiceID, position, li.Description, li.Amount, li.DiscountAmount, li.NetAmount)
		if err != nil {
			return fmt.Errorf("failed to insert platform invoice line item: %w", err)
		}
	}
	return nil
}

// CreateInvoice persists a platform invoice and its line items atomically — joining the
// caller's outer transaction if this repository is already tx-bound (see withTx).
func (r *PostgresBillingRepository) CreateInvoice(ctx context.Context, inv *domain.PlatformInvoice) error {
	return r.withTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO platform_invoices (
				id, tenant_id, tenant_name, subscription_id, period_label, issue_date, due_date,
				sub_total, discount_total, total_amount, amount_paid, amount_due, status, created_at, updated_at
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
		`,
			inv.ID, inv.TenantID, inv.TenantName, inv.SubscriptionID, inv.PeriodLabel, inv.IssueDate, inv.DueDate,
			inv.SubTotal, inv.DiscountTotal, inv.TotalAmount, inv.AmountPaid, inv.AmountDue, string(inv.Status),
			inv.CreatedAt, inv.UpdatedAt,
		)
		if err != nil {
			return fmt.Errorf("failed to insert platform invoice: %w", err)
		}
		return insertLineItems(ctx, tx, inv.ID, inv.LineItems)
	})
}

func (r *PostgresBillingRepository) GetInvoice(ctx context.Context, id string) (*domain.PlatformInvoice, error) {
	query := `SELECT ` + invoiceColumns + ` FROM platform_invoices WHERE id = $1`
	inv, err := r.scanInvoice(r.db.QueryRow(ctx, query, id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrInvoiceNotFound
		}
		return nil, fmt.Errorf("failed to get platform invoice: %w", err)
	}
	items, err := r.listLineItems(ctx, inv.ID)
	if err != nil {
		return nil, err
	}
	inv.LineItems = items
	return inv, nil
}

// GetInvoiceForUpdate reads tenantID's invoice with SELECT ... FOR UPDATE: the row stays locked
// until the caller's RunInTx transaction commits or rolls back, which serializes concurrent
// payments against the same invoice. Outside a transaction the lock would end with the statement,
// so that is refused.
func (r *PostgresBillingRepository) GetInvoiceForUpdate(ctx context.Context, tenantID string, id string) (*domain.PlatformInvoice, error) {
	if _, ok := r.db.(pgx.Tx); !ok {
		return nil, errors.New("GetInvoiceForUpdate must run inside RunInTx")
	}
	query := `SELECT ` + invoiceColumns + ` FROM platform_invoices WHERE id = $1 AND tenant_id = $2 FOR UPDATE`
	inv, err := r.scanInvoice(r.db.QueryRow(ctx, query, id, tenantID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrInvoiceNotFound
		}
		return nil, fmt.Errorf("failed to lock platform invoice: %w", err)
	}
	items, err := r.listLineItems(ctx, inv.ID)
	if err != nil {
		return nil, err
	}
	inv.LineItems = items
	return inv, nil
}

func (r *PostgresBillingRepository) ListInvoices(ctx context.Context, tenantID string, status string) ([]*domain.PlatformInvoice, error) {
	query := `
		SELECT ` + invoiceColumns + `
		FROM platform_invoices
		WHERE (tenant_id = $1 OR $1 = '')
		  AND (status = $2 OR $2 = '')
		ORDER BY issue_date DESC
	`
	rows, err := r.db.Query(ctx, query, tenantID, status)
	if err != nil {
		return nil, fmt.Errorf("failed to list platform invoices: %w", err)
	}
	defer rows.Close()

	var list []*domain.PlatformInvoice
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

	for _, inv := range list {
		items, err := r.listLineItems(ctx, inv.ID)
		if err != nil {
			return nil, err
		}
		inv.LineItems = items
	}
	return list, nil
}

// UpdateInvoice persists a platform invoice's mutable fields and replaces its line items
// atomically — joining the caller's outer transaction if this repository is already tx-bound.
func (r *PostgresBillingRepository) UpdateInvoice(ctx context.Context, inv *domain.PlatformInvoice) error {
	return r.withTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE platform_invoices
			SET sub_total = $2, discount_total = $3, total_amount = $4, amount_paid = $5, amount_due = $6,
			    status = $7, cancelled_reason = $8, cancelled_at = $9, updated_at = NOW()
			WHERE id = $1
		`,
			inv.ID, inv.SubTotal, inv.DiscountTotal, inv.TotalAmount, inv.AmountPaid, inv.AmountDue,
			string(inv.Status), nullIfEmpty(inv.CancelledReason), inv.CancelledAt,
		)
		if err != nil {
			return fmt.Errorf("failed to update platform invoice: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrInvoiceNotFound
		}

		if _, err := tx.Exec(ctx, `DELETE FROM platform_invoice_line_items WHERE invoice_id = $1`, inv.ID); err != nil {
			return fmt.Errorf("failed to clear platform invoice line items: %w", err)
		}
		return insertLineItems(ctx, tx, inv.ID, inv.LineItems)
	})
}

func (r *PostgresBillingRepository) ListOverdueCandidates(ctx context.Context, asOf time.Time) ([]*domain.PlatformInvoice, error) {
	query := `
		SELECT ` + invoiceColumns + `
		FROM platform_invoices
		WHERE status IN ('PENDING', 'PARTIALLY_PAID', 'OVERDUE') AND amount_due > 0
	`
	rows, err := r.db.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("failed to list overdue platform invoice candidates: %w", err)
	}
	defer rows.Close()

	var list []*domain.PlatformInvoice
	for rows.Next() {
		inv, err := r.scanInvoice(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, inv)
	}
	return list, rows.Err()
}
