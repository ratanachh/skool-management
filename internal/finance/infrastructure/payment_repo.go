package infrastructure

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/finance/domain"
)

const paymentColumns = `
	id, school_id, invoice_id, student_id, amount, mode, COALESCE(transaction_ref, ''),
	COALESCE(gateway_reference, ''), status, COALESCE(received_by_user_id, ''), COALESCE(notes, ''),
	paid_at, created_at, updated_at
`

func (r *PostgresFinanceRepository) scanPayment(row pgx.Row) (*domain.Payment, error) {
	var p domain.Payment
	var mode, status string
	err := row.Scan(
		&p.ID, &p.SchoolID, &p.InvoiceID, &p.StudentID, &p.Amount, &mode, &p.TransactionRef,
		&p.GatewayReference, &status, &p.ReceivedByUserID, &p.Notes,
		&p.PaidAt, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	p.Mode = domain.PaymentMode(mode)
	p.Status = domain.PaymentStatus(status)
	return &p, nil
}

func (r *PostgresFinanceRepository) CreatePayment(ctx context.Context, p *domain.Payment) error {
	query := `
		INSERT INTO payments (
			id, school_id, invoice_id, student_id, amount, mode, transaction_ref, gateway_reference,
			status, received_by_user_id, notes, paid_at, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
	`
	_, err := r.db.Exec(ctx, query,
		p.ID, p.SchoolID, p.InvoiceID, p.StudentID, p.Amount, string(p.Mode),
		nullIfEmpty(p.TransactionRef), nullIfEmpty(p.GatewayReference), string(p.Status),
		nullIfEmpty(p.ReceivedByUserID), nullIfEmpty(p.Notes), p.PaidAt, p.CreatedAt, p.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert payment: %w", err)
	}
	return nil
}

func (r *PostgresFinanceRepository) GetPayment(ctx context.Context, schoolID string, id string) (*domain.Payment, error) {
	query := `SELECT ` + paymentColumns + ` FROM payments WHERE id = $1 AND (school_id = $2 OR $2 = '')`
	p, err := r.scanPayment(r.db.QueryRow(ctx, query, id, schoolID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrPaymentNotFound
		}
		return nil, fmt.Errorf("failed to get payment: %w", err)
	}
	return p, nil
}

func (r *PostgresFinanceRepository) ListPaymentsByInvoice(ctx context.Context, schoolID string, invoiceID string) ([]*domain.Payment, error) {
	query := `
		SELECT ` + paymentColumns + `
		FROM payments
		WHERE (school_id = $1 OR $1 = '') AND invoice_id = $2
		ORDER BY paid_at DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, invoiceID)
	if err != nil {
		return nil, fmt.Errorf("failed to list payments for invoice: %w", err)
	}
	defer rows.Close()
	return scanPaymentRows(rows)
}

func (r *PostgresFinanceRepository) ListPayments(ctx context.Context, schoolID string, studentID string, startDate string, endDate string) ([]*domain.Payment, error) {
	query := `
		SELECT ` + paymentColumns + `
		FROM payments
		WHERE (school_id = $1 OR $1 = '')
		  AND (student_id = $2 OR $2 = '')
		  AND ($3 = '' OR paid_at >= $3::date)
		  AND ($4 = '' OR paid_at < ($4::date + INTERVAL '1 day'))
		ORDER BY paid_at DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, studentID, startDate, endDate)
	if err != nil {
		return nil, fmt.Errorf("failed to list payments: %w", err)
	}
	defer rows.Close()
	return scanPaymentRows(rows)
}

func scanPaymentRows(rows pgx.Rows) ([]*domain.Payment, error) {
	var list []*domain.Payment
	for rows.Next() {
		var p domain.Payment
		var mode, status string
		if err := rows.Scan(
			&p.ID, &p.SchoolID, &p.InvoiceID, &p.StudentID, &p.Amount, &mode, &p.TransactionRef,
			&p.GatewayReference, &status, &p.ReceivedByUserID, &p.Notes,
			&p.PaidAt, &p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return nil, err
		}
		p.Mode = domain.PaymentMode(mode)
		p.Status = domain.PaymentStatus(status)
		list = append(list, &p)
	}
	return list, rows.Err()
}

func (r *PostgresFinanceRepository) UpdatePaymentStatus(ctx context.Context, schoolID string, id string, status domain.PaymentStatus) error {
	tag, err := r.db.Exec(ctx, `
		UPDATE payments SET status = $2, updated_at = NOW() WHERE id = $1 AND (school_id = $3 OR $3 = '')
	`, id, string(status), schoolID)
	if err != nil {
		return fmt.Errorf("failed to update payment status: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrPaymentNotFound
	}
	return nil
}

// -------------------------------------------------------------
// Fee Reminders
// -------------------------------------------------------------

func (r *PostgresFinanceRepository) CreateReminderLog(ctx context.Context, log *domain.FeeReminderLog) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO fee_reminder_logs (id, school_id, invoice_id, channel, sent_to_contact, triggered_by_user_id, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, log.ID, log.SchoolID, log.InvoiceID, string(log.Channel), log.SentToContact, nullIfEmpty(log.TriggeredByUserID), log.CreatedAt)
	if err != nil {
		return fmt.Errorf("failed to insert fee reminder log: %w", err)
	}
	return nil
}

func (r *PostgresFinanceRepository) ListReminderLogs(ctx context.Context, schoolID string, invoiceID string) ([]*domain.FeeReminderLog, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id, school_id, invoice_id, channel, COALESCE(sent_to_contact, ''), COALESCE(triggered_by_user_id, ''), created_at
		FROM fee_reminder_logs
		WHERE (school_id = $1 OR $1 = '') AND invoice_id = $2
		ORDER BY created_at DESC
	`, schoolID, invoiceID)
	if err != nil {
		return nil, fmt.Errorf("failed to list fee reminder logs: %w", err)
	}
	defer rows.Close()

	var list []*domain.FeeReminderLog
	for rows.Next() {
		var log domain.FeeReminderLog
		var channel string
		if err := rows.Scan(&log.ID, &log.SchoolID, &log.InvoiceID, &channel, &log.SentToContact, &log.TriggeredByUserID, &log.CreatedAt); err != nil {
			return nil, err
		}
		log.Channel = domain.ReminderChannel(channel)
		list = append(list, &log)
	}
	return list, rows.Err()
}
