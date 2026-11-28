package finance_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/internal/finance/infrastructure"
	"github.com/ratanachh/skool-management/internal/finance/service"
	financeMigrations "github.com/ratanachh/skool-management/migrations/finance"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// TestPostgresFinanceDefaulters_TenantIsolation_WithTestcontainers verifies against a real
// PostgreSQL container that the fee defaulters list and collection summary strictly enforce
// tenant isolation: School A never sees School B's overdue invoices, guardian contact is
// populated from the invoice record, and filters (class_id, min_days_overdue) work accurately.
func TestPostgresFinanceDefaulters_TenantIsolation_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, financeMigrations.MigrationFiles)
	defer cleanup()

	repo, err := infrastructure.NewPostgresFinanceRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresFinanceRepository() failed: %v", err)
	}

	schoolA := "tenant-school-a-uuid"
	schoolB := "tenant-school-b-uuid"

	studentsSchoolA := []memberclient.Student{
		{
			ID:            "std-alice",
			FirstName:     "Alice",
			LastName:      "Tan",
			ClassID:       "cls-grade9",
			ClassName:     "Grade 9",
			SectionName:   "A",
			GuardianName:  "Bob Tan",
			GuardianPhone: "+855-12-111222",
			GuardianEmail: "bob.tan@example.com",
		},
	}
	studentsSchoolB := []memberclient.Student{
		{
			ID:            "std-bob",
			FirstName:     "Bob",
			LastName:      "Sok",
			ClassID:       "cls-grade11",
			ClassName:     "Grade 11",
			SectionName:   "B",
			GuardianName:  "Chea Sok",
			GuardianPhone: "+855-98-333444",
			GuardianEmail: "chea.sok@example.com",
		},
	}

	memberSrv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		tenant := memberclienttest.TenantID(r)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		switch tenant {
		case schoolA:
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": studentsSchoolA})
		case schoolB:
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": studentsSchoolB})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": []memberclient.Student{}})
		}
	})
	memberClient := memberclienttest.NewClient(memberSrv.URL)

	outboxStore := outbox.NewStore()
	feeSvc := service.NewFeeService(repo, repo, outboxStore)
	invoiceSvc := service.NewInvoiceService(repo, memberClient, repo, outboxStore)
	paymentSvc := service.NewPaymentService(repo, repo, outboxStore)
	reportSvc := service.NewReportService(repo)

	// 1. Setup fee structures for both schools
	fsA, err := feeSvc.CreateFeeStructure(ctx, schoolA, service.CreateFeeStructureDTO{
		AcademicYearID: "year-2026",
		Name:           "Tuition Term 1",
		FeeHeadType:    domain.FeeHeadTuition,
		Amount:         1200,
		Cycle:          domain.FeeCycleTermly,
		DueDayOffset:   14,
	})
	if err != nil {
		t.Fatalf("CreateFeeStructure(schoolA) failed: %v", err)
	}

	fsB, err := feeSvc.CreateFeeStructure(ctx, schoolB, service.CreateFeeStructureDTO{
		AcademicYearID: "year-2026",
		Name:           "Tuition Term 1",
		FeeHeadType:    domain.FeeHeadTuition,
		Amount:         2500,
		Cycle:          domain.FeeCycleTermly,
		DueDayOffset:   14,
	})
	if err != nil {
		t.Fatalf("CreateFeeStructure(schoolB) failed: %v", err)
	}

	// 2. Batch generate invoices 45 days in the past so due_date (issued + 14d) is 31 days overdue
	pastIssueDate := time.Now().AddDate(0, 0, -45)

	resA, err := invoiceSvc.GenerateBatchInvoices(ctx, schoolA, service.GenerateBatchInvoicesDTO{
		AcademicYearID:  "year-2026",
		ClassID:         "cls-grade9",
		FeeStructureIDs: []string{fsA.ID},
		PeriodLabel:     "Term 1",
		IssueDate:       pastIssueDate,
	})
	if err != nil {
		t.Fatalf("GenerateBatchInvoices(schoolA) failed: %v", err)
	}
	if len(resA.Created) != 1 {
		t.Fatalf("expected 1 invoice for schoolA, got %d", len(resA.Created))
	}

	resB, err := invoiceSvc.GenerateBatchInvoices(ctx, schoolB, service.GenerateBatchInvoicesDTO{
		AcademicYearID:  "year-2026",
		ClassID:         "cls-grade11",
		FeeStructureIDs: []string{fsB.ID},
		PeriodLabel:     "Term 1",
		IssueDate:       pastIssueDate,
	})
	if err != nil {
		t.Fatalf("GenerateBatchInvoices(schoolB) failed: %v", err)
	}
	if len(resB.Created) != 1 {
		t.Fatalf("expected 1 invoice for schoolB, got %d", len(resB.Created))
	}

	// 3. Multi-Tenant Defaulters Isolation Check
	defaultersA, err := reportSvc.ListDefaulters(ctx, schoolA, "", 0)
	if err != nil {
		t.Fatalf("ListDefaulters(schoolA) failed: %v", err)
	}
	if len(defaultersA) != 1 {
		t.Fatalf("expected 1 defaulter for schoolA, got %d", len(defaultersA))
	}
	dA := defaultersA[0]
	if dA.StudentID != "std-alice" || dA.StudentName != "Alice Tan" {
		t.Errorf("expected student Alice Tan, got %s (%s)", dA.StudentName, dA.StudentID)
	}
	if dA.GuardianName != "Bob Tan" || dA.GuardianPhone != "+855-12-111222" || dA.GuardianEmail != "bob.tan@example.com" {
		t.Errorf("guardian contact info mismatch: name=%s phone=%s email=%s", dA.GuardianName, dA.GuardianPhone, dA.GuardianEmail)
	}
	if dA.AmountDue != 1200 {
		t.Errorf("expected amount due 1200, got %v", dA.AmountDue)
	}
	if dA.DaysOverdue < 30 {
		t.Errorf("expected at least 30 days overdue, got %d", dA.DaysOverdue)
	}

	// Verify School B cannot see School A's defaulters, and School A cannot see School B's defaulters
	defaultersB, err := reportSvc.ListDefaulters(ctx, schoolB, "", 0)
	if err != nil {
		t.Fatalf("ListDefaulters(schoolB) failed: %v", err)
	}
	if len(defaultersB) != 1 {
		t.Fatalf("expected 1 defaulter for schoolB, got %d", len(defaultersB))
	}
	dB := defaultersB[0]
	if dB.StudentID != "std-bob" || dB.StudentName != "Bob Sok" {
		t.Errorf("expected student Bob Sok for schoolB, got %s (%s)", dB.StudentName, dB.StudentID)
	}
	if dB.GuardianName != "Chea Sok" || dB.GuardianPhone != "+855-98-333444" {
		t.Errorf("guardian contact mismatch for schoolB: name=%s phone=%s", dB.GuardianName, dB.GuardianPhone)
	}

	// 4. Multi-Tenant Collection Summary Isolation Check
	sumA, err := reportSvc.GetCollectionSummary(ctx, schoolA, "", "")
	if err != nil {
		t.Fatalf("GetCollectionSummary(schoolA) failed: %v", err)
	}
	if sumA.TotalInvoiced != 1200 || sumA.TotalOutstanding != 1200 || sumA.TotalCollected != 0 || sumA.InvoiceCount != 1 {
		t.Errorf("schoolA summary mismatch: %+v", sumA)
	}

	sumB, err := reportSvc.GetCollectionSummary(ctx, schoolB, "", "")
	if err != nil {
		t.Fatalf("GetCollectionSummary(schoolB) failed: %v", err)
	}
	if sumB.TotalInvoiced != 2500 || sumB.TotalOutstanding != 2500 || sumB.TotalCollected != 0 || sumB.InvoiceCount != 1 {
		t.Errorf("schoolB summary mismatch: %+v", sumB)
	}

	// 5. Test min_days_overdue filter
	filtered, err := reportSvc.ListDefaulters(ctx, schoolA, "", 60)
	if err != nil {
		t.Fatalf("ListDefaulters with minDaysOverdue=60 failed: %v", err)
	}
	if len(filtered) != 0 {
		t.Errorf("expected 0 defaulters with minDaysOverdue=60, got %d", len(filtered))
	}

	// 6. Test class_id filter
	wrongClass, err := reportSvc.ListDefaulters(ctx, schoolA, "cls-grade11", 0)
	if err != nil {
		t.Fatalf("ListDefaulters with class_id=cls-grade11 failed: %v", err)
	}
	if len(wrongClass) != 0 {
		t.Errorf("expected 0 defaulters for schoolA with class_id cls-grade11, got %d", len(wrongClass))
	}

	// 7. Verify full payment clears student from defaulters list and updates collection summary
	_, err = paymentSvc.RecordOfflinePayment(ctx, schoolA, resA.Created[0].ID, "staff-admin", service.RecordOfflinePaymentDTO{
		Amount: 1200, Mode: domain.PaymentModeCash, TransactionRef: "TX-FULL-A",
	})
	if err != nil {
		t.Fatalf("RecordOfflinePayment(schoolA) failed: %v", err)
	}

	defaultersAfterPay, err := reportSvc.ListDefaulters(ctx, schoolA, "", 0)
	if err != nil {
		t.Fatalf("ListDefaulters after payment failed: %v", err)
	}
	if len(defaultersAfterPay) != 0 {
		t.Errorf("expected 0 defaulters for schoolA after full payment, got %d", len(defaultersAfterPay))
	}

	sumAAfterPay, err := reportSvc.GetCollectionSummary(ctx, schoolA, "", "")
	if err != nil {
		t.Fatalf("GetCollectionSummary after payment failed: %v", err)
	}
	if sumAAfterPay.TotalCollected != 1200 || sumAAfterPay.TotalOutstanding != 0 || sumAAfterPay.PaymentCount != 1 {
		t.Errorf("schoolA summary after payment mismatch: %+v", sumAAfterPay)
	}
	// Verify School B summary remains completely untouched
	sumBAfterPay, err := reportSvc.GetCollectionSummary(ctx, schoolB, "", "")
	if err != nil {
		t.Fatalf("GetCollectionSummary(schoolB) after schoolA payment failed: %v", err)
	}
	if sumBAfterPay.TotalCollected != 0 || sumBAfterPay.TotalOutstanding != 2500 || sumBAfterPay.PaymentCount != 0 {
		t.Errorf("schoolB summary was unexpectedly affected: %+v", sumBAfterPay)
	}
}
