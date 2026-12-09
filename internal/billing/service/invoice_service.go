package service

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/billing/domain"
)

// CancelInvoiceDTO carries the reason a platform invoice is being voided.
type CancelInvoiceDTO struct {
	Reason string `json:"reason"`
}

// InvoiceService serves the read side of platform invoices (auto-refreshing overdue status) and
// cancellation. Generation lives on SubscriptionService, which owns the billing-cycle lifecycle
// that invoices are a product of.
type InvoiceService struct {
	repo   domain.BillingRepository
	txs    TxRunner
	outbox OutboxAppender
}

func NewInvoiceService(repo domain.BillingRepository, txs TxRunner, outboxStore OutboxAppender) *InvoiceService {
	return &InvoiceService{repo: repo, txs: txs, outbox: outboxStore}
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

// refreshInvoice refreshes inv's OVERDUE status as of now and persists it if it changed. It first
// works out on a copy whether anything would change, so an unchanged invoice costs no lock; only
// then does it re-read the invoice under a row lock and refresh and write that locked row. Writing
// back inv itself, read before the lock, would undo a payment committed in between. On a change,
// *inv is replaced by the row as written.
func (s *InvoiceService) refreshInvoice(ctx context.Context, inv *domain.PlatformInvoice) (bool, error) {
	probe := *inv
	if !probe.RefreshOverdueStatus(time.Now()) {
		return false, nil
	}
	var refreshed *domain.PlatformInvoice
	var changed bool
	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
		locked, err := txRepo.GetInvoiceForUpdate(ctx, inv.TenantID, inv.ID)
		if err != nil {
			return err
		}
		if !locked.RefreshOverdueStatus(time.Now()) {
			refreshed = locked
			return nil
		}
		if err := txRepo.UpdateInvoice(ctx, locked); err != nil {
			return fmt.Errorf("failed to persist platform invoice status refresh: %w", err)
		}
		refreshed, changed = locked, true
		return publishBillingEvent(ctx, s.outbox, tx, domain.EventInvoiceUpdated, locked.TenantID, domain.InvoiceChangedPayload{
			InvoiceID: locked.ID, TenantID: locked.TenantID, Status: string(locked.Status), TotalAmount: locked.TotalAmount, AmountDue: locked.AmountDue,
		})
	})
	if err != nil {
		return false, err
	}
	*inv = *refreshed
	return changed, nil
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

// CancelInvoice voids a platform invoice that has not yet received any payments. The check and
// the write run on the invoice row locked inside the transaction, so a payment committed between
// reading and cancelling is seen (and refuses the cancel) rather than erased.
func (s *InvoiceService) CancelInvoice(ctx context.Context, id string, dto CancelInvoiceDTO) (*domain.PlatformInvoice, error) {
	inv, err := s.repo.GetInvoice(ctx, id)
	if err != nil {
		return nil, err
	}
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error {
		locked, err := txRepo.GetInvoiceForUpdate(ctx, inv.TenantID, id)
		if err != nil {
			return err
		}
		if locked.Status == domain.InvoiceStatusCancelled {
			return domain.ErrInvoiceAlreadyCancelled
		}
		if domain.ToCents(locked.AmountPaid) > 0 {
			return domain.ErrInvalidInvoiceCancel
		}
		now := time.Now()
		locked.Status = domain.InvoiceStatusCancelled
		locked.CancelledReason = dto.Reason
		locked.CancelledAt = &now
		if err := txRepo.UpdateInvoice(ctx, locked); err != nil {
			return fmt.Errorf("failed to cancel platform invoice: %w", err)
		}
		return publishBillingEvent(ctx, s.outbox, tx, domain.EventInvoiceUpdated, locked.TenantID, domain.InvoiceChangedPayload{
			InvoiceID: locked.ID, TenantID: locked.TenantID, Status: string(locked.Status), TotalAmount: locked.TotalAmount, AmountDue: locked.AmountDue,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetInvoice(ctx, id)
}
