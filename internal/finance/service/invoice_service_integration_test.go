package service_test

import (
	"context"
	"encoding/json"
	"errors"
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

// TestPostgresFinanceIntegration_WithTestcontainers exercises the full fee/invoicing flow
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
	feeSvc := service.NewFeeService(repo, repo, outboxStore)
	invoiceSvc := service.NewInvoiceService(repo, memberClient, repo, outboxStore)
	paymentSvc := service.NewPaymentService(repo, repo, outboxStore)
	reportSvc := service.NewReportService(repo)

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

// TestFeeStructureClassBatch_Integration_WithTestcontainers checks the class rule against the real
// tenant-scoped repository: a class-specific structure bills its class, refuses another class and is
// not found for another school.
func TestFeeStructureClassBatch_Integration_WithTestcontainers(t *testing.T) {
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

	schoolID := "tenant-feeclass-001"
	students := []memberclient.Student{
		{ID: "std-g9", FirstName: "Alex", LastName: "Morgan", ClassID: "cls-g9", ClassName: "Grade 9"},
	}
	memberSrv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/students" || memberclienttest.TenantID(r) != schoolID {
			http.Error(w, "unexpected member-service call", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": students})
	})
	outboxStore := outbox.NewStore()
	feeSvc := service.NewFeeService(repo, repo, outboxStore)
	invoiceSvc := service.NewInvoiceService(repo, memberclienttest.NewClient(memberSrv.URL), repo, outboxStore)

	classFee, err := feeSvc.CreateFeeStructure(ctx, schoolID, service.CreateFeeStructureDTO{
		AcademicYearID: "year-2026", ClassID: "cls-g9", Name: "Grade 9 Lab", FeeHeadType: domain.FeeHeadTuition,
		Amount: 200, Cycle: domain.FeeCycleTermly,
	})
	if err != nil {
		t.Fatalf("CreateFeeStructure(class) failed: %v", err)
	}
	schoolFee, err := feeSvc.CreateFeeStructure(ctx, schoolID, service.CreateFeeStructureDTO{
		AcademicYearID: "year-2026", Name: "Library", FeeHeadType: domain.FeeHeadTuition, Amount: 50, Cycle: domain.FeeCycleTermly,
	})
	if err != nil {
		t.Fatalf("CreateFeeStructure(school-wide) failed: %v", err)
	}

	tests := []struct {
		name        string
		schoolID    string
		classID     string
		period      string
		feeIDs      []string
		wantErr     error
		wantCreated int
	}{
		{name: "other class is rejected", schoolID: schoolID, classID: "cls-g10", period: "P-other", feeIDs: []string{classFee.ID}, wantErr: domain.ErrFeeStructureClassMismatch},
		{name: "mixed request with a mismatched structure is rejected", schoolID: schoolID, classID: "cls-g10", period: "P-mixed", feeIDs: []string{schoolFee.ID, classFee.ID}, wantErr: domain.ErrFeeStructureClassMismatch},
		{name: "other tenant's structure is not found", schoolID: "tenant-feeclass-002", classID: "cls-g9", period: "P-tenant", feeIDs: []string{classFee.ID}, wantErr: domain.ErrFeeStructureNotFound},
		{name: "matching class is billed", schoolID: schoolID, classID: "cls-g9", period: "P-match", feeIDs: []string{classFee.ID}, wantCreated: 1},
		{name: "school-wide structure bills any class", schoolID: schoolID, classID: "cls-g10", period: "P-school", feeIDs: []string{schoolFee.ID}, wantCreated: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := invoiceSvc.GenerateBatchInvoices(ctx, tt.schoolID, service.GenerateBatchInvoicesDTO{
				AcademicYearID: "year-2026", ClassID: tt.classID, FeeStructureIDs: tt.feeIDs, PeriodLabel: tt.period,
			})
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("GenerateBatchInvoices() error = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("GenerateBatchInvoices() failed: %v", err)
			}
			if len(result.Created) != tt.wantCreated {
				t.Errorf("expected %d invoices, got %d", tt.wantCreated, len(result.Created))
			}
		})
	}

	// Only the two accepted batches wrote invoices.
	invoices, err := repo.ListInvoices(ctx, schoolID, "", "", "")
	if err != nil {
		t.Fatalf("ListInvoices() failed: %v", err)
	}
	if len(invoices) != 2 {
		t.Errorf("expected 2 invoices in real postgres, got %d", len(invoices))
	}
}

// TestInvoiceService_OverdueRefreshNeverErasesAConcurrentPayment views an overdue invoice (which
// flips it to OVERDUE and persists that) while a payment is being recorded on it, against real
// Postgres. The refresh writes the whole invoice row, so it must write the locked, current row and
// never an amount_paid read before the payment committed.
func TestInvoiceService_OverdueRefreshNeverErasesAConcurrentPayment(t *testing.T) {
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
	outboxStore := outbox.NewStore()
	payments := service.NewPaymentService(repo, repo, outboxStore)
	invoices := service.NewInvoiceService(repo, nil, repo, outboxStore)
	const schoolID = "tenant-refresh-race-001"
	const viewers = 6
	warmPool(t, pool, 2*viewers)

	for range 5 {
		inv := seedPostgresInvoice(t, repo, schoolID, 500)
		if _, err := pool.Exec(ctx, `UPDATE invoices SET issue_date = $1, due_date = $2 WHERE id = $3 AND school_id = $4`,
			time.Now().AddDate(0, 0, -30), time.Now().AddDate(0, 0, -10), inv.ID, schoolID); err != nil {
			t.Fatalf("backdating invoice: %v", err)
		}

		errs := runConcurrently(viewers+1, func(i int) error {
			if i == 0 {
				_, err := payments.RecordOfflinePayment(ctx, schoolID, inv.ID, "user-bursar", service.RecordOfflinePaymentDTO{Amount: 200, Mode: domain.PaymentModeCash})
				return err
			}
			_, err := invoices.GetInvoice(ctx, schoolID, inv.ID)
			return err
		})
		for i, err := range errs {
			if err != nil {
				t.Fatalf("racing call %d failed: %v", i, err)
			}
		}

		got, err := repo.GetInvoice(ctx, schoolID, inv.ID)
		if err != nil {
			t.Fatalf("GetInvoice() error: %v", err)
		}
		if got.AmountPaid != 200 || got.AmountDue != 300 {
			t.Fatalf("after a 200 payment on 500 raced by overdue refreshes: paid=%v due=%v status=%s; want paid=200 due=300",
				got.AmountPaid, got.AmountDue, got.Status)
		}
	}
}
