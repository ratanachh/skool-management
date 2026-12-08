package infrastructure_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/ratanachh/skool-management/internal/billing/domain"
)

func TestPostgresBillingRepository_Payments(t *testing.T) {
	repo := newTestRepository(t)
	ctx := context.Background()
	plan := createPlan(t, repo, "Starter", 300)
	subA := createSubscription(t, repo, tenantA, plan.ID, domain.SubscriptionStatusActive, day(20))
	subB := createSubscription(t, repo, tenantB, plan.ID, domain.SubscriptionStatusActive, day(20))
	invA := createInvoice(t, repo, subA, "September 2026", day(10), 0, domain.PlatformInvoiceLineItem{Description: "x", Amount: 300})
	invB := createInvoice(t, repo, subB, "September 2026", day(10), 0, domain.PlatformInvoiceLineItem{Description: "x", Amount: 300})

	newPayment := func(inv *domain.PlatformInvoice, amount float64, mode domain.PaymentMode, status domain.PaymentStatus, paidAt time.Time) *domain.Payment {
		now := time.Now().UTC().Truncate(time.Microsecond)
		return &domain.Payment{ID: uuid.New().String(), InvoiceID: inv.ID, TenantID: inv.TenantID, Amount: amount, Mode: mode, Status: status, PaidAt: paidAt, CreatedAt: now, UpdatedAt: now}
	}

	full := newPayment(invA, 120.45, domain.PaymentModeBankTransfer, domain.PaymentStatusConfirmed, day(-1))
	full.TransactionRef, full.RecordedByUserID, full.Notes = "WIRE-9", "kc-superadmin", "first instalment"
	bare := newPayment(invA, 50, domain.PaymentModeStripeBilling, domain.PaymentStatusRecorded, day(0))
	other := newPayment(invB, 70, domain.PaymentModeABAPayway, domain.PaymentStatusRecorded, day(0))
	for _, p := range []*domain.Payment{full, bare, other} {
		if err := repo.CreatePayment(ctx, p); err != nil {
			t.Fatalf("CreatePayment() = %v", err)
		}
	}

	t.Run("a payment round-trips with its optional fields", func(t *testing.T) {
		got, err := repo.GetPayment(ctx, full.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.InvoiceID != invA.ID || got.TenantID != tenantA || got.Amount != 120.45 || got.Mode != domain.PaymentModeBankTransfer ||
			got.Status != domain.PaymentStatusConfirmed || got.TransactionRef != "WIRE-9" || got.RecordedByUserID != "kc-superadmin" ||
			got.Notes != "first instalment" || !got.PaidAt.Equal(full.PaidAt) {
			t.Errorf("payment = %+v", got)
		}
		gotBare, _ := repo.GetPayment(ctx, bare.ID)
		if gotBare.TransactionRef != "" || gotBare.GatewayReference != "" || gotBare.RecordedByUserID != "" || gotBare.Notes != "" {
			t.Errorf("empty optional fields came back as %+v", gotBare)
		}
	})

	t.Run("an invoice lists only its own payments, newest first", func(t *testing.T) {
		list, err := repo.ListPaymentsByInvoice(ctx, invA.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != 2 || list[0].ID != bare.ID || list[1].ID != full.ID {
			t.Fatalf("list = %+v, want [bare, full]", list)
		}
		for _, p := range list {
			if p.TenantID != tenantA {
				t.Errorf("payment %s of tenant %s listed under tenant A's invoice", p.ID, p.TenantID)
			}
		}
		if none, _ := repo.ListPaymentsByInvoice(ctx, "missing"); len(none) != 0 {
			t.Errorf("unknown invoice lists %d payments", len(none))
		}
	})

	t.Run("a status change is stored on that payment only", func(t *testing.T) {
		if err := repo.UpdatePaymentStatus(ctx, bare.ID, domain.PaymentStatusFailed); err != nil {
			t.Fatal(err)
		}
		if got, _ := repo.GetPayment(ctx, bare.ID); got.Status != domain.PaymentStatusFailed {
			t.Errorf("status = %s, want FAILED", got.Status)
		}
		if got, _ := repo.GetPayment(ctx, other.ID); got.Status != domain.PaymentStatusRecorded {
			t.Errorf("other tenant's payment status = %s, want RECORDED", got.Status)
		}
	})

	t.Run("a payment needs an existing invoice", func(t *testing.T) {
		orphan := newPayment(&domain.PlatformInvoice{ID: "missing", TenantID: tenantA}, 1, domain.PaymentModeBankTransfer, domain.PaymentStatusConfirmed, day(0))
		if err := repo.CreatePayment(ctx, orphan); err == nil {
			t.Error("payment for an unknown invoice stored, want the foreign-key error")
		}
	})

	t.Run("unknown payments are not found", func(t *testing.T) {
		if _, err := repo.GetPayment(ctx, "missing"); !errors.Is(err, domain.ErrPaymentNotFound) {
			t.Errorf("GetPayment = %v", err)
		}
		if err := repo.UpdatePaymentStatus(ctx, "missing", domain.PaymentStatusConfirmed); !errors.Is(err, domain.ErrPaymentNotFound) {
			t.Errorf("UpdatePaymentStatus = %v", err)
		}
	})
}
