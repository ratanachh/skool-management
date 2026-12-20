package domain

import (
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrPaymentNotFound      = apperr.New("payment not found")
	ErrInvalidPayment       = apperr.New("invoice_id, tenant_id, and a positive amount are required")
	ErrInvalidPaymentMode   = apperr.New("invalid payment mode")
	ErrPaymentExceedsDue    = apperr.New("payment amount exceeds the invoice's outstanding amount due")
	ErrInvoiceNotPayable    = apperr.New("a cancelled or fully paid invoice cannot accept payments")
	ErrInvalidPaymentStatus = apperr.New("invalid payment status transition")
)

// PaymentMode identifies how a platform subscription payment was collected.
type PaymentMode string

const (
	PaymentModeBankTransfer  PaymentMode = "BANK_TRANSFER"
	PaymentModeStripeBilling PaymentMode = "STRIPE_BILLING"
	PaymentModeABAPayway     PaymentMode = "ABA_PAYWAY"
)

func IsValidPaymentMode(m PaymentMode) bool {
	switch m {
	case PaymentModeBankTransfer, PaymentModeStripeBilling, PaymentModeABAPayway:
		return true
	default:
		return false
	}
}

// IsOfflineMode reports whether a mode is manually reconciled (bank transfer) as opposed to
// processed through an online recurring-billing gateway.
func IsOfflineMode(m PaymentMode) bool {
	return m == PaymentModeBankTransfer
}

// PaymentStatus tracks a payment's confirmation lifecycle, mirroring the same offline-confirms-
// immediately / online-starts-recorded pattern used across this codebase's other payment flows.
type PaymentStatus string

const (
	PaymentStatusRecorded  PaymentStatus = "RECORDED"
	PaymentStatusConfirmed PaymentStatus = "CONFIRMED"
	PaymentStatusFailed    PaymentStatus = "FAILED"
	PaymentStatusRefunded  PaymentStatus = "REFUNDED"
)

func IsValidPaymentStatus(s PaymentStatus) bool {
	switch s {
	case PaymentStatusRecorded, PaymentStatusConfirmed, PaymentStatusFailed, PaymentStatusRefunded:
		return true
	default:
		return false
	}
}

// Payment represents one collection event against a platform invoice.
//
// NOTE ON SCOPE: as with the 5.1 school-fees Payment model, this service models, persists, and
// exposes the payment lifecycle for recurring-billing gateways (initiate -> webhook confirms) but
// does not call out to any external gateway SDK/API — no Stripe/ABA Payway credentials are
// configured anywhere in this codebase.
type Payment struct {
	ID        string `json:"id"`
	InvoiceID string `json:"invoice_id"`
	TenantID  string `json:"tenant_id"`

	Amount           float64     `json:"amount"`
	Mode             PaymentMode `json:"mode"`
	TransactionRef   string      `json:"transaction_ref,omitempty"`
	GatewayReference string      `json:"gateway_reference,omitempty"`

	Status PaymentStatus `json:"status"`

	RecordedByUserID string `json:"recorded_by_user_id,omitempty"`
	Notes            string `json:"notes,omitempty"`

	PaidAt    time.Time `json:"paid_at"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (p *Payment) Validate() error {
	if strings.TrimSpace(p.InvoiceID) == "" || strings.TrimSpace(p.TenantID) == "" {
		return ErrInvalidPayment
	}
	if p.Amount <= 0 {
		return ErrInvalidPayment
	}
	if !IsValidPaymentMode(p.Mode) {
		return ErrInvalidPaymentMode
	}
	if p.Status == "" {
		if IsOfflineMode(p.Mode) {
			p.Status = PaymentStatusConfirmed
		} else {
			p.Status = PaymentStatusRecorded
		}
	}
	if !IsValidPaymentStatus(p.Status) {
		return ErrInvalidPaymentStatus
	}
	if p.PaidAt.IsZero() {
		p.PaidAt = time.Now()
	}
	return nil
}
