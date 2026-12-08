package infrastructure_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/finance/domain"
)

// newPayment builds a confirmed cash payment of amount against invoiceID.
func newPayment(id string, schoolID string, invoiceID string, amount float64, paidAt time.Time) *domain.Payment {
	now := time.Now()
	return &domain.Payment{
		ID: id, SchoolID: schoolID, InvoiceID: invoiceID, StudentID: "std-1", Amount: amount,
		Mode: domain.PaymentModeCash, Status: domain.PaymentStatusConfirmed, PaidAt: paidAt, CreatedAt: now, UpdatedAt: now,
	}
}

func TestPaymentRepository_CreateAndGet(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	mustCreateInvoice(t, repo, newInvoice("inv-1", schoolA, "std-1", "Term 1"))

	paidAt := time.Date(2026, 9, 10, 9, 30, 0, 0, time.UTC)
	offline := newPayment("pay-cash", schoolA, "inv-1", 250.75, paidAt)
	offline.TransactionRef, offline.ReceivedByUserID, offline.Notes = "RCPT-0042", "user-bursar", "paid at the front desk"
	online := newPayment("pay-aba", schoolA, "inv-1", 100, paidAt)
	online.Mode, online.Status, online.GatewayReference = domain.PaymentModeABAPayway, domain.PaymentStatusRecorded, "aba-txn-9"
	for _, p := range []*domain.Payment{offline, online} {
		if err := repo.CreatePayment(ctx, p); err != nil {
			t.Fatalf("CreatePayment(%s) error: %v", p.ID, err)
		}
	}

	tests := []struct {
		name     string
		schoolID string
		id       string
		want     *domain.Payment
		wantErr  error
	}{
		{name: "an offline payment reads back with its receipt details", schoolID: schoolA, id: "pay-cash", want: offline},
		{name: "an online payment reads back with its gateway reference", schoolID: schoolA, id: "pay-aba", want: online},
		{name: "another school cannot read it", schoolID: schoolB, id: "pay-cash", wantErr: domain.ErrPaymentNotFound},
		{name: "an unknown id is not found", schoolID: schoolA, id: "pay-missing", wantErr: domain.ErrPaymentNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := repo.GetPayment(ctx, tt.schoolID, tt.id)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("GetPayment() error = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("GetPayment() error: %v", err)
			}
			w := tt.want
			if got.ID != w.ID || got.SchoolID != w.SchoolID || got.InvoiceID != w.InvoiceID || got.StudentID != w.StudentID ||
				got.Amount != w.Amount || got.Mode != w.Mode || got.Status != w.Status || got.TransactionRef != w.TransactionRef ||
				got.GatewayReference != w.GatewayReference || got.ReceivedByUserID != w.ReceivedByUserID || got.Notes != w.Notes ||
				!got.PaidAt.Equal(w.PaidAt) {
				t.Errorf("GetPayment() = %+v\nwant %+v", got, w)
			}
		})
	}
}

func TestPaymentRepository_CreatePayment_NeedsAnExistingInvoice(t *testing.T) {
	repo := newTestRepo(t)
	if err := repo.CreatePayment(context.Background(), newPayment("pay-orphan", schoolA, "inv-missing", 10, time.Now())); err == nil {
		t.Fatal("CreatePayment() stored a payment for an invoice that does not exist")
	}
}

func TestPaymentRepository_ListPayments(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	mustCreateInvoice(t, repo, newInvoice("inv-1", schoolA, "std-1", "Term 1"))
	mustCreateInvoice(t, repo, newInvoice("inv-2", schoolA, "std-2", "Term 1"))
	mustCreateInvoice(t, repo, newInvoice("inv-b", schoolB, "std-1", "Term 1"))

	first := newPayment("pay-first", schoolA, "inv-1", 100, time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC))
	lastDay := newPayment("pay-last-day", schoolA, "inv-1", 200, time.Date(2026, 9, 30, 23, 59, 0, 0, time.UTC))
	nextMonth := newPayment("pay-october", schoolA, "inv-1", 300, time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC))
	sibling := newPayment("pay-sibling", schoolA, "inv-2", 50, time.Date(2026, 9, 15, 12, 0, 0, 0, time.UTC))
	sibling.StudentID = "std-2"
	otherSchool := newPayment("pay-b", schoolB, "inv-b", 999, time.Date(2026, 9, 15, 12, 0, 0, 0, time.UTC))
	for _, p := range []*domain.Payment{first, lastDay, nextMonth, sibling, otherSchool} {
		if err := repo.CreatePayment(ctx, p); err != nil {
			t.Fatalf("CreatePayment(%s) error: %v", p.ID, err)
		}
	}

	t.Run("by invoice, newest first", func(t *testing.T) {
		tests := []struct {
			name      string
			schoolID  string
			invoiceID string
			want      []string
		}{
			{name: "the school's own invoice", schoolID: schoolA, invoiceID: "inv-1", want: []string{"pay-october", "pay-last-day", "pay-first"}},
			{name: "another school's invoice id returns nothing", schoolID: schoolA, invoiceID: "inv-b", want: nil},
			{name: "another school cannot list this school's invoice", schoolID: schoolB, invoiceID: "inv-1", want: nil},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				list, err := repo.ListPaymentsByInvoice(ctx, tt.schoolID, tt.invoiceID)
				if err != nil {
					t.Fatalf("ListPaymentsByInvoice() error: %v", err)
				}
				if got := paymentIDs(list); !slices.Equal(got, tt.want) {
					t.Errorf("ListPaymentsByInvoice() = %v, want %v", got, tt.want)
				}
			})
		}
	})

	t.Run("by student and date range", func(t *testing.T) {
		tests := []struct {
			name     string
			schoolID string
			student  string
			start    string
			end      string
			want     []string
		}{
			{name: "every payment of the school", schoolID: schoolA, want: []string{"pay-october", "pay-last-day", "pay-sibling", "pay-first"}},
			{name: "one student", schoolID: schoolA, student: "std-2", want: []string{"pay-sibling"}},
			{name: "a month includes its whole last day", schoolID: schoolA, start: "2026-09-01", end: "2026-09-30", want: []string{"pay-last-day", "pay-sibling", "pay-first"}},
			{name: "from a start date only", schoolID: schoolA, start: "2026-09-30", want: []string{"pay-october", "pay-last-day"}},
			{name: "up to an end date only", schoolID: schoolA, end: "2026-09-01", want: []string{"pay-first"}},
			{name: "the other school sees only its own", schoolID: schoolB, want: []string{"pay-b"}},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				list, err := repo.ListPayments(ctx, tt.schoolID, tt.student, tt.start, tt.end)
				if err != nil {
					t.Fatalf("ListPayments() error: %v", err)
				}
				if got := paymentIDs(list); !slices.Equal(got, tt.want) {
					t.Errorf("ListPayments() = %v, want %v", got, tt.want)
				}
			})
		}
	})
}

func TestPaymentRepository_UpdatePaymentStatus(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	mustCreateInvoice(t, repo, newInvoice("inv-1", schoolA, "std-1", "Term 1"))
	recorded := newPayment("pay-1", schoolA, "inv-1", 100, time.Now())
	recorded.Mode, recorded.Status = domain.PaymentModeStripe, domain.PaymentStatusRecorded
	if err := repo.CreatePayment(ctx, recorded); err != nil {
		t.Fatalf("CreatePayment() error: %v", err)
	}

	steps := []struct {
		name       string
		schoolID   string
		id         string
		status     domain.PaymentStatus
		wantErr    error
		wantStatus domain.PaymentStatus
	}{
		{name: "another school cannot confirm it", schoolID: schoolB, id: "pay-1", status: domain.PaymentStatusConfirmed, wantErr: domain.ErrPaymentNotFound, wantStatus: domain.PaymentStatusRecorded},
		{name: "an unknown id is not found", schoolID: schoolA, id: "pay-missing", status: domain.PaymentStatusConfirmed, wantErr: domain.ErrPaymentNotFound, wantStatus: domain.PaymentStatusRecorded},
		{name: "the owning school confirms it", schoolID: schoolA, id: "pay-1", status: domain.PaymentStatusConfirmed, wantStatus: domain.PaymentStatusConfirmed},
	}
	for _, st := range steps {
		t.Run(st.name, func(t *testing.T) {
			if err := repo.UpdatePaymentStatus(ctx, st.schoolID, st.id, st.status); !errors.Is(err, st.wantErr) {
				t.Fatalf("UpdatePaymentStatus() error = %v, want %v", err, st.wantErr)
			}
			got, err := repo.GetPayment(ctx, schoolA, "pay-1")
			if err != nil {
				t.Fatalf("GetPayment() error: %v", err)
			}
			if got.Status != st.wantStatus || got.Amount != 100 {
				t.Errorf("payment status=%s amount=%v, want %s and an unchanged 100", got.Status, got.Amount, st.wantStatus)
			}
		})
	}
}

func TestReminderLogRepository_CreateAndList(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	mustCreateInvoice(t, repo, newInvoice("inv-1", schoolA, "std-1", "Term 1"))
	mustCreateInvoice(t, repo, newInvoice("inv-b", schoolB, "std-1", "Term 1"))

	base := time.Now().Add(-time.Hour)
	logs := []*domain.FeeReminderLog{
		{ID: "rem-sms", SchoolID: schoolA, InvoiceID: "inv-1", Channel: domain.ReminderChannelSMS, SentToContact: "+1-555-0192", TriggeredByUserID: "user-bursar", CreatedAt: base},
		{ID: "rem-email", SchoolID: schoolA, InvoiceID: "inv-1", Channel: domain.ReminderChannelEmail, SentToContact: "parent@example.com", CreatedAt: base.Add(time.Minute)},
		{ID: "rem-b", SchoolID: schoolB, InvoiceID: "inv-b", Channel: domain.ReminderChannelSMS, SentToContact: "+1-555-0000", CreatedAt: base},
	}
	for _, l := range logs {
		if err := repo.CreateReminderLog(ctx, l); err != nil {
			t.Fatalf("CreateReminderLog(%s) error: %v", l.ID, err)
		}
	}

	tests := []struct {
		name      string
		schoolID  string
		invoiceID string
		want      []string
	}{
		{name: "an invoice's reminders newest first", schoolID: schoolA, invoiceID: "inv-1", want: []string{"rem-email", "rem-sms"}},
		{name: "another school cannot list them", schoolID: schoolB, invoiceID: "inv-1", want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list, err := repo.ListReminderLogs(ctx, tt.schoolID, tt.invoiceID)
			if err != nil {
				t.Fatalf("ListReminderLogs() error: %v", err)
			}
			var got []string
			for _, l := range list {
				got = append(got, l.ID)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("ListReminderLogs() = %v, want %v", got, tt.want)
			}
		})
	}

	t.Run("a reminder reads back with its channel and recipient", func(t *testing.T) {
		list, _ := repo.ListReminderLogs(ctx, schoolA, "inv-1")
		sms := list[len(list)-1]
		if sms.Channel != domain.ReminderChannelSMS || sms.SentToContact != "+1-555-0192" || sms.TriggeredByUserID != "user-bursar" || sms.SchoolID != schoolA {
			t.Errorf("reminder = %+v", sms)
		}
		if email := list[0]; email.TriggeredByUserID != "" {
			t.Errorf("an untriggered reminder reads back with user %q", email.TriggeredByUserID)
		}
	})
}

func paymentIDs(list []*domain.Payment) []string {
	var ids []string
	for _, p := range list {
		ids = append(ids, p.ID)
	}
	return ids
}
