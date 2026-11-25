package finance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/internal/finance/handler"
	"github.com/ratanachh/skool-management/internal/finance/service"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
	"github.com/ratanachh/skool-management/pkg/response"
)

func qaFeeClassHTTPApp(t *testing.T, repo *mockFinanceRepository, students []memberclient.Student) *fiber.App {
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

func TestQA_InvoiceHTTPHandler_BatchGenerate_FeeStructureClassMatrix(t *testing.T) {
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
			app := qaFeeClassHTTPApp(t, repo, students)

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
