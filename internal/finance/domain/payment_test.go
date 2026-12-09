package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/finance/domain"
)

func TestPayment_Validate(t *testing.T) {
	t.Parallel()

	paidAt := time.Date(2026, 9, 3, 10, 0, 0, 0, time.UTC)
	valid := func() domain.Payment {
		return domain.Payment{SchoolID: "s1", InvoiceID: "inv-1", StudentID: "std-1", Amount: 50, Mode: domain.PaymentModeCash, PaidAt: paidAt}
	}
	tests := []struct {
		name       string
		mutate     func(p *domain.Payment)
		wantErr    error
		wantStatus domain.PaymentStatus
	}{
		{name: "cash payment is confirmed immediately", mutate: func(p *domain.Payment) {}, wantStatus: domain.PaymentStatusConfirmed},
		{name: "bank transfer is confirmed immediately", mutate: func(p *domain.Payment) { p.Mode = domain.PaymentModeBankTransfer }, wantStatus: domain.PaymentStatusConfirmed},
		{name: "online gateway payment starts recorded", mutate: func(p *domain.Payment) { p.Mode = domain.PaymentModeABAPayway }, wantStatus: domain.PaymentStatusRecorded},
		{name: "explicit status is kept", mutate: func(p *domain.Payment) { p.Mode = domain.PaymentModeStripe; p.Status = domain.PaymentStatusFailed }, wantStatus: domain.PaymentStatusFailed},
		{name: "one cent is a valid amount", mutate: func(p *domain.Payment) { p.Amount = 0.01 }, wantStatus: domain.PaymentStatusConfirmed},
		{name: "zero amount", mutate: func(p *domain.Payment) { p.Amount = 0 }, wantErr: domain.ErrInvalidPayment},
		{name: "negative amount", mutate: func(p *domain.Payment) { p.Amount = -10 }, wantErr: domain.ErrInvalidPayment},
		{name: "amount rounding to 0 cents", mutate: func(p *domain.Payment) { p.Amount = 0.004 }, wantErr: domain.ErrInvalidPayment},
		{name: "amount above the storable maximum", mutate: func(p *domain.Payment) { p.Amount = 10000000000.00 }, wantErr: domain.ErrInvalidPayment},
		{name: "missing school_id", mutate: func(p *domain.Payment) { p.SchoolID = "" }, wantErr: domain.ErrInvalidPayment},
		{name: "blank invoice_id", mutate: func(p *domain.Payment) { p.InvoiceID = " " }, wantErr: domain.ErrInvalidPayment},
		{name: "missing student_id", mutate: func(p *domain.Payment) { p.StudentID = "" }, wantErr: domain.ErrInvalidPayment},
		{name: "unknown mode", mutate: func(p *domain.Payment) { p.Mode = "CRYPTO" }, wantErr: domain.ErrInvalidPaymentMode},
		{name: "unknown status", mutate: func(p *domain.Payment) { p.Status = "PENDING" }, wantErr: domain.ErrInvalidPaymentStatus},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := valid()
			tt.mutate(&p)
			err := p.Validate()
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("Validate() error = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Validate() unexpected error: %v", err)
			}
			if p.Status != tt.wantStatus {
				t.Errorf("Status = %q, want %q", p.Status, tt.wantStatus)
			}
			if !p.PaidAt.Equal(paidAt) {
				t.Errorf("PaidAt = %v, want the given %v to be kept", p.PaidAt, paidAt)
			}
		})
	}
}

func TestPayment_Validate_DefaultsPaidAtToNow(t *testing.T) {
	t.Parallel()
	p := domain.Payment{SchoolID: "s1", InvoiceID: "inv-1", StudentID: "std-1", Amount: 1, Mode: domain.PaymentModeCash}
	before := time.Now()
	if err := p.Validate(); err != nil {
		t.Fatalf("Validate() unexpected error: %v", err)
	}
	if p.PaidAt.Before(before) || p.PaidAt.After(time.Now()) {
		t.Errorf("PaidAt = %v, want the time Validate ran", p.PaidAt)
	}
}

func TestPaymentEnumValidators(t *testing.T) {
	t.Parallel()

	tests := []struct {
		mode        domain.PaymentMode
		wantValid   bool
		wantOffline bool
	}{
		{domain.PaymentModeCash, true, true},
		{domain.PaymentModeBankTransfer, true, true},
		{domain.PaymentModeABAPayway, true, false},
		{domain.PaymentModeStripe, true, false},
		{domain.PaymentModePayPal, true, false},
		{domain.PaymentModeBankQR, true, false},
		{"", false, false},
		{"cash", false, false},
	}
	for _, tt := range tests {
		if got := domain.IsValidPaymentMode(tt.mode); got != tt.wantValid {
			t.Errorf("IsValidPaymentMode(%q) = %v, want %v", tt.mode, got, tt.wantValid)
		}
		if got := domain.IsOfflineMode(tt.mode); got != tt.wantOffline {
			t.Errorf("IsOfflineMode(%q) = %v, want %v", tt.mode, got, tt.wantOffline)
		}
	}
	for _, s := range []domain.PaymentStatus{domain.PaymentStatusRecorded, domain.PaymentStatusConfirmed, domain.PaymentStatusFailed, domain.PaymentStatusRefunded} {
		if !domain.IsValidPaymentStatus(s) {
			t.Errorf("IsValidPaymentStatus(%q) = false, want true", s)
		}
	}
	if domain.IsValidPaymentStatus("PENDING") {
		t.Error("IsValidPaymentStatus accepted PENDING")
	}
	for _, c := range []domain.ReminderChannel{domain.ReminderChannelSMS, domain.ReminderChannelEmail} {
		if !domain.IsValidReminderChannel(c) {
			t.Errorf("IsValidReminderChannel(%q) = false, want true", c)
		}
	}
	if domain.IsValidReminderChannel("WHATSAPP") {
		t.Error("IsValidReminderChannel accepted WHATSAPP")
	}
}
