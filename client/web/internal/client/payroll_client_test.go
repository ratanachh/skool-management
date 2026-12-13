package client_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

func TestPayrollClient_AllMethods(t *testing.T) {
	fakeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.Path

		sendJSON := func(status int, success bool, data any, errMsg string) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": success,
				"data":    data,
				"error":   errMsg,
			})
		}

		if r.Header.Get("X-Simulate-503") == "true" {
			sendJSON(http.StatusServiceUnavailable, false, nil, "service unavailable")
			return
		}
		if r.Header.Get("X-Simulate-404") == "true" {
			sendJSON(http.StatusNotFound, false, nil, "not found")
			return
		}

		switch key {
		case "GET /api/v1/salary-structures":
			sendJSON(http.StatusOK, true, []domain.SalaryStructure{
				{ID: "ss-1", StaffID: "staff-1", BaseSalary: 2000.0, IsActive: true},
			}, "")
		case "GET /api/v1/salary-structures/ss-1":
			sendJSON(http.StatusOK, true, domain.SalaryStructure{
				ID: "ss-1", StaffID: "staff-1", BaseSalary: 2000.0, IsActive: true,
			}, "")
		case "GET /api/v1/salary-structures/sim-500":
			sendJSON(http.StatusInternalServerError, false, nil, "internal server error")
		case "GET /api/v1/salary-structures/sim-503":
			sendJSON(http.StatusServiceUnavailable, false, nil, "service unavailable")
		case "POST /api/v1/salary-structures":
			sendJSON(http.StatusCreated, true, domain.SalaryStructure{
				ID: "ss-new", StaffID: "staff-1", BaseSalary: 2500.0, IsActive: true,
			}, "")
		case "PUT /api/v1/salary-structures/ss-1":
			sendJSON(http.StatusOK, true, domain.SalaryStructure{
				ID: "ss-1", StaffID: "staff-1", BaseSalary: 2800.0, IsActive: true,
			}, "")
		case "DELETE /api/v1/salary-structures/ss-1":
			sendJSON(http.StatusOK, true, map[string]bool{"deleted": true}, "")

		case "POST /api/v1/payroll-runs":
			sendJSON(http.StatusCreated, true, domain.BatchPayrollResult{
				Run:             &domain.PayrollRun{ID: "run-1", PeriodLabel: "Nov 2026", Status: domain.PayrollRunStatusDraft},
				PayslipsCreated: 5,
			}, "")
		case "GET /api/v1/payroll-runs":
			sendJSON(http.StatusOK, true, []domain.PayrollRun{
				{ID: "run-1", PeriodLabel: "Nov 2026", Status: domain.PayrollRunStatusDraft},
			}, "")
		case "GET /api/v1/payroll-runs/run-1":
			sendJSON(http.StatusOK, true, domain.PayrollRun{
				ID: "run-1", PeriodLabel: "Nov 2026", Status: domain.PayrollRunStatusDraft,
			}, "")
		case "POST /api/v1/payroll-runs/run-1/submit":
			sendJSON(http.StatusOK, true, domain.PayrollRun{
				ID: "run-1", PeriodLabel: "Nov 2026", Status: domain.PayrollRunStatusPendingApproval,
			}, "")
		case "POST /api/v1/payroll-runs/run-1/approve":
			sendJSON(http.StatusOK, true, domain.PayrollRun{
				ID: "run-1", PeriodLabel: "Nov 2026", Status: domain.PayrollRunStatusApproved,
			}, "")
		case "POST /api/v1/payroll-runs/run-1/mark-paid":
			sendJSON(http.StatusOK, true, domain.PayrollRun{
				ID: "run-1", PeriodLabel: "Nov 2026", Status: domain.PayrollRunStatusPaid,
			}, "")
		case "POST /api/v1/payroll-runs/run-1/cancel":
			sendJSON(http.StatusOK, true, domain.PayrollRun{
				ID: "run-1", PeriodLabel: "Nov 2026", Status: domain.PayrollRunStatusCancelled,
			}, "")

		case "GET /api/v1/payroll-runs/run-1/payslips":
			sendJSON(http.StatusOK, true, []domain.Payslip{
				{ID: "ps-1", PayrollRunID: "run-1", StaffID: "staff-1", NetAmount: 1800.0},
			}, "")
		case "GET /api/v1/payslips/ps-1":
			sendJSON(http.StatusOK, true, domain.Payslip{
				ID: "ps-1", PayrollRunID: "run-1", StaffID: "staff-1", NetAmount: 1800.0,
			}, "")
		case "POST /api/v1/payslips/ps-1/adjustments":
			sendJSON(http.StatusOK, true, domain.Payslip{
				ID: "ps-1", PayrollRunID: "run-1", StaffID: "staff-1", NetAmount: 1900.0,
			}, "")
		case "GET /api/v1/payroll-runs/run-1/disbursement-report":
			sendJSON(http.StatusOK, true, []domain.DisbursementEntry{
				{StaffID: "staff-1", StaffName: "Sok Dara", NetAmount: 1900.0, DeductionShortfall: 250.5, HasBankDetails: true},
			}, "")

		case "GET /api/v1/staff/payslips":
			sendJSON(http.StatusOK, true, []domain.Payslip{
				{ID: "ps-1", StaffID: "staff-1", NetAmount: 1800.0, Status: domain.PayrollRunStatusApproved},
			}, "")
		case "GET /api/v1/staff/payslips/ps-1":
			sendJSON(http.StatusOK, true, domain.Payslip{
				ID: "ps-1", StaffID: "staff-1", NetAmount: 1800.0, Status: domain.PayrollRunStatusApproved,
			}, "")
		default:
			sendJSON(http.StatusNotFound, false, nil, "endpoint not found")
		}
	}))
	defer fakeServer.Close()

	cfg := &config.Config{GatewayURL: fakeServer.URL}
	gc := client.NewGatewayClientWithHTTP(cfg, fakeServer.Client())
	ctx := context.Background()
	token := "jwt-test-token"

	// 1. ListSalaryStructures
	t.Run("ListSalaryStructures", func(t *testing.T) {
		res, err := gc.ListSalaryStructures(ctx, token, "staff-1", true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res) != 1 || res[0].ID != "ss-1" {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	// 2. GetSalaryStructure
	t.Run("GetSalaryStructure", func(t *testing.T) {
		res, err := gc.GetSalaryStructure(ctx, token, "ss-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.ID != "ss-1" {
			t.Fatalf("unexpected ID: %s", res.ID)
		}
	})

	// 3. CreateSalaryStructure
	t.Run("CreateSalaryStructure", func(t *testing.T) {
		res, err := gc.CreateSalaryStructure(ctx, token, domain.CreateSalaryStructureRequest{
			StaffID:    "staff-1",
			BaseSalary: 2500.0,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.ID != "ss-new" {
			t.Fatalf("unexpected ID: %s", res.ID)
		}
	})

	// 4. UpdateSalaryStructure
	t.Run("UpdateSalaryStructure", func(t *testing.T) {
		res, err := gc.UpdateSalaryStructure(ctx, token, "ss-1", domain.UpdateSalaryStructureRequest{
			BaseSalary: 2800.0,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.BaseSalary != 2800.0 {
			t.Fatalf("unexpected BaseSalary: %f", res.BaseSalary)
		}
	})

	// 5. DeleteSalaryStructure
	t.Run("DeleteSalaryStructure", func(t *testing.T) {
		err := gc.DeleteSalaryStructure(ctx, token, "ss-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	// 6. CreatePayrollRun
	t.Run("CreatePayrollRun", func(t *testing.T) {
		res, err := gc.CreatePayrollRun(ctx, token, domain.CreatePayrollRunRequest{
			PeriodLabel: "Nov 2026",
			PeriodStart: time.Now(),
			PeriodEnd:   time.Now().AddDate(0, 1, 0),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Run == nil || res.Run.ID != "run-1" {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	// 7. ListPayrollRuns
	t.Run("ListPayrollRuns", func(t *testing.T) {
		res, err := gc.ListPayrollRuns(ctx, token, "DRAFT")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res) != 1 || res[0].ID != "run-1" {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	// 8. GetPayrollRun
	t.Run("GetPayrollRun", func(t *testing.T) {
		res, err := gc.GetPayrollRun(ctx, token, "run-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.ID != "run-1" {
			t.Fatalf("unexpected ID: %s", res.ID)
		}
	})

	// 9. SubmitPayrollRun
	t.Run("SubmitPayrollRun", func(t *testing.T) {
		res, err := gc.SubmitPayrollRun(ctx, token, "run-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Status != domain.PayrollRunStatusPendingApproval {
			t.Fatalf("unexpected status: %s", res.Status)
		}
	})

	// 10. ApprovePayrollRun
	t.Run("ApprovePayrollRun", func(t *testing.T) {
		res, err := gc.ApprovePayrollRun(ctx, token, "run-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Status != domain.PayrollRunStatusApproved {
			t.Fatalf("unexpected status: %s", res.Status)
		}
	})

	// 11. MarkPayrollRunPaid
	t.Run("MarkPayrollRunPaid", func(t *testing.T) {
		res, err := gc.MarkPayrollRunPaid(ctx, token, "run-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Status != domain.PayrollRunStatusPaid {
			t.Fatalf("unexpected status: %s", res.Status)
		}
	})

	// 12. CancelPayrollRun
	t.Run("CancelPayrollRun", func(t *testing.T) {
		res, err := gc.CancelPayrollRun(ctx, token, "run-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Status != domain.PayrollRunStatusCancelled {
			t.Fatalf("unexpected status: %s", res.Status)
		}
	})

	// 13. ListRunPayslips
	t.Run("ListRunPayslips", func(t *testing.T) {
		res, err := gc.ListRunPayslips(ctx, token, "run-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res) != 1 || res[0].ID != "ps-1" {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	// 14. GetPayslip
	t.Run("GetPayslip", func(t *testing.T) {
		res, err := gc.GetPayslip(ctx, token, "ps-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.ID != "ps-1" {
			t.Fatalf("unexpected ID: %s", res.ID)
		}
	})

	// 15. AddPayslipAdjustment
	t.Run("AddPayslipAdjustment", func(t *testing.T) {
		res, err := gc.AddPayslipAdjustment(ctx, token, "ps-1", domain.PayslipAdjustmentRequest{
			Category: domain.LineItemBonus,
			Name:     "Performance Bonus",
			Amount:   100.0,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.NetAmount != 1900.0 {
			t.Fatalf("unexpected net: %f", res.NetAmount)
		}
	})

	// 16. GetDisbursementReport
	t.Run("GetDisbursementReport", func(t *testing.T) {
		res, err := gc.GetDisbursementReport(ctx, token, "run-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res) != 1 || res[0].StaffID != "staff-1" || res[0].DeductionShortfall != 250.5 {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	// 17. ListMyPayslips
	t.Run("ListMyPayslips", func(t *testing.T) {
		res, err := gc.ListMyPayslips(ctx, token)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res) != 1 || res[0].ID != "ps-1" {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	// 18. GetMyPayslip
	t.Run("GetMyPayslip", func(t *testing.T) {
		res, err := gc.GetMyPayslip(ctx, token, "ps-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.ID != "ps-1" {
			t.Fatalf("unexpected ID: %s", res.ID)
		}
	})

	// Error handling tests
	t.Run("Error_NotFound", func(t *testing.T) {
		_, err := gc.GetSalaryStructure(ctx, token, "non-existent")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		var apiErr *client.APIError
		if ok := errorsAs(err, &apiErr); !ok || apiErr.Status != http.StatusNotFound {
			t.Fatalf("expected 404 APIError, got: %v", err)
		}
	})

	t.Run("Error_InternalServerError", func(t *testing.T) {
		_, err := gc.GetSalaryStructure(ctx, token, "sim-500")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		var apiErr *client.APIError
		if ok := errorsAs(err, &apiErr); !ok || apiErr.Status != http.StatusInternalServerError {
			t.Fatalf("expected 500 APIError, got: %v", err)
		}
	})

	t.Run("Error_ServiceUnavailable", func(t *testing.T) {
		_, err := gc.GetSalaryStructure(ctx, token, "sim-503")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		var apiErr *client.APIError
		if ok := errorsAs(err, &apiErr); !ok || apiErr.Status != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 APIError, got: %v", err)
		}
	})
}

func errorsAs(err error, target any) bool {
	var apiErr **client.APIError
	if p, ok := target.(**client.APIError); ok {
		apiErr = p
	} else {
		return false
	}
	if ae, ok := err.(*client.APIError); ok {
		*apiErr = ae
		return true
	}
	return false
}
