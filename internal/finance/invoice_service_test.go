package finance_test

import (
	"context"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/internal/finance/service"
	"github.com/ratanachh/skool-management/pkg/memberclient"
)

func seedFeeStructure(t *testing.T, repo *mockFinanceRepository, fs *domain.FeeStructure) *domain.FeeStructure {
	t.Helper()
	if fs.ID == "" {
		fs.ID = "fs-" + fs.Name
	}
	fs.SchoolID = testSchoolID
	if fs.AcademicYearID == "" {
		fs.AcademicYearID = testAcademicYearID
	}
	now := time.Now()
	fs.CreatedAt, fs.UpdatedAt = now, now
	if err := fs.Validate(); err != nil {
		t.Fatalf("invalid seeded fee structure: %v", err)
	}
	if err := repo.CreateFeeStructure(context.Background(), fs); err != nil {
		t.Fatalf("failed to seed fee structure: %v", err)
	}
	return fs
}

func TestInvoiceService_GenerateBatchInvoices(t *testing.T) {
	t.Run("happy - generates one invoice per student with correct totals", func(t *testing.T) {
		repo := newMockFinanceRepository()
		tuition := seedFeeStructure(t, repo, &domain.FeeStructure{Name: "Tuition", FeeHeadType: domain.FeeHeadTuition, Amount: 500, Cycle: domain.FeeCycleTermly, DueDayOffset: 14})

		students := []memberclient.Student{
			{ID: "std-1", FirstName: "Alex", LastName: "Morgan", ClassID: "cls-g10", ClassName: "Grade 10", GuardianPhone: "+1-555-0100"},
			{ID: "std-2", FirstName: "Jamie", LastName: "Lee", ClassID: "cls-g10", ClassName: "Grade 10", GuardianEmail: "jamie.parent@example.com"},
		}
		svc := newTestInvoiceService(t, repo, students)

		result, err := svc.GenerateBatchInvoices(context.Background(), testSchoolID, service.GenerateBatchInvoicesDTO{
			AcademicYearID:  testAcademicYearID,
			ClassID:         "cls-g10",
			FeeStructureIDs: []string{tuition.ID},
			PeriodLabel:     "Term 1 2026-27",
		})
		if err != nil {
			t.Fatalf("GenerateBatchInvoices() failed: %v", err)
		}
		if len(result.Created) != 2 {
			t.Fatalf("expected 2 invoices created, got %d", len(result.Created))
		}
		for _, inv := range result.Created {
			if inv.TotalAmount != 500 || inv.AmountDue != 500 {
				t.Errorf("expected invoice total/due of 500, got total=%v due=%v", inv.TotalAmount, inv.AmountDue)
			}
			if inv.Status != domain.InvoiceStatusPending {
				t.Errorf("expected new invoice to be PENDING, got %s", inv.Status)
			}
		}
	})

	t.Run("happy - skips a student who already has an invoice for the period", func(t *testing.T) {
		repo := newMockFinanceRepository()
		tuition := seedFeeStructure(t, repo, &domain.FeeStructure{Name: "Tuition", FeeHeadType: domain.FeeHeadTuition, Amount: 500})

		existing := &domain.Invoice{
			ID: "inv-existing", SchoolID: testSchoolID, StudentID: "std-1", AcademicYearID: testAcademicYearID,
			PeriodLabel: "Term 1 2026-27", IssueDate: time.Now(), DueDate: time.Now().AddDate(0, 0, 14),
			LineItems: []domain.InvoiceLineItem{{Amount: 500, NetAmount: 500}}, Status: domain.InvoiceStatusPending,
		}
		if err := repo.CreateInvoice(context.Background(), existing); err != nil {
			t.Fatalf("failed to seed existing invoice: %v", err)
		}

		students := []memberclient.Student{{ID: "std-1", FirstName: "Alex", LastName: "Morgan", ClassID: "cls-g10"}}
		svc := newTestInvoiceService(t, repo, students)

		result, err := svc.GenerateBatchInvoices(context.Background(), testSchoolID, service.GenerateBatchInvoicesDTO{
			AcademicYearID:  testAcademicYearID,
			ClassID:         "cls-g10",
			FeeStructureIDs: []string{tuition.ID},
			PeriodLabel:     "Term 1 2026-27",
		})
		if err != nil {
			t.Fatalf("GenerateBatchInvoices() failed: %v", err)
		}
		if len(result.Created) != 0 || result.SkippedCount != 1 {
			t.Errorf("expected 0 created / 1 skipped, got %d created / %d skipped", len(result.Created), result.SkippedCount)
		}
	})

	t.Run("happy - applies student discount and early-bird discount together", func(t *testing.T) {
		repo := newMockFinanceRepository()
		tuition := seedFeeStructure(t, repo, &domain.FeeStructure{
			Name: "Tuition", FeeHeadType: domain.FeeHeadTuition, Amount: 1000,
			EarlyBirdDiscountPercentage: 10, EarlyBirdDiscountDeadlineDays: 30,
		})

		discount := &domain.StudentDiscount{
			ID: "disc-1", SchoolID: testSchoolID, StudentID: "std-1", Type: domain.DiscountTypePercentage,
			Value: 20, Reason: domain.DiscountReasonMerit, IsActive: true,
		}
		if err := repo.CreateStudentDiscount(context.Background(), discount); err != nil {
			t.Fatalf("failed to seed discount: %v", err)
		}

		students := []memberclient.Student{{ID: "std-1", FirstName: "Alex", LastName: "Morgan", ClassID: "cls-g10"}}
		svc := newTestInvoiceService(t, repo, students)

		result, err := svc.GenerateBatchInvoices(context.Background(), testSchoolID, service.GenerateBatchInvoicesDTO{
			AcademicYearID:  testAcademicYearID,
			ClassID:         "cls-g10",
			FeeStructureIDs: []string{tuition.ID},
			PeriodLabel:     "Term 1 2026-27",
			IssueDate:       time.Now(), // within the 30-day early-bird window
		})
		if err != nil {
			t.Fatalf("GenerateBatchInvoices() failed: %v", err)
		}
		if len(result.Created) != 1 {
			t.Fatalf("expected 1 invoice created, got %d", len(result.Created))
		}
		inv := result.Created[0]
		// 1000 - 10% early-bird (100) = 900 remaining, then -20% merit discount on the 900 = 180.
		// Total discount = 100 + 180 = 280. Net = 720.
		wantDiscount := 280.0
		wantNet := 720.0
		if inv.DiscountTotal != wantDiscount {
			t.Errorf("expected combined discount of %v, got %v", wantDiscount, inv.DiscountTotal)
		}
		if inv.TotalAmount != wantNet {
			t.Errorf("expected net total of %v, got %v", wantNet, inv.TotalAmount)
		}
	})

	t.Run("unhappy - rejects a request with no fee structures", func(t *testing.T) {
		repo := newMockFinanceRepository()
		svc := newTestInvoiceService(t, repo, nil)

		_, err := svc.GenerateBatchInvoices(context.Background(), testSchoolID, service.GenerateBatchInvoicesDTO{
			AcademicYearID: testAcademicYearID,
			ClassID:        "cls-g10",
			PeriodLabel:    "Term 1 2026-27",
		})
		if err == nil {
			t.Error("expected an error when no fee_structure_ids are given")
		}
	})
}

func TestInvoiceService_CancelInvoice(t *testing.T) {
	repo := newMockFinanceRepository()
	svc := newTestInvoiceService(t, repo, nil)
	ctx := context.Background()

	unpaid := &domain.Invoice{
		ID: "inv-unpaid", SchoolID: testSchoolID, StudentID: "std-1", AcademicYearID: testAcademicYearID,
		PeriodLabel: "Term 1", IssueDate: time.Now(), DueDate: time.Now().AddDate(0, 0, 14),
		LineItems: []domain.InvoiceLineItem{{Amount: 500, NetAmount: 500}}, Status: domain.InvoiceStatusPending,
		TotalAmount: 500, AmountDue: 500,
	}
	if err := repo.CreateInvoice(ctx, unpaid); err != nil {
		t.Fatalf("failed to seed unpaid invoice: %v", err)
	}

	t.Run("happy - cancels an unpaid invoice", func(t *testing.T) {
		cancelled, err := svc.CancelInvoice(ctx, testSchoolID, "inv-unpaid", service.CancelInvoiceDTO{Reason: "Duplicate billing"})
		if err != nil {
			t.Fatalf("CancelInvoice() failed: %v", err)
		}
		if cancelled.Status != domain.InvoiceStatusCancelled {
			t.Errorf("expected CANCELLED status, got %s", cancelled.Status)
		}
	})

	t.Run("unhappy - cannot cancel an invoice with a payment applied", func(t *testing.T) {
		paid := &domain.Invoice{
			ID: "inv-paid", SchoolID: testSchoolID, StudentID: "std-2", AcademicYearID: testAcademicYearID,
			PeriodLabel: "Term 1", IssueDate: time.Now(), DueDate: time.Now().AddDate(0, 0, 14),
			LineItems: []domain.InvoiceLineItem{{Amount: 500, NetAmount: 500}}, Status: domain.InvoiceStatusPartiallyPaid,
			TotalAmount: 500, AmountPaid: 100, AmountDue: 400,
		}
		if err := repo.CreateInvoice(ctx, paid); err != nil {
			t.Fatalf("failed to seed partially-paid invoice: %v", err)
		}
		if _, err := svc.CancelInvoice(ctx, testSchoolID, "inv-paid", service.CancelInvoiceDTO{Reason: "test"}); err != domain.ErrInvalidInvoiceCancel {
			t.Errorf("expected ErrInvalidInvoiceCancel, got %v", err)
		}
	})
}
