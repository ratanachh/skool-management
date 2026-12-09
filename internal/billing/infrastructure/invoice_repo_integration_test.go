package infrastructure_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/billing/domain"
)

func TestPostgresBillingRepository_Invoices(t *testing.T) {
	repo := newTestRepository(t)
	ctx := context.Background()
	plan := createPlan(t, repo, "Starter", 300)
	subA := createSubscription(t, repo, tenantA, plan.ID, domain.SubscriptionStatusActive, day(20))
	subB := createSubscription(t, repo, tenantB, plan.ID, domain.SubscriptionStatusActive, day(20))

	invA := createInvoice(t, repo, subA, "September 2026", day(-2), 0,
		domain.PlatformInvoiceLineItem{Description: "Monthly subscription", Amount: 300, DiscountAmount: 30})
	invB := createInvoice(t, repo, subB, "September 2026", day(10), 100,
		domain.PlatformInvoiceLineItem{Description: "Monthly subscription", Amount: 300})

	t.Run("an invoice round-trips with its totals and line items", func(t *testing.T) {
		got, err := repo.GetInvoice(ctx, invA.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.TenantID != tenantA || got.SubscriptionID != subA.ID || got.TenantName != invA.TenantName ||
			got.SubTotal != 300 || got.DiscountTotal != 30 || got.TotalAmount != 270 || got.AmountPaid != 0 || got.AmountDue != 270 ||
			got.Status != domain.InvoiceStatusPending || !got.DueDate.Equal(invA.DueDate) {
			t.Errorf("invoice = %+v", got)
		}
		if len(got.LineItems) != 1 || got.LineItems[0].NetAmount != 270 || got.LineItems[0].DiscountAmount != 30 {
			t.Errorf("line items = %+v", got.LineItems)
		}
	})

	t.Run("an invoice is read for update only inside a transaction and only by its tenant", func(t *testing.T) {
		if _, err := repo.GetInvoiceForUpdate(ctx, tenantA, invA.ID); err == nil {
			t.Error("GetInvoiceForUpdate outside a transaction succeeded, want an error")
		}
		err := repo.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, _ pgx.Tx) error {
			got, err := txRepo.GetInvoiceForUpdate(ctx, tenantA, invA.ID)
			if err != nil {
				return err
			}
			if got.ID != invA.ID || got.TotalAmount != 270 || len(got.LineItems) != 1 {
				t.Errorf("locked invoice = %+v", got)
			}
			if _, err := txRepo.GetInvoiceForUpdate(ctx, tenantB, invA.ID); !errors.Is(err, domain.ErrInvoiceNotFound) {
				t.Errorf("tenant B locking tenant A's invoice: %v, want ErrInvoiceNotFound", err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("a locked invoice blocks a second lock until the first transaction ends", func(t *testing.T) {
		err := repo.RunInTx(ctx, func(ctx context.Context, txRepo domain.BillingRepository, _ pgx.Tx) error {
			if _, err := txRepo.GetInvoiceForUpdate(ctx, tenantA, invA.ID); err != nil {
				return err
			}
			waitCtx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			second := repo.RunInTx(waitCtx, func(ctx context.Context, txRepo domain.BillingRepository, _ pgx.Tx) error {
				_, err := txRepo.GetInvoiceForUpdate(ctx, tenantA, invA.ID)
				return err
			})
			if second == nil {
				t.Error("second lock was granted while the first transaction held the row")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("the same subscription cannot be billed twice for one period", func(t *testing.T) {
		dup := *invA
		dup.ID = "dup-" + invA.ID
		if err := repo.CreateInvoice(ctx, &dup); err == nil {
			t.Error("duplicate period invoice stored, want the unique violation")
		}
	})

	t.Run("lists are scoped to the tenant and filter by status", func(t *testing.T) {
		tests := []struct {
			name, tenant, status string
			want                 []string
		}{
			{"tenant A never sees tenant B's invoice", tenantA, "", []string{invA.ID}},
			{"tenant B never sees tenant A's invoice", tenantB, "", []string{invB.ID}},
			{"status filter", "", string(domain.InvoiceStatusPartiallyPaid), []string{invB.ID}},
			{"unknown tenant", "tenant-unknown", "", nil},
			{"no filter", "", "", []string{invA.ID, invB.ID}},
		}
		for _, tt := range tests {
			list, err := repo.ListInvoices(ctx, tt.tenant, tt.status)
			if err != nil {
				t.Fatal(err)
			}
			ids := make([]string, 0, len(list))
			for _, inv := range list {
				ids = append(ids, inv.ID)
				if len(inv.LineItems) != 1 {
					t.Errorf("%s: invoice %s listed with %d line items, want 1", tt.name, inv.ID, len(inv.LineItems))
				}
			}
			if !sameIDs(ids, tt.want) {
				t.Errorf("%s: ids = %v, want %v", tt.name, ids, tt.want)
			}
		}
	})

	t.Run("an update stores new amounts, status and cancellation and replaces the line items", func(t *testing.T) {
		inv, _ := repo.GetInvoice(ctx, invB.ID)
		inv.LineItems = append(inv.LineItems, domain.PlatformInvoiceLineItem{Description: "Proration", Amount: 50})
		inv.AmountPaid = 350
		inv.RecalculateTotals()
		if err := repo.UpdateInvoice(ctx, inv); err != nil {
			t.Fatal(err)
		}
		got, _ := repo.GetInvoice(ctx, invB.ID)
		if got.SubTotal != 350 || got.TotalAmount != 350 || got.AmountPaid != 350 || got.AmountDue != 0 || got.Status != domain.InvoiceStatusPaid || len(got.LineItems) != 2 {
			t.Errorf("updated invoice = %+v", got)
		}

		cancelled, _ := repo.GetInvoice(ctx, invA.ID)
		now := time.Now().UTC().Truncate(time.Microsecond)
		cancelled.Status, cancelled.CancelledReason, cancelled.CancelledAt = domain.InvoiceStatusCancelled, "duplicate", &now
		if err := repo.UpdateInvoice(ctx, cancelled); err != nil {
			t.Fatal(err)
		}
		got, _ = repo.GetInvoice(ctx, invA.ID)
		if got.Status != domain.InvoiceStatusCancelled || got.CancelledReason != "duplicate" || got.CancelledAt == nil || !got.CancelledAt.Equal(now) {
			t.Errorf("cancelled invoice = %+v", got)
		}
	})

	t.Run("amounts are stored to the cent", func(t *testing.T) {
		inv := createInvoice(t, repo, subA, "October 2026", day(30), 299.99,
			domain.PlatformInvoiceLineItem{Description: "Monthly subscription", Amount: 300})
		got, _ := repo.GetInvoice(ctx, inv.ID)
		if got.AmountDue != 0.01 || got.AmountPaid != 299.99 || got.Status != domain.InvoiceStatusPartiallyPaid {
			t.Errorf("stored paid %v due %v status %s, want 299.99, exactly 0.01, PARTIALLY_PAID", got.AmountPaid, got.AmountDue, got.Status)
		}
	})

	t.Run("overdue candidates are open invoices with money still due", func(t *testing.T) {
		plan2 := createPlan(t, repo, "Overdue plan", 40)
		subC := createSubscription(t, repo, "tenant-c-billing-it", plan2.ID, domain.SubscriptionStatusActive, day(20))
		open := createInvoice(t, repo, subC, "Open", day(-1), 0, domain.PlatformInvoiceLineItem{Description: "x", Amount: 40})
		partial := createInvoice(t, repo, subC, "Partial", day(-1), 10, domain.PlatformInvoiceLineItem{Description: "x", Amount: 40})
		createInvoice(t, repo, subC, "Settled", day(-1), 40, domain.PlatformInvoiceLineItem{Description: "x", Amount: 40})
		createInvoice(t, repo, subC, "Free", day(-1), 0, domain.PlatformInvoiceLineItem{Description: "x", Amount: 40, DiscountAmount: 40})

		list, err := repo.ListOverdueCandidates(ctx, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, inv := range list {
			if inv.TenantID == "tenant-c-billing-it" {
				ids = append(ids, inv.ID)
			}
			if inv.Status == domain.InvoiceStatusCancelled || inv.Status == domain.InvoiceStatusPaid || inv.AmountDue <= 0 {
				t.Errorf("candidate %s is %s with %v due", inv.ID, inv.Status, inv.AmountDue)
			}
		}
		if !sameIDs(ids, []string{open.ID, partial.ID}) {
			t.Errorf("tenant C candidates = %v, want open and partial", ids)
		}
	})

	t.Run("line items read back in the order they were inserted in one transaction", func(t *testing.T) {
		items := make([]domain.PlatformInvoiceLineItem, 8)
		for i := range items {
			items[i] = domain.PlatformInvoiceLineItem{Description: fmt.Sprintf("line %d", i), Amount: float64(10 * (i + 1))}
		}
		inv := createInvoice(t, repo, subA, "Line order", day(5), 0, items...) // CreateInvoice inserts every line in one tx

		// All lines of one transaction share created_at. Rewriting the first line's row (here by
		// changing its id) moves it to the end of the table, as any later UPDATE may: the order read
		// back must not depend on where rows happen to sit.
		err := repo.RunInTx(ctx, func(ctx context.Context, _ domain.BillingRepository, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE platform_invoice_line_items SET id = id || '-moved' WHERE invoice_id = $1 AND description = 'line 0'`, inv.ID)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}

		got, err := repo.GetInvoice(ctx, inv.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.LineItems) != len(items) {
			t.Fatalf("line items = %d, want %d", len(got.LineItems), len(items))
		}
		for i, li := range got.LineItems {
			if li.Description != items[i].Description || li.Amount != items[i].Amount {
				t.Errorf("line %d = %q %v, want %q %v", i, li.Description, li.Amount, items[i].Description, items[i].Amount)
			}
		}
	})

	t.Run("unknown invoices are not found", func(t *testing.T) {
		if _, err := repo.GetInvoice(ctx, "missing"); !errors.Is(err, domain.ErrInvoiceNotFound) {
			t.Errorf("GetInvoice = %v", err)
		}
		if err := repo.UpdateInvoice(ctx, &domain.PlatformInvoice{ID: "missing", Status: domain.InvoiceStatusPending}); !errors.Is(err, domain.ErrInvoiceNotFound) {
			t.Errorf("UpdateInvoice = %v", err)
		}
	})
}
