package service_test

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/internal/finance/service"
)

// defaultersRecorder records the arguments ReportService passes to the repository.
type defaultersRecorder struct {
	*mockFinanceRepository
	schoolID       string
	classID        string
	minDaysOverdue int
	asOf           time.Time
}

func (r *defaultersRecorder) ListDefaulters(_ context.Context, schoolID string, classID string, minDaysOverdue int, asOf time.Time) ([]*domain.DefaulterEntry, error) {
	r.schoolID, r.classID, r.minDaysOverdue, r.asOf = schoolID, classID, minDaysOverdue, asOf
	return []*domain.DefaulterEntry{{InvoiceID: "inv-1", AmountDue: 120.5}}, nil
}

func TestReportService_ListDefaulters(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		minDays int
		want    int
	}{
		{name: "passes a positive threshold through", minDays: 30, want: 30},
		{name: "keeps a zero threshold", minDays: 0, want: 0},
		{name: "clamps a negative threshold to zero", minDays: -5, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rec := &defaultersRecorder{mockFinanceRepository: newMockFinanceRepository()}
			svc := service.NewReportService(rec)

			before := time.Now()
			list, err := svc.ListDefaulters(context.Background(), testSchoolID, "cls-g10", tt.minDays)
			if err != nil {
				t.Fatalf("ListDefaulters() error: %v", err)
			}
			if rec.schoolID != testSchoolID || rec.classID != "cls-g10" || rec.minDaysOverdue != tt.want {
				t.Errorf("repository got school %q class %q minDays %d; want %q %q %d", rec.schoolID, rec.classID, rec.minDaysOverdue, testSchoolID, "cls-g10", tt.want)
			}
			if rec.asOf.Before(before) || rec.asOf.After(time.Now()) {
				t.Errorf("asOf = %v, want the current time", rec.asOf)
			}
			if len(list) != 1 || list[0].AmountDue != 120.5 {
				t.Errorf("ListDefaulters() = %+v, want the repository's rows unchanged", list)
			}
		})
	}
}

func TestReportService_GetCollectionSummary(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := newMockFinanceRepository()
	now := time.Now()

	invoices := []*domain.Invoice{
		{ID: "inv-paid", SchoolID: testSchoolID, TotalAmount: 900, AmountPaid: 900, AmountDue: 0, DiscountTotal: 100, Status: domain.InvoiceStatusPaid},
		{ID: "inv-partial", SchoolID: testSchoolID, TotalAmount: 1025, AmountPaid: 400.5, AmountDue: 624.5, LateFineTotal: 25, Status: domain.InvoiceStatusPartiallyPaid},
		{ID: "inv-other-school", SchoolID: otherSchoolID, TotalAmount: 5000, AmountDue: 5000, Status: domain.InvoiceStatusPending},
	}
	for _, inv := range invoices {
		if err := repo.CreateInvoice(ctx, inv); err != nil {
			t.Fatalf("CreateInvoice() error: %v", err)
		}
	}
	payments := []*domain.Payment{
		{ID: "pay-1", SchoolID: testSchoolID, InvoiceID: "inv-paid", Amount: 900, Status: domain.PaymentStatusConfirmed, PaidAt: now},
		{ID: "pay-2", SchoolID: testSchoolID, InvoiceID: "inv-partial", Amount: 400.5, Status: domain.PaymentStatusConfirmed, PaidAt: now},
		{ID: "pay-pending", SchoolID: testSchoolID, InvoiceID: "inv-partial", Amount: 300, Status: domain.PaymentStatusRecorded, PaidAt: now},
		{ID: "pay-other", SchoolID: otherSchoolID, InvoiceID: "inv-other-school", Amount: 70, Status: domain.PaymentStatusConfirmed, PaidAt: now},
	}
	for _, p := range payments {
		if err := repo.CreatePayment(ctx, p); err != nil {
			t.Fatalf("CreatePayment() error: %v", err)
		}
	}

	got, err := service.NewReportService(repo).GetCollectionSummary(ctx, testSchoolID, "2026-01-01", "2026-12-31")
	if err != nil {
		t.Fatalf("GetCollectionSummary() error: %v", err)
	}
	want := domain.CollectionSummary{
		SchoolID: testSchoolID, StartDate: "2026-01-01", EndDate: "2026-12-31",
		TotalInvoiced: 1925, TotalCollected: 1300.5, TotalOutstanding: 624.5, TotalDiscounts: 100, TotalLateFines: 25,
		InvoiceCount: 2, PaidInvoiceCount: 1, PaymentCount: 2,
	}
	money := func(a, b float64) bool { return math.Abs(a-b) < 0.005 }
	if got.SchoolID != want.SchoolID || got.StartDate != want.StartDate || got.EndDate != want.EndDate ||
		!money(got.TotalInvoiced, want.TotalInvoiced) || !money(got.TotalCollected, want.TotalCollected) ||
		!money(got.TotalOutstanding, want.TotalOutstanding) || !money(got.TotalDiscounts, want.TotalDiscounts) ||
		!money(got.TotalLateFines, want.TotalLateFines) || got.InvoiceCount != want.InvoiceCount ||
		got.PaidInvoiceCount != want.PaidInvoiceCount || got.PaymentCount != want.PaymentCount {
		t.Errorf("GetCollectionSummary() = %+v, want %+v (own school only, confirmed payments only)", *got, want)
	}
}
