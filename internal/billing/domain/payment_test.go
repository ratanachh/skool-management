package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/billing/domain"
)

func TestPayment_Validate(t *testing.T) {
	t.Parallel()

	paidAt := time.Date(2026, 9, 5, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name       string
		payment    domain.Payment
		wantErr    error
		wantStatus domain.PaymentStatus
	}{
		{name: "a bank transfer is confirmed straight away", payment: domain.Payment{InvoiceID: "inv", TenantID: "t", Amount: 100, Mode: domain.PaymentModeBankTransfer}, wantStatus: domain.PaymentStatusConfirmed},
		{name: "a Stripe payment starts as recorded", payment: domain.Payment{InvoiceID: "inv", TenantID: "t", Amount: 100, Mode: domain.PaymentModeStripeBilling}, wantStatus: domain.PaymentStatusRecorded},
		{name: "an ABA Payway payment starts as recorded", payment: domain.Payment{InvoiceID: "inv", TenantID: "t", Amount: 0.01, Mode: domain.PaymentModeABAPayway}, wantStatus: domain.PaymentStatusRecorded},
		{name: "an explicit valid status is kept", payment: domain.Payment{InvoiceID: "inv", TenantID: "t", Amount: 5, Mode: domain.PaymentModeBankTransfer, Status: domain.PaymentStatusRefunded}, wantStatus: domain.PaymentStatusRefunded},
		{name: "a zero amount is rejected", payment: domain.Payment{InvoiceID: "inv", TenantID: "t", Amount: 0, Mode: domain.PaymentModeBankTransfer}, wantErr: domain.ErrInvalidPayment},
		{name: "a negative amount is rejected", payment: domain.Payment{InvoiceID: "inv", TenantID: "t", Amount: -50, Mode: domain.PaymentModeBankTransfer}, wantErr: domain.ErrInvalidPayment},
		{name: "a blank invoice is rejected", payment: domain.Payment{InvoiceID: " ", TenantID: "t", Amount: 10, Mode: domain.PaymentModeBankTransfer}, wantErr: domain.ErrInvalidPayment},
		{name: "a blank tenant is rejected", payment: domain.Payment{InvoiceID: "inv", TenantID: "", Amount: 10, Mode: domain.PaymentModeBankTransfer}, wantErr: domain.ErrInvalidPayment},
		{name: "an unknown mode is rejected", payment: domain.Payment{InvoiceID: "inv", TenantID: "t", Amount: 10, Mode: "CASH"}, wantErr: domain.ErrInvalidPaymentMode},
		{name: "an unknown status is rejected", payment: domain.Payment{InvoiceID: "inv", TenantID: "t", Amount: 10, Mode: domain.PaymentModeBankTransfer, Status: "PENDING"}, wantErr: domain.ErrInvalidPaymentStatus},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := tt.payment
			err := p.Validate()
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Validate() = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				return
			}
			if p.Status != tt.wantStatus {
				t.Errorf("Status = %v, want %v", p.Status, tt.wantStatus)
			}
			if p.PaidAt.IsZero() {
				t.Error("PaidAt was left zero, want it defaulted to now")
			}
		})
	}

	t.Run("a given paid-at time is kept", func(t *testing.T) {
		t.Parallel()
		p := domain.Payment{InvoiceID: "inv", TenantID: "t", Amount: 10, Mode: domain.PaymentModeBankTransfer, PaidAt: paidAt}
		if err := p.Validate(); err != nil {
			t.Fatalf("Validate() = %v", err)
		}
		if !p.PaidAt.Equal(paidAt) {
			t.Errorf("PaidAt = %v, want %v", p.PaidAt, paidAt)
		}
	})
}

func TestPaymentMode_Classification(t *testing.T) {
	t.Parallel()

	tests := []struct {
		mode        domain.PaymentMode
		wantValid   bool
		wantOffline bool
	}{
		{domain.PaymentModeBankTransfer, true, true},
		{domain.PaymentModeStripeBilling, true, false},
		{domain.PaymentModeABAPayway, true, false},
		{"", false, false},
		{"bank_transfer", false, false},
	}
	for _, tt := range tests {
		if got := domain.IsValidPaymentMode(tt.mode); got != tt.wantValid {
			t.Errorf("IsValidPaymentMode(%q) = %v, want %v", tt.mode, got, tt.wantValid)
		}
		if got := domain.IsOfflineMode(tt.mode); got != tt.wantOffline {
			t.Errorf("IsOfflineMode(%q) = %v, want %v", tt.mode, got, tt.wantOffline)
		}
	}
}

func TestPaymentStatus_IsValid(t *testing.T) {
	t.Parallel()

	for _, s := range []domain.PaymentStatus{domain.PaymentStatusRecorded, domain.PaymentStatusConfirmed, domain.PaymentStatusFailed, domain.PaymentStatusRefunded} {
		if !domain.IsValidPaymentStatus(s) {
			t.Errorf("IsValidPaymentStatus(%q) = false, want true", s)
		}
	}
	for _, s := range []domain.PaymentStatus{"", "PAID", "confirmed"} {
		if domain.IsValidPaymentStatus(s) {
			t.Errorf("IsValidPaymentStatus(%q) = true, want false", s)
		}
	}
}
