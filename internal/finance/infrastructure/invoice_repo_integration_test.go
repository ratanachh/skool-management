package infrastructure_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/finance/domain"
)

func TestInvoiceRepository_CreateAndGet(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()

	inv := newInvoice("inv-1", schoolA, "std-1", "Term 1")
	mustCreateFeeStructure(t, repo, newFeeStructure("fs-tuition", schoolA, "Tuition"))
	inv.LineItems = []domain.InvoiceLineItem{
		{FeeStructureID: "fs-tuition", FeeHeadType: domain.FeeHeadTuition, Description: "Tuition", Amount: 1000, DiscountAmount: 150},
		{FeeHeadType: domain.FeeHeadExam, Description: "Exam", Amount: 49.99},
	}
	inv.LateFineTotal = 25
	inv.AmountPaid = 300.01
	inv.RecalculateTotals()
	mustCreateInvoice(t, repo, inv)

	tests := []struct {
		name     string
		schoolID string
		id       string
		wantErr  error
	}{
		{name: "the owning school reads totals and line items back", schoolID: schoolA, id: "inv-1"},
		{name: "another school cannot read it", schoolID: schoolB, id: "inv-1", wantErr: domain.ErrInvoiceNotFound},
		{name: "an unknown id is not found", schoolID: schoolA, id: "inv-missing", wantErr: domain.ErrInvoiceNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := repo.GetInvoice(ctx, tt.schoolID, tt.id)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("GetInvoice() error = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("GetInvoice() error: %v", err)
			}
			if got.SubTotal != 1049.99 || got.DiscountTotal != 150 || got.LateFineTotal != 25 || got.TotalAmount != 924.99 ||
				got.AmountPaid != 300.01 || got.AmountDue != 624.98 || got.Status != domain.InvoiceStatusPartiallyPaid {
				t.Errorf("totals sub=%v disc=%v fine=%v total=%v paid=%v due=%v status=%s; want 1049.99 150 25 924.99 300.01 624.98 PARTIALLY_PAID",
					got.SubTotal, got.DiscountTotal, got.LateFineTotal, got.TotalAmount, got.AmountPaid, got.AmountDue, got.Status)
			}
			if !got.IssueDate.Equal(inv.IssueDate) || !got.DueDate.Equal(inv.DueDate) {
				t.Errorf("dates issue=%v due=%v, want %v %v", got.IssueDate, got.DueDate, inv.IssueDate, inv.DueDate)
			}
			if got.StudentName != inv.StudentName || got.ClassID != inv.ClassID || got.GuardianPhone != inv.GuardianPhone || got.SectionID != "" {
				t.Errorf("snapshot fields = %q %q %q %q", got.StudentName, got.ClassID, got.GuardianPhone, got.SectionID)
			}
			if got.CancelledAt != nil || got.CancelledReason != "" {
				t.Errorf("a new invoice reads back as cancelled: %v %q", got.CancelledAt, got.CancelledReason)
			}
			if len(got.LineItems) != 2 {
				t.Fatalf("line items = %d, want 2", len(got.LineItems))
			}
			byHead := map[domain.FeeHeadType]domain.InvoiceLineItem{}
			for _, li := range got.LineItems {
				byHead[li.FeeHeadType] = li
			}
			tuition, exam := byHead[domain.FeeHeadTuition], byHead[domain.FeeHeadExam]
			if tuition.FeeStructureID != "fs-tuition" || tuition.Amount != 1000 || tuition.DiscountAmount != 150 || tuition.NetAmount != 850 {
				t.Errorf("tuition line = %+v", tuition)
			}
			if exam.FeeStructureID != "" || exam.Amount != 49.99 || exam.DiscountAmount != 0 || exam.NetAmount != 49.99 || exam.Description != "Exam" {
				t.Errorf("exam line = %+v", exam)
			}
		})
	}
}

func TestInvoiceRepository_CreateInvoice_IsAllOrNothing(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()

	inv := newInvoice("inv-bad-line", schoolA, "std-1", "Term 1")
	inv.LineItems = append(inv.LineItems, domain.InvoiceLineItem{FeeHeadType: domain.FeeHeadLab, Amount: 1e11, NetAmount: 1e11})
	if err := repo.CreateInvoice(ctx, inv); err == nil {
		t.Fatal("CreateInvoice() accepted a line amount the column cannot hold")
	}
	if _, err := repo.GetInvoice(ctx, schoolA, "inv-bad-line"); !errors.Is(err, domain.ErrInvoiceNotFound) {
		t.Errorf("invoice header was kept after its line item failed (get error: %v)", err)
	}
}

func TestInvoiceRepository_OneInvoicePerStudentAndPeriod(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	mustCreateInvoice(t, repo, newInvoice("inv-1", schoolA, "std-1", "Term 1"))

	tests := []struct {
		name    string
		inv     *domain.Invoice
		wantErr bool
	}{
		{name: "a second invoice for the same student and period is refused", inv: newInvoice("inv-dup", schoolA, "std-1", "Term 1"), wantErr: true},
		{name: "the next period is allowed", inv: newInvoice("inv-2", schoolA, "std-1", "Term 2")},
		{name: "the same student id and period in another school is allowed", inv: newInvoice("inv-b", schoolB, "std-1", "Term 1")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := repo.CreateInvoice(ctx, tt.inv); (err != nil) != tt.wantErr {
				t.Fatalf("CreateInvoice() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}

	exists := []struct {
		name     string
		schoolID string
		student  string
		year     string
		period   string
		want     bool
	}{
		{name: "existing period", schoolID: schoolA, student: "std-1", year: yearID, period: "Term 1", want: true},
		{name: "unbilled period", schoolID: schoolA, student: "std-1", year: yearID, period: "Term 3", want: false},
		{name: "another academic year", schoolID: schoolA, student: "std-1", year: "year-2027", period: "Term 1", want: false},
		{name: "another student", schoolID: schoolA, student: "std-2", year: yearID, period: "Term 1", want: false},
		{name: "another school's invoice does not count", schoolID: "tenant-unknown", student: "std-1", year: yearID, period: "Term 1", want: false},
	}
	for _, tt := range exists {
		t.Run("exists: "+tt.name, func(t *testing.T) {
			got, err := repo.ExistsInvoiceForPeriod(ctx, tt.schoolID, tt.student, tt.year, tt.period)
			if err != nil {
				t.Fatalf("ExistsInvoiceForPeriod() error: %v", err)
			}
			if got != tt.want {
				t.Errorf("ExistsInvoiceForPeriod() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestInvoiceRepository_ListInvoices(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()

	sept := newInvoice("inv-sept", schoolA, "std-1", "September")
	oct := newInvoice("inv-oct", schoolA, "std-1", "October")
	oct.IssueDate, oct.DueDate = day(2026, 10, 1), day(2026, 10, 15)
	oct.AmountPaid = 1000
	oct.RecalculateTotals()
	g9 := newInvoice("inv-g9", schoolA, "std-2", "September")
	g9.ClassID = "cls-g9"
	g9.IssueDate = day(2026, 8, 1)
	otherSchool := newInvoice("inv-b", schoolB, "std-1", "September")
	for _, inv := range []*domain.Invoice{sept, oct, g9, otherSchool} {
		mustCreateInvoice(t, repo, inv)
	}

	tests := []struct {
		name     string
		schoolID string
		student  string
		classID  string
		status   string
		want     []string
	}{
		{name: "every invoice of the school, newest issue date first", schoolID: schoolA, want: []string{"inv-oct", "inv-sept", "inv-g9"}},
		{name: "one student", schoolID: schoolA, student: "std-2", want: []string{"inv-g9"}},
		{name: "one class", schoolID: schoolA, classID: "cls-g10", want: []string{"inv-oct", "inv-sept"}},
		{name: "one status", schoolID: schoolA, status: string(domain.InvoiceStatusPaid), want: []string{"inv-oct"}},
		{name: "the other school sees only its own", schoolID: schoolB, want: []string{"inv-b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list, err := repo.ListInvoices(ctx, tt.schoolID, tt.student, tt.classID, tt.status)
			if err != nil {
				t.Fatalf("ListInvoices() error: %v", err)
			}
			var got []string
			for _, inv := range list {
				got = append(got, inv.ID)
				if len(inv.LineItems) != 1 || inv.LineItems[0].NetAmount != 1000 {
					t.Errorf("invoice %s line items = %+v, want its one 1000.00 line", inv.ID, inv.LineItems)
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("ListInvoices() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestInvoiceRepository_UpdateInvoice(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	mustCreateInvoice(t, repo, newInvoice("inv-1", schoolA, "std-1", "Term 1"))

	t.Run("another school cannot change it or its line items", func(t *testing.T) {
		hijack := newInvoice("inv-1", schoolB, "std-1", "Term 1")
		hijack.LineItems = []domain.InvoiceLineItem{{FeeHeadType: domain.FeeHeadOther, Amount: 1}}
		hijack.AmountPaid = 1
		hijack.RecalculateTotals()
		if err := repo.UpdateInvoice(ctx, hijack); !errors.Is(err, domain.ErrInvoiceNotFound) {
			t.Fatalf("UpdateInvoice() error = %v, want ErrInvoiceNotFound", err)
		}
		got, _ := repo.GetInvoice(ctx, schoolA, "inv-1")
		if got.Status != domain.InvoiceStatusPending || got.AmountPaid != 0 || got.TotalAmount != 1000 ||
			len(got.LineItems) != 1 || got.LineItems[0].Amount != 1000 {
			t.Errorf("invoice after another school's update = status %s paid %v total %v items %+v", got.Status, got.AmountPaid, got.TotalAmount, got.LineItems)
		}
	})

	t.Run("an unknown id is not found", func(t *testing.T) {
		if err := repo.UpdateInvoice(ctx, newInvoice("inv-missing", schoolA, "std-9", "Term 1")); !errors.Is(err, domain.ErrInvoiceNotFound) {
			t.Fatalf("UpdateInvoice() error = %v, want ErrInvoiceNotFound", err)
		}
	})

	t.Run("a partial payment and late fine are stored with replaced line items", func(t *testing.T) {
		inv, _ := repo.GetInvoice(ctx, schoolA, "inv-1")
		inv.LineItems = []domain.InvoiceLineItem{
			{FeeHeadType: domain.FeeHeadTuition, Amount: 1000, DiscountAmount: 100},
			{FeeHeadType: domain.FeeHeadTransport, Amount: 80.5},
		}
		inv.LateFineTotal = 25
		inv.AmountPaid = 500.25
		inv.RecalculateTotals()
		inv.RefreshOverdueStatus(day(2026, 10, 1))
		if err := repo.UpdateInvoice(ctx, inv); err != nil {
			t.Fatalf("UpdateInvoice() error: %v", err)
		}
		got, _ := repo.GetInvoice(ctx, schoolA, "inv-1")
		if got.SubTotal != 1080.5 || got.DiscountTotal != 100 || got.TotalAmount != 1005.5 || got.AmountPaid != 500.25 ||
			got.AmountDue != 505.25 || got.Status != domain.InvoiceStatusOverdue {
			t.Errorf("stored sub=%v disc=%v total=%v paid=%v due=%v status=%s; want 1080.5 100 1005.5 500.25 505.25 OVERDUE",
				got.SubTotal, got.DiscountTotal, got.TotalAmount, got.AmountPaid, got.AmountDue, got.Status)
		}
		if len(got.LineItems) != 2 {
			t.Errorf("line items = %d, want the 2 replacements", len(got.LineItems))
		}
	})

	t.Run("a cancellation stores its reason and time", func(t *testing.T) {
		inv, _ := repo.GetInvoice(ctx, schoolA, "inv-1")
		at := time.Now().UTC().Truncate(time.Second)
		inv.Status, inv.CancelledReason, inv.CancelledAt = domain.InvoiceStatusCancelled, "Duplicate billing", &at
		if err := repo.UpdateInvoice(ctx, inv); err != nil {
			t.Fatalf("UpdateInvoice() error: %v", err)
		}
		got, _ := repo.GetInvoice(ctx, schoolA, "inv-1")
		if got.Status != domain.InvoiceStatusCancelled || got.CancelledReason != "Duplicate billing" || got.CancelledAt == nil || !got.CancelledAt.Equal(at) {
			t.Errorf("cancellation = %s %q %v, want CANCELLED %q %v", got.Status, got.CancelledReason, got.CancelledAt, "Duplicate billing", at)
		}
	})
}

func TestInvoiceRepository_ListOverdueCandidates(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()

	pending := newInvoice("inv-pending", schoolA, "std-1", "P1")
	partial := newInvoice("inv-partial", schoolA, "std-2", "P1")
	partial.AmountPaid = 0.01
	partial.RecalculateTotals()
	overdue := newInvoice("inv-overdue", schoolA, "std-3", "P1")
	overdue.Status = domain.InvoiceStatusOverdue
	paid := newInvoice("inv-paid", schoolA, "std-4", "P1")
	paid.AmountPaid = 1000
	paid.RecalculateTotals()
	cancelled := newInvoice("inv-cancelled", schoolA, "std-5", "P1")
	cancelled.Status = domain.InvoiceStatusCancelled
	otherSchool := newInvoice("inv-b", schoolB, "std-1", "P1")
	for _, inv := range []*domain.Invoice{pending, partial, overdue, paid, cancelled, otherSchool} {
		mustCreateInvoice(t, repo, inv)
	}

	list, err := repo.ListOverdueCandidates(ctx, schoolA, day(2026, 10, 1))
	if err != nil {
		t.Fatalf("ListOverdueCandidates() error: %v", err)
	}
	var got []string
	for _, inv := range list {
		got = append(got, inv.ID)
	}
	slices.Sort(got)
	want := []string{"inv-overdue", "inv-partial", "inv-pending"}
	if !slices.Equal(got, want) {
		t.Errorf("ListOverdueCandidates() = %v, want %v (unsettled invoices of the school only)", got, want)
	}
}

func TestInvoiceRepository_ListDefaulters(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	asOf := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)

	dueOn := func(inv *domain.Invoice, due time.Time) *domain.Invoice {
		inv.IssueDate, inv.DueDate = due.AddDate(0, 0, -14), due
		return inv
	}
	longOverdue := dueOn(newInvoice("inv-60", schoolA, "std-1", "P1"), day(2026, 9, 1))
	partial := dueOn(newInvoice("inv-30", schoolA, "std-2", "P1"), day(2026, 10, 1))
	partial.AmountPaid = 400.5
	partial.RecalculateTotals()
	recent := dueOn(newInvoice("inv-5", schoolA, "std-3", "P1"), day(2026, 10, 26))
	notYetDue := dueOn(newInvoice("inv-future", schoolA, "std-4", "P1"), day(2026, 11, 15))
	g9 := dueOn(newInvoice("inv-g9", schoolA, "std-5", "P1"), day(2026, 9, 10))
	g9.ClassID, g9.ClassName = "cls-g9", "Grade 9"
	paid := dueOn(newInvoice("inv-paid", schoolA, "std-6", "P1"), day(2026, 9, 1))
	paid.AmountPaid = 1000
	paid.RecalculateTotals()
	cancelled := dueOn(newInvoice("inv-cancelled", schoolA, "std-7", "P1"), day(2026, 9, 1))
	cancelled.Status = domain.InvoiceStatusCancelled
	otherSchool := dueOn(newInvoice("inv-b", schoolB, "std-1", "P1"), day(2026, 9, 1))
	for _, inv := range []*domain.Invoice{longOverdue, partial, recent, notYetDue, g9, paid, cancelled, otherSchool} {
		mustCreateInvoice(t, repo, inv)
	}

	tests := []struct {
		name     string
		schoolID string
		classID  string
		minDays  int
		want     []string
	}{
		{name: "every unpaid invoice past due, oldest first", schoolID: schoolA, minDays: 0, want: []string{"inv-60", "inv-g9", "inv-30", "inv-5"}},
		{name: "at least 30 days overdue", schoolID: schoolA, minDays: 30, want: []string{"inv-60", "inv-g9", "inv-30"}},
		{name: "more days than any invoice", schoolID: schoolA, minDays: 90, want: nil},
		{name: "one class", schoolID: schoolA, classID: "cls-g10", minDays: 30, want: []string{"inv-60", "inv-30"}},
		{name: "the other school sees only its own", schoolID: schoolB, minDays: 0, want: []string{"inv-b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list, err := repo.ListDefaulters(ctx, tt.schoolID, tt.classID, tt.minDays, asOf)
			if err != nil {
				t.Fatalf("ListDefaulters() error: %v", err)
			}
			var got []string
			for _, e := range list {
				got = append(got, e.InvoiceID)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("ListDefaulters() = %v, want %v", got, tt.want)
			}
		})
	}

	t.Run("an entry carries the amount still owed and the days overdue", func(t *testing.T) {
		list, err := repo.ListDefaulters(ctx, schoolA, "", 30, asOf)
		if err != nil {
			t.Fatalf("ListDefaulters() error: %v", err)
		}
		var e *domain.DefaulterEntry
		for _, entry := range list {
			if entry.InvoiceID == "inv-30" {
				e = entry
			}
		}
		if e == nil {
			t.Fatal("inv-30 missing from the defaulters list")
		}
		if e.AmountDue != 599.5 || e.DaysOverdue != 30 || e.DueDate != "2026-10-01" || e.StudentID != "std-2" ||
			e.ClassName != "Grade 10" || e.GuardianPhone != "+1-555-0192" || e.PeriodLabel != "P1" {
			t.Errorf("entry = %+v, want 599.5 owed, 30 days, due 2026-10-01", e)
		}
	})
}

func TestInvoiceRepository_GetCollectionSummary(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()

	sept := newInvoice("inv-sept", schoolA, "std-1", "September")
	sept.LineItems[0].DiscountAmount = 100.25
	sept.AmountPaid = 899.75
	sept.RecalculateTotals() // total 899.75, fully paid
	oct := newInvoice("inv-oct", schoolA, "std-1", "October")
	oct.IssueDate, oct.DueDate = day(2026, 10, 31), day(2026, 11, 14)
	oct.LateFineTotal = 25.2
	oct.AmountPaid = 0.3
	oct.RecalculateTotals() // total 1025.20, 1024.90 owed
	nov := newInvoice("inv-nov", schoolA, "std-1", "November")
	nov.IssueDate, nov.DueDate = day(2026, 11, 1), day(2026, 11, 15)
	otherSchool := newInvoice("inv-b", schoolB, "std-1", "September")
	// A cancelled invoice was never owed: it must not count as invoiced or outstanding.
	cancelled := newInvoice("inv-dec-cancelled", schoolA, "std-2", "December")
	cancelled.IssueDate, cancelled.DueDate = day(2026, 12, 1), day(2026, 12, 15)
	cancelled.Status = domain.InvoiceStatusCancelled
	cancelled.CancelledReason = "withdrawn"
	for _, inv := range []*domain.Invoice{sept, oct, nov, otherSchool, cancelled} {
		mustCreateInvoice(t, repo, inv)
	}

	pay := func(id string, schoolID string, invoiceID string, amount float64, status domain.PaymentStatus, paidAt time.Time) {
		t.Helper()
		p := newPayment(id, schoolID, invoiceID, amount, paidAt)
		p.Status = status
		if err := repo.CreatePayment(ctx, p); err != nil {
			t.Fatalf("CreatePayment(%s) error: %v", id, err)
		}
	}
	pay("pay-sept", schoolA, "inv-sept", 899.75, domain.PaymentStatusConfirmed, time.Date(2026, 9, 10, 9, 0, 0, 0, time.UTC))
	pay("pay-oct-a", schoolA, "inv-oct", 0.1, domain.PaymentStatusConfirmed, time.Date(2026, 10, 31, 8, 0, 0, 0, time.UTC))
	pay("pay-oct-b", schoolA, "inv-oct", 0.2, domain.PaymentStatusConfirmed, time.Date(2026, 10, 31, 23, 30, 0, 0, time.UTC))
	pay("pay-gateway", schoolA, "inv-oct", 500, domain.PaymentStatusRecorded, time.Date(2026, 10, 20, 9, 0, 0, 0, time.UTC))
	pay("pay-failed", schoolA, "inv-oct", 700, domain.PaymentStatusFailed, time.Date(2026, 10, 21, 9, 0, 0, 0, time.UTC))
	pay("pay-nov", schoolA, "inv-nov", 10, domain.PaymentStatusConfirmed, time.Date(2026, 11, 1, 0, 30, 0, 0, time.UTC))
	pay("pay-b", schoolB, "inv-b", 1000, domain.PaymentStatusConfirmed, time.Date(2026, 9, 10, 9, 0, 0, 0, time.UTC))

	tests := []struct {
		name     string
		schoolID string
		start    string
		end      string
		want     domain.CollectionSummary
	}{
		{
			name: "September to October, end date inclusive, confirmed payments only", schoolID: schoolA, start: "2026-09-01", end: "2026-10-31",
			want: domain.CollectionSummary{TotalInvoiced: 1924.95, TotalCollected: 900.05, TotalOutstanding: 1024.9, TotalDiscounts: 100.25, TotalLateFines: 25.2, InvoiceCount: 2, PaidInvoiceCount: 1, PaymentCount: 3},
		},
		{
			name: "all time", schoolID: schoolA,
			want: domain.CollectionSummary{TotalInvoiced: 2924.95, TotalCollected: 910.05, TotalOutstanding: 2024.9, TotalDiscounts: 100.25, TotalLateFines: 25.2, InvoiceCount: 3, PaidInvoiceCount: 1, PaymentCount: 4},
		},
		{
			name: "a single day", schoolID: schoolA, start: "2026-10-31", end: "2026-10-31",
			want: domain.CollectionSummary{TotalInvoiced: 1025.2, TotalCollected: 0.3, TotalOutstanding: 1024.9, TotalLateFines: 25.2, InvoiceCount: 1, PaymentCount: 2},
		},
		{
			name: "the other school counts only its own", schoolID: schoolB,
			want: domain.CollectionSummary{TotalInvoiced: 1000, TotalCollected: 1000, TotalOutstanding: 1000, InvoiceCount: 1, PaymentCount: 1},
		},
		{name: "a range holding only a cancelled invoice is all zero", schoolID: schoolA, start: "2026-12-01", end: "2026-12-31", want: domain.CollectionSummary{}},
		{name: "a school with no activity is all zero", schoolID: "tenant-unknown", want: domain.CollectionSummary{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := repo.GetCollectionSummary(ctx, tt.schoolID, tt.start, tt.end)
			if err != nil {
				t.Fatalf("GetCollectionSummary() error: %v", err)
			}
			want := tt.want
			want.SchoolID, want.StartDate, want.EndDate = tt.schoolID, tt.start, tt.end
			if *got != want {
				t.Errorf("GetCollectionSummary() = %+v\nwant %+v", *got, want)
			}
		})
	}
}
