package service_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/ratanachh/skool-management/internal/billing/domain"
	billingService "github.com/ratanachh/skool-management/internal/billing/service"
)

// seedInvoice stores a one-line invoice for tenantID with the given total and amount already paid,
// due dueIn from now (negative means already past due), its status derived from those amounts.
func seedInvoice(t *testing.T, repo *mockBillingRepository, tenantID string, total float64, paid float64, dueIn time.Duration) *domain.PlatformInvoice {
	t.Helper()
	now := time.Now()
	inv := &domain.PlatformInvoice{
		ID: uuid.New().String(), TenantID: tenantID, SubscriptionID: "sub-" + tenantID, PeriodLabel: "September 2026",
		IssueDate: now.Add(dueIn).AddDate(0, 0, -14), DueDate: now.Add(dueIn),
		LineItems:  []domain.PlatformInvoiceLineItem{{Description: "Monthly subscription", Amount: total}},
		AmountPaid: paid, CreatedAt: now, UpdatedAt: now,
	}
	inv.RecalculateTotals()
	if err := inv.Validate(); err != nil {
		t.Fatalf("invalid seeded invoice: %v", err)
	}
	if err := repo.CreateInvoice(context.Background(), inv); err != nil {
		t.Fatalf("failed to seed invoice: %v", err)
	}
	return inv
}

func newTestInvoiceService(repo *mockBillingRepository) (*billingService.InvoiceService, *mockOutboxAppender) {
	outboxStore := &mockOutboxAppender{}
	return billingService.NewInvoiceService(repo, &mockBillingTxRunner{repo: repo}, outboxStore), outboxStore
}

const otherTenantID = "tenant-riverside-uuid-002"

func TestInvoiceService_GetInvoice(t *testing.T) {
	t.Parallel()

	const day = 24 * time.Hour
	tests := []struct {
		name       string
		total      float64
		paid       float64
		dueIn      time.Duration
		cancelled  bool
		wantStatus domain.PlatformInvoiceStatus
		wantEvent  bool
	}{
		{name: "an unpaid invoice past its due date is returned and stored as overdue", total: 100, dueIn: -2 * day, wantStatus: domain.InvoiceStatusOverdue, wantEvent: true},
		{name: "a partly paid invoice past its due date becomes overdue", total: 100, paid: 40, dueIn: -2 * day, wantStatus: domain.InvoiceStatusOverdue, wantEvent: true},
		{name: "an invoice not yet due stays pending", total: 100, dueIn: 3 * day, wantStatus: domain.InvoiceStatusPending},
		{name: "a paid invoice past its due date stays paid", total: 100, paid: 100, dueIn: -2 * day, wantStatus: domain.InvoiceStatusPaid},
		{name: "a cancelled invoice past its due date stays cancelled", total: 100, dueIn: -2 * day, cancelled: true, wantStatus: domain.InvoiceStatusCancelled},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockBillingRepository()
			seeded := seedInvoice(t, repo, testTenantID, tt.total, tt.paid, tt.dueIn)
			if tt.cancelled {
				seeded.Status = domain.InvoiceStatusCancelled
				if err := repo.UpdateInvoice(context.Background(), seeded); err != nil {
					t.Fatal(err)
				}
			}
			svc, outboxStore := newTestInvoiceService(repo)

			got, err := svc.GetInvoice(context.Background(), seeded.ID)
			if err != nil {
				t.Fatalf("GetInvoice() = %v", err)
			}
			if got.Status != tt.wantStatus {
				t.Errorf("returned status = %s, want %s", got.Status, tt.wantStatus)
			}
			stored, _ := repo.GetInvoice(context.Background(), seeded.ID)
			if stored.Status != tt.wantStatus {
				t.Errorf("stored status = %s, want %s", stored.Status, tt.wantStatus)
			}
			if !sameCents(stored.AmountDue, tt.total-tt.paid) {
				t.Errorf("AmountDue = %v, want %v (a status refresh must not touch money)", stored.AmountDue, tt.total-tt.paid)
			}
			wantEvents := []string{}
			if tt.wantEvent {
				wantEvents = []string{domain.EventInvoiceUpdated}
			}
			if got := outboxStore.eventTypes(); !slices.Equal(got, wantEvents) {
				t.Errorf("events = %v, want %v", got, wantEvents)
			}
		})
	}

	t.Run("an unknown invoice is not found", func(t *testing.T) {
		t.Parallel()
		svc, _ := newTestInvoiceService(newMockBillingRepository())
		if _, err := svc.GetInvoice(context.Background(), "missing"); !errors.Is(err, domain.ErrInvoiceNotFound) {
			t.Fatalf("GetInvoice() = %v, want ErrInvoiceNotFound", err)
		}
	})

	t.Run("an overdue refresh that cannot be stored is reported and not applied", func(t *testing.T) {
		t.Parallel()
		repo := newMockBillingRepository()
		seeded := seedInvoice(t, repo, testTenantID, 100, 0, -48*time.Hour)
		svc := billingService.NewInvoiceService(repo, &mockBillingTxRunner{repo: repo}, failingOutboxAppender{})
		if _, err := svc.GetInvoice(context.Background(), seeded.ID); err == nil {
			t.Fatal("GetInvoice() = nil error, want the outbox failure")
		}
		if stored, _ := repo.GetInvoice(context.Background(), seeded.ID); stored.Status != domain.InvoiceStatusPending {
			t.Errorf("stored status = %s, want PENDING after rollback", stored.Status)
		}
	})
}

func TestInvoiceService_ListInvoices(t *testing.T) {
	t.Parallel()
	repo := newMockBillingRepository()
	mine := seedInvoice(t, repo, testTenantID, 100, 0, -48*time.Hour)
	minePaid := seedInvoice(t, repo, testTenantID, 50, 50, 72*time.Hour)
	theirs := seedInvoice(t, repo, otherTenantID, 300, 0, 72*time.Hour)
	svc, _ := newTestInvoiceService(repo)
	ctx := context.Background()

	tests := []struct {
		name     string
		tenantID string
		status   string
		wantIDs  []string
	}{
		{name: "a tenant filter returns only that tenant's invoices", tenantID: testTenantID, wantIDs: []string{mine.ID, minePaid.ID}},
		{name: "the other tenant never sees the first tenant's invoices", tenantID: otherTenantID, wantIDs: []string{theirs.ID}},
		{name: "a status filter applies within the tenant", tenantID: testTenantID, status: string(domain.InvoiceStatusPaid), wantIDs: []string{minePaid.ID}},
		{name: "no filter lists every tenant", wantIDs: []string{mine.ID, minePaid.ID, theirs.ID}},
		{name: "an unknown tenant gets nothing", tenantID: "tenant-unknown", wantIDs: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list, err := svc.ListInvoices(ctx, tt.tenantID, tt.status)
			if err != nil {
				t.Fatalf("ListInvoices() = %v", err)
			}
			var ids []string
			for _, inv := range list {
				ids = append(ids, inv.ID)
				if tt.tenantID != "" && inv.TenantID != tt.tenantID {
					t.Errorf("invoice %s of tenant %s leaked into tenant %s's list", inv.ID, inv.TenantID, tt.tenantID)
				}
			}
			slices.Sort(ids)
			want := slices.Clone(tt.wantIDs)
			slices.Sort(want)
			if !slices.Equal(ids, want) {
				t.Errorf("ids = %v, want %v", ids, want)
			}
		})
	}

	t.Run("listing refreshes overdue status", func(t *testing.T) {
		list, err := svc.ListInvoices(ctx, testTenantID, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, inv := range list {
			if inv.ID == mine.ID && inv.Status != domain.InvoiceStatusOverdue {
				t.Errorf("past-due invoice listed as %s, want OVERDUE", inv.Status)
			}
		}
	})
}

func TestInvoiceService_RefreshOverdueInvoices(t *testing.T) {
	t.Parallel()
	repo := newMockBillingRepository()
	const day = 24 * time.Hour
	lateA := seedInvoice(t, repo, testTenantID, 100, 0, -3*day)
	lateB := seedInvoice(t, repo, otherTenantID, 200, 50, -1*day)
	notDue := seedInvoice(t, repo, testTenantID, 100, 0, 5*day)
	paid := seedInvoice(t, repo, testTenantID, 100, 100, -3*day)
	svc, outboxStore := newTestInvoiceService(repo)
	ctx := context.Background()

	count, err := svc.RefreshOverdueInvoices(ctx)
	if err != nil {
		t.Fatalf("RefreshOverdueInvoices() = %v", err)
	}
	if count != 2 {
		t.Errorf("refreshed = %d, want 2", count)
	}
	for id, want := range map[string]domain.PlatformInvoiceStatus{
		lateA.ID: domain.InvoiceStatusOverdue, lateB.ID: domain.InvoiceStatusOverdue,
		notDue.ID: domain.InvoiceStatusPending, paid.ID: domain.InvoiceStatusPaid,
	} {
		if inv, _ := repo.GetInvoice(ctx, id); inv.Status != want {
			t.Errorf("invoice %s status = %s, want %s", id, inv.Status, want)
		}
	}
	if got := len(outboxStore.eventTypes()); got != 2 {
		t.Errorf("events = %d, want 2", got)
	}

	again, err := svc.RefreshOverdueInvoices(ctx)
	if err != nil || again != 0 {
		t.Errorf("second run refreshed %d (err %v), want 0", again, err)
	}
}

func TestInvoiceService_CancelInvoice(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		paid       float64
		dueIn      time.Duration
		preCancel  bool
		missing    bool
		wantErr    error
		wantStatus domain.PlatformInvoiceStatus
	}{
		{name: "an unpaid invoice is cancelled with its reason", dueIn: 48 * time.Hour, wantStatus: domain.InvoiceStatusCancelled},
		{name: "an unpaid overdue invoice can be cancelled", dueIn: -48 * time.Hour, wantStatus: domain.InvoiceStatusCancelled},
		{name: "a partly paid invoice cannot be cancelled", paid: 0.01, dueIn: 48 * time.Hour, wantErr: domain.ErrInvalidInvoiceCancel, wantStatus: domain.InvoiceStatusPartiallyPaid},
		{name: "a paid invoice cannot be cancelled", paid: 100, dueIn: 48 * time.Hour, wantErr: domain.ErrInvalidInvoiceCancel, wantStatus: domain.InvoiceStatusPaid},
		{name: "a cancelled invoice cannot be cancelled again", dueIn: 48 * time.Hour, preCancel: true, wantErr: domain.ErrInvoiceAlreadyCancelled, wantStatus: domain.InvoiceStatusCancelled},
		{name: "an unknown invoice is not found", missing: true, dueIn: 48 * time.Hour, wantErr: domain.ErrInvoiceNotFound, wantStatus: domain.InvoiceStatusPending},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockBillingRepository()
			seeded := seedInvoice(t, repo, testTenantID, 100, tt.paid, tt.dueIn)
			svc, outboxStore := newTestInvoiceService(repo)
			ctx := context.Background()
			if tt.preCancel {
				if _, err := svc.CancelInvoice(ctx, seeded.ID, billingService.CancelInvoiceDTO{Reason: "first"}); err != nil {
					t.Fatal(err)
				}
			}
			eventsBefore := len(outboxStore.eventTypes())
			id := seeded.ID
			if tt.missing {
				id = "missing"
			}

			got, err := svc.CancelInvoice(ctx, id, billingService.CancelInvoiceDTO{Reason: "duplicate billing"})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("CancelInvoice() error = %v, want %v", err, tt.wantErr)
			}
			stored, _ := repo.GetInvoice(ctx, seeded.ID)
			if stored.Status != tt.wantStatus {
				t.Errorf("stored status = %s, want %s", stored.Status, tt.wantStatus)
			}
			if tt.wantErr != nil {
				if n := len(outboxStore.eventTypes()); n != eventsBefore {
					t.Errorf("a rejected cancel emitted %d events", n-eventsBefore)
				}
				return
			}
			if got.CancelledReason != "duplicate billing" || got.CancelledAt == nil {
				t.Errorf("cancelled invoice reason %q at %v, want the reason and a timestamp", got.CancelledReason, got.CancelledAt)
			}
			if !sameCents(stored.TotalAmount, 100) {
				t.Errorf("TotalAmount = %v, cancelling must not rewrite the billed amount", stored.TotalAmount)
			}
			if events := outboxStore.eventTypes(); !slices.Equal(events, []string{domain.EventInvoiceUpdated}) {
				t.Errorf("events = %v, want [%s]", events, domain.EventInvoiceUpdated)
			}
		})
	}
}
