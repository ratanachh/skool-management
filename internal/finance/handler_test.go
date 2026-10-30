package finance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/internal/finance/handler"
	"github.com/ratanachh/skool-management/internal/finance/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
	"github.com/ratanachh/skool-management/pkg/response"
)

func setupTestFinanceApp(t *testing.T, repo *mockFinanceRepository, authorizedByUser map[string]memberclient.AuthorizedStudents) *fiber.App {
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
		userID := r.URL.Query().Get("user_id")
		authorized, ok := authorizedByUser[userID]
		w.Header().Set("Content-Type", "application/json")
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(fiber.Map{"success": false, "error": "not found"})
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(fiber.Map{"success": true, "data": authorized})
	})
	t.Cleanup(memberSrv.Close)
	memberClient := memberclienttest.NewClient(memberSrv.URL)

	cfg := &config.Config{}
	feeSvc := service.NewFeeService(cfg, repo, newTxRunner(repo), newOutboxAppender())
	invoiceSvc := service.NewInvoiceService(cfg, repo, memberClient, newTxRunner(repo), newOutboxAppender())
	paymentSvc := service.NewPaymentService(cfg, repo, newTxRunner(repo), newOutboxAppender())
	reportSvc := service.NewReportService(cfg, repo)

	api := app.Group("/api/v1")
	handler.NewFeeHTTPHandler(feeSvc).RegisterRoutes(api)
	handler.NewInvoiceHTTPHandler(invoiceSvc, paymentSvc, reportSvc).RegisterRoutes(api)
	handler.NewPortalHTTPHandler(invoiceSvc, paymentSvc, memberClient).RegisterRoutes(api)
	return app
}

func TestFeeHTTPHandler_RBACGating(t *testing.T) {
	repo := newMockFinanceRepository()
	app := setupTestFinanceApp(t, repo, nil)

	payload, _ := json.Marshal(service.CreateFeeStructureDTO{
		AcademicYearID: testAcademicYearID, Name: "Tuition", FeeHeadType: domain.FeeHeadTuition, Amount: 500,
	})

	t.Run("unhappy - teacher cannot create a fee structure", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/fee-structures", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User-ID", "kc-user-teacher")
		req.Header.Set("X-User-Role", "TEACHER")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for a teacher, got %d (err: %v)", resp.StatusCode, err)
		}
	})

	t.Run("happy - school admin can create a fee structure", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/fee-structures", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User-ID", "kc-user-admin")
		req.Header.Set("X-User-Role", "SCHOOL_ADMIN")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusCreated {
			t.Fatalf("expected 201 Created for a school admin, got %d (err: %v)", resp.StatusCode, err)
		}
	})
}

func TestPortalHTTPHandler_StudentInvoices_OwnershipEnforced(t *testing.T) {
	repo := newMockFinanceRepository()
	inv := seedInvoice(t, repo, 0)

	authorized := map[string]memberclient.AuthorizedStudents{
		"kc-user-student-1": {Role: "STUDENT", StudentIDs: []string{inv.StudentID}},
	}
	app := setupTestFinanceApp(t, repo, authorized)

	t.Run("happy - student views their own invoice", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/student/invoices/"+inv.ID, nil)
		req.Header.Set("X-User-ID", "kc-user-student-1")
		req.Header.Set("X-User-Role", "STUDENT")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusOK {
			t.Fatalf("expected 200 OK, got %d (err: %v)", resp.StatusCode, err)
		}
	})

	t.Run("unhappy - an unrecognized caller is denied", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/student/invoices/"+inv.ID, nil)
		req.Header.Set("X-User-ID", "kc-user-unknown")
		req.Header.Set("X-User-Role", "STUDENT")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusForbidden {
			t.Fatalf("expected 403 Forbidden, got %d (err: %v)", resp.StatusCode, err)
		}
	})

	t.Run("unhappy - a student cannot view another student's invoice by guessing its ID", func(t *testing.T) {
		otherInv := &domain.Invoice{
			ID: "inv-other-student", SchoolID: testSchoolID, StudentID: "std-someone-else", AcademicYearID: testAcademicYearID,
			PeriodLabel: "Term 1", IssueDate: time.Now(), DueDate: time.Now().AddDate(0, 0, 14),
			LineItems: []domain.InvoiceLineItem{{Amount: 500, NetAmount: 500}},
		}
		otherInv.RecalculateTotals()
		if err := repo.CreateInvoice(context.Background(), otherInv); err != nil {
			t.Fatalf("failed to seed other student's invoice: %v", err)
		}

		req := httptest.NewRequest(http.MethodGet, "/api/v1/student/invoices/"+otherInv.ID, nil)
		req.Header.Set("X-User-ID", "kc-user-student-1")
		req.Header.Set("X-User-Role", "STUDENT")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusForbidden {
			t.Fatalf("expected 403 Forbidden when the invoice ID belongs to a different student, got %d (err: %v)", resp.StatusCode, err)
		}
	})
}

func TestInvoiceHTTPHandler_BatchGenerateAndPaymentFlow(t *testing.T) {
	repo := newMockFinanceRepository()
	app := setupTestFinanceApp(t, repo, nil)
	adminHeaders := map[string]string{"X-User-ID": "kc-user-admin", "X-User-Role": "SCHOOL_ADMIN"}

	// Batch-generate invoices would normally call member-service's real student roster; the test
	// app's fake member-service (used for the internal ownership endpoint) doesn't serve ListStudents,
	// so this sub-test exercises the request/response contract and RBAC rather than the full roster
	// fetch (covered instead by TestInvoiceService_GenerateBatchInvoices with its own fake roster).
	t.Run("unhappy - non-admin cannot list invoices", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/invoices", nil)
		req.Header.Set("X-User-ID", "kc-user-student-1")
		req.Header.Set("X-User-Role", "STUDENT")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusForbidden {
			t.Fatalf("expected 403 Forbidden, got %d (err: %v)", resp.StatusCode, err)
		}
	})

	t.Run("happy - admin can list invoices and record an offline payment", func(t *testing.T) {
		inv := seedInvoice(t, repo, 0)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/invoices?student_id="+inv.StudentID, nil)
		for k, v := range adminHeaders {
			req.Header.Set(k, v)
		}
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusOK {
			t.Fatalf("expected 200 OK listing invoices, got %d (err: %v)", resp.StatusCode, err)
		}
		var body response.APIResponse
		_ = json.NewDecoder(resp.Body).Decode(&body)
		if !body.Success {
			t.Errorf("expected success response listing invoices")
		}

		payPayload, _ := json.Marshal(service.RecordOfflinePaymentDTO{Amount: 500, Mode: domain.PaymentModeCash, TransactionRef: "RCPT-1"})
		payReq := httptest.NewRequest(http.MethodPost, "/api/v1/invoices/"+inv.ID+"/payments/offline", bytes.NewReader(payPayload))
		payReq.Header.Set("Content-Type", "application/json")
		for k, v := range adminHeaders {
			payReq.Header.Set(k, v)
		}
		payResp, err := app.Test(payReq)
		if err != nil || payResp.StatusCode != fiber.StatusCreated {
			t.Fatalf("expected 201 Created recording payment, got %d (err: %v)", payResp.StatusCode, err)
		}
	})
}
