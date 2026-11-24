package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// -------------------------------------------------------------
// Fee Structures (INC1-09)
// -------------------------------------------------------------

// ListFeeStructures lists fee structures matching the filter via GET /api/v1/fee-structures.
func (c *GatewayClient) ListFeeStructures(ctx context.Context, token string, filter domain.FeeStructureFilter) ([]domain.FeeStructure, error) {
	q := url.Values{}
	if filter.AcademicYearID != "" {
		q.Set("academic_year_id", filter.AcademicYearID)
	}
	if filter.ClassID != "" {
		q.Set("class_id", filter.ClassID)
	}
	if filter.ActiveOnly {
		q.Set("active_only", "true")
	}

	path := "/api/v1/fee-structures"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}

	var list []domain.FeeStructure
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &list, nil); err != nil {
		return nil, err
	}
	return list, nil
}

// GetFeeStructure returns a single fee structure by ID via GET /api/v1/fee-structures/:id.
func (c *GatewayClient) GetFeeStructure(ctx context.Context, token string, id string) (*domain.FeeStructure, error) {
	var fs domain.FeeStructure
	path := "/api/v1/fee-structures/" + url.PathEscape(id)
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &fs, nil); err != nil {
		return nil, err
	}
	return &fs, nil
}

// CreateFeeStructure creates a new fee structure via POST /api/v1/fee-structures.
func (c *GatewayClient) CreateFeeStructure(ctx context.Context, token string, req domain.CreateFeeStructureRequest) (*domain.FeeStructure, error) {
	var fs domain.FeeStructure
	if err := c.callJSON(ctx, token, http.MethodPost, "/api/v1/fee-structures", req, &fs, nil); err != nil {
		return nil, err
	}
	return &fs, nil
}

// UpdateFeeStructure updates an existing fee structure via PUT /api/v1/fee-structures/:id.
func (c *GatewayClient) UpdateFeeStructure(ctx context.Context, token string, id string, req domain.UpdateFeeStructureRequest) (*domain.FeeStructure, error) {
	var fs domain.FeeStructure
	path := "/api/v1/fee-structures/" + url.PathEscape(id)
	if err := c.callJSON(ctx, token, http.MethodPut, path, req, &fs, nil); err != nil {
		return nil, err
	}
	return &fs, nil
}

// DeleteFeeStructure deletes a fee structure via DELETE /api/v1/fee-structures/:id.
func (c *GatewayClient) DeleteFeeStructure(ctx context.Context, token string, id string) error {
	path := "/api/v1/fee-structures/" + url.PathEscape(id)
	return c.callJSON(ctx, token, http.MethodDelete, path, nil, nil, nil)
}

// -------------------------------------------------------------
// Student Discounts (INC1-09)
// -------------------------------------------------------------

// ListDiscounts lists student discounts via GET /api/v1/discounts.
func (c *GatewayClient) ListDiscounts(ctx context.Context, token string, studentID string, activeOnly bool) ([]domain.StudentDiscount, error) {
	q := url.Values{}
	if studentID != "" {
		q.Set("student_id", studentID)
	}
	if activeOnly {
		q.Set("active_only", "true")
	}

	path := "/api/v1/discounts"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}

	var list []domain.StudentDiscount
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &list, nil); err != nil {
		return nil, err
	}
	return list, nil
}

// CreateDiscount creates a new student discount via POST /api/v1/discounts.
func (c *GatewayClient) CreateDiscount(ctx context.Context, token string, req domain.CreateDiscountRequest) (*domain.StudentDiscount, error) {
	var d domain.StudentDiscount
	if err := c.callJSON(ctx, token, http.MethodPost, "/api/v1/discounts", req, &d, nil); err != nil {
		return nil, err
	}
	return &d, nil
}

// UpdateDiscount updates an existing student discount via PUT /api/v1/discounts/:id.
func (c *GatewayClient) UpdateDiscount(ctx context.Context, token string, id string, req domain.UpdateDiscountRequest) (*domain.StudentDiscount, error) {
	var d domain.StudentDiscount
	path := "/api/v1/discounts/" + url.PathEscape(id)
	if err := c.callJSON(ctx, token, http.MethodPut, path, req, &d, nil); err != nil {
		return nil, err
	}
	return &d, nil
}

// DeleteDiscount deletes a student discount via DELETE /api/v1/discounts/:id.
func (c *GatewayClient) DeleteDiscount(ctx context.Context, token string, id string) error {
	path := "/api/v1/discounts/" + url.PathEscape(id)
	return c.callJSON(ctx, token, http.MethodDelete, path, nil, nil, nil)
}

// -------------------------------------------------------------
// Invoices & Batch Generation (INC1-10, INC1-11)
// -------------------------------------------------------------

// GenerateInvoices batch generates invoices via POST /api/v1/invoices/batch-generate.
func (c *GatewayClient) GenerateInvoices(ctx context.Context, token string, req domain.GenerateInvoicesRequest) (*domain.BatchInvoiceResult, error) {
	var res domain.BatchInvoiceResult
	if err := c.callJSON(ctx, token, http.MethodPost, "/api/v1/invoices/batch-generate", req, &res, nil); err != nil {
		return nil, err
	}
	return &res, nil
}

// ListInvoices lists invoices via GET /api/v1/invoices.
func (c *GatewayClient) ListInvoices(ctx context.Context, token string, filter domain.InvoiceFilter) ([]domain.Invoice, error) {
	q := url.Values{}
	if filter.StudentID != "" {
		q.Set("student_id", filter.StudentID)
	}
	if filter.ClassID != "" {
		q.Set("class_id", filter.ClassID)
	}
	if filter.Status != "" {
		q.Set("status", filter.Status)
	}

	path := "/api/v1/invoices"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}

	var list []domain.Invoice
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &list, nil); err != nil {
		return nil, err
	}
	return list, nil
}

// GetInvoice returns an invoice by ID via GET /api/v1/invoices/:id.
func (c *GatewayClient) GetInvoice(ctx context.Context, token string, id string) (*domain.Invoice, error) {
	var inv domain.Invoice
	path := "/api/v1/invoices/" + url.PathEscape(id)
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &inv, nil); err != nil {
		return nil, err
	}
	return &inv, nil
}

// CancelInvoice voids an invoice via POST /api/v1/invoices/:id/cancel.
func (c *GatewayClient) CancelInvoice(ctx context.Context, token string, id string, reason string) error {
	path := "/api/v1/invoices/" + url.PathEscape(id) + "/cancel"
	payload := map[string]string{"reason": reason}
	return c.callJSON(ctx, token, http.MethodPost, path, payload, nil, nil)
}

// -------------------------------------------------------------
// Payments (INC1-11)
// -------------------------------------------------------------

// RecordOfflinePayment records a cash/bank payment via POST /api/v1/invoices/:id/payments/offline.
func (c *GatewayClient) RecordOfflinePayment(ctx context.Context, token string, invoiceID string, req domain.OfflinePaymentRequest) (*domain.Payment, error) {
	var p domain.Payment
	path := "/api/v1/invoices/" + url.PathEscape(invoiceID) + "/payments/offline"
	if err := c.callJSON(ctx, token, http.MethodPost, path, req, &p, nil); err != nil {
		return nil, err
	}
	return &p, nil
}

// ListInvoicePayments lists payments made toward an invoice via GET /api/v1/invoices/:id/payments.
func (c *GatewayClient) ListInvoicePayments(ctx context.Context, token string, invoiceID string) ([]domain.Payment, error) {
	var list []domain.Payment
	path := "/api/v1/invoices/" + url.PathEscape(invoiceID) + "/payments"
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &list, nil); err != nil {
		return nil, err
	}
	return list, nil
}

// -------------------------------------------------------------
// Defaulters & Reporting (INC1-12)
// -------------------------------------------------------------

// ListDefaulters lists fee defaulters via GET /api/v1/finance-reports/defaulters.
func (c *GatewayClient) ListDefaulters(ctx context.Context, token string, classID string, minDaysOverdue int) ([]domain.DefaulterEntry, error) {
	q := url.Values{}
	if classID != "" {
		q.Set("class_id", classID)
	}
	if minDaysOverdue > 0 {
		q.Set("min_days_overdue", strconv.Itoa(minDaysOverdue))
	}

	path := "/api/v1/finance-reports/defaulters"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}

	var list []domain.DefaulterEntry
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &list, nil); err != nil {
		return nil, err
	}
	return list, nil
}

// ListAcademicYears returns all academic years via GET /api/v1/academic/years.
func (c *GatewayClient) ListAcademicYears(ctx context.Context, token string) ([]domain.AcademicYear, error) {
	var list []domain.AcademicYear
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/academic/years", nil, &list, nil); err != nil {
		return nil, err
	}
	return list, nil
}
