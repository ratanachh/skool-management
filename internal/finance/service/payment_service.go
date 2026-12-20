package service

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/pkg/apperr"
)

// -------------------------------------------------------------
// DTOs
// -------------------------------------------------------------

// RecordOfflinePaymentDTO logs a cash or bank-transfer receipt collected in person. Offline
// payments are trusted immediately (the staff member physically received the funds) and applied
// to the invoice's balance the moment they're recorded.
type RecordOfflinePaymentDTO struct {
	Amount         float64            `json:"amount"`
	Mode           domain.PaymentMode `json:"mode"` // CASH or BANK_TRANSFER
	TransactionRef string             `json:"transaction_ref,omitempty"`
	Notes          string             `json:"notes,omitempty"`
}

// InitiateOnlinePaymentDTO records the start of a gateway-processed payment (ABA Payway, Stripe,
// PayPal, bank QR). It is NOT applied to the invoice balance until ConfirmOnlinePayment reports the
// gateway confirmed it — see the scope note on domain.Payment for why this service does not call
// out to any gateway SDK itself.
type InitiateOnlinePaymentDTO struct {
	Amount           float64            `json:"amount"`
	Mode             domain.PaymentMode `json:"mode"` // ABA_PAYWAY, STRIPE, PAYPAL, or BANK_QR
	GatewayReference string             `json:"gateway_reference,omitempty"`
}

// ConfirmOnlinePaymentDTO carries a payment gateway's callback/webhook result for a previously
// initiated online payment.
type ConfirmOnlinePaymentDTO struct {
	Status           domain.PaymentStatus `json:"status"` // CONFIRMED or FAILED
	GatewayReference string               `json:"gateway_reference,omitempty"`
}

// SendReminderDTO requests a defaulter reminder be logged for an invoice.
//
// NOTE ON SCOPE: see domain.FeeReminderLog — this records the intent/recipient, it does not
// dispatch a real SMS/email (no provider is configured anywhere in this codebase).
type SendReminderDTO struct {
	Channel domain.ReminderChannel `json:"channel"`
}

// -------------------------------------------------------------
// PaymentService
// -------------------------------------------------------------

type PaymentService struct {
	repo   domain.FinanceRepository
	txs    TxRunner
	outbox OutboxAppender
}

func NewPaymentService(repo domain.FinanceRepository, txs TxRunner, outboxStore OutboxAppender) *PaymentService {
	return &PaymentService{repo: repo, txs: txs, outbox: outboxStore}
}

// RecordOfflinePayment logs a cash/bank-transfer receipt and immediately applies it to the
// invoice's outstanding balance.
func (s *PaymentService) RecordOfflinePayment(ctx context.Context, schoolID string, invoiceID string, receivedByUserID string, dto RecordOfflinePaymentDTO) (*domain.Payment, error) {
	if !domain.IsOfflineMode(dto.Mode) {
		return nil, domain.ErrInvalidPaymentMode
	}
	return s.recordPayment(ctx, schoolID, invoiceID, receivedByUserID, dto.Amount, dto.Mode, dto.TransactionRef, "", dto.Notes)
}

// InitiateOnlinePayment records a pending gateway transaction WITHOUT applying it to the invoice
// balance yet; ConfirmOnlinePayment finalizes it once the gateway confirms.
func (s *PaymentService) InitiateOnlinePayment(ctx context.Context, schoolID string, invoiceID string, dto InitiateOnlinePaymentDTO) (*domain.Payment, error) {
	if domain.IsOfflineMode(dto.Mode) || !domain.IsValidPaymentMode(dto.Mode) {
		return nil, domain.ErrInvalidPaymentMode
	}

	inv, err := s.repo.GetInvoice(ctx, schoolID, invoiceID)
	if err != nil {
		return nil, err
	}
	// Early refusal only: nothing is applied yet. ConfirmOnlinePayment re-checks against the
	// locked invoice, because the balance can change between initiation and the gateway callback.
	if err := inv.CheckPayable(dto.Amount); err != nil {
		return nil, err
	}

	now := time.Now()
	p := &domain.Payment{
		ID:               uuid.New().String(),
		SchoolID:         schoolID,
		InvoiceID:        invoiceID,
		StudentID:        inv.StudentID,
		Amount:           dto.Amount,
		Mode:             dto.Mode,
		GatewayReference: dto.GatewayReference,
		Status:           domain.PaymentStatusRecorded,
		PaidAt:           now,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.FinanceRepository, tx pgx.Tx) error {
		if err := txRepo.CreatePayment(ctx, p); err != nil {
			return fmt.Errorf("failed to record online payment: %w", err)
		}
		return publishFinanceEvent(ctx, s.outbox, tx, domain.EventPaymentInitiated, schoolID, domain.PaymentChangedPayload{
			PaymentID: p.ID, SchoolID: schoolID, InvoiceID: invoiceID, Amount: p.Amount, Mode: string(p.Mode),
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetPayment(ctx, schoolID, p.ID)
}

// ConfirmOnlinePayment applies a gateway callback result to a previously initiated online payment.
// Only on CONFIRMED does the amount get applied to the invoice's balance; FAILED leaves it unpaid.
//
// A CONFIRMED result the invoice can no longer take (it was cancelled, or the amount now exceeds
// the amount due because another payment settled it first) is not applied: the payment is marked
// FAILED in the same transaction, and the error says why. FAILED is final, as in billing: any later
// confirmation of it is refused with ErrInvalidPaymentStatus. The gateway has collected that
// money, so it has to be refunded outside this service.
func (s *PaymentService) ConfirmOnlinePayment(ctx context.Context, schoolID string, paymentID string, dto ConfirmOnlinePaymentDTO) (*domain.Payment, error) {
	if dto.Status != domain.PaymentStatusConfirmed && dto.Status != domain.PaymentStatusFailed {
		return nil, domain.ErrInvalidPaymentStatus
	}

	p, err := s.repo.GetPayment(ctx, schoolID, paymentID)
	if err != nil {
		return nil, err
	}
	if p.Status != domain.PaymentStatusRecorded {
		return nil, fmt.Errorf("payment is already %s, cannot re-confirm: %w", p.Status, domain.ErrInvalidPaymentStatus)
	}

	var rejected error
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.FinanceRepository, tx pgx.Tx) error {
		// Lock the invoice first: every payment change on it queues here, so the status re-read
		// below sees any concurrent confirmation of this same payment (a retried gateway webhook)
		// and it is applied once, not twice; and the amount due checked below stays true until commit.
		inv, err := txRepo.GetInvoiceForUpdate(ctx, schoolID, p.InvoiceID)
		if err != nil {
			return err
		}
		current, err := txRepo.GetPayment(ctx, schoolID, paymentID)
		if err != nil {
			return err
		}
		if current.Status != domain.PaymentStatusRecorded {
			return fmt.Errorf("payment is already %s, cannot re-confirm: %w", current.Status, domain.ErrInvalidPaymentStatus)
		}

		status := dto.Status
		eventType := domain.EventPaymentFailed
		if status == domain.PaymentStatusConfirmed {
			if err := inv.ApplyPayment(p.Amount); err != nil {
				rejected = err
				status = domain.PaymentStatusFailed
			} else {
				eventType = domain.EventPaymentConfirmed
				if err := txRepo.UpdateInvoice(ctx, inv); err != nil {
					return fmt.Errorf("failed to apply payment to invoice: %w", err)
				}
			}
		}
		if err := txRepo.UpdatePaymentStatus(ctx, schoolID, paymentID, status); err != nil {
			return err
		}
		return publishFinanceEvent(ctx, s.outbox, tx, eventType, schoolID, domain.PaymentChangedPayload{
			PaymentID: paymentID, SchoolID: schoolID, InvoiceID: p.InvoiceID, Amount: p.Amount, Mode: string(p.Mode),
		})
	})
	if err != nil {
		return nil, err
	}
	if rejected != nil {
		return nil, fmt.Errorf("payment %s of %.2f on invoice %s not applied and marked FAILED: %w", paymentID, p.Amount, p.InvoiceID, rejected)
	}
	return s.repo.GetPayment(ctx, schoolID, paymentID)
}

// recordPayment is the shared offline-payment path: validate against the invoice's remaining
// balance, persist as CONFIRMED, and apply it to the invoice immediately.
func (s *PaymentService) recordPayment(ctx context.Context, schoolID string, invoiceID string, receivedByUserID string, amount float64, mode domain.PaymentMode, transactionRef string, gatewayRef string, notes string) (*domain.Payment, error) {
	inv, err := s.repo.GetInvoice(ctx, schoolID, invoiceID)
	if err != nil {
		return nil, err
	}
	// Early refusal only; the binding check is applyPaymentToInvoice's, on the locked row.
	if err := inv.CheckPayable(amount); err != nil {
		return nil, err
	}

	now := time.Now()
	p := &domain.Payment{
		ID:               uuid.New().String(),
		SchoolID:         schoolID,
		InvoiceID:        invoiceID,
		StudentID:        inv.StudentID,
		Amount:           amount,
		Mode:             mode,
		TransactionRef:   transactionRef,
		GatewayReference: gatewayRef,
		Status:           domain.PaymentStatusConfirmed,
		ReceivedByUserID: receivedByUserID,
		Notes:            notes,
		PaidAt:           now,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.FinanceRepository, tx pgx.Tx) error {
		if err := applyPaymentToInvoice(ctx, txRepo, schoolID, invoiceID, amount); err != nil {
			return err
		}
		if err := txRepo.CreatePayment(ctx, p); err != nil {
			return fmt.Errorf("failed to record payment: %w", err)
		}
		return publishFinanceEvent(ctx, s.outbox, tx, domain.EventPaymentRecorded, schoolID, domain.PaymentChangedPayload{
			PaymentID: p.ID, SchoolID: schoolID, InvoiceID: invoiceID, Amount: amount, Mode: string(mode),
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetPayment(ctx, schoolID, p.ID)
}

// applyPaymentToInvoice locks the invoice row, re-checks the payment against what is still owed
// and only then adds it to AmountPaid. It must run on a transaction-bound txRepo: the lock taken
// by GetInvoiceForUpdate is what stops two payments (online or offline) from both passing the
// check against the same balance. A refused payment returns ErrInvoiceNotPayable (cancelled
// invoice) or ErrPaymentExceedsDue, and the caller's transaction rolls back.
func applyPaymentToInvoice(ctx context.Context, txRepo domain.FinanceRepository, schoolID string, invoiceID string, amount float64) error {
	inv, err := txRepo.GetInvoiceForUpdate(ctx, schoolID, invoiceID)
	if err != nil {
		return err
	}
	if err := inv.ApplyPayment(amount); err != nil {
		return fmt.Errorf("payment of %.2f on invoice %s refused: %w", amount, invoiceID, err)
	}
	if err := txRepo.UpdateInvoice(ctx, inv); err != nil {
		return fmt.Errorf("failed to apply payment to invoice: %w", err)
	}
	return nil
}

func (s *PaymentService) GetPayment(ctx context.Context, schoolID string, id string) (*domain.Payment, error) {
	return s.repo.GetPayment(ctx, schoolID, id)
}

func (s *PaymentService) ListPaymentsByInvoice(ctx context.Context, schoolID string, invoiceID string) ([]*domain.Payment, error) {
	return s.repo.ListPaymentsByInvoice(ctx, schoolID, invoiceID)
}

func (s *PaymentService) ListPayments(ctx context.Context, schoolID string, studentID string, startDate string, endDate string) ([]*domain.Payment, error) {
	return s.repo.ListPayments(ctx, schoolID, studentID, startDate, endDate)
}

// -------------------------------------------------------------
// Fee Reminders
// -------------------------------------------------------------

func (s *PaymentService) SendReminder(ctx context.Context, schoolID string, invoiceID string, triggeredByUserID string, dto SendReminderDTO) (*domain.FeeReminderLog, error) {
	if !domain.IsValidReminderChannel(dto.Channel) {
		return nil, apperr.New("invalid reminder channel: must be SMS or EMAIL")
	}
	inv, err := s.repo.GetInvoice(ctx, schoolID, invoiceID)
	if err != nil {
		return nil, err
	}

	contact := inv.GuardianEmail
	if dto.Channel == domain.ReminderChannelSMS {
		contact = inv.GuardianPhone
	}
	if contact == "" {
		return nil, apperr.Newf("no guardian %s contact on file for this invoice", dto.Channel)
	}

	log := &domain.FeeReminderLog{
		ID:                uuid.New().String(),
		SchoolID:          schoolID,
		InvoiceID:         invoiceID,
		Channel:           dto.Channel,
		SentToContact:     contact,
		TriggeredByUserID: triggeredByUserID,
		CreatedAt:         time.Now(),
	}
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.FinanceRepository, tx pgx.Tx) error {
		if err := txRepo.CreateReminderLog(ctx, log); err != nil {
			return fmt.Errorf("failed to log fee reminder: %w", err)
		}
		return publishFinanceEvent(ctx, s.outbox, tx, domain.EventReminderSent, schoolID, domain.ReminderSentPayload{
			ReminderLogID: log.ID, SchoolID: schoolID, InvoiceID: invoiceID, Channel: string(dto.Channel),
		})
	})
	if err != nil {
		return nil, err
	}
	return log, nil
}

func (s *PaymentService) ListReminderLogs(ctx context.Context, schoolID string, invoiceID string) ([]*domain.FeeReminderLog, error) {
	return s.repo.ListReminderLogs(ctx, schoolID, invoiceID)
}
