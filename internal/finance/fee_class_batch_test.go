package finance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/internal/finance/handler"
	"github.com/ratanachh/skool-management/internal/finance/infrastructure"
	"github.com/ratanachh/skool-management/internal/finance/service"
	financeMigrations "github.com/ratanachh/skool-management/migrations/finance"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/response"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// FU-W4-8 / SEC-INC1-10-01: a class-specific fee structure only bills its own class.

func TestFeeStructure_AppliesToClass(t *testing.T) {
	tests := []struct {
		name      string
		structure domain.FeeStructure
		classID   string
		want      bool
	}{
		{name: "school-wide structure applies to any class", structure: domain.FeeStructure{}, classID: "cls-g10", want: true},
		{name: "class-specific structure applies to its own class", structure: domain.FeeStructure{ClassID: "cls-g9"}, classID: "cls-g9", want: true},
		{name: "class-specific structure rejects another class", structure: domain.FeeStructure{ClassID: "cls-g9"}, classID: "cls-g10", want: false},
		{name: "class-specific structure rejects an empty class", structure: domain.FeeStructure{ClassID: "cls-g9"}, classID: "", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.structure.AppliesToClass(tt.classID); got != tt.want {
				t.Errorf("AppliesToClass(%q) = %v, want %v", tt.classID, got, tt.want)
			}
		})
	}
}

func TestInvoiceService_GenerateBatchInvoices_FeeStructureClass(t *testing.T) {
	students := []memberclient.Student{
		{ID: "std-1", FirstName: "Alex", LastName: "Morgan", ClassID: "cls-g9", ClassName: "Grade 9", SectionID: "sec-9a"},
	}
	tests := []struct {
		name        string
		feeClassID  string
		schoolID    string
		targetClass string
		section     string
		wantErr     error
		wantCreated int
	}{
		{name: "matching class is billed", feeClassID: "cls-g9", schoolID: testSchoolID, targetClass: "cls-g9", wantCreated: 1},
		{name: "matching class section is billed", feeClassID: "cls-g9", schoolID: testSchoolID, targetClass: "cls-g9", section: "sec-9a", wantCreated: 1},
		{name: "other class is rejected", feeClassID: "cls-g9", schoolID: testSchoolID, targetClass: "cls-g10", wantErr: domain.ErrFeeStructureClassMismatch},
		{name: "other class section is rejected", feeClassID: "cls-g9", schoolID: testSchoolID, targetClass: "cls-g10", section: "sec-10a", wantErr: domain.ErrFeeStructureClassMismatch},
		{name: "school-wide structure bills any class", feeClassID: "", schoolID: testSchoolID, targetClass: "cls-g10", wantCreated: 1},
		{name: "other tenant's structure is not found", feeClassID: "cls-g9", schoolID: "tenant-other", targetClass: "cls-g9", wantErr: domain.ErrFeeStructureNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newMockFinanceRepository()
			fs := seedFeeStructure(t, repo, &domain.FeeStructure{
				Name: "Tuition", ClassID: tt.feeClassID, FeeHeadType: domain.FeeHeadTuition, Amount: 500, Cycle: domain.FeeCycleTermly,
			})
			svc := newTestInvoiceService(t, repo, students)

			result, err := svc.GenerateBatchInvoices(context.Background(), tt.schoolID, service.GenerateBatchInvoicesDTO{
				AcademicYearID:  testAcademicYearID,
				ClassID:         tt.targetClass,
				SectionID:       tt.section,
				FeeStructureIDs: []string{fs.ID},
				PeriodLabel:     "Term 1 2026-27",
			})
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("GenerateBatchInvoices() error = %v, want %v", err, tt.wantErr)
				}
				if invoices, _ := repo.ListInvoices(context.Background(), testSchoolID, "", "", ""); len(invoices) != 0 {
					t.Errorf("expected no invoices after a rejected batch, got %d", len(invoices))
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
}

func TestInvoiceHTTPHandler_BatchGenerate_FeeStructureClassMismatch(t *testing.T) {
	repo := newMockFinanceRepository()
	fs := seedFeeStructure(t, repo, &domain.FeeStructure{
		Name: "Grade 9 Tuition", ClassID: "cls-g9", FeeHeadType: domain.FeeHeadTuition, Amount: 500, Cycle: domain.FeeCycleTermly,
	})
	app := setupTestFinanceApp(t, repo, nil)

	payload, _ := json.Marshal(service.GenerateBatchInvoicesDTO{
		AcademicYearID: testAcademicYearID, ClassID: "cls-g10", FeeStructureIDs: []string{fs.ID}, PeriodLabel: "Term 1 2026-27",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/invoices/batch-generate", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-ID", "kc-user-admin")
	req.Header.Set("X-User-Role", "SCHOOL_ADMIN")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test() failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", resp.StatusCode)
	}
	var body response.APIResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if body.Error != domain.ErrFeeStructureClassMismatch.Error() {
		t.Errorf("expected the apperr message %q, got %q", domain.ErrFeeStructureClassMismatch.Error(), body.Error)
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

func newFeeClassBatchHTTPApp(t *testing.T, repo *mockFinanceRepository, students []memberclient.Student) *fiber.App {
	t.Helper()
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		tenantID := c.Get("X-Tenant-ID")
		if tenantID == "" {
			tenantID = testSchoolID
		}
		c.Locals("tenant_id", tenantID)
		c.Locals("user_id", c.Get("X-User-ID"))
		c.Locals("user_role", c.Get("X-User-Role"))
		return c.Next()
	})

	memberSrv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/students" {
			http.Error(w, "unexpected member-service path", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": students})
	})
	t.Cleanup(memberSrv.Close)
	memberClient := memberclienttest.NewClient(memberSrv.URL)

	feeSvc := service.NewFeeService(repo, newTxRunner(repo), newOutboxAppender())
	invoiceSvc := service.NewInvoiceService(repo, memberClient, newTxRunner(repo), newOutboxAppender())
	paymentSvc := service.NewPaymentService(repo, newTxRunner(repo), newOutboxAppender())
	reportSvc := service.NewReportService(repo)

	api := app.Group("/api/v1")
	handler.NewFeeHTTPHandler(feeSvc).RegisterRoutes(api)
	handler.NewInvoiceHTTPHandler(invoiceSvc, paymentSvc, reportSvc).RegisterRoutes(api)
	return app
}

func TestInvoiceHTTPHandler_BatchGenerate_FeeStructureClassMatrix(t *testing.T) {
	students := []memberclient.Student{
		{ID: "std-1", FirstName: "Alex", LastName: "Morgan", ClassID: "cls-g9", ClassName: "Grade 9", SectionID: "sec-9a"},
	}

	tests := []struct {
		name       string
		tenantID   string
		targetCls  string
		targetSec  string
		useFees    func(classFeeID, schoolFeeID string) []string
		wantStatus int
		wantErr    string
		wantCount  int
	}{
		{
			name:       "class-specific structure rejects other class with 400 apperr",
			tenantID:   testSchoolID,
			targetCls:  "cls-g10",
			useFees:    func(classFeeID, _ string) []string { return []string{classFeeID} },
			wantStatus: http.StatusBadRequest,
			wantErr:    domain.ErrFeeStructureClassMismatch.Error(),
		},
		{
			name:       "class-specific structure rejects section of other class with 400 apperr",
			tenantID:   testSchoolID,
			targetCls:  "cls-g10",
			targetSec:  "sec-10a",
			useFees:    func(classFeeID, _ string) []string { return []string{classFeeID} },
			wantStatus: http.StatusBadRequest,
			wantErr:    domain.ErrFeeStructureClassMismatch.Error(),
		},
		{
			name:       "mixed school-wide and mismatched class structure rejects entire batch",
			tenantID:   testSchoolID,
			targetCls:  "cls-g10",
			useFees:    func(classFeeID, schoolFeeID string) []string { return []string{schoolFeeID, classFeeID} },
			wantStatus: http.StatusBadRequest,
			wantErr:    domain.ErrFeeStructureClassMismatch.Error(),
		},
		{
			name:       "other tenant fee structure returns not found",
			tenantID:   "tenant-other-school",
			targetCls:  "cls-g9",
			useFees:    func(classFeeID, _ string) []string { return []string{classFeeID} },
			wantStatus: http.StatusBadRequest,
			wantErr:    domain.ErrFeeStructureNotFound.Error(),
		},
		{
			name:       "class-specific structure succeeds for its own class",
			tenantID:   testSchoolID,
			targetCls:  "cls-g9",
			useFees:    func(classFeeID, _ string) []string { return []string{classFeeID} },
			wantStatus: http.StatusCreated,
			wantCount:  1,
		},
		{
			name:       "class-specific structure succeeds for a section of its own class",
			tenantID:   testSchoolID,
			targetCls:  "cls-g9",
			targetSec:  "sec-9a",
			useFees:    func(classFeeID, _ string) []string { return []string{classFeeID} },
			wantStatus: http.StatusCreated,
			wantCount:  1,
		},
		{
			name:       "school-wide structure succeeds for any class",
			tenantID:   testSchoolID,
			targetCls:  "cls-g10",
			useFees:    func(_, schoolFeeID string) []string { return []string{schoolFeeID} },
			wantStatus: http.StatusCreated,
			wantCount:  1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newMockFinanceRepository()
			classFee := seedFeeStructure(t, repo, &domain.FeeStructure{
				ID: "fs-g9", Name: "Grade 9 Lab", ClassID: "cls-g9", FeeHeadType: domain.FeeHeadLab, Amount: 100, Cycle: domain.FeeCycleTermly,
			})
			schoolFee := seedFeeStructure(t, repo, &domain.FeeStructure{
				ID: "fs-all", Name: "Library", FeeHeadType: domain.FeeHeadLibrary, Amount: 50, Cycle: domain.FeeCycleTermly,
			})
			app := newFeeClassBatchHTTPApp(t, repo, students)

			payload, _ := json.Marshal(service.GenerateBatchInvoicesDTO{
				AcademicYearID:  testAcademicYearID,
				ClassID:         tt.targetCls,
				SectionID:       tt.targetSec,
				FeeStructureIDs: tt.useFees(classFee.ID, schoolFee.ID),
				PeriodLabel:     "Term 1 2026-27",
			})
			req := httptest.NewRequest(http.MethodPost, "/api/v1/invoices/batch-generate", bytes.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Tenant-ID", tt.tenantID)
			req.Header.Set("X-User-ID", "kc-user-admin")
			req.Header.Set("X-User-Role", "SCHOOL_ADMIN")

			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("app.Test() failed: %v", err)
			}
			defer func() { _ = resp.Body.Close() }()

			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
			var apiResp response.APIResponse
			if err := json.NewDecoder(resp.Body).Decode(&apiResp); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if tt.wantErr != "" {
				if apiResp.Success {
					t.Fatal("expected success=false on rejected batch")
				}
				if apiResp.Error != tt.wantErr {
					t.Errorf("error = %q, want %q", apiResp.Error, tt.wantErr)
				}
				if invs, _ := repo.ListInvoices(context.Background(), tt.tenantID, "", "", ""); len(invs) != 0 {
					t.Errorf("expected 0 invoices persisted on failure, got %d", len(invs))
				}
				return
			}
			if !apiResp.Success {
				t.Fatalf("expected success=true, got error=%q", apiResp.Error)
			}
			if invs, _ := repo.ListInvoices(context.Background(), tt.tenantID, "", "", ""); len(invs) != tt.wantCount {
				t.Errorf("expected %d invoices persisted, got %d", tt.wantCount, len(invs))
			}
		})
	}
}
