package domain

import (
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrPaymentNotFound      = apperr.New("payment not found")
	ErrInvalidPayment       = apperr.New("invoice_id, student_id, and a positive amount are required")
	ErrInvalidPaymentMode   = apperr.New("invalid payment mode")
	ErrPaymentExceedsDue    = apperr.New("payment amount exceeds the invoice's outstanding amount due")
	ErrInvoiceNotPayable    = apperr.New("a cancelled invoice cannot accept payments")
	ErrInvalidPaymentStatus = apperr.New("invalid payment status transition")
	ErrReminderLogNotFound  = apperr.New("fee reminder log entry not found")
)

// PaymentMode identifies how a payment was collected
type PaymentMode string

const (
	PaymentModeCash         PaymentMode = "CASH"
	PaymentModeBankTransfer PaymentMode = "BANK_TRANSFER"
	PaymentModeABAPayway    PaymentMode = "ABA_PAYWAY"
	PaymentModeStripe       PaymentMode = "STRIPE"
	PaymentModePayPal       PaymentMode = "PAYPAL"
	PaymentModeBankQR       PaymentMode = "BANK_QR"
)

func IsValidPaymentMode(m PaymentMode) bool {
	switch m {
	case PaymentModeCash, PaymentModeBankTransfer, PaymentModeABAPayway, PaymentModeStripe, PaymentModePayPal, PaymentModeBankQR:
		return true
	default:
		return false
	}
}

// IsOfflineMode reports whether a mode is collected in-person/manually reconciled (cash, bank
// transfer receipt) as opposed to processed through an online payment gateway.
func IsOfflineMode(m PaymentMode) bool {
	return m == PaymentModeCash || m == PaymentModeBankTransfer
}

// PaymentStatus tracks a payment's confirmation lifecycle. Offline payments are recorded as
// CONFIRMED immediately (the staff member physically received the money); online gateway payments
// start RECORDED until a gateway callback confirms or fails them.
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

// Payment represents one collection event against an invoice, whether an offline cash/bank-transfer
// receipt or an online gateway transaction (ABA Payway, Stripe, PayPal, bank QR).
//
// NOTE ON SCOPE: this service models, persists, and exposes the payment record lifecycle for online
// gateways (initiate -> gateway redirect happens client-side -> ConfirmOnlinePayment callback), but
// does not itself call out to any external gateway SDK/API — no gateway credentials are configured
// anywhere in this codebase. A gateway integration adapter can be plugged in behind
// InitiateOnlinePayment/ConfirmOnlinePayment without changing this domain model.
type Payment struct {
	ID       string `json:"id"`
	SchoolID string `json:"school_id"`

	InvoiceID string `json:"invoice_id"`
	StudentID string `json:"student_id"`

	Amount           float64     `json:"amount"`
	Mode             PaymentMode `json:"mode"`
	TransactionRef   string      `json:"transaction_ref,omitempty"`   // offline: receipt/cheque/bank ref
	GatewayReference string      `json:"gateway_reference,omitempty"` // online: gateway transaction ID

	Status PaymentStatus `json:"status"`

	ReceivedByUserID string `json:"received_by_user_id,omitempty"` // staff who logged an offline payment
	Notes            string `json:"notes,omitempty"`

	PaidAt    time.Time `json:"paid_at"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (p *Payment) Validate() error {
	if strings.TrimSpace(p.SchoolID) == "" || strings.TrimSpace(p.InvoiceID) == "" || strings.TrimSpace(p.StudentID) == "" {
		return ErrInvalidPayment
	}
	if !IsStorableAmount(p.Amount) {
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

// ReminderChannel identifies how a fee reminder was (nominally) delivered.
//
// NOTE ON SCOPE: this codebase has no SMTP/SMS provider wired anywhere (see notification-service),
// so triggering a reminder here records an auditable log entry of the intent/recipient rather than
// dispatching a real message — consistent with the rest of the platform's scope boundary.
type ReminderChannel string

const (
	ReminderChannelSMS   ReminderChannel = "SMS"
	ReminderChannelEmail ReminderChannel = "EMAIL"
)

func IsValidReminderChannel(c ReminderChannel) bool {
	switch c {
	case ReminderChannelSMS, ReminderChannelEmail:
		return true
	default:
		return false
	}
}

// FeeReminderLog records that a defaulter reminder was triggered for an invoice.
type FeeReminderLog struct {
	ID                string          `json:"id"`
	SchoolID          string          `json:"school_id"`
	InvoiceID         string          `json:"invoice_id"`
	Channel           ReminderChannel `json:"channel"`
	SentToContact     string          `json:"sent_to_contact"`
	TriggeredByUserID string          `json:"triggered_by_user_id,omitempty"`
	CreatedAt         time.Time       `json:"created_at"`
}
