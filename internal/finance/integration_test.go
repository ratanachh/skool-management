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
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// TestPostgresFinanceIntegration_WithTestcontainers exercises the full Phase 5.1 fee/invoicing flow
// (fee structure definition, batch invoice generation with discounts, offline & online payment
// collection, cancellation, and financial reporting) against a real PostgreSQL container with
// migrations applied — verifying the transactional invoice+line-item writes, unique constraint on
// (school_id, student_id, academic_year_id, period_label), and aggregation queries all work against
// a real SQL dialect, not just the in-memory mock used by the rest of this package's tests.
func TestPostgresFinanceIntegration_WithTestcontainers(t *testing.T) {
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

	cfg := &config.Config{}
	schoolID := "tenant-greenwood-uuid-001"

	students := []memberclient.Student{
		{ID: "std-alex", FirstName: "Alex", LastName: "Morgan", ClassID: "cls-g10", ClassName: "Grade 10", GuardianName: "Robert Morgan", GuardianPhone: "+1-555-0192", GuardianEmail: "robert.morgan@gmail.com"},
		{ID: "std-jamie", FirstName: "Jamie", LastName: "Lee", ClassID: "cls-g10", ClassName: "Grade 10", GuardianName: "Pat Lee", GuardianEmail: "pat.lee@example.com"},
	}
	memberSrv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/students" || memberclienttest.TenantID(r) != schoolID {
			http.Error(w, "unexpected member-service call", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": students})
	})
	memberClient := memberclienttest.NewClient(memberSrv.URL)

	outboxStore := outbox.NewStore()
	feeSvc := service.NewFeeService(cfg, repo, repo, outboxStore)
	invoiceSvc := service.NewInvoiceService(cfg, repo, memberClient, repo, outboxStore)
	paymentSvc := service.NewPaymentService(cfg, repo, repo, outboxStore)
	reportSvc := service.NewReportService(cfg, repo)

	// 1. Define a fee structure with an early-bird discount, in real Postgres
	fs, err := feeSvc.CreateFeeStructure(ctx, schoolID, service.CreateFeeStructureDTO{
		AcademicYearID: "year-2026", Name: "Term 1 Tuition", FeeHeadType: domain.FeeHeadTuition,
		Amount: 1000, Cycle: domain.FeeCycleTermly, DueDayOffset: 14,
		EarlyBirdDiscountPercentage: 10, EarlyBirdDiscountDeadlineDays: 30,
		LateFineType: domain.LateFineTypeFlat, LateFineValue: 25, LateFineGraceDays: 3,
	})
	if err != nil {
		t.Fatalf("CreateFeeStructure() failed in real postgres: %v", err)
	}

	// 2. Grant Alex a merit scholarship, in real Postgres
	if _, err := feeSvc.CreateStudentDiscount(ctx, schoolID, service.CreateStudentDiscountDTO{
		StudentID: "std-alex", Type: domain.DiscountTypePercentage, Value: 15, Reason: domain.DiscountReasonMerit,
	}); err != nil {
		t.Fatalf("CreateStudentDiscount() failed in real postgres: %v", err)
	}

	// 3. Batch-generate invoices for the whole class, in real Postgres
	result, err := invoiceSvc.GenerateBatchInvoices(ctx, schoolID, service.GenerateBatchInvoicesDTO{
		AcademicYearID:  "year-2026",
		ClassID:         "cls-g10",
		FeeStructureIDs: []string{fs.ID},
		PeriodLabel:     "Term 1 2026-27",
		IssueDate:       time.Now(),
	})
	if err != nil {
		t.Fatalf("GenerateBatchInvoices() failed in real postgres: %v", err)
	}
	if len(result.Created) != 2 {
		t.Fatalf("expected 2 invoices created in real postgres, got %d", len(result.Created))
	}

	var alexInvoice, jamieInvoice *domain.Invoice
	for _, inv := range result.Created {
		switch inv.StudentID {
		case "std-alex":
			alexInvoice = inv
		case "std-jamie":
			jamieInvoice = inv
		}
	}
	if alexInvoice == nil || jamieInvoice == nil {
		t.Fatalf("expected invoices for both students, got %+v", result.Created)
	}
	// Alex: 1000 - 10% early-bird (100) = 900, then -15% merit on 900 = 135. Total discount 235, net 765.
	if alexInvoice.TotalAmount != 765 {
		t.Errorf("expected Alex's invoice total to be 765 (early-bird + merit discount), got %v", alexInvoice.TotalAmount)
	}
	// Jamie: 1000 - 10% early-bird only = 900.
	if jamieInvoice.TotalAmount != 900 {
		t.Errorf("expected Jamie's invoice total to be 900 (early-bird only), got %v", jamieInvoice.TotalAmount)
	}
	if alexInvoice.GuardianPhone != "+1-555-0192" {
		t.Errorf("expected Alex's invoice to denormalize the guardian phone, got %q", alexInvoice.GuardianPhone)
	}

	// 4. Re-running batch generation for the same period must skip both students (unique constraint), in real Postgres
	result2, err := invoiceSvc.GenerateBatchInvoices(ctx, schoolID, service.GenerateBatchInvoicesDTO{
		AcademicYearID:  "year-2026",
		ClassID:         "cls-g10",
		FeeStructureIDs: []string{fs.ID},
		PeriodLabel:     "Term 1 2026-27",
	})
	if err != nil {
		t.Fatalf("second GenerateBatchInvoices() failed in real postgres: %v", err)
	}
	if len(result2.Created) != 0 || result2.SkippedCount != 2 {
		t.Fatalf("expected the re-run to skip both already-invoiced students, got %d created / %d skipped", len(result2.Created), result2.SkippedCount)
	}

	// 5. Record a partial offline payment for Jamie, in real Postgres
	payment, err := paymentSvc.RecordOfflinePayment(ctx, schoolID, jamieInvoice.ID, "staff-sarah", service.RecordOfflinePaymentDTO{
		Amount: 400, Mode: domain.PaymentModeCash, TransactionRef: "RCPT-1001",
	})
	if err != nil {
		t.Fatalf("RecordOfflinePayment() failed in real postgres: %v", err)
	}
	if payment.Status != domain.PaymentStatusConfirmed {
		t.Fatalf("expected offline payment to be CONFIRMED, got %s", payment.Status)
	}

	reloadedJamie, err := invoiceSvc.GetInvoice(ctx, schoolID, jamieInvoice.ID)
	if err != nil {
		t.Fatalf("GetInvoice() failed in real postgres: %v", err)
	}
	if reloadedJamie.Status != domain.InvoiceStatusPartiallyPaid || reloadedJamie.AmountDue != 500 {
		t.Fatalf("expected Jamie's invoice PARTIALLY_PAID with 500 due, got status=%s due=%v", reloadedJamie.Status, reloadedJamie.AmountDue)
	}

	// 6. Cancel Alex's (unpaid) invoice, in real Postgres
	cancelled, err := invoiceSvc.CancelInvoice(ctx, schoolID, alexInvoice.ID, service.CancelInvoiceDTO{Reason: "Withdrawn from term"})
	if err != nil {
		t.Fatalf("CancelInvoice() failed in real postgres: %v", err)
	}
	if cancelled.Status != domain.InvoiceStatusCancelled {
		t.Fatalf("expected Alex's invoice CANCELLED, got %s", cancelled.Status)
	}

	// 7. Financial reporting: collection summary should reflect the confirmed payment, in real Postgres
	summary, err := reportSvc.GetCollectionSummary(ctx, schoolID, "", "")
	if err != nil {
		t.Fatalf("GetCollectionSummary() failed in real postgres: %v", err)
	}
	if summary.TotalCollected != 400 {
		t.Errorf("expected total collected of 400, got %v", summary.TotalCollected)
	}
	if summary.PaymentCount != 1 {
		t.Errorf("expected 1 confirmed payment counted, got %d", summary.PaymentCount)
	}

	// 8. List payments for Jamie directly, in real Postgres
	jamiePayments, err := paymentSvc.ListPayments(ctx, schoolID, "std-jamie", "", "")
	if err != nil || len(jamiePayments) != 1 {
		t.Fatalf("expected 1 payment for Jamie in real postgres, got %d (err: %v)", len(jamiePayments), err)
	}
}
