package infrastructure

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/billing/domain"
)

const paymentColumns = `
	id, invoice_id, tenant_id, amount, mode, COALESCE(transaction_ref, ''),
	COALESCE(gateway_reference, ''), status, COALESCE(recorded_by_user_id, ''), COALESCE(notes, ''),
	paid_at, created_at, updated_at
`

func (r *PostgresBillingRepository) scanPayment(row pgx.Row) (*domain.Payment, error) {
	var p domain.Payment
	var mode, status string
	err := row.Scan(
		&p.ID, &p.InvoiceID, &p.TenantID, &p.Amount, &mode, &p.TransactionRef,
		&p.GatewayReference, &status, &p.RecordedByUserID, &p.Notes,
		&p.PaidAt, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	p.Mode = domain.PaymentMode(mode)
	p.Status = domain.PaymentStatus(status)
	return &p, nil
}

func (r *PostgresBillingRepository) CreatePayment(ctx context.Context, p *domain.Payment) error {
	query := `
		INSERT INTO platform_payments (
			id, invoice_id, tenant_id, amount, mode, transaction_ref, gateway_reference, status,
			recorded_by_user_id, notes, paid_at, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
	`
	_, err := r.db.Exec(ctx, query,
		p.ID, p.InvoiceID, p.TenantID, p.Amount, string(p.Mode), nullIfEmpty(p.TransactionRef),
		nullIfEmpty(p.GatewayReference), string(p.Status), nullIfEmpty(p.RecordedByUserID),
		nullIfEmpty(p.Notes), p.PaidAt, p.CreatedAt, p.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert platform payment: %w", err)
	}
	return nil
}

func (r *PostgresBillingRepository) GetPayment(ctx context.Context, id string) (*domain.Payment, error) {
	query := `SELECT ` + paymentColumns + ` FROM platform_payments WHERE id = $1`
	p, err := r.scanPayment(r.db.QueryRow(ctx, query, id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrPaymentNotFound
		}
		return nil, fmt.Errorf("failed to get platform payment: %w", err)
	}
	return p, nil
}

func (r *PostgresBillingRepository) ListPaymentsByInvoice(ctx context.Context, invoiceID string) ([]*domain.Payment, error) {
	query := `SELECT ` + paymentColumns + ` FROM platform_payments WHERE invoice_id = $1 ORDER BY paid_at DESC`
	rows, err := r.db.Query(ctx, query, invoiceID)
	if err != nil {
		return nil, fmt.Errorf("failed to list platform payments for invoice: %w", err)
	}
	defer rows.Close()

	var list []*domain.Payment
	for rows.Next() {
		p, err := r.scanPayment(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

func (r *PostgresBillingRepository) UpdatePaymentStatus(ctx context.Context, id string, status domain.PaymentStatus) error {
	tag, err := r.db.Exec(ctx, `UPDATE platform_payments SET status = $2, updated_at = NOW() WHERE id = $1`, id, string(status))
	if err != nil {
		return fmt.Errorf("failed to update platform payment status: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrPaymentNotFound
	}
	return nil
}
