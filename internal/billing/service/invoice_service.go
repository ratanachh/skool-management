package service

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/billing/domain"
	"github.com/ratanachh/skool-management/pkg/config"
)

// CancelInvoiceDTO carries the reason a platform invoice is being voided.
type CancelInvoiceDTO struct {
	Reason string `json:"reason"`
}

// InvoiceService serves the read side of platform invoices (auto-refreshing overdue status) and
// cancellation. Generation lives on SubscriptionService, which owns the billing-cycle lifecycle
// that invoices are a product of.
type InvoiceService struct {
	cfg    *config.Config
	repo   domain.BillingRepository
	txs    TxRunner
	outbox OutboxAppender
}

func NewInvoiceService(cfg *config.Config, repo domain.BillingRepository, txs TxRunner, outboxStore OutboxAppender) *InvoiceService {
	return &InvoiceService{cfg: cfg, repo: repo, txs: txs, outbox: outboxStore}
}

// GetInvoice returns a single platform invoice, auto-refreshing its OVERDUE status as of now
// before returning it (and persisting the refresh if it changed).
func (s *InvoiceService) GetInvoice(ctx context.Context, id string) (*domain.PlatformInvoice, error) {
	inv, err := s.repo.GetInvoice(ctx, id)
	if err != nil {
		return nil, err
	}
	if changed, err := s.refreshInvoice(ctx, inv); err != nil {
		return nil, err
	} else if changed {
		return s.repo.GetInvoice(ctx, id)
	}
	return inv, nil
}

func (s *InvoiceService) ListInvoices(ctx context.Context, tenantID string, status string) ([]*domain.PlatformInvoice, error) {
	invoices, err := s.repo.ListInvoices(ctx, tenantID, status)
	if err != nil {
		return nil, err
	}
	for _, inv := range invoices {
		if _, err := s.refreshInvoice(ctx, inv); err != nil {
			return nil, err
		}
	}
	return invoices, nil
}

func (s *InvoiceService) refreshInvoice(ctx context.Context, inv *domain.PlatformInvoice) (bool, error) {
	if inv.Status == domain.InvoiceStatusCancelled || inv.Status == domain.InvoiceStatusPaid {
		return false, nil
	}
	if !inv.RefreshOverdueStatus(time.Now()) {
		return false, nil
	}
	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateInvoice(ctx, inv); err != nil {
			return fmt.Errorf("failed to persist platform invoice status refresh: %w", err)
		}
		return publishBillingEvent(ctx, s.outbox, tx, domain.EventInvoiceUpdated, inv.TenantID, domain.InvoiceChangedPayload{
			InvoiceID: inv.ID, TenantID: inv.TenantID, Status: string(inv.Status), TotalAmount: inv.TotalAmount, AmountDue: inv.AmountDue,
		})
	})
	if err != nil {
		return false, err
	}
	return true, nil
}

// RefreshOverdueInvoices batch-recalculates overdue status across every invoice that could
// plausibly be overdue, for on-demand administrative recalculation or a future scheduled job (see
// the equivalent finance-service RefreshOverdueInvoices for the same rationale). Returns how many
// invoices actually changed.
func (s *InvoiceService) RefreshOverdueInvoices(ctx context.Context) (int, error) {
	candidates, err := s.repo.ListOverdueCandidates(ctx, time.Now())
	if err != nil {
		return 0, fmt.Errorf("failed to list overdue platform invoice candidates: %w", err)
	}
	var refreshed int
	for _, inv := range candidates {
		changed, err := s.refreshInvoice(ctx, inv)
		if err != nil {
			return refreshed, err
		}
		if changed {
			refreshed++
		}
	}
	return refreshed, nil
}

// CancelInvoice voids a platform invoice that has not yet received any payments.
func (s *InvoiceService) CancelInvoice(ctx context.Context, id string, dto CancelInvoiceDTO) (*domain.PlatformInvoice, error) {
	inv, err := s.repo.GetInvoice(ctx, id)
	if err != nil {
		return nil, err
	}
	if inv.Status == domain.InvoiceStatusCancelled {
		return nil, domain.ErrInvoiceAlreadyCancelled
	}
	if inv.AmountPaid > 0 {
		return nil, domain.ErrInvalidInvoiceCancel
	}

	now := time.Now()
	inv.Status = domain.InvoiceStatusCancelled
	inv.CancelledReason = dto.Reason
	inv.CancelledAt = &now
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateInvoice(ctx, inv); err != nil {
			return fmt.Errorf("failed to cancel platform invoice: %w", err)
		}
		return publishBillingEvent(ctx, s.outbox, tx, domain.EventInvoiceUpdated, inv.TenantID, domain.InvoiceChangedPayload{
			InvoiceID: inv.ID, TenantID: inv.TenantID, Status: string(inv.Status), TotalAmount: inv.TotalAmount, AmountDue: inv.AmountDue,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetInvoice(ctx, id)
}
