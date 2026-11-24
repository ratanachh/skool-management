package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// ListSalaryStructures returns the salary structures matching the optional staffID and activeOnly filter.
func (c *GatewayClient) ListSalaryStructures(ctx context.Context, token string, staffID string, activeOnly bool) ([]domain.SalaryStructure, error) {
	q := url.Values{}
	if staffID != "" {
		q.Set("staff_id", staffID)
	}
	if activeOnly {
		q.Set("active_only", "true")
	}

	path := "/api/v1/salary-structures"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}

	var list []domain.SalaryStructure
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &list, nil); err != nil {
		return nil, err
	}
	return list, nil
}

// GetSalaryStructure returns a single salary structure by ID.
func (c *GatewayClient) GetSalaryStructure(ctx context.Context, token string, id string) (*domain.SalaryStructure, error) {
	var ss domain.SalaryStructure
	path := "/api/v1/salary-structures/" + url.PathEscape(id)
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &ss, nil); err != nil {
		return nil, err
	}
	return &ss, nil
}

// CreateSalaryStructure defines a staff member's recurring salary configuration.
func (c *GatewayClient) CreateSalaryStructure(ctx context.Context, token string, req domain.CreateSalaryStructureRequest) (*domain.SalaryStructure, error) {
	var ss domain.SalaryStructure
	if err := c.callJSON(ctx, token, http.MethodPost, "/api/v1/salary-structures", req, &ss, nil); err != nil {
		return nil, err
	}
	return &ss, nil
}

// UpdateSalaryStructure updates the mutable fields of an existing salary structure.
func (c *GatewayClient) UpdateSalaryStructure(ctx context.Context, token string, id string, req domain.UpdateSalaryStructureRequest) (*domain.SalaryStructure, error) {
	var ss domain.SalaryStructure
	path := "/api/v1/salary-structures/" + url.PathEscape(id)
	if err := c.callJSON(ctx, token, http.MethodPut, path, req, &ss, nil); err != nil {
		return nil, err
	}
	return &ss, nil
}

// DeleteSalaryStructure permanently removes a salary structure.
func (c *GatewayClient) DeleteSalaryStructure(ctx context.Context, token string, id string) error {
	path := "/api/v1/salary-structures/" + url.PathEscape(id)
	return c.callJSON(ctx, token, http.MethodDelete, path, nil, nil, nil)
}

// CreatePayrollRun generates a batch payroll run with DRAFT payslips.
func (c *GatewayClient) CreatePayrollRun(ctx context.Context, token string, req domain.CreatePayrollRunRequest) (*domain.BatchPayrollResult, error) {
	var res domain.BatchPayrollResult
	if err := c.callJSON(ctx, token, http.MethodPost, "/api/v1/payroll-runs", req, &res, nil); err != nil {
		return nil, err
	}
	return &res, nil
}

// ListPayrollRuns lists monthly payroll runs, optionally filtered by status.
func (c *GatewayClient) ListPayrollRuns(ctx context.Context, token string, status string) ([]domain.PayrollRun, error) {
	path := "/api/v1/payroll-runs"
	if status != "" {
		path += "?status=" + url.QueryEscape(status)
	}

	var list []domain.PayrollRun
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &list, nil); err != nil {
		return nil, err
	}
	return list, nil
}

// GetPayrollRun returns one payroll run by ID.
func (c *GatewayClient) GetPayrollRun(ctx context.Context, token string, id string) (*domain.PayrollRun, error) {
	var run domain.PayrollRun
	path := "/api/v1/payroll-runs/" + url.PathEscape(id)
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &run, nil); err != nil {
		return nil, err
	}
	return &run, nil
}

// SubmitPayrollRun advances a DRAFT run to PENDING_APPROVAL.
func (c *GatewayClient) SubmitPayrollRun(ctx context.Context, token string, id string) (*domain.PayrollRun, error) {
	var run domain.PayrollRun
	path := "/api/v1/payroll-runs/" + url.PathEscape(id) + "/submit"
	if err := c.callJSON(ctx, token, http.MethodPost, path, nil, &run, nil); err != nil {
		return nil, err
	}
	return &run, nil
}

// ApprovePayrollRun advances a PENDING_APPROVAL run to APPROVED.
func (c *GatewayClient) ApprovePayrollRun(ctx context.Context, token string, id string) (*domain.PayrollRun, error) {
	var run domain.PayrollRun
	path := "/api/v1/payroll-runs/" + url.PathEscape(id) + "/approve"
	if err := c.callJSON(ctx, token, http.MethodPost, path, nil, &run, nil); err != nil {
		return nil, err
	}
	return &run, nil
}

// MarkPayrollRunPaid advances an APPROVED run to PAID.
func (c *GatewayClient) MarkPayrollRunPaid(ctx context.Context, token string, id string) (*domain.PayrollRun, error) {
	var run domain.PayrollRun
	path := "/api/v1/payroll-runs/" + url.PathEscape(id) + "/mark-paid"
	if err := c.callJSON(ctx, token, http.MethodPost, path, nil, &run, nil); err != nil {
		return nil, err
	}
	return &run, nil
}

// CancelPayrollRun cancels a DRAFT or PENDING_APPROVAL run.
func (c *GatewayClient) CancelPayrollRun(ctx context.Context, token string, id string) (*domain.PayrollRun, error) {
	var run domain.PayrollRun
	path := "/api/v1/payroll-runs/" + url.PathEscape(id) + "/cancel"
	if err := c.callJSON(ctx, token, http.MethodPost, path, nil, &run, nil); err != nil {
		return nil, err
	}
	return &run, nil
}

// ListRunPayslips returns all payslips for a specific payroll run.
func (c *GatewayClient) ListRunPayslips(ctx context.Context, token string, runID string) ([]domain.Payslip, error) {
	var list []domain.Payslip
	path := "/api/v1/payroll-runs/" + url.PathEscape(runID) + "/payslips"
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &list, nil); err != nil {
		return nil, err
	}
	return list, nil
}

// GetPayslip returns a single payslip by ID.
func (c *GatewayClient) GetPayslip(ctx context.Context, token string, id string) (*domain.Payslip, error) {
	var p domain.Payslip
	path := "/api/v1/payslips/" + url.PathEscape(id)
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &p, nil); err != nil {
		return nil, err
	}
	return &p, nil
}

// AddPayslipAdjustment appends a bonus, overtime, or manual correction line item to a DRAFT payslip.
func (c *GatewayClient) AddPayslipAdjustment(ctx context.Context, token string, payslipID string, req domain.PayslipAdjustmentRequest) (*domain.Payslip, error) {
	var p domain.Payslip
	path := "/api/v1/payslips/" + url.PathEscape(payslipID) + "/adjustments"
	if err := c.callJSON(ctx, token, http.MethodPost, path, req, &p, nil); err != nil {
		return nil, err
	}
	return &p, nil
}

// GetDisbursementReport returns the bank transfer rows for an APPROVED or PAID payroll run.
func (c *GatewayClient) GetDisbursementReport(ctx context.Context, token string, runID string) ([]domain.DisbursementEntry, error) {
	var list []domain.DisbursementEntry
	path := "/api/v1/payroll-runs/" + url.PathEscape(runID) + "/disbursement-report"
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &list, nil); err != nil {
		return nil, err
	}
	return list, nil
}

// ListMyPayslips lists the authenticated teacher's own payslips from APPROVED or PAID runs.
func (c *GatewayClient) ListMyPayslips(ctx context.Context, token string) ([]domain.Payslip, error) {
	var list []domain.Payslip
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/staff/payslips", nil, &list, nil); err != nil {
		return nil, err
	}
	return list, nil
}

// GetMyPayslip returns a single payslip for the authenticated teacher.
func (c *GatewayClient) GetMyPayslip(ctx context.Context, token string, id string) (*domain.Payslip, error) {
	var p domain.Payslip
	path := "/api/v1/staff/payslips/" + url.PathEscape(id)
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &p, nil); err != nil {
		return nil, err
	}
	return &p, nil
}

// Ensure unused strconv isn't imported if not needed
var _ = strconv.Itoa
