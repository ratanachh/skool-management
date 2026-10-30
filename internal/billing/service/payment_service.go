package service

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/billing/domain"
	"github.com/ratanachh/skool-management/pkg/config"
)

// -------------------------------------------------------------
// DTOs
// -------------------------------------------------------------

// RecordOfflinePaymentDTO logs a bank-transfer receipt collected manually against a platform
// invoice. It is trusted immediately and applied to the invoice's balance the moment it's recorded.
type RecordOfflinePaymentDTO struct {
	Amount         float64            `json:"amount"`
	Mode           domain.PaymentMode `json:"mode"` // BANK_TRANSFER
	TransactionRef string             `json:"transaction_ref,omitempty"`
	Notes          string             `json:"notes,omitempty"`
}

// InitiateOnlinePaymentDTO records the start of a recurring-billing gateway payment (Stripe
// Billing, ABA Payway). See domain.Payment for why no gateway SDK is actually called.
type InitiateOnlinePaymentDTO struct {
	Amount           float64            `json:"amount"`
	Mode             domain.PaymentMode `json:"mode"` // STRIPE_BILLING or ABA_PAYWAY
	GatewayReference string             `json:"gateway_reference,omitempty"`
}

// ConfirmOnlinePaymentDTO carries a gateway callback/webhook result for a previously initiated
// online payment.
type ConfirmOnlinePaymentDTO struct {
	Status           domain.PaymentStatus `json:"status"` // CONFIRMED or FAILED
	GatewayReference string               `json:"gateway_reference,omitempty"`
}

// -------------------------------------------------------------
// PaymentService
// -------------------------------------------------------------

// PaymentService collects payments against platform invoices and, on full settlement or failure,
// drives the owning subscription's dunning state machine (SubscriptionService).
type PaymentService struct {
	cfg             *config.Config
	repo            domain.BillingRepository
	subscriptionSvc *SubscriptionService
	txs             TxRunner
	outbox          OutboxAppender
}

func NewPaymentService(cfg *config.Config, repo domain.BillingRepository, subscriptionSvc *SubscriptionService, txs TxRunner, outboxStore OutboxAppender) *PaymentService {
	return &PaymentService{cfg: cfg, repo: repo, subscriptionSvc: subscriptionSvc, txs: txs, outbox: outboxStore}
}

// RecordOfflinePayment logs a bank-transfer receipt and immediately applies it to the invoice's
// balance, reactivating a PAST_DUE/SUSPENDED subscription if this settles the invoice in full.
func (s *PaymentService) RecordOfflinePayment(ctx context.Context, invoiceID string, recordedByUserID string, dto RecordOfflinePaymentDTO) (*domain.Payment, error) {
	if !domain.IsOfflineMode(dto.Mode) {
		return nil, domain.ErrInvalidPaymentMode
	}
	return s.recordPayment(ctx, invoiceID, recordedByUserID, dto.Amount, dto.Mode, dto.TransactionRef, "", dto.Notes)
}

// InitiateOnlinePayment records a pending gateway transaction WITHOUT applying it to the invoice
// balance yet; ConfirmOnlinePayment finalizes it once the gateway confirms.
func (s *PaymentService) InitiateOnlinePayment(ctx context.Context, invoiceID string, dto InitiateOnlinePaymentDTO) (*domain.Payment, error) {
	if domain.IsOfflineMode(dto.Mode) || !domain.IsValidPaymentMode(dto.Mode) {
		return nil, domain.ErrInvalidPaymentMode
	}

	inv, err := s.repo.GetInvoice(ctx, invoiceID)
	if err != nil {
		return nil, err
	}
	if inv.Status == domain.InvoiceStatusCancelled {
		return nil, domain.ErrInvoiceNotPayable
	}
	if dto.Amount <= 0 || dto.Amount > inv.AmountDue {
		return nil, domain.ErrPaymentExceedsDue
	}

	now := time.Now()
	p := &domain.Payment{
		ID: uuid.New().String(), InvoiceID: invoiceID, TenantID: inv.TenantID,
		Amount: dto.Amount, Mode: dto.Mode, GatewayReference: dto.GatewayReference,
		Status: domain.PaymentStatusRecorded, PaidAt: now, CreatedAt: now, UpdatedAt: now,
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
		if err := txRepo.CreatePayment(ctx, p); err != nil {
			return fmt.Errorf("failed to record online payment: %w", err)
		}
		return publishBillingEvent(ctx, s.outbox, tx, domain.EventPaymentRecorded, p.TenantID, domain.PaymentChangedPayload{
			PaymentID: p.ID, InvoiceID: p.InvoiceID, Amount: p.Amount, Status: string(p.Status),
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetPayment(ctx, p.ID)
}

// ConfirmOnlinePayment applies a gateway callback result to a previously initiated online payment.
// CONFIRMED applies the amount to the invoice (and reactivates the subscription if settled in
// full); FAILED marks the subscription's renewal attempt failed, advancing its dunning state.
func (s *PaymentService) ConfirmOnlinePayment(ctx context.Context, paymentID string, dto ConfirmOnlinePaymentDTO) (*domain.Payment, error) {
	if dto.Status != domain.PaymentStatusConfirmed && dto.Status != domain.PaymentStatusFailed {
		return nil, domain.ErrInvalidPaymentStatus
	}

	p, err := s.repo.GetPayment(ctx, paymentID)
	if err != nil {
		return nil, err
	}
	if p.Status != domain.PaymentStatusRecorded {
		return nil, fmt.Errorf("payment is already %s, cannot re-confirm: %w", p.Status, domain.ErrInvalidPaymentStatus)
	}

	var settledInFull bool
	eventType := domain.EventPaymentFailed
	if dto.Status == domain.PaymentStatusConfirmed {
		eventType = domain.EventPaymentConfirmed
	}
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
		if err := txRepo.UpdatePaymentStatus(ctx, paymentID, dto.Status); err != nil {
			return err
		}
		if dto.Status == domain.PaymentStatusConfirmed {
			paidInFull, err := s.applyPaymentToInvoice(ctx, txRepo, tx, p.InvoiceID, p.Amount)
			if err != nil {
				return err
			}
			settledInFull = paidInFull
		}
		return publishBillingEvent(ctx, s.outbox, tx, eventType, p.TenantID, domain.PaymentChangedPayload{
			PaymentID: p.ID, InvoiceID: p.InvoiceID, Amount: p.Amount, Status: string(dto.Status),
		})
	})
	if err != nil {
		return nil, err
	}

	// Subscription reactivation/dunning is a separate aggregate root — run as its own transaction
	// after the payment transaction above has committed, rather than forcing an artificial single
	// transaction across SubscriptionService's repo calls too.
	inv, err := s.repo.GetInvoice(ctx, p.InvoiceID)
	if err != nil {
		return nil, err
	}
	if dto.Status == domain.PaymentStatusConfirmed {
		if settledInFull {
			if err := s.subscriptionSvc.ReactivateAfterPayment(ctx, inv.SubscriptionID); err != nil {
				return nil, fmt.Errorf("failed to reactivate subscription after payment: %w", err)
			}
		}
	} else if _, err := s.subscriptionSvc.MarkRenewalPaymentFailed(ctx, inv.SubscriptionID); err != nil {
		return nil, fmt.Errorf("failed to record renewal payment failure: %w", err)
	}
	return s.repo.GetPayment(ctx, paymentID)
}

func (s *PaymentService) recordPayment(ctx context.Context, invoiceID string, recordedByUserID string, amount float64, mode domain.PaymentMode, transactionRef string, gatewayRef string, notes string) (*domain.Payment, error) {
	inv, err := s.repo.GetInvoice(ctx, invoiceID)
	if err != nil {
		return nil, err
	}
	if inv.Status == domain.InvoiceStatusCancelled {
		return nil, domain.ErrInvoiceNotPayable
	}
	if amount <= 0 || amount > inv.AmountDue {
		return nil, domain.ErrPaymentExceedsDue
	}

	now := time.Now()
	p := &domain.Payment{
		ID: uuid.New().String(), InvoiceID: invoiceID, TenantID: inv.TenantID,
		Amount: amount, Mode: mode, TransactionRef: transactionRef, GatewayReference: gatewayRef,
		Status: domain.PaymentStatusConfirmed, RecordedByUserID: recordedByUserID, Notes: notes,
		PaidAt: now, CreatedAt: now, UpdatedAt: now,
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}

	var settledInFull bool
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
		if err := txRepo.CreatePayment(ctx, p); err != nil {
			return fmt.Errorf("failed to record payment: %w", err)
		}
		paidInFull, err := s.applyPaymentToInvoice(ctx, txRepo, tx, invoiceID, amount)
		if err != nil {
			return err
		}
		settledInFull = paidInFull
		return publishBillingEvent(ctx, s.outbox, tx, domain.EventPaymentRecorded, p.TenantID, domain.PaymentChangedPayload{
			PaymentID: p.ID, InvoiceID: p.InvoiceID, Amount: p.Amount, Status: string(p.Status),
		})
	})
	if err != nil {
		return nil, err
	}

	// Subscription reactivation is a separate aggregate root — run as its own transaction after
	// the payment transaction above has committed (see the same note in ConfirmOnlinePayment).
	if settledInFull {
		if err := s.subscriptionSvc.ReactivateAfterPayment(ctx, inv.SubscriptionID); err != nil {
			return nil, fmt.Errorf("failed to reactivate subscription after payment: %w", err)
		}
	}
	return s.repo.GetPayment(ctx, p.ID)
}

// applyPaymentToInvoice applies amount to invoiceID's balance using txRepo/tx — the caller's
// outer transaction — and reports whether the invoice became fully PAID as a result (the caller
// decides what to do about subscription reactivation afterward, since that's a separate
// aggregate root run as its own transaction).
func (s *PaymentService) applyPaymentToInvoice(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx, invoiceID string, amount float64) (bool, error) {
	inv, err := txRepo.GetInvoice(ctx, invoiceID)
	if err != nil {
		return false, err
	}
	inv.AmountPaid += amount
	inv.RecalculateTotals()
	if err := txRepo.UpdateInvoice(ctx, inv); err != nil {
		return false, fmt.Errorf("failed to apply payment to platform invoice: %w", err)
	}
	if err := publishBillingEvent(ctx, s.outbox, tx, domain.EventInvoiceUpdated, inv.TenantID, domain.InvoiceChangedPayload{
		InvoiceID: inv.ID, TenantID: inv.TenantID, Status: string(inv.Status), TotalAmount: inv.TotalAmount, AmountDue: inv.AmountDue,
	}); err != nil {
		return false, err
	}
	return inv.Status == domain.InvoiceStatusPaid, nil
}

func (s *PaymentService) GetPayment(ctx context.Context, id string) (*domain.Payment, error) {
	return s.repo.GetPayment(ctx, id)
}

func (s *PaymentService) ListPaymentsByInvoice(ctx context.Context, invoiceID string) ([]*domain.Payment, error) {
	return s.repo.ListPaymentsByInvoice(ctx, invoiceID)
}
